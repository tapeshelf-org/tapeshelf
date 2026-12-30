package setup

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

const gb = int64(1_000_000_000)

// sample is the plan of the fresh install, with what newPlan needs.
func sample(t *testing.T) (app.FirstPlan, []collection.Collection, config.Settings) {
	t.Helper()
	a := fixture.Open(fixture.FreshInstall)
	p, err := a.FirstPlan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all, err := a.Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Settings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p, all, s
}

// putOff moves rows of the plan to Later.
func putOff(p app.FirstPlan, ids ...string) app.FirstPlan {
	var order []app.FirstPlanRow
	for _, r := range p.Order {
		if len(ids) == 0 || slices.Contains(ids, r.Collection) {
			p.Later = append(p.Later, r)
		} else {
			order = append(order, r)
		}
	}
	p.Order, p.Suggested = order, false
	return p
}

// What no scenario has.
func TestPlan(t *testing.T) {
	p, all, s := sample(t)
	golden.Check(t, "plan-none", Plan(newPlan(app.FirstPlan{Generation: 5, Blank: 6}, nil, s, false)))
	golden.Check(t, "plan-all-later", Plan(newPlan(putOff(p), all, s, false)))
	golden.Check(t, "plan-some-later", Plan(newPlan(putOff(p, "ps5", "photos"), all, s, false)))

	unknown := p
	unknown.Generation, unknown.FullWrite, unknown.FullRead = 0, 0, 0
	unknown.Order = slices.Clone(p.Order)
	for i, r := range unknown.Order {
		unknown.Order[i] = app.FirstPlanRow{Collection: r.Collection, Bytes: r.Bytes}
	}
	golden.Check(t, "plan-no-drive", Plan(newPlan(unknown, all, s, false)))
}

