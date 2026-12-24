package tapes

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

var now = fixture.Now

// everyday is the sample data, which a test changes.
func everyday(t *testing.T) data {
	t.Helper()
	d, err := (&Handler{app: fixture.Open(fixture.Everyday)}).load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (d data) change(id string, f func(*library.Tape)) {
	for i := range d.tapes {
		if d.tapes[i].ID == id {
			f(&d.tapes[i])
		}
	}
}

// gone marks a tape as one that does not count any more.
func gone(d data, id string, c library.Condition) {
	d.change(id, func(t *library.Tape) { t.Condition, t.State, t.NextCheckAt = c, library.State(c), nil })
}

// leave puts a tape on a trip.
func leave(d *data, id string) {
	d.trips = append(d.trips, library.Trip{ID: 9, From: "home", To: "family-house", Date: time.Date(2026, 12, 17, 0, 0, 0, 0, now.Location()), State: library.TripPacked})
	d.change(id, func(t *library.Tape) { t.Trip = 9 })
}

// mixed has a tape in every state.
func mixed(t *testing.T) data {
	d := everyday(t)
	gone(d, "T002", library.Lost)
	gone(d, "T003", library.Damaged)
	gone(d, "T004", library.Destroyed)
	gone(d, "T005", library.Replaced)
	d.change("T005", func(t *library.Tape) { t.ReplacedBy = "T007" })
	d.change("T007", func(t *library.Tape) { t.Replaces = "T005" })
	gone(d, "T101", library.Retired)
	leave(&d, "T006")
	d.change("T001", func(t *library.Tape) { t.Note = "The case is cracked.\nHandle with care." })
	return d
}

func row(t *testing.T, vm ListVM, id string) RowVM {
	t.Helper()
	i := slices.IndexFunc(vm.Rows, func(r RowVM) bool { return r.Tape == id })
	if i < 0 {
		t.Fatalf("the list does not have %s", id)
	}
	return vm.Rows[i]
}

// The columns of the mockup. What differs on purpose is in the comment.
func TestRows(t *testing.T) {
	vm := newList(everyday(t), routes.TapesView{Tape: "T007"}, now)
	for _, want := range []string{
		"T001|PS5|Vol. 1|Archive|2021–2025|1.46 TB|2/2 ok|Home|Dec 2025|Check due warn",
		"T002|PS4|Vol. 1|Archive|2014–2018|1.45 TB|2/2 ok|Home|Dec 2025|Full muted",
		"T003|Photos|Vol. 1|Photos|2010–2021|1.47 TB|1/1 muted|Home|Jan 14|Full muted",
		"T004|PS4|Vol. 2|Archive|2019–Oct 2026|1.45 TB|1/2 · no tape bad|Home|Oct 10|Full muted", // 2019–2026 there, but 2022–Sep 2026 for T005
		"T005|Photos|Vol. 2|Photos|2022–Sep 2026|1.48 TB|1/1 muted|Home|Oct 20|Full muted",
		"T006|PS5|Vol. 2|Archive|2025–Jul 2026|1.49 TB|1/2 · queued warn|Home|Jul 14|Full muted",
		"T007|Retro Games|Vol. 1|Archive|1,832 items, packed|1.47 TB|1/1 muted|Home|Dec 12|Full muted",
		"T008|PS5|Vol. 3|Archive|Jul–Dec 2026|1.15 TB|1/2 · when full muted|in the drive|Today|Open info",
		"T009|Projects & docs|Vol. 1|Snapshot|3 snapshots|381 GB|1/1 muted|Home|Sep 30|Open info", // 0.38 TB there
		"T101|PS5|Vol. 1|copy 2|of T001|1.46 TB|2/2 ok|Family house|Oct 11|Full muted",
		"T102|PS4|Vol. 1|copy 2|of T002|1.45 TB|2/2 ok|Family house|Oct 11|Full muted",
	} {
		r := row(t, vm, want[:4])
		kind := r.Kind
		if r.Copy != "" {
			kind = r.Copy
		}
		got := strings.Join([]string{r.Tape, r.Name, r.Volume, kind, r.About, r.Used, r.Copies.Text + " " + string(r.Copies.Tone), r.Where, r.Written, r.Status.Text + " " + string(r.Status.Tone)}, "|")
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
		if r.Current != (r.Tape == "T007") {
			t.Errorf("%s is the current row: %t", r.Tape, r.Current)
		}
	}
	if len(vm.Rows) != 11 || vm.Long || vm.Filtered != "" {
		t.Errorf("the list has %d rows, long %t, %q", len(vm.Rows), vm.Long, vm.Filtered)
	}
}

func TestRowsInOtherStates(t *testing.T) {
	vm := newList(mixed(t), routes.TapesView{}, now)
	for _, want := range []string{
		"T002|–|last at Home|Lost bad", "T003|–|Home|Damaged bad", "T004|–|–|Destroyed muted", "T005|–|Home|Replaced muted",
		"T006|1/2 · queued|on the way to Family house|Full muted", "T101|–|Family house|Retired muted",
	} {
		r := row(t, vm, want[:4])
		if got := strings.Join([]string{r.Tape, r.Copies.Text, r.Where, r.Status.Text + " " + string(r.Status.Tone)}, "|"); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	golden.Check(t, "list-states", List(vm))
	away := everyday(t)
	leave(&away, "T101")
	if got := newPanel(away, "T001", now).Notices; !slices.ContainsFunc(got, func(n NoticeVM) bool { return n.Text == "T001 at Home, T101 on the way to Family house." }) {
		t.Errorf("a copy on the way: %+v", got)
	}

	// A tape that was formatted and not written yet, and one whose collection is gone.
	d := everyday(t)
	d.change("T009", func(t *library.Tape) { t.WrittenAt = nil })
	d.change("T003", func(t *library.Tape) { t.Collection = "gone" })
	vm = newList(d, routes.TapesView{}, now)
	if got := row(t, vm, "T009").Written; got != "–" {
		t.Errorf("a tape without files was written %s", got)
	}
	if got := row(t, vm, "T003"); got.Copies.Text != "–" || got.Name != "Photos" {
		t.Errorf("a tape without a collection is %+v", got)
	}
	if got := newPanel(d, "T003", now); len(got.Notices) != 0 {
		t.Errorf("the details of a tape without a collection are %+v", got)
	}
	d.change("T007", func(t *library.Tape) { t.Volume = 12 }) // newer than what the collection says
	if got, row := newPanel(d, "T007", now), row(t, newList(d, routes.TapesView{}, now), "T007"); len(got.Notices) != 0 || row.Copies.Text != "–" {
		t.Errorf("an unknown volume: %+v, %+v", got.Notices, row)
	}
}

func shelf(n int) library.Blank { return library.Blank{Count: &n} }

// Each reason for which no job makes a copy has words in the list and next to it.
func TestMissingCopies(t *testing.T) {
	d := everyday(t) // copy 2 of T004 is missing
	for _, tt := range []struct {
		change            func(*app.CopyDue)
		pill, title, text string
	}{
		{func(*app.CopyDue) {}, "1/2 · no tape", "Copy 2 is missing", "buy one more"},
		{func(c *app.CopyDue) { c.Reason = collection.NotYet }, "1/2 · soon", "Copy 2 is missing", "about to be added"},
		{func(c *app.CopyDue) { c.Reason, c.Job = collection.NotCancelled, 12 }, "1/2 · not queued", "Copy 2 is missing", "job #12 was cancelled"},
		{func(c *app.CopyDue) { c.Reason = copying.NotChecked }, "1/2 · not queued", "Copy 2 is missing", "finds nothing wrong with T004"},
		{func(c *app.CopyDue) { c.Copy = 3 }, "1/2 · not queued", "Copy 2 is missing", "no job makes this one."}, // nobody says why
	} {
		due := d.due[0]
		tt.change(&due)
		changed := d
		changed.due = []app.CopyDue{due}
		if got := row(t, newList(changed, routes.TapesView{}, now), "T004").Copies.Text; got != tt.pill {
			t.Errorf("%s: the list says %q", due.Reason, got)
		}
		if got := newPanel(changed, "T004", now).Notices[0]; got.Title != tt.title || !strings.Contains(got.Text, tt.text) || len(got.Links) != 1 {
			t.Errorf("%s: %+v", due.Reason, got)
		}
	}

	// A tape that a job writes, and one with which no job goes on. Neither protects anything yet.
	for i := range d.collections {
		if v := d.collections[i].Volumes; d.collections[i].ID == "ps4" {
			v[1].Copies[1].State, v[1].Copies[1].Tape, v[1].Copies[1].Incomplete = library.CopyWritten, "T104", true
		}
	}
	if got := newPanel(d, "T004", now).Notices[0]; row(t, newList(d, routes.TapesView{}, now), "T004").Copies.Text != "1/2 · not finished" || got.Title != "Copy 2 is not finished" || !strings.Contains(got.Text, "T104") {
		t.Errorf("a copy that was begun: %+v", got)
	}
	without := d
	without.due = nil
	for _, tt := range []struct {
		name              string
		job               int64
		works, empty      bool
		pill, title, text string
	}{
		{"a job writes it", 58, true, true, "1/2 · being made", "Copy 2 is being made", "It is on T104"},
		{"its job is paused", 58, false, false, "1/2 · job waits", "Copy 2 is not finished", "Job #58 does that when it goes on."},
		{"its job was cancelled a moment ago", 0, false, true, "1/2 · not finished", "Copy 2 is not finished", "or was not read back."},
	} {
		for i := range d.collections {
			if v := d.collections[i].Volumes; d.collections[i].ID == "ps4" {
				one := &v[1].Copies[1]
				one.Job, one.Works, one.Empty = tt.job, tt.works, tt.empty
			}
		}
		got := newPanel(without, "T004", now).Notices[0]
		if pill := row(t, newList(without, routes.TapesView{}, now), "T004").Copies.Text; pill != tt.pill || got.Title != tt.title || !strings.Contains(got.Text, tt.text) {
			t.Errorf("%s: %q, %+v", tt.name, pill, got)
		}
	}

	for i := range d.collections {
		if d.collections[i].ID == "projects-docs" {
			d.collections[i].Copies = 2
			d.collections[i].Volumes[0].Copies = append(d.collections[i].Volumes[0].Copies, library.Copy{Number: 2, State: library.CopyPlanned})
		}
	}
	if got := row(t, newList(d, routes.TapesView{}, now), "T009").Copies; got != (PillVM{"1/2", ui.Warn}) {
		t.Errorf("a snapshot collection: %+v", got)
	}
	if got := newPanel(d, "T009", now).Notices[0]; got.Title != "Copy 2 lacks the last snapshot here" || len(got.Links) != 0 {
		t.Errorf("a snapshot collection: %+v", got)
	}
}

// A tape on which nothing counts yet is no copy, and the page says who is going to change that.
func TestAnEmptyTape(t *testing.T) {
	for _, tt := range []struct {
		name              string
		job               int64
		works             bool
		pill, title, text string
		links             int
	}{
		{"a job writes", 57, true, "0/1 · being written", "The first files are being written", "Job #57 writes them.", 0},
		{"the job waits", 57, false, "0/1 · job waits", "Nothing is on it yet", "Job #57 formatted it and waits now", 1},
		{"the job was cancelled, or has failed", 0, false, "0/1 · nothing yet", "Nothing is on it yet", "The next files of Projects & docs go on it.", 0},
	} {
		d := everyday(t)
		d.change("T009", func(t *library.Tape) { t.WrittenAt, t.Usage.Free = nil, t.Usage.Capacity })
		for i := range d.collections {
			if d.collections[i].ID == "projects-docs" {
				one := &d.collections[i].Volumes[0].Copies[0]
				one.Incomplete, one.Empty, one.Job, one.Works = true, true, tt.job, tt.works
				d.collections[i].Volumes[0].Holders = nil
			}
		}
		r, got := row(t, newList(d, routes.TapesView{}, now), "T009"), newPanel(d, "T009", now).Notices[0]
		if r.Copies.Text != tt.pill || r.Used != "0 B" || got.Title != tt.title || !strings.Contains(got.Text, tt.text) || len(got.Links) != tt.links {
			t.Errorf("%s: %+v, %+v", tt.name, r, got)
		}
		if tt.works {
			golden.Check(t, "panel-first-files", Panel(newPanel(d, "T009", now)))
		}
	}
}

func TestFilter(t *testing.T) {
	d := mixed(t)
	for _, tt := range []struct {
		view routes.TapesView
		want string
	}{
		{routes.TapesView{}, "T001 T002 T003 T004 T005 T006 T007 T008 T009 T101 T102"},
		{routes.TapesView{Text: "t00001L5"}, "T001"},
		{routes.TapesView{Text: " ps5  VOL. 1 "}, "T001 T101"},
		{routes.TapesView{Text: "cracked"}, "T001"},
		{routes.TapesView{Text: "nothing"}, ""},
		{routes.TapesView{Collection: "ps4"}, "T002 T004 T102"},
		{routes.TapesView{Collection: "ps4", Place: "family-house"}, "T102"},
		{routes.TapesView{Place: onTheWay}, "T006"},
		{routes.TapesView{Place: "home", Collection: "ps5"}, "T001 T008"}, // T006 has left, and the place of T101 is another
		{routes.TapesView{Place: "home", Collection: "ps4"}, "T002"},      // T004 is nowhere
		{routes.TapesView{State: "lost"}, "T002"},
		{routes.TapesView{State: "check_due"}, "T001"},
		{routes.TapesView{State: "no such state"}, ""},
	} {
		vm := newList(d, tt.view, now)
		var got []string
		for _, r := range vm.Rows {
			got = append(got, r.Tape)
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%+v finds %v, want %s", tt.view, got, tt.want)
		}
		if (vm.Filtered != "") != (tt.view != routes.TapesView{}) || (vm.Empty.Title != "") != (tt.want == "") {
			t.Errorf("%+v: %q, and %+v", tt.view, vm.Filtered, vm.Empty)
		}
	}
	// A link keeps the filter, and "Show all tapes" the tape.
	vm := newList(d, routes.TapesView{Tape: "T002", Collection: "ps4"}, now)
	if r := row(t, vm, "T102"); r.URL != "/tapes?collection=ps4&tape=T102" || vm.AllURL != "/tapes?tape=T002" || vm.Filtered != "3 of 11 tapes" {
		t.Errorf("the row leads to %s, and the list to %s: %s", r.URL, vm.AllURL, vm.Filtered)
	}

	form := newFilter(d, routes.TapesView{Tape: "T007", Place: "home", State: "open"})
	if form.Tape != "T007" || len(form.Selects) != 3 {
		t.Fatalf("the form is %+v", form)
	}
	labels := func(s SelectVM) (all, chosen []string) {
		for _, o := range s.Options {
			all = append(all, o.Label)
			if o.Selected {
				chosen = append(chosen, o.Label)
			}
		}
		return all, chosen
	}
	for i, want := range []string{
		"[All collections PS5 PS4 Retro Games Photos Projects & docs] [All collections]", // nothing of Family archive is on tape
		"[All places Home Family house On the way] [Home]",
		"[Any status Open Full Check due Lost Damaged Destroyed Replaced Retired] [Open]",
	} {
		if all, chosen := labels(form.Selects[i]); fmt.Sprint(all, " ", chosen) != want {
			t.Errorf("%s offers %v %v, want %s", form.Selects[i].Name, all, chosen, want)
		}
	}
	if form := newFilter(data{blank: shelf(3)}, routes.TapesView{}); len(form.Selects) != 0 {
		t.Errorf("without tapes, there is a filter: %+v", form)
	}
	// What was chosen stays in the form, also when no tape is like that any more.
	if _, chosen := labels(newFilter(everyday(t), routes.TapesView{State: "lost"}).Selects[2]); !slices.Equal(chosen, []string{"Lost"}) {
		t.Errorf("the chosen state is %v", chosen)
	}
}

func TestWithoutTapes(t *testing.T) {
	golden.Check(t, "list-empty", List(newList(data{}, routes.TapesView{}, now)))
	golden.Check(t, "list-empty-counted", List(newList(data{blank: shelf(0)}, routes.TapesView{}, now)))
	golden.Check(t, "list-only-blank", List(newList(data{blank: shelf(5)}, routes.TapesView{}, now)))
	golden.Check(t, "list-none-found", List(newList(everyday(t), routes.TapesView{Tape: "T007", Text: "x"}, now)))
	if got := newSummary(data{}).Text; got != "No tapes yet. Blank tapes get their number when they are first written." {
		t.Errorf("the summary is %q", got)
	}
}

// many is a library with 200 tapes.
func many(t *testing.T) data {
	d := everyday(t)
	first := d.tapes[0]
	d.tapes = nil
	for n := range 200 {
		one := first
		one.ID, one.Volume, one.Name = fmt.Sprintf("T%03d", n+1), n+1, fmt.Sprintf("PS5 Vol. %d", n+1)
		d.tapes = append(d.tapes, one)
	}
	return d
}

func TestALongList(t *testing.T) {
	vm := newList(many(t), routes.TapesView{Tape: "T150"}, now)
	if r := row(t, vm, "T151"); !vm.Long || r.ID != "tapes-list-row-T151" || r.URL != "/tapes?tape=T151#tapes-list-row-T151" {
		t.Errorf("long %t, the row is %+v", vm.Long, r)
	}
	if got := newSummary(many(t)).Text; !strings.HasPrefix(got, "200 tapes · LTO-5 · 200 volumes. ") {
		t.Errorf("the summary is %q", got)
	}
}

func TestSummary(t *testing.T) {
	const note = " Blank tapes get their number when they are first written."
	if got := newSummary(everyday(t)).Text; got != "11 tapes · LTO-5 · 9 volumes and 2 copies."+note {
		t.Errorf("got %q", got)
	}
	d := mixed(t)
	d.change("T009", func(t *library.Tape) { t.Generation = 7 })
	if got := newSummary(d).Text; got != "6 tapes · LTO-5 and LTO-7 · 5 volumes and 1 copy · 5 not in use any more."+note {
		t.Errorf("got %q", got)
	}
	// A job writes copy 2 on T102, or somebody has cancelled it.
	d = everyday(t)
	for _, c := range d.collections {
		for _, v := range c.Volumes {
			for i := range v.Copies {
				v.Copies[i].Incomplete = v.Copies[i].Incomplete || v.Copies[i].Tape == "T102"
			}
		}
	}
	if got := newSummary(d).Text; got != "11 tapes · LTO-5 · 9 volumes and 1 copy · 1 copy not finished."+note {
		t.Errorf("got %q", got)
	}
}

// Whoever comes here to count the tapes sees what they are for, as on the page Jobs.
func TestBlank(t *testing.T) {
	golden.Check(t, "blank-uncounted", Blank(jobs.BlankOf(app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{NotCounted: true}}}, blankID, blankID)))
	golden.Check(t, "blank", Blank(jobs.BlankOf(app.Overview{Totals: app.Totals{BlankTapes: app.BlankTapes{Planned: 1, ToBuy: 2, Spare: 1}}}, blankID, blankID)))
}

