package migration

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func handler(s fixture.Scenario) *Handler {
	a := fixture.Open(s)
	rd := render.New(slog.New(slog.DiscardHandler))
	return New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
}

// get asks for a page in the way of the router.
func get(s fixture.Scenario, url string, caller access.Caller) *httptest.ResponseRecorder {
	h, r := handler(s), httptest.NewRequest("GET", url, nil)
	page := h.Drive
	if id, ok := strings.CutPrefix(r.URL.Path, routes.MigrationPlan()); ok {
		page = h.Tapes
		if id != "" {
			page = h.Move
			r.SetPathValue("id", id[1:])
		}
	}
	rec := httptest.NewRecorder()
	may := func(method, _ string) bool { return method == "GET" || caller.Scope == access.Admin }
	accesstest.As(caller, http.HandlerFunc(page)).ServeHTTP(rec, r.WithContext(ui.WithMay(r.Context(), may)))
	return rec
}

func TestPages(t *testing.T) {
	for name, tt := range map[string]struct {
		scenario fixture.Scenario
		url      string
	}{
		// The mockups.
		"drive": {fixture.Migration, routes.Migration()},
		"tapes": {fixture.Migration, routes.MigrationPlan()},
		"move":  {fixture.Migration, routes.MigrationVerify("ps5")},

		"drive-merge":       {fixture.Migration, routes.MigrationChosen(url.Values{"old": {"merge"}})},
		"drive-unreadable":  {fixture.Everyday, routes.MigrationChosen(url.Values{"generation": {"8"}, "drives": {"replace"}})},
		"drive-fresh":       {fixture.FreshInstall, routes.Migration()},
		"tapes-none-chosen": {fixture.Migration, routes.MigrationPlanChosen(url.Values{"chosen": {"1"}, "from": {"staging"}})},
		"tapes-unreadable":  {fixture.Everyday, routes.MigrationPlanChosen(url.Values{"generation": {"8"}, "drives": {"replace"}})},
		"tapes-fresh":       {fixture.FreshInstall, routes.MigrationPlan()},
		"move-next":         {fixture.Migration, routes.MigrationVerify("ps4")},
	} {
		rec := get(tt.scenario, tt.url, accesstest.Owner)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		golden.CheckPage(t, "page-"+name, rec.Body.String())
	}
	if rec := get(fixture.Migration, routes.MigrationVerify("nothing"), accesstest.Owner); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `<nav class="sidebar"`) {
		t.Errorf("a collection that does not exist: %d %s", rec.Code, rec.Body)
	}
	golden.Check(t, "changed", Changed())
}

// actions finds a button that changes something.
var actions = regexp.MustCompile(`hx-action="/`)

// Somebody who may only look gets the pages without their buttons.
func TestWithoutButtons(t *testing.T) {
	for _, page := range []string{routes.Migration(), routes.MigrationPlan(), routes.MigrationVerify("ps5")} {
		owner, reader := get(fixture.Migration, page, accesstest.Owner).Body.String(), get(fixture.Migration, page, access.Caller{Scope: access.Read}).Body.String()
		if !actions.MatchString(owner) || actions.MatchString(reader) {
			t.Errorf("%s: the owner has buttons: %t, a reader has some: %t", page, actions.MatchString(owner), actions.MatchString(reader))
		}
	}
}

func TestAddress(t *testing.T) {
	for query, want := range map[string]app.MigrationRequest{
		"": {},
		"drives=replace&from=staging&generation=8&old=merge_and_keep": {Generation: 8, Replace: true, Staged: true, OldTapes: app.MergeAndKeep},
		"choice-ps5=close_open&chosen=1&move=photos&move=ps5":         {Choices: map[string]app.MigrationChoice{"ps5": app.CloseOpen}, Move: []string{"photos", "ps5"}},
		"chosen=1": {Move: []string{}},
	} {
		q, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := readRequest(q)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", query, got, want)
		}
		if back := address(got).Encode(); back != query {
			t.Errorf("%s becomes %s", query, back)
		}
	}
	// What the form sends for the suggestion, and what nobody knows.
	for _, query := range []string{"generation=0&drives=keep&old=&from=drives&choice-ps5=", "generation=70&drives=x&old=burn&from=x", "generation=seven"} {
		q, _ := url.ParseQuery(query)
		if got, _ := readRequest(q); !reflect.DeepEqual(got, app.MigrationRequest{}) {
			t.Errorf("%s: %+v", query, got)
		}
	}
}