func TestTiles(t *testing.T) {
	row := func(tapes int) app.FirstPlanRow {
		return app.FirstPlanRow{Collection: "ps5", Bytes: int64(tapes) * 1000 * gb, Tapes: tapes, Write: time.Duration(tapes) * 3 * time.Hour, Read: time.Duration(tapes) * 2 * time.Hour}
	}
	for _, tt := range []struct {
		name         string
		blank        int
		order        []app.FirstPlanRow
		tapes, spare string
		hours, note  string
		warn         bool
	}{
		{"some are missing", 6, []app.FirstPlanRow{row(1), row(10)}, "11 × LTO-5", "plus 1 spare for new data", "about 55 h", "Enough for tapes 1–6. Buy 6 more: 5 to finish, 1 spare", true},
		{"the first collection alone is too big", 2, []app.FirstPlanRow{row(8)}, "8 × LTO-5", "plus 1 spare for new data", "about 40 h", "Enough for tapes 1–2. Buy 7 more: 6 to finish, 1 spare", true},
		{"one blank tape", 1, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Enough for tape 1. Buy 2 more: 1 to finish, 1 spare", true},
		{"no blank tape", 0, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Buy 3 more: 2 to finish, 1 spare", true},
		{"only the spare one is missing", 2, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "plus 1 spare for new data", "about 10 h", "Enough for the whole plan. Buy 1 more: to have a spare one", false},
		{"enough", 5, []app.FirstPlanRow{row(2)}, "2 × LTO-5", "", "about 10 h", "Enough for the whole plan. 3 to spare.", false},
		{"everything is for later", 0, nil, "None", "", "Nothing", "The plan needs none yet.", false},
	} {
		p := app.FirstPlan{Order: tt.order, Generation: 5, Blank: tt.blank, Later: []app.FirstPlanRow{row(30)}}
		vm := newPlan(p, []collection.Collection{{ID: "ps5", Name: "PS5"}}, config.Settings{}, false)
		if got := vm.Tiles[1]; got.Value != tt.tapes || got.Note != tt.spare {
			t.Errorf("%s: tapes needed: %+v", tt.name, got)
		}
		if got := vm.Tiles[2].Value; got != tt.hours {
			t.Errorf("%s: writing time %q, want %q", tt.name, got, tt.hours)
		}
		if strings.Join(vm.Blank.Notes, " ") != tt.note || vm.Blank.Warn != tt.warn {
			t.Errorf("%s: blank tapes: %+v, want %q", tt.name, vm.Blank, tt.note)
		}
	}
}

// TestNobodyHasCounted is for a field with 0, which nobody could send by entering 0.
func TestNobodyHasCounted(t *testing.T) {
	for _, tt := range []struct {
		not  bool
		want string
	}{{true, ""}, {false, "0"}} {
		p := app.FirstPlan{Order: []app.FirstPlanRow{{Collection: "ps5", Tapes: 2}}, Generation: 5, NotCounted: tt.not}
		if vm := newPlan(p, []collection.Collection{{ID: "ps5", Name: "PS5"}}, config.Settings{}, false); vm.Blank.Count != tt.want || strings.Join(vm.Blank.Notes, " ") != "Buy 3 more: 2 to finish, 1 spare" {
			t.Errorf("not counted %v: %+v", tt.not, vm.Blank)
		}
	}
}

// TestLaterIsNotCounted compares a plan in which a collection is for later with one that
// does not have it.
func TestLaterIsNotCounted(t *testing.T) {
	p, all, s := sample(t)
	later := newPlan(putOff(p, "ps5"), all, s, false)
	without := putOff(p, "ps5")
	without.Later = nil
	want := newPlan(without, all, s, false)
	if !slices.Equal(later.Tiles, want.Tiles) || !reflect.DeepEqual(later.Blank, want.Blank) || !slices.Equal(later.Reminders, want.Reminders) {
		t.Errorf("the numbers are %+v %+v, want %+v %+v", later.Tiles, later.Blank, want.Tiles, want.Blank)
	}
	if later.Tiles[0].Value != "8.80 TB" || later.Tiles[1].Value != "8 × LTO-5" || !strings.HasPrefix(later.Blank.Notes[0], "Enough for tapes 1–6. Buy 3 more") {
		t.Errorf("without 4.10 TB on 3 tapes: %+v %+v", later.Tiles, later.Blank)
	}
	if n := len(later.Rows); n != 5 || len(later.Later) != 1 || later.Later[0].Tapes != "" || later.Later[0].Up.Label != "" {
		t.Errorf("%d rows, and for later %+v", n, later.Later)
	}
	if got := later.Rows[3]; got.Name != "PS4" || got.Number != "4" || got.Tapes != "tapes 5–6" {
		t.Errorf("PS4 does not move up: %+v", got)
	}
}

// A screen reader reads out the sentences that have changed.
func TestStatusAfterAMove(t *testing.T) {
	p, all, s := sample(t)
	before := newPlan(p, all, s, false)
	p.Order = slices.Clone(p.Order)
	p.Order[1], p.Order[2] = p.Order[2], p.Order[1]
	var changed []string
	for i, sentence := range newPlan(p, all, s, false).Status {
		if sentence != before.Status[i] {
			changed = append(changed, sentence)
		}
	}
	if want := []string{"2nd: Photos, tapes 2–3.", "3rd: Family archive, tape 4."}; !slices.Equal(changed, want) {
		t.Errorf("it reads out %q, want %q", changed, want)
	}
}

func TestMoves(t *testing.T) {
	p, all, s := sample(t)
	rows := newPlan(p, all, s, false).Rows
	for i, row := range rows {
		if row.Up.Disabled != (i == 0) || row.Down.Disabled != (i == len(rows)-1) {
			t.Errorf("%s is %d of %d: up %t, down %t", row.Name, i+1, len(rows), row.Up.Disabled, row.Down.Disabled)
		}
	}
}

func TestReminders(t *testing.T) {
	at := func(size int64) collection.Settings {
		return collection.Settings{Archive: &collection.ArchiveSettings{StartVolumeAt: size}}
	}
	ps5 := collection.Collection{Name: "PS5", Kind: collection.Archive, Settings: at(50 * gb)}
	retro := collection.Collection{Name: "Retro", Kind: collection.Archive, Settings: at(200 * gb)}
	docs := collection.Collection{Name: "Docs", Kind: collection.Snapshot, Settings: collection.Settings{Snapshot: &collection.SnapshotSettings{EveryMonths: 1}}}
	for _, tt := range []struct {
		planned []collection.Collection
		months  int
		want    []ReminderVM
	}{
		{nil, 0, nil},
		{nil, 24, []ReminderVM{{ui.FillGrey, "Check each tape", "every 24 months"}}},
		{[]collection.Collection{ps5}, 12, []ReminderVM{{ui.FillGreen, "Archive new items in PS5", "when 50 GB has piled up"}, {ui.FillGrey, "Check each tape", "once a year"}}},
		{[]collection.Collection{ps5, docs, retro}, 0, []ReminderVM{
			{ui.FillAccent, "Add a snapshot of Docs", "every month, only what changed, same tape"},
			{ui.FillGreen, "Archive new items in PS5 and Retro", "when 50 GB to 200 GB has piled up, as set per collection"},
		}},
	} {
		if got := newReminders(tt.planned, tt.months); !slices.Equal(got, tt.want) {
			t.Errorf("%+v, want %+v", got, tt.want)
		}
	}
}

func TestPhone(t *testing.T) {
	_, _, s := sample(t)
	if got := newPhone(s.Notify); got.Topic != "ntfy.example.org/ts-7f3a" || !got.Locked || got.EnvVar != "TAPESHELF_NTFY_URL" || got.Title != "Reminders go to your phone" {
		t.Errorf("a topic from the environment: %+v", got)
	}
	off := s.Notify
	off.Rules = nil
	if got := newPhone(off); got.Title != "Reminders don't go to your phone" || got.Topic == "" {
		t.Errorf("a topic without a rule: %+v", got)
	}
	none := s.Notify
	none.NtfyURL.Value, none.NtfyURL.Source = "", config.FromDefault
	if got := newPhone(none); got.Title != "Reminders don't go to your phone" || got.Topic != "" || got.Locked {
		t.Errorf("no topic: %+v", got)
	}
}

func TestNewOrder(t *testing.T) {
	for _, tt := range []struct{ items, later, move, want string }{
		{"a b c", "", "", "a b c"},
		{"a b c", "", "up:b", "b a c"},
		{"a b c", "", "down:b", "a c b"},
		{"a b c", "", "up:a", "a b c"},
		{"a b c", "", "down:c", "a b c"},
		{"a b c", "b", "", "a c"},
		{"a b c", "b", "up:c", "c a"}, // past the one that is for later
		{"a b c", "b", "up:b", "a c"},
		{"a b c", "a b c", "", ""},
		{"a b c", "", "up:x", "a b c"},
		{"a b c", "", "sideways:b", "a b c"},
		{"a b c", "", "up", "a b c"},
	} {
		if got := strings.Join(newOrder(strings.Fields(tt.items), strings.Fields(tt.later), tt.move), " "); got != tt.want {
			t.Errorf("%+v: %s", tt, got)
		}
	}
}

// changing notes what the page asks for.
type changing struct {
	*fixture.App
	asked []string
	err   error
}

func (a *changing) ChangePlan(_ context.Context, version string, order []string, later *[]string) (app.FirstPlan, error) {
	a.asked = append(a.asked, fmt.Sprint("plan ", version, order, later == nil))
	return app.FirstPlan{}, a.err
}

func (a *changing) ResetPlan(context.Context) (app.FirstPlan, error) {
	a.asked = append(a.asked, "reset")
	return app.FirstPlan{}, a.err
}

func (a *changing) SetBlankTapes(_ context.Context, n int) (int, error) {
	a.asked = append(a.asked, fmt.Sprint("blank ", n))
	return n, a.err
}

func TestPlanActions(t *testing.T) {
	a := &changing{App: fixture.Open(fixture.FreshInstall)}
	rd, live := newLive(a.App)
	h := New(rd, live, a, func() time.Time { return now })
	do := func(handler http.HandlerFunc, method string, fields url.Values, want, shown string) {
		t.Helper()
		a.asked = nil
		rec := send(handler, method, planID, fields)
		if got := strings.Join(a.asked, ", "); got != want || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), shown) {
			t.Errorf("%s %v asks for %q, want %q, and answers %d %s", method, fields, got, want, rec.Code, rec.Body)
		}
	}
	form := url.Values{"item": {"ps5", "ps4", "photos"}, "version": {"v1", "v1", "v1"}}
	fragment := `id="` + planID + `"`
	do(h.ChangePlan, "PUT", form, "plan v1[ps5 ps4 photos] true", fragment)
	form.Set("move", "up:photos")
	form.Set("later", "ps5")
	do(h.ChangePlan, "PUT", form, "plan v1[photos ps4] true", fragment)
	do(h.ResetPlan, "POST", nil, "reset", fragment)
	do(h.SetBlankTapes, "PUT", url.Values{"count": {"12"}}, "blank 12", fragment)
	do(h.SetBlankTapes, "PUT", url.Values{"count": {"many"}}, "blank -1", fragment)

	// Somebody else was faster. The answer has the new plan, and says what has happened.
	a.err = fault.CheckVersion(2, 1)
	if rec, body := send(h.ChangePlan, "PUT", planID, form), ""; true {
		if body = rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, fragment) || !strings.Contains(body, copy.PlanStale) || !strings.Contains(body, "Retro Games") {
			t.Errorf("an old plan answers %d %s", rec.Code, body)
		}
	}

	// A refusal says why.
	a.err = fault.New(fault.Conflict, "The plan was changed in the meantime.")
	if rec := send(h.ChangePlan, "PUT", planID, form); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "The plan was changed in the meantime.") {
		t.Errorf("a refusal answers %d %s", rec.Code, rec.Body)
	}
}