func TestPanel(t *testing.T) {
	for _, tt := range []struct {
		id, golden string
		data       func(*testing.T) data
		want       []string // titles of the notices
	}{
		{"T007", "", everyday, []string{"One copy, as the collection asks"}},
		{"T001", "", everyday, []string{"2 copies, as the collection asks"}},
		{"T101", "panel-copy", everyday, []string{"2 copies, as the collection asks"}},
		{"T004", "panel-no-copy", everyday, []string{"Copy 2 is missing"}},
		{"T006", "panel-queued", everyday, []string{"Copy 2 is in the queue"}},
		{"T008", "panel-in-drive", everyday, []string{"In the drive now", "Copy 2 comes when this volume is full"}},
		{"T009", "", everyday, []string{"One copy, as the collection asks"}},
		{"T001", "panel-check-due", mixed, nil},
		{"T002", "panel-lost", mixed, []string{"Does not count any more"}},
		{"T003", "", mixed, []string{"Does not count any more"}},
		{"T004", "panel-destroyed", mixed, []string{"Does not count any more"}},
		{"T005", "panel-replaced", mixed, []string{"Does not count any more"}},
		{"T006", "panel-on-the-way", mixed, []string{"On the way from Home to Family house", "Copy 2 is in the queue"}},
		{"T101", "", mixed, []string{"Does not count any more"}},
	} {
		vm := newPanel(tt.data(t), tt.id, now)
		var titles []string
		for _, n := range vm.Notices {
			titles = append(titles, n.Title)
			if n.Text == "" {
				t.Errorf("%s: %q has no text", tt.id, n.Title)
			}
		}
		if tt.want != nil && !slices.Equal(titles, tt.want) {
			t.Errorf("%s says %q, want %q", tt.id, titles, tt.want)
		}
		if counts := titles[0] != "Does not count any more"; counts != (vm.Check.Label != "") || counts != (vm.LostURL != "") || counts != (vm.LabelURL != "") {
			t.Errorf("%s has the buttons %+v, %q, %q", tt.id, vm.Check, vm.LostURL, vm.LabelURL)
		}
		if tt.golden != "" {
			golden.Check(t, tt.golden, Panel(vm))
		}
	}
	golden.Check(t, "panel-none", Panel(newPanel(everyday(t), "", now)))
	golden.Check(t, "panel-unknown", Panel(newPanel(everyday(t), "<T999>", now)))
}

