package settings

import (
	"context"
	"errors"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"
	"go.yaml.in/yaml/v4"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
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
	errors := int64(1204)
	for name, tt := range map[string]struct {
		drives    []drives.Drive
		histories []app.DriveHistory
		jobs      []job.Job
	}{
		"none":  {},
		"gone":  {drives: []drives.Drive{drive(t, 5, in(drives.StateGone))}, histories: []app.DriveHistory{{Serial: "HU10427XJK", TapesWritten: 11, ReadErrors: &errors}}},
		"first": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role = drives.StateNew, "" })}},
		"cleaning": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.State, d.Alerts = drives.StateNeedsCleaning, []tape.Alert{tape.AlertCleanPeriodic}
		})}},
		"alerts": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.Alerts = []tape.Alert{tape.AlertWriteFailure, 39, tape.AlertCleaningExpired}
		})}},
		"checking": {
			drives:    []drives.Drive{drive(t, 5, nil), drive(t, 7, func(d *drives.Drive) { d.State, d.Role = drives.StateBusy, drives.RoleNewVolumes })},
			histories: check(3, "T004"),
		},
		"check-started": {drives: []drives.Drive{drive(t, 7, in(drives.StateBusy))}, histories: check(0, "T001")},
		"checked":       {drives: []drives.Drive{drive(t, 7, nil)}, histories: check(4, "")},
		"unreadable":    {drives: []drives.Drive{drive(t, 7, nil)}, histories: check(4, "", "T001", "T003")},
		"paused": {
			drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.Loaded = &drives.Loaded{Tape: "T008"} })},
			jobs:   []job.Job{{ID: 57, State: job.Paused, HoldsDrive: true, Drive: "HU10427XJK"}},
		},
	} {
		golden.Check(t, "drives-"+name, DriveList(newDriveList(tt.drives, tt.histories, tt.jobs, 11, golden.Now)))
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
		if got := newSummary(list); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestStateOfADrive(t *testing.T) {
	loaded := &drives.Loaded{Tape: "T008"}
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
		{drive(t, 5, in(drives.StateGone)), running(job.StepWrite), "Not connected", ui.Bad},
	} {
		card := newDriveList([]drives.Drive{tt.drive}, nil, tt.jobs, 11, golden.Now).Cards[0]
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
	vm := newTapeTable([]drives.Drive{as(8), as(5), as(6), as(7), as(9), as(5), drive(t, 5, in(drives.StateGone))}, tapes)
	if want := []string{"LTO-5 drive", "LTO-6 drive", "LTO-7 drive", "LTO-8 drive", "LTO-9 drive"}; !slices.Equal(vm.Drives, want) {
		t.Errorf("the columns are %v", vm.Drives)
	}
	if gone := newTapeTable([]drives.Drive{drive(t, 5, in(drives.StateGone))}, tapes); len(gone.Drives) > 0 {
		t.Errorf("a drive that is not connected has the column %v", gone.Drives)
	}
	const w, r, no = "read + write", "read only", "–"
	want := map[string][]string{
		"LTO-5 · 1.50 TB": {w, w, r, no, no},
		"LTO-6 · 2.50 TB": {no, w, w, no, no},
		"LTO-7 · 6.00 TB": {no, no, w, w, no},
		"LTO-8 · 12.0 TB": {no, no, no, w, w},
		"LTO-9 · 18.0 TB": {no, no, no, no, w},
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
		{some(9), "Your only tape is LTO-9 (highlighted).", ""},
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
		{nil, "/dev/nst0"}, {[]drives.Drive{simulated}, "/dev/nst0"}, {[]drives.Drive{simulated, drive(t, 7, nil)}, "/dev/nst1"},
		{[]drives.Drive{drive(t, 7, in(drives.StateGone))}, "/dev/nst0"},
	} {
		if got := deviceOf(tt.list); got != tt.want {
			t.Errorf("got %s, want %s", got, tt.want)
		}
	}
}

// TestComposeSnippet checks that what the page shows works as a part of compose.yml: the
// example in the repository has the same lines.
func TestComposeSnippet(t *testing.T) {
	type service struct {
		Volumes           []string `yaml:"volumes"`
		DeviceCgroupRules []string `yaml:"device_cgroup_rules"`
	}
	var shown service
	if err := yaml.Unmarshal([]byte(copy.SettingsHotplugCompose), &shown); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile("../../../../compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var example struct{ Services map[string]service }
	if err := yaml.Unmarshal(file, &example); err != nil {
		t.Fatal(err)
	}
	real := example.Services["tapeshelf"]
	if !reflect.DeepEqual(shown.Volumes, []string{"/dev:/dev"}) || !slices.Contains(real.Volumes, "/dev:/dev") || len(real.DeviceCgroupRules) == 0 ||
		!slices.Equal(shown.DeviceCgroupRules, real.DeviceCgroupRules) {
		t.Errorf("the page shows %+v, and compose.yml has %+v", shown, real)
	}
}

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
	facts := newFacts(drive(t, 5, nil), app.DriveHistory{CleanedAt: &cleaned}, 11, golden.Now)
	if got := facts[4]; got.Label != copy.SettingsDriveCleaned || got.Value != "Sep 9" {
		t.Errorf("got %+v", got)
	}
}