// The row says what is true for its items: a file that is larger than a tape is on several.
func TestPlanItems(t *testing.T) {
	p, all, s := sample(t)
	p.Order = slices.Clone(p.Order)
	i := slices.IndexFunc(p.Order, func(r app.FirstPlanRow) bool { return r.Collection == "ps5" })
	if row := newPlan(p, all, s, false).Rows[i]; !strings.Contains(row.Facts, "each whole on one tape") {
		t.Errorf("the row is %+v", row)
	}
	p.Order[i].Split = true
	p.Order[i].TooLarge = 2
	if row := newPlan(p, all, s, false).Rows[i]; row.Problem.Label != "2 items are too large for every tape and are left out." {
		t.Errorf("with items that are too large, the problem is %+v", row.Problem)
	}
	if row := newPlan(p, all, s, false).Rows[i]; !strings.Contains(row.Facts, "split only where a file is bigger than a tape") || strings.Contains(row.Facts, "each whole") {
		t.Errorf("with a large file, the row is %+v", row)
	}
}

// Only a chain of one tape gets its changes on the same tape.
func TestPlanOfSnapshots(t *testing.T) {
	p, all, s := sample(t)
	i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.Kind == collection.Snapshot })
	row := slices.IndexFunc(p.Order, func(r app.FirstPlanRow) bool { return r.Collection == all[i].ID })
	for _, tt := range []struct {
		mode  string
		tapes int
		want  string
	}{
		{"incremental", 1, "322 GB full copy now, then only changes every 3 months, on the same tape"},
		{"incremental", 2, "322 GB full copy now, then only changes every 3 months, on up to 2 tapes"},
		{collection.SnapshotFull, 2, "322 GB full copy now, then one every 3 months"},
	} {
		all[i].Settings.Snapshot = &collection.SnapshotSettings{EveryMonths: 3, Mode: tt.mode, ChainTapes: tt.tapes}
		if got := newPlan(p, all, s, false).Rows[row].Facts; got != tt.want {
			t.Errorf("%s on %d tapes: %q, want %q", tt.mode, tt.tapes, got, tt.want)
		}
	}
}