// An old first copy that a recovery has kept says why it counts. One that has become copy 2 after a move
// says of which tape.
func TestAnOlderCopy(t *testing.T) {
	d := everyday(t)
	d.change("T003", func(t *library.Tape) { t.PartOf = "T005" })
	d.giveUp = library.GivingUp{Tape: library.Tape{ID: "T003"}, Newer: "T005"}
	vm := newPanel(d, "T003", now)
	want := []NoticeVM{{
		Kind: ui.BoxRaised, Title: "Still counts beside T005", Text: "The catalog does not have every file of this tape on T005, which is newer.",
		Links: []ui.Link{{Label: "Show the new tape", Href: show("T005")}},
	}}
	if !reflect.DeepEqual(vm.Notices, want) || len(vm.CopyOf) != 0 {
		t.Errorf("the first copy says %+v and %+v, want %+v", vm.Notices, vm.CopyOf, want)
	}
	golden.Check(t, "panel-kept", Panel(vm))

	d.change("T003", func(t *library.Tape) { t.Copy = 2 })
	if vm := newPanel(d, "T003", now); len(vm.Notices) != 0 || len(vm.CopyOf) != 1 || vm.CopyOf[0].Label != "copy 2 of T005" {
		t.Errorf("copy 2 says %+v and %+v", vm.Notices, vm.CopyOf)
	}

	// Without the newer tape, both say what they are now.
	for copy := range 2 {
		d.change("T003", func(t *library.Tape) { t.Copy, t.PartOfIs = copy+1, library.Damaged })
		want := []NoticeVM{{
			Kind: ui.BoxWarn, Title: "Still counts without T005", Text: "T005, which is newer, is damaged. This tape has files of the same volume, but maybe not all of them.",
			Links: []ui.Link{{Label: "Show the new tape", Href: show("T005")}},
		}}
		if vm := newPanel(d, "T003", now); !reflect.DeepEqual(vm.Notices, want) {
			t.Errorf("copy %d says %+v, want %+v", copy+1, vm.Notices, want)
		}
	}
}