func of(t *testing.T, s fixture.Scenario, query string) data {
	t.Helper()
	d, err := handler(s).load(httptest.NewRequestWithContext(context.Background(), "GET", "/?"+query, nil))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRows(t *testing.T) {
	type row struct{ now, with, choice, note string }
	for query, want := range map[string]map[string]row{
		"": {
			"PS5":            {"Vol. 3 filling on LTO-5, 254 GB free", "Vol. 3 can only be finished in the LTO-5 drive", "Finish Vol. 3 on LTO-5, then Vol. 4 on LTO-7", "Possible because you keep both drives"},
			"PS4":            {"2 full volumes", "Next volume goes to LTO-7", "No decision needed", ""},
			"Retro Games":    {"Vol. 1 full, 630 GB waiting", "Vol. 2 starts on LTO-7, room for 5.73 TB", "No decision needed", ""},
			"Photos":         {"2 full volumes, 74 GB waiting", "Vol. 3 starts on LTO-7, room for 5.73 TB", "Start Vol. 3 on LTO-7 at 200 GB", ""},
			"Family archive": {"nothing on tape yet", "Vol. 1 straight on LTO-7", "No decision needed", ""},
			"Projects & docs": {"chain on LTO-5 T009, 1.12 TB free", "A chain can't continue on LTO-7. A new one starts with a full copy", "New chain on LTO-7 from Dec 30",
				"T009 stays as history, readable on both drives"},
		},
		"drives=replace": {
			"PS5": {"Vol. 3 filling on LTO-5, 254 GB free", "Vol. 3 closes, and Vol. 4 starts on LTO-7", "No decision needed", ""},
			"Projects & docs": {"chain on LTO-5 T009, 1.12 TB free", "A chain can't continue on LTO-7. A new one starts with a full copy", "No decision needed",
				"T009 stays as history, readable in the LTO-7 drive"},
		},
		"generation=8&choice-projects-docs=keep_chain&choice-photos=start_now": {
			"Photos":          {"2 full volumes, 74 GB waiting", "Vol. 3 starts on LTO-8, room for 11.7 TB", "Start Vol. 3 on LTO-8 now", ""},
			"Projects & docs": {"chain on LTO-5 T009, 1.12 TB free", "A chain can't continue on LTO-8. A new one starts with a full copy", "Keep adding to T009 on LTO-5", "Possible because you keep both drives"},
		},
		"generation=8": {
			"Projects & docs": {"chain on LTO-5 T009, 1.12 TB free", "A chain can't continue on LTO-8. A new one starts with a full copy", "New chain on LTO-8 from Dec 30", "T009 stays as history, readable in the LTO-5 drive"},
		},
		"generation=6&choice-ps5=close_open": {
			"PS5": {"Vol. 3 filling on LTO-5, 254 GB free", "Vol. 3 can be finished in the new drive too", "Close Vol. 3 now, Vol. 4 on LTO-6", ""},
		},
		"old=merge": {
			"PS5": {"Vol. 3 filling on LTO-5, 254 GB free", "Moves to T00012L7 as PS5 Vol. 1–3", "No decision needed", ""},
		},
	} {
		found := 0
		for _, r := range newDrive(of(t, fixture.Migration, query), golden.Now).Form.Rows {
			got := row{r.Now, r.With, r.State, r.Note}
			for _, o := range r.Options {
				if o.Chosen {
					got.choice = o.Label
				}
			}
			if w, ok := want[r.Name]; ok {
				found++
				if got != w {
					t.Errorf("%s: %s:\n%q\nwant\n%q", query, r.Name, got, w)
				}
			}
		}
		if found != len(want) {
			t.Errorf("%s: found %d rows of %d", query, found, len(want))
		}
	}
}

func TestDriveFooter(t *testing.T) {
	for _, tt := range []struct {
		scenario    fixture.Scenario
		query       string
		text, apply string
	}{
		{fixture.Migration, "", "Needs 3 blank LTO-7 tapes by the next snapshot", "Apply plan"},
		{fixture.Migration, "old=merge", "Needs 6 blank LTO-7 tapes by the next snapshot", "Apply plan"},
		{fixture.Migration, "generation=8", "Needs 3 blank LTO-8 tapes by the next snapshot. There is nothing to apply before an LTO-8 drive is connected.", ""},
		{fixture.Everyday, "", "Needs 3 blank LTO-7 tapes by the next snapshot. There is nothing to apply before an LTO-7 drive is connected.", ""},
	} {
		vm := newDrive(of(t, tt.scenario, tt.query), golden.Now)
		if vm.Footer.Text != tt.text || vm.Footer.Do.Label != tt.apply || vm.Footer.Back != (ui.Link{Label: "Keep writing to LTO-5 only", Href: routes.Drives()}) {
			t.Errorf("%s %s: %+v", tt.scenario, tt.query, vm.Footer)
		}
	}

	d := of(t, fixture.Migration, "")
	d.plan.Generations = nil
	vm := newDrive(d, golden.Now)
	if vm.Form.Header.Title != "Nothing newer" || vm.Footer.Do.URL != "" || len(vm.Form.Rows) != 0 {
		t.Errorf("without a newer generation: %+v", vm)
	}
	if vm := newTapes(d); vm.Header.Title != "Nothing newer" || vm.Footer.Do.URL != "" || len(vm.Form.Tapes) != 0 {
		t.Errorf("without a newer generation: %+v", vm)
	}
	golden.Check(t, "drive-nothing-newer", DriveForm(vm.Form))
}

// After a plan was applied, the page says what it was, and only a change can be applied.
func TestAppliedPlan(t *testing.T) {
	newer := func(query string, old bool) DrivePageVM {
		d := of(t, fixture.Migration, query)
		drive := *d.plan.Drive
		drive.State, drive.Role = drives.StateIdle, drives.RoleAll
		d.plan.Drive, d.plan.AppliedAt = &drive, new(golden.Now.AddDate(0, 0, -3))
		if !old {
			d.plan.OldDrive = nil
		}
		return newDrive(d, golden.Now)
	}
	vm := newer("", true)
	if want := "You applied this plan on Dec 15, 21:24. The LTO-7 drive works next to your LTO-5 drive since then. You can still change it."; vm.Form.Header.Sub != want {
		t.Errorf("the page begins with %q", vm.Form.Header.Sub)
	}
	if f := vm.Footer; !f.Do.Disabled || f.Do.Label != "Apply the changes" || !strings.HasSuffix(f.Text, ". This is what you applied") || f.Back.Label != "Back to Drives" {
		t.Errorf("without a change: %+v", f)
	}
	for _, query := range []string{"choice-ps5=close_open", "drives=replace"} {
		if f := newer(query, true).Footer; f.Do.Disabled || f.Do.Label != "Apply the changes" {
			t.Errorf("%s: %+v", query, f)
		}
	}
	if row := newer("choice-ps5=close_open", true).Form.Rows[0]; row.Note != "Until you apply it: Finish Vol. 3 on LTO-5, then Vol. 4 on LTO-7" {
		t.Errorf("the row does not say what counts: %+v", row)
	}
	if vm := newer("", false); !strings.Contains(vm.Form.Header.Sub, "The LTO-7 drive gets all jobs since then.") || !vm.Footer.Do.Disabled {
		t.Errorf("after the old drive was replaced: %s, %+v", vm.Form.Header.Sub, vm.Footer)
	}
	golden.Check(t, "drive-applied", templ.Join(DriveForm(newer("choice-ps5=close_open", true).Form), Footer(newer("", true).Footer)))
}

// A choice that something else made impossible is not forgotten, and is never applied.
func TestChoiceThatIsNotPossible(t *testing.T) {
	vm := newDrive(of(t, fixture.Migration, "drives=replace&choice-ps5=close_open&choice-photos=start_now"), golden.Now)
	if row := vm.Form.Rows[0]; row.Note != copy.MigrationNotPossible || len(row.Options) != 0 {
		t.Errorf("the row says %+v", row)
	}
	if want := []HiddenVM{{"before-ps5", "close_open"}}; !slices.Equal(vm.Form.Kept, want) {
		t.Errorf("the form keeps %v", vm.Form.Kept)
	}
	vm = newDrive(of(t, fixture.Migration, "before-ps5=close_open&before-ps4=x"), golden.Now)
	for _, o := range vm.Form.Rows[0].Options {
		if o.Chosen != (o.Value == "close_open") {
			t.Errorf("with both drives again: %+v", o)
		}
	}
	if d := of(t, fixture.Migration, "before-ps5=close_open&choice-ps5=finish_open"); d.plan.Request.Choices["ps5"] != app.FinishOpen {
		t.Errorf("a later choice does not count: %v", d.plan.Request.Choices)
	}
}

// Every pair of generations: what only an old drive reads is at the top of the page, and no sentence
// contradicts what the drives can do.
func TestEveryPairOfGenerations(t *testing.T) {
	for _, old := range tape.Generations {
		for _, to := range tape.Generations {
			if to <= old {
				continue
			}
			for _, replaces := range []bool{false, true} {
				before := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "OLD", Generation: old}, Role: drives.RoleAll, State: drives.StateIdle, Version: 2}
				state := app.MigrationState{
					Drives: []drives.Drive{before}, Numbers: []string{"T003", "T004", "T005"}, Blank: new(2), Version: "1",
					Tapes: []library.Tape{{ID: "T001", Collection: "ps5", Volume: 1, Copy: 1, Generation: old, Condition: library.OK, Usage: tape.Usage{Capacity: 10e9, Free: 5e9}}},
				}
				c := collection.Collection{ID: "ps5", Name: "PS5", Kind: collection.Archive, State: collection.Active, Copies: 1}
				state.Collections = []collection.Collection{c}
				{
					d := data{plan: app.PlanMigration(state, app.MigrationRequest{Generation: to, Replace: replaces}), collections: named(state.Collections)}
					vm := newDrive(d, golden.Now)
					var body strings.Builder
					if err := DriveForm(vm.Form).Render(t.Context(), &body); err != nil {
						t.Fatal(err)
					}
					name := fmt.Sprintf("%s to %s, replaces: %t", old, to, replaces)
					if (vm.Form.OnlyOld != "") == to.Reads(old) || vm.Form.NobodyReads != (replaces && !to.Reads(old)) {
						t.Errorf("%s: the box says %q, %t", name, vm.Form.OnlyOld, vm.Form.NobodyReads)
					}
					if says := strings.Contains(body.String(), "also writes"); says != to.Writes(old) {
						t.Errorf("%s: the page says that the new drive writes: %t", name, says)
					}
					if says := strings.Contains(body.String(), "becomes read only"); says != (to.Reads(old) && !to.Writes(old)) {
						t.Errorf("%s: the page says that tapes become read only: %t", name, says)
					}
					if says := strings.Contains(body.String(), "reads all of your tapes"); says != to.Reads(old) {
						t.Errorf("%s: the page says that everything can be read: %t", name, says)
					}
					if offers := len(vm.Form.Old.Choices) > 0; !offers {
						t.Errorf("%s: there is a choice for the old tapes: %t", name, offers)
					}
				}
			}
		}
	}
}