// What is not scanned yet is not empty.
func TestPlanWithoutAScan(t *testing.T) {
	p, all, s := sample(t)
	p.Order = slices.Clone(p.Order)
	p.Order[0].Bytes = 0
	if row := newPlan(p, all, s, false).Rows[0]; row.Facts != copy.PlanEmptyRow {
		t.Errorf("an empty collection says %q", row.Facts)
	}
	for i := range all {
		if all[i].ID == p.Order[0].Collection {
			all[i].Folders = []collection.Folder{{Path: "/storage/new"}}
		}
	}
	if row := newPlan(p, all, s, false).Rows[0]; row.Facts != copy.CollectionNewUnscanned {
		t.Errorf("a collection without a scan says %q", row.Facts)
	}
	if row := newPlan(p, all, s, true).Rows[0]; row.Facts != copy.FolderBeingScanned {
		t.Errorf("during the scan it says %q", row.Facts)
	}
}

// Before a scan has gone through all folders, no number may look like the answer, and least of all
// "0 B", "None" or "Nothing".
func TestPlanBeforeTheScanHasEnded(t *testing.T) {
	for name, tt := range map[string]struct {
		scanning, found bool
		tiles           []string
		row             string
	}{
		"nothing found yet": {true, false, []string{"Counting…", "Counting…", "Counting…"}, "being scanned"},
		"something found":   {true, true, []string{"40 GB so far", "1 × LTO-5 so far", "about 10 min so far"}, "being scanned · 40 GB so far"},
		"no scan runs":      {false, false, []string{"Not known yet", "Not known yet", "Not known yet"}, "not scanned yet"},
	} {
		all := []collection.Collection{{ID: "films", Name: "Films", Folders: []collection.Folder{{Path: "/storage/films"}}}}
		p := app.FirstPlan{Generation: 5, Blank: 6, Order: []app.FirstPlanRow{{Collection: "films"}}}
		if tt.found {
			p.Order[0] = app.FirstPlanRow{Collection: "films", Bytes: 40e9, Tapes: 1, Write: 5 * time.Minute, Read: 5 * time.Minute}
		}
		vm := newPlan(p, all, config.Settings{}, tt.scanning)
		for i, want := range tt.tiles {
			if got := vm.Tiles[i].Value; got != want {
				t.Errorf("%s: tile %d says %q, want %q", name, i, got, want)
			}
		}
		if vm.Rows[0].Facts != tt.row || !slices.Equal(vm.Blank.Notes, []string{copy.PlanBuyLater}) {
			t.Errorf("%s: the row says %q, and the blank tapes %q", name, vm.Rows[0].Facts, vm.Blank.Notes)
		}
		html := check(t, "plan-"+strings.ReplaceAll(name, " ", "-"), Plan(vm))
		for _, wrong := range []string{">0 B<", ">None<", ">Nothing<", copy.PlanNoneNeeded} {
			if strings.Contains(html, wrong) {
				t.Errorf("%s: the plan says %q", name, wrong)
			}
		}
	}
	// Without a drive, only the amount can be counted.
	vm := newPlan(app.FirstPlan{Order: []app.FirstPlanRow{{Collection: "a"}}}, []collection.Collection{{ID: "a", Folders: []collection.Folder{{}}}}, config.Settings{}, true)
	if vm.Tiles[0].Value != copy.ScanCounting || vm.Tiles[1].Note != copy.PlanNoDrive {
		t.Errorf("without a drive: %+v", vm.Tiles)
	}
}