// Only for a copy that can be made now is there a link to the page that makes it.
func TestWhereACopyIsOffered(t *testing.T) {
	d := everyday(t)
	for id, want := range map[string]bool{"T001": false, "T004": true, "T006": true, "T007": true, "T008": false, "T009": false} {
		offered := false
		for _, n := range newPanel(d, id, now).Notices {
			offered = offered || slices.ContainsFunc(n.Links, func(l ui.Link) bool { return l.Href == routes.TapeCopy(id) })
		}
		if offered != want {
			t.Errorf("%s leads to the page about its copy: %t, want %t", id, offered, want)
		}
	}
	// More copies than the collection wants.
	for i := range d.collections {
		d.collections[i].Copies = 1
	}
	if got := newPanel(d, "T001", now).Notices[0].Title; got != "2 copies, more than the collection asks for" {
		t.Errorf("T001 says %q", got)
	}
}

// A tape that was rebuilt without some files says so, and leads to the list.
func TestPanelSaysWhatIsMissing(t *testing.T) {
	d := everyday(t)
	for i := range d.tapes {
		if d.tapes[i].ID == "T001" {
			d.tapes[i].Missing = 1
		}
	}
	if n := newPanel(d, "T001", now).Notices[0]; n.Title != "T001 lacks 1 file" || len(n.Links) != 2 || n.Links[0].Href != routes.TapeMissing("T001", "") || n.Links[1].Href != routes.TapeRebuild("T001") {
		t.Errorf("the notice is %+v", n)
	}
}