// Old tapes of two generations, of which the new drive reads only one.
func TestMixedGenerations(t *testing.T) {
	tapes := []library.Tape{
		{ID: "T001", Generation: 5, Condition: library.OK}, {ID: "T002", Generation: 5, Condition: library.OK}, {ID: "T003", Generation: 7, Condition: library.OK},
	}
	before := []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "A", Generation: 5}, Role: drives.RoleFinishVolumes}, {DriveInfo: tape.DriveInfo{Serial: "B", Generation: 7}, Role: drives.RoleAll}}
	see := func(to tape.Generation) (DriveFormVM, string) {
		p := app.PlanMigration(app.MigrationState{Drives: before, Tapes: tapes, Numbers: []string{"T004", "T005", "T006", "T007"}}, app.MigrationRequest{Generation: to, Replace: true})
		f := newDrive(data{plan: p}, golden.Now).Form
		var points []string
		for _, point := range f.Drives.Points {
			points = append(points, point.Text)
		}
		return f, strings.Join(points, " ")
	}
	f, points := see(8)
	if want := "An LTO-8 drive cannot read 2 of your 3 older tapes: T001 and T002."; !strings.HasPrefix(f.OnlyOld, want) || !strings.Contains(f.OnlyOld, "moved") {
		t.Errorf("the box says %q", f.OnlyOld)
	}
	if want := copy.MigrationStopsReading("LTO-8", "LTO-5") + " " + copy.MigrationKeepsWriting("LTO-8", "LTO-7"); points != want {
		t.Errorf("the points are %q, want %q", points, want)
	}
	if tile := f.Tiles[1]; tile.Value != "2" || tile.Small != "not readable" || !tile.Warn {
		t.Errorf("the tile is %+v", tile)
	}
	if !strings.HasPrefix(f.Old.Text, "LTO-8 can't read LTO-5 tapes, so they need a drive that does until they are moved.") {
		t.Errorf("the text about the old tapes is %q", f.Old.Text)
	}
	before, tapes = before[:1], []library.Tape{{ID: "T001", Generation: 5, Condition: library.OK}, {ID: "T003", Generation: 6, Condition: library.OK}}
	if f, _ := see(7); f.Tiles[1].Value != "Readable" || f.Tiles[1].Small != "partly writable" || f.Tiles[1].Note != "on LTO-7, which adds only to the LTO-6 tapes" || f.OnlyOld != "" {
		t.Errorf("the tile is %+v", f.Tiles[1])
	}
}

