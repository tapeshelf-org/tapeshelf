package settings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// drive returns a drive of the sample data that does nothing, with one change.
func drive(t *testing.T, generation tape.Generation, change func(d *drives.Drive)) drives.Drive {
	t.Helper()
	for _, d := range fixture.Open(fixture.Migration).Drives() {
		if d.Generation == generation {
			d.State, d.Role, d.Job, d.Loaded = drives.StateIdle, drives.RoleAll, 0, nil
			if change != nil {
				change(&d)
			}
			return d
		}
	}
	t.Fatalf("the sample data has no drive of the generation %s", generation)
	return drives.Drive{}
}

func in(state drives.State) func(*drives.Drive) { return func(d *drives.Drive) { d.State = state } }

func TestDrivesPage(t *testing.T) {
	for name, scenario := range map[string]fixture.Scenario{"drives": fixture.Everyday, "drives-fresh": fixture.FreshInstall, "drives-migration": fixture.Migration} {
		h := handlers(fixture.Open(scenario)).drives
		rec := ask(h.Page, "GET", "/settings/drives", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", scenario, rec.Code)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
}

func TestDrivesPageWithoutItsData(t *testing.T) {
	h := handlers(broken{fixture.Open(fixture.Everyday)}).drives
	body := ask(h.Page, "GET", "/settings/drives", nil).Body.String()
	if !strings.Contains(body, `<div id="settings-drives-list" class="error" role="alert">`) || !strings.Contains(body, copy.SettingsHotplug) || strings.Contains(body, "I/O") {
		t.Errorf("want a message in place of the drives:\n%s", body)
	}
}

type broken struct{ *fixture.App }

func (broken) Jobs(context.Context, []job.State, paging.Request) (paging.Page[job.Job], error) {
	return paging.Page[job.Job]{}, errors.New("disk I/O error")
}

// TestDriveStates has the states that the sample data does not have.
func TestDriveStates(t *testing.T) {
	names := []string{"PS5 Vol. 1", "PS4 Vol. 1", "Photos Vol. 1", "PS4 Vol. 2"}
	check := func(checked int, next string, unreadable ...string) []app.DriveHistory {
		c := &app.DriveCheck{Files: 20, Next: next, Total: 4}
		for i, name := range names[:checked] {
			id := "T00" + string(rune('1'+i))
			c.Checked = append(c.Checked, app.CheckedTape{Tape: id, Name: name, Readable: !slices.Contains(unreadable, id)})
		}
		return []app.DriveHistory{{Serial: "CZ17HK2041", Check: c}}
	}
	months := golden.Now.AddDate(0, -5, 0)
	history := func(h drives.History) []app.DriveHistory {
		return []app.DriveHistory{{Serial: "HU10427XJK", History: h}}
	}
	old := drive(t, 5, in(drives.StateGone))
	second := drive(t, 7, func(d *drives.Drive) { d.State, d.Role = drives.StateNew, "" })
	chosen := drive(t, 7, nil)
	for name, tt := range map[string]struct {
		drives    []drives.Drive
		histories []app.DriveHistory
		jobs      []job.Job
		one       bool             // only one drive can work, as in the real application
		change    *app.DriveChange // what the button of the drive with the state new changes
		busy      int64            // the job that is in the way of that
	}{
		"none":  {},
		"gone":  {drives: []drives.Drive{drive(t, 5, in(drives.StateGone))}, histories: history(drives.History{TapesWritten: 11, Reads: &drives.Reads{Since: months, Uses: 3, Corrected: new(int64(1204)), Failed: 2}})},
		"first": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role = drives.StateNew, "" })}},
		"cleaning": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.State, d.Alerts = drives.StateNeedsCleaning, []tape.Alert{tape.AlertCleanPeriodic}
		})}},
		"alerts": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.Alerts = []tape.Alert{tape.AlertWriteFailure, 39, tape.AlertCleaningExpired}
		})}},
		"cleaning-now": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.State, d.Cleaning, d.Alerts = drives.StateBusy, true, []tape.Alert{tape.AlertCleanNow}
		})}},
		"writing": {
			drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
				d.State, d.Job, d.Loaded = drives.StateBusy, 57, &drives.Loaded{Tape: "T008", Cartridge: tape.Tape{Generation: 5}}
			})},
			jobs:      []job.Job{{ID: 57, State: job.Running, HoldsDrive: true, Drive: "HU10427XJK", Steps: []job.Step{{Name: job.StepWrite, State: job.StepRunning}}}},
			histories: history(drives.History{TapesWritten: 1, Reads: &drives.Reads{Since: golden.Now.AddDate(0, 0, -9), Uses: 2, Corrected: new(int64(12))}}),
		},
		// It says nothing about itself, and has a tape that it cannot read.
		"silent": {
			drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
				d.Firmware, d.PowerOnHours, d.Loads, d.AlertsKnown = "", nil, nil, false
				d.Loaded = &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 5}}
			})},
			histories: history(drives.History{Reads: &drives.Reads{Since: golden.Now, Uses: 1}}),
		},
		"tape-reads": {drives: []drives.Drive{drive(t, 7, func(d *drives.Drive) {
			d.Loaded = &drives.Loaded{Tape: "T001", LTFS: true, Cartridge: tape.Tape{Generation: 5, Content: tape.ContentVolume}}
		})}},
		// A newer drive in place of a broken one.
		"second": {one: true, drives: []drives.Drive{old, second}, change: &app.DriveChange{
			Change: drives.Change{From: []drives.Drive{old}, To: second}, Tapes: library.ForDrive{ReadsOnly: []string{"T001", "T008"}, Closes: []string{"T008"}}, CountBlank: true,
		}},
		// The old one has come back while a job works on the new one.
		"replaced": {one: true, busy: 57, drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateNew, "", 2 }), chosen}, change: &app.DriveChange{
			Change: drives.Change{From: []drives.Drive{chosen}, To: drive(t, 5, nil)}, Tapes: library.ForDrive{Writes: []string{"T001"}, Unreadable: []string{"T009"}},
		}},
		"replaced-gone": {one: true, drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateGone, "", 2 }), chosen}},
		"checking": {
			drives:    []drives.Drive{drive(t, 5, nil), drive(t, 7, func(d *drives.Drive) { d.State, d.Role = drives.StateBusy, drives.RoleNewVolumes })},
			histories: check(3, "T004"),
		},
		"check-started": {drives: []drives.Drive{drive(t, 7, in(drives.StateBusy))}, histories: check(0, "T001")},
		"checked":       {drives: []drives.Drive{drive(t, 7, nil)}, histories: check(4, "")},
		"unreadable":    {drives: []drives.Drive{drive(t, 7, nil)}, histories: check(4, "", "T001", "T003")},
		"paused": {
			drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.Loaded = &drives.Loaded{Tape: "T008", Cartridge: tape.Tape{Generation: 5}} })},
			jobs:   []job.Job{{ID: 57, State: job.Paused, HoldsDrive: true, Drive: "HU10427XJK"}},
		},
	} {
		vm := newDriveList(tt.drives, tt.histories, tt.jobs, 11, golden.Now, !tt.one)
		vm.How = howToConnect(config.AnyDrive)
		for i, c := range vm.Cards {
			if c.New && tt.change != nil {
				var busy *fault.Error
				if tt.busy > 0 {
					busy = &fault.Error{Code: fault.DriveBusy, Details: map[string]any{"job": tt.busy}}
				}
				vm.Cards[i].Switch = new(newSwitch(*tt.change, busy))
			}
		}
		golden.Check(t, "drives-"+name, DriveList(vm))
	}
}