// Nothing rebuilds a tape of snapshots, so its details do not say so.
func TestGoneTapeOfSnapshots(t *testing.T) {
	d := everyday(t)
	for id, want := range map[string]string{"T009": "What to do now", "T007": "Rebuild it"} {
		gone(d, id, library.Damaged)
		if n := newPanel(d, id, now).Notices[0]; len(n.Links) != 1 || n.Links[0].Label != want || n.Links[0].Href != routes.TapeRebuild(id) {
			t.Errorf("%s: %+v", id, n.Links)
		}
	}
}

// Where no drive can read the tape, a reason stands in place of the button. Everything else stays.
func TestNoDriveCanCheck(t *testing.T) {
	d := everyday(t)
	if vm := newPanel(d, "T007", now); vm.Check.URL != routes.TapeCheck("T007") || vm.CannotCheck != "" {
		t.Errorf("with the drive: %+v, %q", vm.Check, vm.CannotCheck)
	}
	d.cannotRead = true
	vm := newPanel(d, "T007", now)
	if vm.Check.Label != "" || vm.CannotCheck != "No drive here can read T007, so it cannot be checked." || vm.LabelURL == "" || vm.LostURL == "" {
		t.Errorf("without one: %+v, %q, %q, %q", vm.Check, vm.CannotCheck, vm.LabelURL, vm.LostURL)
	}
	golden.Check(t, "panel-no-drive-reads", Panel(vm))
	// A tape that does not count gets neither.
	d.change("T007", func(t *library.Tape) { t.Condition, t.State = library.Lost, library.State(library.Lost) })
	if vm := newPanel(d, "T007", now); vm.Check.Label != "" || vm.CannotCheck != "" {
		t.Errorf("a lost one: %+v, %q", vm.Check, vm.CannotCheck)
	}
}

