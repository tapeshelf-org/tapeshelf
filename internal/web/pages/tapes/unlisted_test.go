package tapes

import (
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// The list and the details name a tape of which the catalog may not know everything, and say what helps. That
// depends on what has become of the tape.
func TestUnlisted(t *testing.T) {
	const id = "T001"
	is := func(c library.Condition) func(*library.Tape) {
		return func(t *library.Tape) {
			t.Unlisted, t.Condition = true, c
			if c != library.OK {
				t.State = library.State(c)
			}
		}
	}
	check := routes.TapeCheck(id)
	for name, tt := range map[string]struct {
		change     func(*library.Tape)
		cannotRead bool
		unread     bool   // it also has files that only it has
		says       string // "" if the pages say nothing
		buttons    int    // for a check, in all notices and beside "Browse files"
		link       string
	}{
		"counts":                       {is(library.OK), false, false, "A check reads these files and adds them to the catalog.", 1, ""},
		"no drive for it":              {is(library.OK), true, false, "A check reads these files", 0, ""},
		"check has failed":             {func(t *library.Tape) { is(library.OK)(t); t.Suspect, t.CheckFailedAt = true, new(now) }, false, false, "not all of them can be read", 1, ""},
		"lost":                         {is(library.Lost), false, false, "mark it as found, and then check it", 0, "Mark it as found"},
		"damaged":                      {is(library.Damaged), false, false, "also if the tape stays marked as damaged. Then rebuild it.", 1, "Rebuild it"},
		"a damaged older copy":         {func(t *library.Tape) { is(library.Damaged)(t); t.PartOf = "T005" }, false, false, "this tape is not rebuilt, so restore then what only it has. “Find and restore” asks before it reads a damaged tape. What the catalog does not know, you can only copy yourself. Mount the tape", 1, "What to do now"},
		"an older copy without an end": {func(t *library.Tape) { is(library.Damaged)(t); t.PartOf, t.NoEndAt = "T005", new(now) }, false, false, "asks before it reads a damaged tape. Do not repair it with another program", 1, "What to do now"},
		"an older copy, check has failed": {func(t *library.Tape) {
			is(library.OK)(t)
			t.Suspect, t.CheckFailedAt, t.PartOf = true, new(now), "T005"
		}, false, false, "restore what only this tape has now, while it still counts", 1, ""},
		"damaged, and has the only copy of a file": {is(library.Damaged), false, true, "So check the tape first", 1, "Rebuild it"},
		"damaged, and no drive for it":             {is(library.Damaged), true, false, "No drive here can read T001", 0, "Rebuild it"},
		"replaced":                                 {is(library.Replaced), false, false, "choose “I still have this tape”", 0, "I still have this tape"},
		"retired":                                  {is(library.Retired), false, false, "open /_tapeshelf/README.txt", 0, ""},
		"destroyed":                                {is(library.Destroyed), false, false, "", 0, ""},
		"known":                                    {func(*library.Tape) {}, false, false, "", 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := everyday(t)
			d.change(id, tt.change)
			d.cannotRead = tt.cannotRead
			if tt.unread {
				d.unread = []rebuilding.Unread{{Tape: library.Tape{ID: id}, Files: 1}}
			}
			one, _ := d.tape(id)
			if row := newRow(d, one, routes.TapesView{}, now); row.Unlisted != (tt.says != "") {
				t.Errorf("the row is marked: %t", row.Unlisted)
			}
			vm := newPanel(d, id, now)
			i := slices.IndexFunc(vm.Notices, func(n NoticeVM) bool { return n.Title == "Nobody knows everything that is on T001" })
			if (i >= 0) != (tt.says != "") || i >= 0 && !strings.Contains(vm.Notices[i].Text, tt.says) {
				t.Errorf("notice %d of %+v, want one that says %q", i, vm.Notices, tt.says)
			}
			buttons, links := 0, []string{}
			if vm.Check.URL == check {
				buttons++
			}
			for _, n := range vm.Notices {
				if one.PartOf != "" && strings.Contains(n.Text, "rebuild it") {
					t.Errorf("nothing rebuilds an older copy, and the page says %q", n.Text)
				}
				if n.Action.URL == check {
					buttons++
				}
				for _, l := range n.Links {
					links = append(links, l.Label)
				}
			}
			if buttons != tt.buttons || tt.link != "" && !slices.Contains(links, tt.link) {
				t.Errorf("there are %d buttons for a check and the links %q, want %d and %q", buttons, links, tt.buttons, tt.link)
			}
		})
	}

	t.Run("a damaged tape of snapshots", func(t *testing.T) {
		d := everyday(t)
		d.change("T009", is(library.Damaged))
		vm := newPanel(d, "T009", now)
		if !slices.ContainsFunc(vm.Notices, func(n NoticeVM) bool { return strings.Contains(n.Text, "this tape is not rebuilt") }) {
			t.Errorf("the notices are %+v", vm.Notices)
		}
		d.change("T009", func(t *library.Tape) { is(library.OK)(t); t.Suspect, t.CheckFailedAt = true, new(now) })
		for _, n := range newPanel(d, "T009", now).Notices {
			if n.Title == "Nobody knows everything that is on T009" && (!strings.Contains(n.Text, "Do that before you mark it as damaged") || strings.Contains(n.Text, "rebuild it")) {
				t.Errorf("while it counts, the page says %q", n.Text)
			}
		}
	})

	t.Run("without an end of data", func(t *testing.T) {
		one, _, err := fixture.Open(fixture.Everyday).NoEnd(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d := everyday(t)
		d.change(one.ID, func(t *library.Tape) { *t = one })
		golden.Check(t, "panel-no-end", Panel(newPanel(d, one.ID, now)))
	})

	d := everyday(t)
	d.change(id, is(library.Damaged))
	golden.Check(t, "panel-unlisted", Panel(newPanel(d, id, now)))
	one, _ := d.tape(id)
	golden.Check(t, "row-unlisted", List(ListVM{ID: listID, Rows: []RowVM{newRow(d, one, routes.TapesView{}, now)}}))
}