// A library without tapes has nothing to lose, and the plan is as good for it.
func TestWithoutTapes(t *testing.T) {
	old := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "OLD", Generation: 5}, Role: drives.RoleAll}
	found := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "NEW", Generation: 9, Model: "Ultrium 45000"}, State: drives.StateNew}
	p := app.PlanMigration(app.MigrationState{Drives: []drives.Drive{old, found}, Numbers: []string{"T001"}}, app.MigrationRequest{})
	vm := newDrive(data{plan: p}, golden.Now)
	if p.Request.Generation != 9 || vm.Footer.Do.URL == "" || vm.Form.OnlyOld != "" || vm.Form.Old.Title != "" || len(vm.Form.Tiles) != 3 {
		t.Errorf("the plan is for %s: %+v", p.Request.Generation, vm)
	}
	// The box about replacing the drive is not left with only its heading.
	if points := vm.Form.Drives.Points; len(points) != 1 || points[0].Text != copy.MigrationNoTapes {
		t.Errorf("replacing the drive says %+v", points)
	}
}

// A drive that cannot read the old tapes must not look like a good reason to give away
// the one that can.
func TestUnreadableOldTapes(t *testing.T) {
	vm := newDrive(of(t, fixture.Everyday, "generation=8"), golden.Now)
	if p := vm.Form.Drives.Points[0]; !p.Warn || !strings.Contains(p.Text, "nothing can read them any more") {
		t.Errorf("the first point is %+v", p)
	}
	if want := "An LTO-8 drive cannot read your 11 older tapes: T001, T002, T003, T004, T005 and 6 more. Without an older drive that reads them, nobody can restore from them, check them or copy them. Keep the old drive until everything on them is moved and checked."; vm.Form.OnlyOld != want || vm.Form.NobodyReads {
		t.Errorf("the box says %q, %t", vm.Form.OnlyOld, vm.Form.NobodyReads)
	}
	for _, p := range vm.Form.Drives.Points {
		if strings.Contains(p.Text, "keep working") {
			t.Errorf("the page says %q", p.Text)
		}
	}
	if tile := vm.Form.Tiles[1]; tile.Value != "Not readable" || !tile.Warn {
		t.Errorf("the tile is %+v", tile)
	}
	vm = newDrive(of(t, fixture.Everyday, "generation=8&drives=replace"), golden.Now)
	for i, c := range vm.Form.Old.Choices {
		if c.Disabled != (i > 0) {
			t.Errorf("%s can be chosen: %t", c.Title, !c.Disabled)
		}
	}
	if strings.Contains(vm.Form.Old.Choices[0].Note, "check makes sure") {
		t.Errorf("without a drive, something checks the tapes: %s", vm.Form.Old.Choices[0].Note)
	}
}

func TestTapes(t *testing.T) {
	vm := newTapes(of(t, fixture.Migration, ""))
	// What waits is not copied: it goes on the new tapes after the replacement.
	if want := "8 LTO-5 tapes → 4 LTO-7 · 11.4 TB · each collection still on its own tape"; vm.Form.Summary != want {
		t.Errorf("the summary is %q", vm.Form.Summary)
	}
	if want := "Needs 4 blank LTO-7 tapes · about 23 h of copying, limited by the LTO-5 drive reading at 140 MB/s · you can stop after any tape"; vm.Footer.Text != want || vm.Footer.Do.Label != "Start with PS5" {
		t.Errorf("the footer is %+v", vm.Footer)
	}
	first := vm.Form.Tapes[0]
	if first.Used != "4.20 of 5.73 TB · 1.53 TB free for new items" || first.PartsLabel != "Vol. 1 · T001, 1.46 TB; Vol. 2 · T006, 1.49 TB; Vol. 3 · T008, 1.15 TB; 96 GB new" ||
		first.Parts[3].Label != "" || first.Parts[1].X != "25.48%" || first.Replaces != "Replaces T001, T006 and T008 (LTO-5 Vol. 1–3) after every file is checked" {
		t.Errorf("the first tape is %+v", first)
	}

	for query, want := range map[string][]string{ // the button, the summary, and the collections with a tick
		"chosen=1":                      {"", "", ""},
		"chosen=1&move=photos&move=ps4": {"Start with PS4", "4 LTO-5 tapes → 2 LTO-7 · 5.85 TB · each collection still on its own tape", "PS4 Photos"},
		// The job refuses snapshots, so nobody can tick them.
		"chosen=1&move=projects-docs":    {"", "", ""},
		"drives=replace&chosen=1&move=x": {"", "", ""},
		// There is no such drive.
		"generation=6&chosen=1&move=ps4": {"", "2 LTO-5 tapes → 2 LTO-6 · 2.90 TB · each collection still on its own tape", "PS4"},
	} {
		vm := newTapes(of(t, fixture.Migration, query))
		var ticks []string
		for _, c := range vm.Form.Collections {
			if c.Checked {
				ticks = append(ticks, c.Title)
			}
		}
		if got := []string{vm.Footer.Do.Label, vm.Form.Summary, strings.Join(ticks, " ")}; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}

	for _, query := range []string{"", "chosen=1&move=projects-docs"} {
		for _, c := range newTapes(of(t, fixture.Migration, query)).Form.Collections {
			if c.Value == "projects-docs" && (c.Checked || !c.Disabled || !strings.HasPrefix(c.Hint, "Snapshots are not moved")) {
				t.Errorf("%q: the snapshots can be chosen: %+v", query, c)
			}
		}
	}

	// All tapes of a chain are named.
	d := of(t, fixture.Migration, "")
	i := slices.IndexFunc(d.plan.Moves, func(m app.Move) bool { return m.Collection == "projects-docs" })
	move := d.plan.Moves[i]
	move.Old = append(slices.Clone(move.Old), library.Tape{ID: "T010"})
	if got := newPick(d, move).Note; !strings.HasPrefix(got, "Snapshots on T009 and T010 · ") {
		t.Errorf("a chain on two tapes is %q", got)
	}

	// The staging folder needs room for the largest old tape.
	d = of(t, fixture.Migration, "from=staging")
	if vm := newTapes(d); vm.Form.Room != "" || vm.Footer.Do.URL == "" || strings.Contains(vm.Footer.Text, "limited") {
		t.Errorf("with room: %+v", vm.Footer)
	}
	d.plan.Staging.Free = 1_000e9
	if vm := newTapes(d); vm.Form.Room != "/staging has 1.00 TB free, and the largest old tape needs 1.49 TB." || vm.Footer.Do.URL != "" {
		t.Errorf("without room: %q, %+v", vm.Form.Room, vm.Footer)
	}
}