// A tape about which something is wrong says so before everything else.
func TestSuspectTape(t *testing.T) {
	d := everyday(t)
	d.change("T007", func(t *library.Tape) { t.Suspect, t.State = true, library.StateCheckDue })
	d.change("T003", func(t *library.Tape) { t.Missing = 2 })
	vm := newList(d, routes.TapesView{}, now)
	if a, b := row(t, vm, "T007").Status, row(t, vm, "T003").Status; a != (PillVM{"Suspect", ui.Bad}) || b != (PillVM{"Lacks files", ui.Bad}) {
		t.Errorf("the list says %+v and %+v", a, b)
	}
	// Not every file has to be read back by now, so the page does not say so.
	d.change("T009", func(t *library.Tape) { t.Suspect, t.State = true, library.StateCheckDue })
	if got := newPanel(d, "T009", now).Facts[1].Text; !strings.HasPrefix(got, "none of the whole tape yet") || strings.Contains(got, "each file") {
		t.Errorf("the last check of T009 is %q", got)
	}
	if got := newPanel(d, "T007", now); got.Notices[0].Title != "Check this tape first" || got.Check.URL == "" {
		t.Errorf("the details are %+v", got)
	}
	if got := newPanel(d, "T007", now).Facts[1].Text; strings.Contains(got, "OK") {
		t.Errorf("the last check is %q", got)
	}
	gone(d, "T007", library.Damaged)
	if got := status(d.tapes[slices.IndexFunc(d.tapes, func(t library.Tape) bool { return t.ID == "T007" })]).Text; got != "Damaged" {
		t.Errorf("a damaged tape is %q", got)
	}
}

// The application knows no items, only files, and those only of tapes that count.
func TestWithoutItems(t *testing.T) {
	d := everyday(t)
	d.contents = map[string]app.TapeContents{
		"T007": {Files: 371_540, CatalogAt: &now, CatalogTapes: 1}, "T003": {CatalogAt: &now, CatalogTapes: 1},
	}
	if got := row(t, newList(d, routes.TapesView{}, now), "T007").About; got != "371,540 files" {
		t.Errorf("the list says %q", got)
	}
	if got := newPanel(d, "T007", now); got.Status != "Full · 1.47 TB · 371,540 files · Home" || got.Files.Files[1].Text != "371,540 files, with sha256" {
		t.Errorf("the details are %+v", got)
	}
	gone(d, "T003", library.Lost)
	if got := newPanel(d, "T003", now).Files.Files[1].Text; got != "the list of its files, with sha256" {
		t.Errorf("of a lost tape, %q", got)
	}
}