// 0 as the amount means that nothing waits.
func TestPiledUp(t *testing.T) {
	for _, tt := range []struct {
		sizes []int64
		want  string
	}{
		{[]int64{50 * gb, 50 * gb}, "50 GB"},
		{[]int64{50 * gb, 200 * gb}, "50 GB to 200 GB"},
		{[]int64{0, 0}, "as soon as there are some"},
		{[]int64{0, 50 * gb}, "as soon as there are some, or when up to 50 GB has piled up"},
	} {
		var all []collection.Collection
		for _, size := range tt.sizes {
			all = append(all, collection.Collection{Settings: collection.Settings{Archive: &collection.ArchiveSettings{StartVolumeAt: size}}})
		}
		if got := piledUp(all); !strings.Contains(got, tt.want) {
			t.Errorf("%v: %q, want %q", tt.sizes, got, tt.want)
		}
	}
}

// A collection that waits for more has no tape, and its row says how much is missing.
func TestPlanWaits(t *testing.T) {
	p, all, s := sample(t)
	p.Order = slices.Clone(p.Order)
	p.Order[1].Tapes, p.Order[1].Missing = 0, 30*gb
	if row := newPlan(p, all, s, false).Rows[1]; row.Tapes != "" || !strings.Contains(row.Facts, "begins by itself when 30 GB more is there") {
		t.Errorf("the row is %+v", row)
	}
}