// The choices of one page must survive the other one.
func TestChoicesStay(t *testing.T) {
	const query = "choice-ps5=close_open&chosen=1&drives=replace&generation=7&move=ps4&old=merge"
	d := of(t, fixture.Migration, query)
	drive, tapes := newDrive(d, golden.Now), newTapes(d)
	if got := drive.Form.Old.TapesURL; got != routes.MigrationPlan()+"?"+query {
		t.Errorf("the link to the tapes is %s", got)
	}
	if got := tapes.Header.Back.Href; got != routes.Migration()+"?"+query || tapes.Footer.Back.Href != got {
		t.Errorf("the link back is %s", got)
	}
	if want := []HiddenVM{{"chosen", "1"}, {"move", "ps4"}, {"before-ps5", "close_open"}}; !slices.Equal(drive.Form.Kept, want) {
		t.Errorf("the first form keeps %v", drive.Form.Kept)
	}
	if want := []HiddenVM{{"choice-ps5", "close_open"}, {"drives", "replace"}, {"generation", "7"}, {"old", "merge"}}; !slices.Equal(tapes.Form.Kept, want) {
		t.Errorf("the second form keeps %v", tapes.Form.Kept)
	}
}

// moving returns the move of PS5 with another job.
func moving(t *testing.T, change func(*app.MoveProgress)) app.MoveProgress {
	t.Helper()
	p, err := fixture.Open(fixture.Migration).MigrationMove(context.Background(), "ps5")
	if err != nil {
		t.Fatal(err)
	}
	p.Example = false
	p.All = slices.Clone(p.All)
	if change != nil {
		change(&p)
		p.All[0] = p.Move
	}
	return p
}

// working sets the job to a state in the middle of a step. Nothing is known about the check.
func working(state job.State, step string, wait *job.Wait) func(*app.MoveProgress) {
	return func(p *app.MoveProgress) {
		p.OldTapes, p.FromNAS, p.Items, p.Files = nil, nil, 0, 0
		j := *p.Job
		j.State, j.Wait, j.FinishedAt, j.Steps = state, wait, nil, slices.Clone(j.Steps)
		j.Progress = &job.Progress{Done: job.Amount{Bytes: 2_100e9}, Total: job.Amount{Bytes: 4_196e9}}
		now := false
		for i := range j.Steps {
			switch {
			case j.Steps[i].Name == step:
				now = true
				j.Steps[i].State, j.Steps[i].FinishedAt = job.StepRunning, nil
			case now:
				j.Steps[i] = job.Step{Name: j.Steps[i].Name, State: job.StepPending}
			}
		}
		p.Job = &j
	}
}