func TestFacts(t *testing.T) {
	d := everyday(t)
	text := func(id string) string {
		var all []string
		for _, f := range newPanel(d, id, now).Facts {
			all = append(all, strings.Join(strings.Fields(f.Label+": "+f.Link.Label+f.Code+" "+f.Text), " "))
		}
		return strings.Join(all, "\n")
	}
	for id, want := range map[string]string{
		"T007": "Collection: Retro Games Vol. 2 queued as T011\nLast check: Dec 12 · written and read back, 1,832 of 1,832 items OK\nBarcode: T00007L5 9 loads",
		"T002": "Collection: PS4\nLast check: Nov 20 · read back, 172 of 172 items OK\nBarcode: T00002L5 6 loads",
		"T001": "Collection: PS5\nLast check: Dec 9, 2025 · written and read back, 96 of 96 items OK. The next one has been due since Dec 9.\nBarcode: T00001L5 7 loads",
		"T009": "Collection: Projects & docs\nLast check: none of the whole tape yet; each file was read back after it was written\nBarcode: T00009L5 4 loads",
	} {
		if got := text(id); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", id, got, want)
		}
	}
	d.contents = map[string]app.TapeContents{} // a tape that a job has only formatted
	if vm := newPanel(d, "T008", now); len(vm.Files.Files) != 0 || vm.Status != "Open · 1.15 TB · in the drive" || vm.Facts[2].Text != "" || newPanel(d, "T003", now).Facts[1].Text != "Jan 14 · written and read back" {
		t.Errorf("without contents: %+v", vm)
	}
}

// "Last check" is the last check that has passed, and a check that has failed after it has its
// day beside it.
func TestTheLastCheckAndOneThatFailed(t *testing.T) {
	day := func(month time.Month, d int) *time.Time {
		return new(time.Date(2026, month, d, 20, 0, 0, 0, now.Location()))
	}
	for _, tt := range []struct {
		golden          string
		checked, failed *time.Time
		want            string
	}{
		{"facts-never-checked", nil, nil, "none of the whole tape yet; each file was read back after it was written"},
		{"facts-passed", day(time.March, 2), nil, "Mar 2 · read back, 157 of 157 items OK"},
		{"facts-failed-after-a-pass", day(time.March, 2), day(time.July, 3), "Mar 2 · read back · failed on Jul 3. The next one has been due since Jul 3."},
		{"facts-failed-without-a-pass", nil, day(time.July, 3), "none of the whole tape yet · failed on Jul 3. The next one has been due since Jul 3."},
		{"facts-passed-after-a-failure", day(time.August, 1), nil, "Aug 1 · read back, 157 of 157 items OK"},
	} {
		d := everyday(t)
		d.change("T003", func(one *library.Tape) {
			one.CheckedAt, one.CheckFailedAt = tt.checked, tt.failed
			if tt.failed != nil {
				// What a check that fails does; see library.Tx.CheckFailed.
				one.Suspect, one.State, one.NextCheckAt = true, library.StateCheckDue, tt.failed
			}
		})
		vm := newPanel(d, "T003", now)
		if got := vm.Facts[1]; got.Label != "Last check" || got.Text != tt.want {
			t.Errorf("%s: %+v\nwant %q", tt.golden, got, tt.want)
		}
		golden.Check(t, tt.golden, facts(vm.Facts))
	}
}

func TestEdit(t *testing.T) {
	d := mixed(t)
	for id, want := range map[string]string{"T001": "", "T006": "", "T002": "Nobody knows", "T004": "nowhere", "T008": "in the drive"} {
		one, _ := d.tape(id)
		vm := newEdit(d, one)
		if (len(vm.Places) == 2) != (want == "") || !strings.Contains(vm.PlaceNote, want) || vm.Version != "1" {
			t.Errorf("%s: %+v", id, vm)
		}
	}
	one, _ := d.tape("T001")
	golden.Check(t, "edit", Edit(newEdit(d, one)))
	one, _ = d.tape("T008")
	golden.Check(t, "edit-in-drive", Edit(newEdit(d, one)))
}

// The panel of a tape in a drive says where the button "Eject now" is, but not while a job uses it.
func TestTheTapeIsInTheDrive(t *testing.T) {
	d := mixed(t)
	text := func() string { return newPanel(d, "T008", now).Notices[0].Text }
	if got := text(); got != "Job #57 uses it, so leave it there." {
		t.Errorf("while a job uses it: %q", got)
	}
	d.drives = slices.Clone(d.drives)
	d.drive("T008").Job = 0
	if got := text(); got != "No job uses it. You can eject it on the page Jobs." {
		t.Errorf("afterwards: %q", got)
	}
}