func TestSummary(t *testing.T) {
	five, seven := drive(t, 5, nil), drive(t, 7, nil)
	reads := drive(t, 5, func(d *drives.Drive) { d.Role = drives.RoleReadOnly })
	for want, list := range map[string][]drives.Drive{
		"No drive is connected": {drive(t, 5, in(drives.StateGone))},
		"1 drive · copies of tapes go through the staging folder":                            {five, drive(t, 7, in(drives.StateGone))},
		"2 drives · tape copies go straight from one to the other, no staging folder needed": {five, seven},
		"2 drives · copies of tapes go through the staging folder":                           {reads, seven},
		"2 drives · a new drive waits for your decision":                                     {five, drive(t, 7, in(drives.StateNew))},
		"3 drives · tape copies go straight from one to the other, no staging folder needed": {reads, seven, five},
	} {
		if got := newSummary(list, 0, true); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// TestOneDrive: as long as only one drive can work, another one can only take its place.
func TestOneDrive(t *testing.T) {
	first, second := drive(t, 5, nil), drive(t, 7, func(d *drives.Drive) { d.State, d.Role = drives.StateNew, "" })
	for want, list := range map[string][]drives.Drive{
		"1 drive": {first, drive(t, 7, in(drives.StateGone))},
		"2 drives · tapeshelf works with one of them so far": {first, second},
		"1 drive · it gets no jobs until you choose it":      {drive(t, 5, in(drives.StateGone)), second},
		"2 drives": {first, drive(t, 7, nil)}, // both get jobs, which only the API can say so far
		"2 drives · none of them gets jobs until you choose one": {second, second},
	} {
		if got := newSummary(list, 0, false); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := newSummary(nil, 1, false) + ", " + newSummary([]drives.Drive{first}, 2, false); got != "1 drive that cannot be used, 1 drive · 2 drives that cannot be used" {
		t.Errorf("with refused drives: %q", got)
	}
	rec := ask(handlers(oneDrive{fixture.Open(fixture.Migration)}).drives.Page, "GET", "/settings/drives", nil)
	for _, wrong := range []string{"/migration", copy.SettingsDriveRole + "<", `name="role"`, copy.SettingsDriveIsNew, copy.SettingsDriveKeep, copy.SettingsHotplugAuto} {
		if strings.Contains(rec.Body.String(), wrong) {
			t.Errorf("the page has %q", wrong)
		}
	}
	for _, want := range []string{"/drives/CZ17HK2041/adopt", copy.SettingsDriveInstead + "<", copy.SettingsDriveSecond("HP Ultrium 3000"), "/dev/nst0</code>"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("the page does not have %q: %s", want, rec.Body)
		}
	}
}

func TestWhatAnotherDriveCanDo(t *testing.T) {
	five, seven := drive(t, 5, nil), drive(t, 7, nil)
	twin := drive(t, 5, func(d *drives.Drive) { d.Serial = "HU3" })
	many := []string{"T001", "T002", "T003", "T004", "T005", "T006"}
	for name, tt := range map[string]struct {
		change app.DriveChange
		label  string
		want   []string
	}{
		"nothing was chosen": {app.DriveChange{Change: drives.Change{To: five}}, copy.SettingsDriveUse, []string{copy.SettingsDriveNoneYet}},
		"the same model": {
			app.DriveChange{Change: drives.Change{From: []drives.Drive{five}, To: twin}, Tapes: library.ForDrive{Writes: many}}, copy.SettingsDriveInstead,
			[]string{copy.SettingsDriveSecond("HP Ultrium 3000 HU10427XJK"), copy.SettingsDriveMoves("HP Ultrium 3000 HU10427XJK"), "It can read and write all your 6 tapes."},
		},
		"newer": {
			app.DriveChange{Change: drives.Change{From: []drives.Drive{five}, To: seven}, Tapes: library.ForDrive{Writes: many[:1], ReadsOnly: many, Unreadable: many[:2], Closes: many[:3]}, CountBlank: true}, copy.SettingsDriveInstead,
			[]string{
				copy.SettingsDriveSecond("HP Ultrium 3000"), copy.SettingsDriveMoves("HP Ultrium 3000"), "It can read and write T001.", "It can read 6 tapes, but not write there.",
				"No more files go on T001, T002 and T003, which will be closed for good. What waits goes on new LTO-7 tapes.",
				"It cannot read T001 and T002. Nothing changes there, but only another drive can read the files.", copy.SettingsDriveCountsNew,
			},
		},
	} {
		if vm := newSwitch(tt.change, nil); vm.Use.Label != tt.label || !slices.Equal(vm.Text, tt.want) || vm.Blocked != "" {
			t.Errorf("%s: %+v", name, vm)
		}
	}
}

// adopting records what the page asks for.
type adopting struct {
	oneDrive
	err   error
	asked []string
}

func (a *adopting) AdoptDrive(_ context.Context, serial string, mode app.AdoptMode) (drives.Drive, error) {
	a.asked = append(a.asked, serial+" "+string(mode))
	return drives.Drive{}, a.err
}

func TestUseThisDrive(t *testing.T) {
	a := &adopting{oneDrive: oneDrive{fixture.Open(fixture.Migration)}}
	press := func() *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /drives/{id}/adopt", handlers(a).drives.Adopt)
		return ask(mux.ServeHTTP, "POST", "/drives/CZ17HK2041/adopt", url.Values{"mode": {"replace"}})
	}
	if rec := press(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="settings-drives-list"`) || !slices.Equal(a.asked, []string{"CZ17HK2041 replace"}) {
		t.Errorf("%d %s, asked for %v", rec.Code, rec.Body, a.asked)
	}
	a.err = fault.New(fault.DriveBusy, "Job 57 is in the way.")
	if rec := press(); !strings.Contains(rec.Body.String(), "Job 57 is in the way.") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

type oneDrive struct{ *fixture.App }

func (oneDrive) ManyDrives() bool    { return false }
func (oneDrive) DriveDevice() string { return "/dev/nst0" }

func TestHowToConnect(t *testing.T) {
	for device, want := range map[string]string{"": copy.SettingsDrivesNotSet, config.AnyDrive: copy.SettingsDrivesHow, "/dev/sg3": copy.SettingsDrivesAt("/dev/sg3")} {
		if got := howToConnect(device); got != want {
			t.Errorf("%q: %q, want %q", device, got, want)
		}
	}
}

// TestLimits has the tapes that a drive cannot use as usual.
func TestLimits(t *testing.T) {
	for _, tt := range []struct {
		drive  tape.Generation
		loaded *drives.Loaded
		want   string // a part of the text, or "" for none
	}{
		{5, nil, ""},
		{5, &drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 5, Content: tape.ContentBlank}}, ""},
		{6, &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 5, Content: tape.ContentOther}}, ""},
		{7, &drives.Loaded{LTFS: true, Cartridge: tape.Tape{Generation: 5, Content: tape.ContentVolume}}, "can read it, but not write"},
		{8, &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 6}}, "which the LTO-8 drive cannot use"},
		{5, &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 4}}, "This is an LTO-4 tape."},
		{10, &drives.Loaded{LTFS: true, Cartridge: tape.Tape{Generation: 9, Content: tape.ContentVolume}}, "It writes LTO-10 tapes."},
		{8, &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 8, Variant: tape.VariantM8}}, "M8 format"},
		{5, &drives.Loaded{Foreign: true, Cartridge: tape.Tape{Generation: 5}}, "cannot read the tape"},
		{5, &drives.Loaded{Foreign: true}, "cannot say which generation"},
	} {
		got := newLimits(drives.Drive{DriveInfo: tape.DriveInfo{Vendor: "IBM", Generation: tt.drive}, Loaded: tt.loaded})
		if (tt.want == "") != (len(got) == 0) || tt.want != "" && !strings.Contains(strings.Join(got, " "), tt.want) {
			t.Errorf("%s with %+v: %q, want %q", tt.drive, tt.loaded, got, tt.want)
		}
	}
}

func TestReadErrors(t *testing.T) {
	long, lately := golden.Now.AddDate(-1, 0, 0), golden.Now.AddDate(0, 0, -20)
	for _, tt := range []struct {
		reads *drives.Reads
		want  string
		bad   bool
	}{
		{nil, "not counted yet", false},
		{&drives.Reads{Since: long}, "nothing read", false},
		{&drives.Reads{Since: long, Uses: 3, Corrected: new(int64)}, "0 corrected", false},
		{&drives.Reads{Since: lately, Uses: 3, Corrected: new(int64)}, "0 corrected, since Nov 28", false},
		{&drives.Reads{Since: long, Uses: 3, Corrected: new(int64(1204)), Failed: 2}, "1,204 corrected, 2 failed", true},
		{&drives.Reads{Since: long, Uses: 3}, "corrected: unknown, 0 failed", false},
	} {
		if got := readErrors(tt.reads, golden.Now); got.Value != tt.want || got.Bad != tt.bad {
			t.Errorf("%+v: %+v, want %q", tt.reads, got, tt.want)
		}
	}
}

// TestUsedDrive: only hours from before the drive came here make it a used one.
func TestUsedDrive(t *testing.T) {
	for want, change := range map[string]func(*drives.Drive){
		"unknown":      func(d *drives.Drive) { d.PowerOnHours = nil },
		"0":            func(d *drives.Drive) { d.PowerOnHours = new(0) },
		"500":          func(d *drives.Drive) { d.PowerOnHours, d.AddedAt = new(500), golden.Now.AddDate(0, 0, -20) },
		"4,210 (used)": func(d *drives.Drive) { d.PowerOnHours, d.AddedAt = new(4210), golden.Now.AddDate(0, 0, -20) },
	} {
		if got := newFacts(drive(t, 5, change), app.DriveHistory{}, 0, golden.Now)[2]; got.Label != copy.SettingsDriveHours || got.Value != want {
			t.Errorf("got %+v, want %s", got, want)
		}
	}
}

func TestStateOfADrive(t *testing.T) {
	loaded := &drives.Loaded{Tape: "T008", Cartridge: tape.Tape{Generation: 5}}
	busy := drive(t, 5, func(d *drives.Drive) { d.State, d.Job, d.Loaded = drives.StateBusy, 57, loaded })
	running := func(step string) []job.Job {
		return []job.Job{{ID: 57, State: job.Running, HoldsDrive: true, Drive: "HU10427XJK", Steps: []job.Step{{Name: step, State: job.StepRunning}}}}
	}
	for _, tt := range []struct {
		drive drives.Drive
		jobs  []job.Job
		state string
		tone  ui.Tone
	}{
		{busy, running(job.StepWrite), "Writing · T008, job #57", ui.Info},
		{busy, running(job.StepVerify), "Reading back · T008, job #57", ui.Info},
		{busy, running("other"), "Running · T008, job #57", ui.Info},
		{busy, nil, "Busy · used by job #57", ui.Info}, // the job is not in the list yet
		{drive(t, 5, func(d *drives.Drive) { d.Loaded = loaded }), nil, "Idle · T008", ui.Ok},
		{drive(t, 5, nil), nil, "Idle", ui.Ok},
		{drive(t, 5, func(d *drives.Drive) { d.State, d.Cleaning = drives.StateBusy, true }), nil, "Cleaning now", ui.Info},
		{drive(t, 5, in(drives.StateGone)), running(job.StepWrite), "Not connected", ui.Bad},
	} {
		card := newDriveList([]drives.Drive{tt.drive}, nil, tt.jobs, 11, golden.Now, true).Cards[0]
		if card.State != tt.state || card.Tone != tt.tone {
			t.Errorf("got %q in %s, want %q in %s", card.State, card.Tone, tt.state, tt.tone)
		}
	}
}

// TestTapeTable compares the cells with the rules of docs/product.md, "Hardware
// assumptions".
func TestTapeTable(t *testing.T) {
	as := func(g tape.Generation) drives.Drive {
		return drive(t, 5, func(d *drives.Drive) { d.Generation = g })
	}
	tapes := []library.Tape{{Generation: 5, Condition: library.OK}, {Generation: 5, Condition: library.Lost}, {Generation: 9, Condition: library.Destroyed}}
	vm := newTapeTable([]drives.Drive{as(8), as(5), as(6), as(7), as(9), as(10), as(5), as(0), drive(t, 5, in(drives.StateGone))}, tapes)
	if want := []string{"LTO-5 drive", "LTO-6 drive", "LTO-7 drive", "LTO-8 drive", "LTO-9 drive", "LTO-10 drive"}; !slices.Equal(vm.Drives, want) {
		t.Errorf("the columns are %v", vm.Drives)
	}
	if gone := newTapeTable([]drives.Drive{drive(t, 5, in(drives.StateGone))}, tapes); len(gone.Drives) > 0 {
		t.Errorf("a drive that is not connected has the column %v", gone.Drives)
	}
	const w, r, no = "read + write", "read only", "–"
	want := map[string][]string{
		"LTO-5 · 1.50 TB": {w, w, r, no, no, no},
		"LTO-6 · 2.50 TB": {no, w, w, no, no, no},
		"LTO-7 · 6.00 TB": {no, no, w, w, no, no},
		"LTO-8 · 12.0 TB": {no, no, no, w, w, no},
		"LTO-9 · 18.0 TB": {no, no, no, no, w, no},

		"LTO-10 · 30.0 TB": {no, no, no, no, no, w},
	}
	if len(vm.Rows) != len(want) {
		t.Errorf("there are %d rows", len(vm.Rows))
	}
	for _, row := range vm.Rows {
		var got []string
		for _, u := range row.Uses {
			got = append(got, u.Text)
			if u.Writes != (u.Text == w) || u.Reads != (u.Text == r) {
				t.Errorf("%s: %+v", row.Label, u)
			}
		}
		if !slices.Equal(got, want[row.Label]) || row.Yours != strings.HasPrefix(row.Label, "LTO-5") {
			t.Errorf("%s (yours: %t): %v, want %v", row.Label, row.Yours, got, want[row.Label])
		}
	}
}

func TestTapesInTheTable(t *testing.T) {
	some := func(generations ...tape.Generation) (all []library.Tape) {
		for _, g := range generations {
			all = append(all, library.Tape{Generation: g, Condition: library.OK})
		}
		return all
	}
	for _, tt := range []struct {
		tapes          []library.Tape
		caption, limit string
	}{
		{nil, "You have no tapes yet.", ""},
		{some(5), "Your only tape is LTO-5 (highlighted).", "An LTO-8 drive does not read LTO-5 tapes. Before you ever move past LTO-7, they need to be copied."},
		{some(7, 6, 7), "Your tapes are 1 LTO-6, 2 LTO-7 (highlighted).", "An LTO-8 drive does not read LTO-6 tapes. Before you ever move past LTO-7, they need to be copied."},
		{some(7, 7), "All 2 of your tapes are LTO-7 (highlighted).", "An LTO-9 drive does not read LTO-7 tapes. Before you ever move past LTO-8, they need to be copied."},
		{some(9), "Your only tape is LTO-9 (highlighted).", "An LTO-10 drive does not read LTO-9 tapes. Before you ever move past LTO-9, they need to be copied."},
		{some(10), "Your only tape is LTO-10 (highlighted).", ""},
	} {
		if vm := newTapeTable(nil, tt.tapes); vm.Caption != tt.caption || vm.Limit != tt.limit {
			t.Errorf("got %q and %q, want %q and %q", vm.Caption, vm.Limit, tt.caption, tt.limit)
		}
	}
	golden.Check(t, "drives-tapes-none", TapeTable(newTapeTable(nil, nil)))
}

func TestDeviceInTheExample(t *testing.T) {
	simulated := drive(t, 5, func(d *drives.Drive) { d.Device, d.Simulated = "fake:1", true })
	for _, tt := range []struct {
		list []drives.Drive
		want string
	}{
		{nil, copy.SettingsHotplugDevice}, {[]drives.Drive{simulated}, copy.SettingsHotplugDevice}, {[]drives.Drive{simulated, drive(t, 7, nil)}, "/dev/nst1"},
		{[]drives.Drive{drive(t, 7, in(drives.StateGone))}, copy.SettingsHotplugDevice},
	} {
		if got := deviceOf(tt.list); got != tt.want {
			t.Errorf("got %s, want %s", got, tt.want)
		}
	}
}

func TestRefusedAndCalibrating(t *testing.T) {
	info := tape.DriveInfo{Serial: "HU4", Vendor: "HP", Model: "Ultrium 1840", Generation: 4}
	vm := newDriveList([]drives.Drive{drive(t, 7, func(d *drives.Drive) {
		d.State, d.Generation, d.Calibrating = drives.StateBusy, 9, golden.Now.Add(-time.Hour)
	})}, nil, nil, 0, golden.Now, false)
	vm.Refused = newRefused([]drives.Refused{{DriveInfo: info, Why: tape.Refusal(info, nil)}, {DriveInfo: tape.DriveInfo{Vendor: "HP", Model: "DAT 160"}, Why: "This is no LTO drive."}})
	golden.Check(t, "drives-refused", DriveList(vm))

	body := ask(handlers(refusing{fixture.Open(fixture.Everyday)}).drives.Page, "GET", "/settings/drives", nil).Body.String()
	if !strings.Contains(body, "Why not") || !strings.Contains(body, "1 drive that cannot be used") {
		t.Errorf("the page does not tell about the refused drive: %s", body)
	}
}

type refusing struct{ *fixture.App }

func (refusing) RefusedDrives() []drives.Refused { return []drives.Refused{{Why: "Why not"}} }

// The role is text for somebody who may not change it, and also where the application
// cannot change it yet. Nobody but an administrator decides about a new drive.
func TestDrivesForReaders(t *testing.T) {
	h := handlers(fixture.Open(fixture.Migration)).drives
	body := askAs(access.Read, h.Page, "GET", "/settings/drives", nil).Body.String()
	if strings.Contains(body, "<form") || strings.Contains(body, `hx-action="/`) || !strings.Contains(body, "Role: Write everything") {
		t.Errorf("a reader gets %s", body)
	}
}

func TestLastCleaning(t *testing.T) {
	cleaned := golden.Now.Add(-100 * 24 * time.Hour)
	facts := newFacts(drive(t, 5, func(d *drives.Drive) { d.CleanedAt = cleaned }), app.DriveHistory{}, 11, golden.Now)
	if got := facts[4]; got.Label != copy.SettingsDriveCleaned || got.Value != "Sep 9" {
		t.Errorf("got %+v", got)
	}
}

// ejectForm is the form without the rest of the page, which has others.
func ejectForm(h site) string {
	_, form, _ := strings.Cut(ask(h.drives.Page, "GET", "/settings/drives", nil).Body.String(), `<form id="settings-drives-eject"`)
	form, _, _ = strings.Cut(form, "</form>")
	return form
}

// TestEjectForm has one setting with two fields: without the tick, it is 0.
func TestEjectForm(t *testing.T) {
	a := open(t)
	h := handlers(a)
	load := func() url.Values {
		t.Helper()
		return sent(ejectForm(h))
	}
	save := func(version int64, after int, change func(url.Values)) string {
		t.Helper()
		form := load()
		change(form)
		rec := ask(h.Save, "PATCH", "/settings", form)
		if s := a.now(t); s.Version != version || s.Drives.EjectAfterMinutes.Value != after {
			t.Errorf("%v: stored %+v as version %d, want %d as version %d: %d %s", form, s.Drives, s.Version, after, version, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	tick := func(form url.Values) { form[fieldEject] = []string{"false", "true"} }

	if form := load(); form.Get(fieldEjectAfter) != "30" || len(form[fieldEject]) != 1 {
		t.Errorf("the form begins with %v", form)
	}
	save(1, 0, func(url.Values) {})
	save(1, 0, func(form url.Values) { form.Set(fieldEjectAfter, "45") }) // nobody sees the field without the tick
	if body := save(2, 30, tick); !strings.Contains(body, "Saved 21:24") || !strings.Contains(body, `id="settings-drives-eject"`) {
		t.Errorf("the answer is %s", body)
	}
	save(3, 45, func(form url.Values) { form.Set(fieldEjectAfter, "45") })
	for _, typed := range []string{"4", "1441", "soon", ""} {
		body := save(3, 45, func(form url.Values) { form.Set(fieldEjectAfter, typed) })
		if !strings.Contains(body, "from 5 to 1440") || !strings.Contains(body, `value="`+typed+`"`) || strings.Contains(body, "drives.eject_after_minutes must") {
			t.Errorf("%q: the answer is %s", typed, body)
		}
	}
	save(4, 0, func(form url.Values) { form.Set(fieldEject, "false") })
}

func TestEjectFormFromCompose(t *testing.T) {
	for value, on := range map[string]bool{"15": true, "0": false} {
		h := handlers(open(t, "TAPESHELF_EJECT_AFTER_MINUTES="+value))
		form := ejectForm(h)
		if strings.Contains(form, `name="drives.eject_after_minutes"`) || !strings.Contains(form, "TAPESHELF_EJECT_AFTER_MINUTES") ||
			strings.Contains(form, " checked") != on || strings.Contains(form, `value="15"`) != on {
			t.Errorf("%s: the form is %s", value, form)
		}
	}
	body := askAs(access.Read, handlers(fixture.Open(fixture.Everyday)).drives.Page, "GET", "/settings/drives", nil).Body.String()
	if !strings.Contains(body, copy.SettingsEject) || strings.Contains(body, `name="eject" value="false"`) || strings.Contains(body, `<form id="settings-drives-eject"`) {
		t.Errorf("somebody who may not change the settings gets %s", body)
	}
}

// The message about tapes that come out has a rule as soon as it can happen.
func TestRuleForEjectedTapes(t *testing.T) {
	a := open(t)
	h := handlers(a)
	name, _ := copy.SettingsNotifyEvent(string(config.EventTapeEjected))
	rules := func() bool {
		return strings.Contains(ask(h.notify.Page, "GET", "/settings/notifications", nil).Body.String(), name)
	}
	if rules() {
		t.Error("the setting is off, but the page Notifications has the rule")
	}
	if _, err := a.ChangeSettings(t.Context(), 1, map[string]json.RawMessage{fieldEjectAfter: json.RawMessage("30")}); err != nil {
		t.Fatal(err)
	}
	if !rules() {
		t.Error("the setting is on, but the page Notifications has no rule")
	}
}