// A move takes weeks, so its page makes sense at any time. Only after the check may it
// say that an old tape is not needed.
func TestMove(t *testing.T) {
	replaced := func(p *app.MoveProgress) {
		day := golden.Now.AddDate(0, 0, -2)
		p.ReplacedAt = &day
		p.OldTapes = slices.Clone(p.OldTapes)
		p.OldTapes[2].Drive, p.OldTapes[2].MarkedAt = "", &day
		p.OldTapes[0].MarkedAt, p.OldTapes[0].ChipOnly = &day, true
	}
	writing := func(t app.OldTape) app.OldTape {
		t.Drive, t.MarkedAt, t.Writing = "HU1", nil, true
		return t
	}
	for _, tt := range []struct {
		name    string
		change  func(*app.MoveProgress)
		title   string
		current string // the step in the trail
		pill    string
		text    string // of the state
		states  string // of the four steps
		rest    string // what the list of collections says about PS5
	}{
		{"checked", nil, "PS5 → LTO-7: checked, ready to replace", "5 · Replace", "", "", "done done done done", "checked · waiting for you"},
		{"planned", func(p *app.MoveProgress) { p.Job, p.OldTapes, p.FromNAS = nil, nil, nil },
			"PS5 → LTO-7: not started", "2 · New tapes", "not started", "Nothing has begun. The old tapes stay in the catalog until every file on the new one is checked and you press Replace.", "todo todo todo todo", "next: insert T001 + blank LTO-7"},
		{"not-chosen", func(p *app.MoveProgress) { p.Job, p.OldTapes, p.FromNAS, p.Chosen = nil, nil, nil, false },
			"PS5 → LTO-7: not started", "2 · New tapes", "not started", "PS5 is not chosen in the plan. Its old tapes stay in the catalog as they are.", "todo todo todo todo", "next: insert T001 + blank LTO-7"},
		{"queued", func(p *app.MoveProgress) {
			working(job.Queued, "", nil)(p)
			for i := range p.Job.Steps {
				p.Job.Steps[i] = job.Step{Name: p.Job.Steps[i].Name, State: job.StepPending}
			}
		}, "PS5 → LTO-7: copying", "3 · Copy", "in the queue", "", "todo todo todo todo", "in the queue"},
		{"copying", working(job.Running, job.StepWrite, nil), "PS5 → LTO-7: copying", "3 · Copy", "Running", "", "current todo todo todo", "Running"},
		{"waiting", working(job.Waiting, job.StepWrite, &job.Wait{Reason: job.ReasonTape, Tape: "T006"}),
			"PS5 → LTO-7: copying", "3 · Copy", "Waiting for a tape", "Insert T006.", "current todo todo todo", "Waiting for a tape"},
		{"waiting for a blank tape", working(job.Waiting, job.StepFormat, &job.Wait{Reason: job.ReasonBlankTape, Generation: 7}),
			"PS5 → LTO-7: copying", "3 · Copy", "Waiting for a tape", "Insert a blank LTO-7 tape.", "todo todo todo todo", "Waiting for a tape"},
		{"checking", working(job.Running, job.StepVerify, nil), "PS5 → LTO-7: checking", "4 · Verify", "Running", "", "done current todo todo", "Running"},
		{"stopped", working(job.Stopped, job.StepVerify, nil), "PS5 → LTO-7: checking", "4 · Verify", "Stopped with a problem", "", "done current todo todo", "Stopped with a problem"},
		{"failed", working(job.Failed, job.StepWrite, nil),
			"PS5 → LTO-7: ended early", "2 · New tapes", "ended early", "The move ended early. Nothing has changed: the old tapes are in the catalog as before, and you can start again.", "todo todo todo todo", "next: insert T001 + blank LTO-7"},
		{"replaced", replaced, "PS5 → LTO-7: moved", "", "", "", "done done done done", "replaced"},
		{"marking", func(p *app.MoveProgress) { replaced(p); p.OldTapes[2] = writing(p.OldTapes[2]) },
			"PS5 → LTO-7: moved", "", "", "", "done done done done", "replaced"},
		{"replaced long ago", func(p *app.MoveProgress) { replaced(p); p.Job = nil }, "PS5 → LTO-7: moved", "", "", "", "done done done done", "replaced"},
	} {
		p := moving(t, tt.change)
		d, _ := handler(fixture.Migration).app.Collections(t.Context())
		vm := newMove(p, named(d), true, golden.Now)
		current := ""
		for _, s := range vm.Trail {
			if s.State == ui.StepCurrent {
				current = s.Label
			}
		}
		var states []string
		for _, s := range vm.Steps {
			states = append(states, string(s.State))
		}
		if vm.Header.Title != tt.title || current != tt.current || vm.State.Pill != tt.pill || vm.State.Text != tt.text || strings.Join(states, " ") != tt.states || vm.Rest.Rows[0].State != tt.rest {
			t.Errorf("%s: %q, %q, %q, %q, %q, %q", tt.name, vm.Header.Title, current, vm.State.Pill, vm.State.Text, states, vm.Rest.Rows[0].State)
		}
		if checked := p.Checked(); (vm.Library.Title != "") != checked || (vm.Marks.Title != "") != checked || (vm.Library.Replace.URL != "") != (checked && p.ReplacedAt == nil) {
			t.Errorf("%s: the replacement is there: %+v", tt.name, vm.Library)
		}

		var body strings.Builder
		if err := Move(vm).Render(access.With(t.Context(), accesstest.Owner), &body); err != nil {
			t.Fatal(err)
		}
		if !p.Checked() {
			for _, word := range []string{"not needed", "reuse", "RETIRED", "erase", "sticker", "/replace", "/retire"} {
				if strings.Contains(body.String(), word) {
					t.Errorf("%s: before the check, the page says %q", tt.name, word)
				}
			}
		}
		if !strings.Contains(tt.name, " ") {
			golden.Check(t, "move-"+tt.name, Move(vm))
		}
	}

	// Without a drive that writes old tapes, nobody is told to insert them.
	d, _ := handler(fixture.Migration).app.Collections(t.Context())
	vm := newMove(moving(t, func(p *app.MoveProgress) { p.Marker = 0 }), named(d), true, golden.Now)
	for _, row := range vm.Marks.Rows {
		if !strings.HasSuffix(row.Name, "only the sticker") || row.Later != nil || row.State != "" {
			t.Errorf("only the sticker can say it, but: %+v", row)
		}
	}
	golden.Check(t, "move-sticker-only", Move(vm))
}

// The plan says which collections are under way, and starts only one at a time.
func TestTapesUnderWay(t *testing.T) {
	for _, tt := range []struct {
		name        string
		change      func(*app.MoveProgress)
		state       string
		start, next string
	}{
		{"copying", working(job.Running, job.StepWrite, nil), "Running", "", routes.MigrationVerify("ps5")},
		{"checked", nil, "checked · waiting for you", "Start with PS4", ""},
	} {
		d := of(t, fixture.Migration, "")
		d.plan.Moves = slices.Clone(d.plan.Moves)
		d.plan.Moves[0] = moving(t, tt.change).Move
		vm := newTapes(d)
		if vm.Form.Tapes[0].State != tt.state || vm.Footer.Do.Label != tt.start || vm.Footer.Next.Href != tt.next || !vm.Form.Collections[0].Disabled || !vm.Form.Collections[0].Checked {
			t.Errorf("%s: %+v, %+v, %+v", tt.name, vm.Form.Tapes[0], vm.Footer, vm.Form.Collections[0])
		}
		if !strings.HasPrefix(vm.Footer.Text, "Needs 3 blank LTO-7 tapes") {
			t.Errorf("%s: %s", tt.name, vm.Footer.Text)
		}
		golden.Check(t, "tapes-"+tt.name, templ.Join(TapesForm(vm.Form), Footer(vm.Footer)))
	}
}