// The panel of an old tape says what its note says, and whether the note is there yet.
func TestTheNoteOnAnOldTape(t *testing.T) {
	d := mixed(t)
	at := now.Add(-time.Hour)
	for _, tt := range []struct {
		mark library.Mark
		want string
	}{
		{library.Mark{State: library.MarkWaiting}, "the next time the tape is in a drive"},
		{library.Mark{State: library.MarkLater}, "the next time the tape is in a drive"},
		{library.Mark{State: library.MarkDone, At: at}, "In the chip and on the tape since"},
		{library.Mark{State: library.MarkPartly, At: at, Missing: []string{library.MarkFile}}, "The tape itself could not get the file"},
	} {
		tt.mark.Main, tt.mark.MainName = "T012", "PS5 Vol. 1–3"
		d.change("T005", func(t *library.Tape) { t.Mark = &tt.mark })
		notices := newPanel(d, "T005", now).Notices
		last := notices[len(notices)-1]
		if !strings.HasPrefix(last.Title, "Note on the tape: ") || !strings.HasSuffix(last.Title, "replaced by T012") || !strings.Contains(last.Text, tt.want) {
			t.Errorf("%s: the notices are %+v", tt.mark.State, notices)
		}
	}
	// The state "writing" stays after an interruption, so what the panel says depends on the drive.
	d.change("T005", func(t *library.Tape) {
		t.Mark = &library.Mark{State: library.MarkWriting, Stay: "a", Main: "T012", MainName: "PS5 Vol. 1–3"}
	})
	shelf := d.drives
	in := func(state drives.State, stay string) []drives.Drive {
		return []drives.Drive{{State: state, Loaded: &drives.Loaded{Tape: "T005", Stay: stay}}}
	}
	onlyReads := in(drives.StateIdle, "a")
	onlyReads[0].Role = drives.RoleReadOnly
	for _, tt := range []struct {
		name   string
		drives []drives.Drive
		want   string
	}{
		{"in the drive", in(drives.StateBusy, "a"), "It is being written now."},
		{"on the shelf", shelf, "The last try to write it was interrupted. It is written the next time the tape is in a drive that has time for it."},
		{"still in the drive", in(drives.StateIdle, "a"), "The last try to write it was interrupted. Eject the tape and insert it again, and tapeshelf writes it."},
		{"in a drive that only reads", onlyReads, "The last try to write it was interrupted. It is written the next time the tape is in a drive that has time for it."},
		{"inserted again", in(drives.StateIdle, "b"), "The last try to write it was interrupted. It is written the next time the tape is in a drive that has time for it."},
	} {
		d.drives = tt.drives
		notices := newPanel(d, "T005", now).Notices
		if got := notices[len(notices)-1].Text; got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
	d.drives = shelf
	if notices := newPanel(d, "T001", now).Notices; slices.ContainsFunc(notices, func(n NoticeVM) bool { return strings.HasPrefix(n.Title, "Note on") }) {
		t.Errorf("a tape without a note has %+v", notices)
	}
}

// A tape to which a collection moves says that it does not count yet, in the list and in its panel,
// and offers nothing that would treat it as one that counts.
func TestANewTapeOfAMove(t *testing.T) {
	d := everyday(t)
	gone(d, "T008", library.Standby)
	if got := row(t, newList(d, routes.TapesView{}, now), "T008").Status; got != (PillVM{"Not in use yet", ui.Info}) {
		t.Errorf("the row says %+v", got)
	}
	vm := newPanel(d, "T008", now)
	if len(vm.Notices) != 1 || vm.Notices[0].Title != "Not in use yet" || !strings.Contains(vm.Notices[0].Text, "only the old tapes count") {
		t.Errorf("the panel says %+v", vm.Notices)
	}
	if vm.Check.Label != "" || vm.LostURL != "" || vm.LabelURL != "" {
		t.Errorf("the panel has the buttons %+v, %q, %q", vm.Check, vm.LostURL, vm.LabelURL)
	}
	golden.Check(t, "panel-standby", Panel(vm))
}

// A tape of a chain names the others that belong to it.
func TestTapeOfALongChain(t *testing.T) {
	d, err := (&Handler{app: fixture.Open(fixture.LongChain)}).load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"T009": "3 snapshots|tape 1 of 3||the snapshots on T010 and T011",
		"T010": "5 snapshots · chain of T009|tape 2 of 3|T009|the snapshots on T011",
		"T011": "1 snapshot · chain of T009|tape 3 of 3|T009 and T010|",
	} {
		vm := newPanel(d, id, now)
		facts := map[string]string{}
		for _, f := range vm.Facts {
			facts[f.Label] = f.Text
		}
		one, _ := d.tape(id)
		if got := strings.Join([]string{newRow(d, one, routes.TapesView{}, now).About, facts["Chain"], facts["Also needs"], facts["Needed by"]}, "|"); got != want {
			t.Errorf("%s says %q, want %q", id, got, want)
		}
		if id == "T010" {
			golden.Check(t, "panel-in-a-chain", Panel(vm))
		}
	}
}