func TestCapacity(t *testing.T) {
	for g, want := range map[tape.Generation]string{5: "1.5 TB", 6: "2.5 TB", 7: "6 TB", 8: "12 TB", 9: "18 TB"} {
		if got := capacity(g); got != want {
			t.Errorf("LTO-%d has %q, want %q", g, got, want)
		}
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	body := ""
	for _, page := range []string{routes.Migration(), routes.MigrationPlan(), routes.MigrationVerify("ps5"), routes.MigrationVerify("ps4")} {
		body += get(fixture.Migration, page, accesstest.Owner).Body.String()
	}
	golden.WantStyles(t, body)
}

// applying notes what the button sends.
type applying struct {
	App
	asked   app.MigrationRequest
	version string
	moves   string // the collection that the last button moves
	err     error
}

func (a *applying) MoveCollection(_ context.Context, collection string) (*job.Job, error) {
	a.moves = collection
	return nil, a.err
}

func (a *applying) ApplyMigration(_ context.Context, r app.MigrationRequest, version string) (app.MigrationPlan, error) {
	a.asked, a.version = r, version
	return app.MigrationPlan{}, a.err
}

// The button sends the whole form with the version of the plan that the page shows.
func TestApply(t *testing.T) {
	h := handler(fixture.Migration)
	a := &applying{App: h.app}
	h.app = a
	press := func() *httptest.ResponseRecorder {
		body := strings.NewReader("version=abc&drives=replace&generation=7&choice-ps5=close_open&choice-photos=&before-ps4=start_now&old=merge")
		r := httptest.NewRequest("POST", routes.MigrationApply(), body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(h.Apply)).ServeHTTP(rec, r)
		return rec
	}
	rec := press()
	want := app.MigrationRequest{Generation: 7, Replace: true, OldTapes: app.MergeTapes, Choices: map[string]app.MigrationChoice{"ps5": app.CloseOpen}}
	if rec.Code != http.StatusOK || a.version != "abc" || !reflect.DeepEqual(a.asked, want) {
		t.Errorf("%d, %s, %+v", rec.Code, a.version, a.asked)
	}
	// Without the changed element, nothing would make the form load the new plan.
	const changed = `<div id="migration-changed" hidden></div>`
	for _, tt := range []struct {
		err    error
		status int
		text   string
		loads  bool
	}{
		{collection.ErrGenerationChanged("new"), http.StatusConflict, copy.MigrationStale, true},
		{fault.New(fault.DriveBusy, "Job 57 is working on the drive HU1."), http.StatusConflict, "Job 57 is working on the drive HU1.", false},
		{nil, http.StatusOK, "", true},
	} {
		a.err = tt.err
		if rec := press(); rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.text) || strings.Contains(rec.Body.String(), changed) != tt.loads {
			t.Errorf("%v: %d %s", tt.err, rec.Code, rec.Body)
		}
	}
	if do := newDrive(of(t, fixture.Migration, ""), golden.Now).Footer.Do; do.Name != "version" || do.Value != "demo" {
		t.Errorf("the button sends %s=%s", do.Name, do.Value)
	}
}

func TestStart(t *testing.T) {
	h := handler(fixture.Migration)
	a := &applying{App: h.app}
	h.app = a
	for _, err := range []error{nil, fault.New(fault.Conflict, "Job 57 moves a collection already.")} {
		a.err = err
		r := httptest.NewRequest("POST", routes.MigrationStart("ps5"), nil)
		r.SetPathValue("id", "ps5")
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, http.HandlerFunc(h.Start)).ServeHTTP(rec, r)
		if (rec.Code == http.StatusOK) != (err == nil) || a.moves != "ps5" || err != nil && !strings.Contains(rec.Body.String(), err.Error()) {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
}

// replacing notes what the button Replace sends.
type replacing struct {
	App
	job  int64
	sent rebuilding.Replacement
}

func (a *replacing) ReplaceTapes(_ context.Context, job int64, r rebuilding.Replacement) ([]library.Tape, error) {
	a.job, a.sent = job, r
	return nil, nil
}

// The button Replace says how many files the new tapes lack, and whether old tapes stay as copies. A
// tape that is to be marked later says so, and only after the replacement is there a button for it.
func TestReplaceAndMarks(t *testing.T) {
	h := handler(fixture.Migration)
	all, _ := h.app.Collections(t.Context())
	lacking := func(p *app.MoveProgress) { p.Missing = []app.Unreadable{{Tape: "T012", Files: 2}} }
	id := moving(t, nil).Job.ID
	vm := newMove(moving(t, lacking), named(all), true, golden.Now)
	if b := vm.Library.Replace; b.Name != "missing" || b.Value != "2" || !strings.HasPrefix(b.Confirm, "2 files are missing on the new tapes") || b.URL != routes.JobReplace(id) {
		t.Errorf("the button is %+v", b)
	}
	if last := vm.Hard[len(vm.Hard)-1]; last.Title != "2 files are missing on T012" || last.Link.Href != routes.TapeMissing("T012", "") {
		t.Errorf("what the new tape lacks: %+v", last)
	}
	if vm := newMove(moving(t, nil), named(all), true, golden.Now); vm.Library.Replace.Name != "" || vm.Library.Replace.Confirm != "" {
		t.Errorf("without anything missing, the button is %+v", vm.Library.Replace)
	}

	// Without old tapes as copies, the page says what that leaves, and the button does it.
	kept := newMove(moving(t, nil), named(all), true, golden.Now)
	none := newMove(moving(t, nil), named(all), false, golden.Now)
	if kept.ID == none.ID || none.Library.Replace.URL != routes.JobReplaceKeeping(id, false) || kept.Library.ChangeURL != routes.MigrationVerifyKeeping("ps5", false) || none.Library.ChangeURL != routes.MigrationVerify("ps5") {
		t.Errorf("keeping: %s %+v, not keeping: %s %+v", kept.ID, kept.Library, none.ID, none.Library)
	}
	if !slices.ContainsFunc(kept.Library.Fate, func(f FateVM) bool { return strings.HasPrefix(f.Text, "becomes copy 2") }) ||
		slices.ContainsFunc(none.Library.Fate, func(f FateVM) bool { return strings.HasPrefix(f.Text, "becomes copy") }) ||
		strings.Contains(none.Marks.Sticker, "copy 2") {
		t.Errorf("the fates are %+v and %+v, the stickers %q", kept.Library.Fate, none.Library.Fate, none.Marks.Sticker)
	}

	// Marks: later, and a button for it only after the replacement.
	later := func(p *app.MoveProgress) {
		p.OldTapes = slices.Clone(p.OldTapes)
		p.OldTapes[1].Later = true
	}
	for _, replaced := range []bool{false, true} {
		vm := newMove(moving(t, func(p *app.MoveProgress) {
			later(p)
			if replaced {
				day := golden.Now.AddDate(0, 0, -1)
				p.ReplacedAt = &day
			}
		}), named(all), true, golden.Now)
		buttons := 0
		for _, row := range vm.Marks.Rows {
			if row.Number == "T006" && (!strings.HasSuffix(row.Name, "marked the next time it is in a drive") || row.Later != nil) {
				t.Errorf("a tape marked later: %+v", row)
			}
			if row.Later != nil {
				buttons++
			}
		}
		if (buttons > 0) != replaced || (vm.Marks.Print.Href != "") != replaced {
			t.Errorf("replaced %t: %d buttons, print %q", replaced, buttons, vm.Marks.Print.Href)
		}
	}

	// While the tape is in the drive, "as soon as it is free" is only true if tapeshelf tries it then.
	for _, tt := range []struct {
		interrupted, rests, later bool
		name                      string
		tone                      ui.Tone
	}{
		{false, false, false, "in the LTO-7 drive, marked as soon as it is free", ui.Info},
		{true, false, false, "in the LTO-7 drive, marked as soon as it is free", ui.Info}, // tapeshelf has started again since
		{true, true, false, "in the LTO-7 drive, but its note was interrupted: eject the tape and insert it again", ui.Warn},
		{false, true, true, "marked the next time it is in a drive", ui.Muted},
	} {
		p, day := app.MoveProgress{Marker: 7}, golden.Now
		p.ReplacedAt = &day
		one := app.OldTape{Tape: library.Tape{ID: "T001", Name: "PS5 Vol. 1"}, Drive: "HU1", Interrupted: tt.interrupted, Rests: tt.rests, Later: tt.later}
		if row := newMark(p, one, "x", golden.Now); row.Name != "PS5 Vol. 1 · "+tt.name || row.Tone != tt.tone || row.Later != nil {
			t.Errorf("%+v: %+v", tt, row)
		}
	}
	// Nothing is promised that tapeshelf does not do: not in a drive that only reads, and not for a note
	// of which the rest is never tried again.
	day := golden.Now
	for _, tt := range []struct {
		old   app.OldTape
		name  string
		tone  ui.Tone
		later bool
	}{
		{app.OldTape{Drive: "HU2", In: 6, OnlyReads: true}, "in a drive that only reads: eject it and insert it in the other one, LTO-7", ui.Warn, true},
		{app.OldTape{Drive: "HU2", In: 6, OnlyReads: true, Interrupted: true, Rests: true}, "in a drive that only reads: eject it and insert it in the other one, LTO-7", ui.Warn, true},
		{app.OldTape{Drive: "HU2", In: 6, OnlyReads: true, Later: true, Rests: true}, "marked the next time it is in a drive", ui.Muted, false},
		{app.OldTape{Drive: "HU2", In: 6, OnlyReads: true, Later: true}, "marked the next time it is in a drive", ui.Muted, false},
		{app.OldTape{Drive: "HU2", In: 6}, "in the LTO-6 drive, marked as soon as it is free", ui.Info, false},
		{app.OldTape{Drive: "HU2", In: 6, MarkedAt: &day, FileOnly: true}, "Dec 18, 21:24 · only the file on the tape and the sticker: the chip could not get the name", ui.Ok, false},
		{app.OldTape{Drive: "HU2", In: 6, NoNote: true}, "only the sticker", "", false},
	} {
		tt.old.Tape = library.Tape{ID: "T001", Name: "PS5 Vol. 1"}
		p := app.MoveProgress{Marker: 7}
		p.ReplacedAt = &day
		if row := newMark(p, tt.old, "x", golden.Now); row.Name != "PS5 Vol. 1 · "+tt.name || row.Tone != tt.tone || (row.Later != nil) != tt.later {
			t.Errorf("%+v: %+v", tt.old, row)
		}
	}

	// Snapshots are not moved, so their page offers nothing.
	snapshots, err := h.app.MigrationMove(t.Context(), "projects-docs")
	if err != nil {
		t.Fatal(err)
	}
	if vm := newMove(snapshots, named(all), true, golden.Now); vm.Block.Title != "Nothing to move" || !strings.HasPrefix(vm.Block.Text, "Snapshots are not moved") {
		t.Errorf("the page about snapshots is %+v", vm.Block)
	}

	// What the buttons send.
	a := &replacing{App: h.app}
	h.app = a
	send := func(target string, form url.Values, path map[string]string, handle http.HandlerFunc) {
		r := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range path {
			r.SetPathValue(k, v)
		}
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, handle).ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body)
		}
	}
	send(routes.JobReplaceKeeping(57, false), url.Values{"missing": {"2"}}, map[string]string{"id": "57"}, h.Replace)
	if a.job != 57 || a.sent != (rebuilding.Replacement{Missing: 2, KeepNone: true}) {
		t.Errorf("Replace sends %+v", a)
	}
	send(routes.JobReplace(57), nil, map[string]string{"id": "57"}, h.Replace)
	if a.sent != (rebuilding.Replacement{}) {
		t.Errorf("Replace sends %+v", a)
	}
	send(routes.JobReplaceLeaving(57, false, 3, true), url.Values{"missing": {"2"}}, map[string]string{"id": "57"}, h.Replace)
	if a.sent != (rebuilding.Replacement{Missing: 2, KeepNone: true, Left: 3, Unknown: true}) {
		t.Errorf("Replace sends %+v", a)
	}
}

// While a folder was not scanned, nobody knows whether something waits that would come along.
func TestNothingWaitsOnlyIfScanned(t *testing.T) {
	d := of(t, fixture.Migration, "")
	i := slices.IndexFunc(d.plan.Moves, func(m app.Move) bool { return m.Collection == "ps4" })
	m := d.plan.Moves[i]
	m.Added = 0
	last := m.New[len(m.New)-1]
	last.Parts = slices.DeleteFunc(slices.Clone(last.Parts), func(p app.TapePart) bool { return p.Tape == "" })
	c := d.collections["ps4"]
	c.Statistics.WaitingBytes = 0
	d.collections["ps4"] = c
	if notes := newTape(d, m, last).Notes; !slices.Contains(notes, "Nothing waits, so nothing new is added") {
		t.Errorf("everything was scanned: %q", notes)
	}
	c.Folders = []collection.Folder{{Path: "/storage/new"}}
	d.collections["ps4"] = c
	if notes := newTape(d, m, last).Notes; slices.Contains(notes, "Nothing waits, so nothing new is added") {
		t.Errorf("a folder was not scanned: %q", notes)
	}
}
