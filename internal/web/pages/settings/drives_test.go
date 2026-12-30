package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// drive returns a drive of the sample data that does nothing and says no temperature, with one change.
func drive(t *testing.T, generation tape.Generation, change func(d *drives.Drive)) drives.Drive {
	t.Helper()
	for _, d := range fixture.Open(fixture.Migration).Drives() {
		if d.Generation == generation {
			d.State, d.Role, d.Job, d.Loaded, d.Temperature = drives.StateIdle, drives.RoleAll, 0, nil, nil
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
	for name, scenario := range map[string]fixture.Scenario{
		"drives": fixture.Everyday, "drives-fresh": fixture.FreshInstall, "drives-migration": fixture.Migration,
		"drives-another-computer": fixture.AnotherComputer, "drives-computer-off": fixture.ComputerOff,
	} {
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
	second := drive(t, 7, unchosen)
	chosen := drive(t, 7, nil)
	for name, tt := range map[string]struct {
		drives    []drives.Drive
		histories []app.DriveHistory
		jobs      []job.Job
		change    *app.DriveChange // what the button of the drive with the state new changes
		busy      int64            // the job that is in the way of that
	}{
		"none":  {},
		"gone":  {drives: []drives.Drive{drive(t, 5, in(drives.StateGone))}, histories: history(drives.History{TapesWritten: 11, Reads: &drives.Reads{Since: months, Uses: 3, Corrected: new(int64(1204)), Failed: 2}})},
		"first": {drives: []drives.Drive{drive(t, 5, unchosen)}, change: &app.DriveChange{Change: drives.Change{To: drive(t, 5, unchosen)}}},
		"cleaning": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.State, d.Alerts = drives.StateNeedsCleaning, []tape.Alert{tape.AlertCleanPeriodic}
		})}},
		"alerts": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.Alerts = []tape.Alert{tape.AlertWriteFailure, tape.AlertTemperature, 39, tape.AlertCleaningExpired}
			d.Temperature = &tape.Temperature{Celsius: 62, Limit: new(60), ReadAt: golden.Now.Add(-time.Minute)}
		})}},
		"cleaning-now": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
			d.State, d.Cleaning, d.Alerts = drives.StateBusy, true, []tape.Alert{tape.AlertCleanNow}
		})}},
		"writing": {
			drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) {
				d.State, d.Job, d.Loaded = drives.StateBusy, 57, &drives.Loaded{Tape: "T008", Cartridge: tape.Tape{Generation: 5}}
				d.Temperature = &tape.Temperature{Celsius: 49, ReadAt: golden.Now.Add(-time.Minute)}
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
		"second": {drives: []drives.Drive{old, second}, change: &app.DriveChange{
			Change: drives.Change{From: []drives.Drive{old}, To: second}, Tapes: library.ForDrive{ReadsOnly: []string{"T001", "T008"}, Closes: []string{"T008"}}, CountBlank: true,
		}},
		// The old one has come back while a job works on the new one.
		"replaced": {busy: 57, drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateNew, "", 2 }), chosen}, change: &app.DriveChange{
			Change: drives.Change{From: []drives.Drive{chosen}, To: drive(t, 5, func(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateNew, "", 2 })}, Tapes: library.ForDrive{Writes: []string{"T001"}, Unreadable: []string{"T009"}},
		}},
		"replaced-gone": {drives: []drives.Drive{drive(t, 5, func(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateGone, "", 2 }), chosen}},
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
		vm := newDriveList(driveData{list: tt.drives, histories: tt.histories, jobs: tt.jobs, tapes: 11}, golden.Now)
		vm.How = howToConnect(config.AnyDrive)
		for i, c := range vm.Cards {
			if !c.Chosen && tt.change != nil {
				var busy *fault.Error
				if tt.busy > 0 {
					busy = &fault.Error{Code: fault.DriveBusy, Details: map[string]any{"job": tt.busy}}
				}
				together := app.DriveChange{Change: drives.Change{To: tt.change.To}, Roles: drives.RolesTogether(tt.change.To, tt.change.From)}
				vm.Cards[i].Decide = new(newDecide(*tt.change, together, busy, tt.change.To.Generation > 5, drivesID))
			}
		}
		golden.Check(t, "drives-"+name, DriveList(vm))
	}
}

func TestSummary(t *testing.T) {
	five, seven := drive(t, 5, nil), drive(t, 7, nil)
	reads := drive(t, 5, func(d *drives.Drive) { d.Role = drives.RoleReadOnly })
	undecided := drive(t, 7, unchosen)
	later := drive(t, 7, func(d *drives.Drive) { unchosen(d); d.Dismissed = true })
	for _, tt := range []struct {
		want string
		list []drives.Drive
	}{
		{"No drive is connected", []drives.Drive{drive(t, 5, in(drives.StateGone))}},
		{"1 drive · tape copies go through the staging folder", []drives.Drive{five, drive(t, 7, in(drives.StateGone))}},
		{"2 drives · tape copies go straight from one to the other, no staging folder needed", []drives.Drive{five, seven}},
		{"2 drives · tape copies go straight from one to the other, no staging folder needed", []drives.Drive{reads, seven}},
		{"2 drives · tape copies go through the staging folder", []drives.Drive{reads, reads}},
		{"3 drives · tape copies go straight from one to the other, no staging folder needed", []drives.Drive{reads, seven, five}},
		{"2 drives · a new drive waits for your decision", []drives.Drive{five, undecided}},
		{"2 drives · only one of them gets jobs", []drives.Drive{five, later}},
		{"3 drives · only 2 of them get jobs", []drives.Drive{five, seven, later}},
		{"1 drive · it gets no jobs until you choose it", []drives.Drive{drive(t, 5, in(drives.StateGone)), undecided}},
		{"2 drives · none of them gets jobs until you choose one", []drives.Drive{undecided, undecided}},
	} {
		if got := newSummary(remote.HubState{}, tt.list, 0); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
	if got := newSummary(remote.HubState{}, nil, 1) + ", " + newSummary(remote.HubState{}, []drives.Drive{five}, 2); got != "1 drive that cannot be used, 1 drive · 2 drives that cannot be used · tape copies go through the staging folder" {
		t.Errorf("with refused drives: %q", got)
	}
}

// A drive on another computer is counted while that computer has its card, also when it is not
// connected, and the line names the computer, as design/screens/DrivesAgent.html does.
func TestSummaryElsewhere(t *testing.T) {
	five := drive(t, 5, func(d *drives.Drive) { d.Serial = "HU1" }) // in the NAS
	there := drives.Drive{DriveInfo: workshopDrive, State: drives.StateBusy, Role: drives.RoleAll, Job: 57}
	gone := there
	gone.State, gone.Job = drives.StateGone, 0
	garageDrive := workshopDrive
	garageDrive.Serial, garageDrive.Computer = "HU2", "garage"
	garage := remote.AgentState{Name: "Garage drive", From: "192.0.2.41:50100", Computer: remote.Computer{Name: "garage"}, Drives: []remote.OfferState{{Info: garageDrive}}}
	inGarage := drives.Drive{DriveInfo: garageDrive, State: drives.StateIdle, Role: drives.RoleAll}
	ended := &remote.Event{Computer: "workshop", Reason: "the other side does not answer"}
	busy := workshop
	busy.Drives = []remote.OfferState{{Info: workshopDrive, Work: remote.Writing}}
	nameless := workshop
	nameless.Computer.Name = ""
	for _, tt := range []struct {
		name, want string
		hub        remote.HubState
		list       []drives.Drive
		refused    int
	}{
		{"", "1 drive, on the computer workshop · tape copies go through the staging folder", remote.HubState{Agents: []remote.AgentState{workshop}}, []drives.Drive{there}, 0},
		{"summary-both", "2 drives, 1 on the computer workshop · tape copies go straight from one to the other, no staging folder needed", remote.HubState{Agents: []remote.AgentState{workshop}}, []drives.Drive{five, there}, 0},
		{"", "2 drives, on the computers workshop and garage · tape copies go straight from one to the other, no staging folder needed", remote.HubState{Agents: []remote.AgentState{workshop, garage}}, []drives.Drive{there, inGarage}, 0},
		{"", "3 drives, 2 on the computers workshop and garage · tape copies go straight from one to the other, no staging folder needed", remote.HubState{Agents: []remote.AgentState{workshop, garage}}, []drives.Drive{there, five, inGarage}, 0},
		// The computer is off, or has lost the network.
		{"summary-off", "1 drive, on the computer workshop, which is not connected", remote.HubState{Ended: ended}, []drives.Drive{gone}, 0},
		{"", "1 drive, on the computer workshop, which is not connected", remote.HubState{}, []drives.Drive{gone}, 0},
		{"", "1 drive, on the computer workshop, which is not connected · 1 drive that cannot be used", remote.HubState{}, []drives.Drive{gone}, 1},
		{"summary-off-and-here", "2 drives, 1 on the computer workshop, which is not connected · tape copies go through the staging folder", remote.HubState{Ended: ended}, []drives.Drive{five, gone}, 0},
		{"", "2 drives, on the computers workshop and garage, which are not connected", remote.HubState{}, []drives.Drive{gone, {DriveInfo: garageDrive, State: drives.StateGone}}, 0},
		{"", "2 drives, 1 on the computer garage, 1 on the computer workshop, which is not connected · tape copies go through the staging folder", remote.HubState{Agents: []remote.AgentState{garage}}, []drives.Drive{gone, inGarage}, 0},
		// It is back, and its drive still finishes what it did before.
		{"", "1 drive, on the computer workshop", remote.HubState{Agents: []remote.AgentState{busy}}, []drives.Drive{gone}, 0},
		{"", "1 drive, on the computer 192.0.2.40:50112 · tape copies go through the staging folder", remote.HubState{Agents: []remote.AgentState{nameless}}, []drives.Drive{there}, 0},
		// A drive of the NAS that is gone is not counted.
		{"", "No drive is connected", remote.HubState{}, []drives.Drive{drive(t, 5, in(drives.StateGone))}, 0},
	} {
		got := newSummary(tt.hub, tt.list, tt.refused)
		if got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
		if tt.name != "" {
			golden.Check(t, tt.name, Summary(got))
		}
	}
}

// unchosen makes it a drive about which nobody has decided.
func unchosen(d *drives.Drive) { d.State, d.Role, d.Version = drives.StateNew, "", 1 }

func TestWhatAnotherDriveCanDo(t *testing.T) {
	five, seven := drive(t, 5, nil), drive(t, 7, unchosen)
	twin := drive(t, 5, func(d *drives.Drive) { unchosen(d); d.Serial = "HU3" })
	six := drive(t, 5, func(d *drives.Drive) { d.Serial, d.Model, d.Generation = "HU6", "Ultrium 6250", 6 })
	back := drive(t, 5, func(d *drives.Drive) { unchosen(d); d.Version = 3 })
	many := []string{"T001", "T002", "T003", "T004", "T005", "T006"}
	for name, tt := range map[string]struct {
		to    drives.Drive
		from  []drives.Drive
		tapes library.ForDrive
		blank bool
		plan  bool
		facts []string // about the drive, and then the two choices
		keep  string
		alone string
	}{
		"nothing was chosen": {to: five, facts: []string{copy.SettingsDriveNoneYet}, alone: "Use this drive: "},
		"the same model": {
			to: twin, from: []drives.Drive{five}, tapes: library.ForDrive{Writes: many},
			facts: []string{copy.SettingsDriveIsNew, "It can read and write all your 6 tapes."},
			keep:  "Keep both drives: Keep both: this drive gets all kinds of jobs, next to the HP Ultrium 3000 HU10427XJK.",
			alone: "Use this drive instead: " + copy.SettingsDriveMoves("HP Ultrium 3000 HU10427XJK", false),
		},
		"newer": {
			to: seven, from: []drives.Drive{five}, blank: true, plan: true,
			tapes: library.ForDrive{Writes: many[:1], ReadsOnly: many, Unreadable: many[:2], Closes: many[:3]},
			facts: []string{
				copy.SettingsDriveIsNew, "It can read and write T001.", "It can read 6 tapes, but cannot write to them.",
				"! It cannot read T001 and T002. Only another drive can read the files there, so keep one that does for as long as you need them.",
			},
			keep: "Keep both drives: Keep both: this drive begins the new volumes. The HP Ultrium 3000 finishes the open ones, makes copies and reads.",
			alone: "Use this drive instead: " + copy.SettingsDriveMoves("HP Ultrium 3000", false) +
				" No more files go on T001, T002 and T003, which will be closed for good. What waits goes on new LTO-7 tapes. " + copy.SettingsDriveCountsNew,
		},
		"the old one is back": {
			to: back, from: []drives.Drive{drive(t, 7, nil)},
			facts: []string{copy.SettingsDriveSecond("HP Ultrium 15000")},
			keep:  "Keep both drives: Keep both: the HP Ultrium 15000 begins the new volumes. This drive finishes open ones, makes copies and reads.",
			alone: "Use this drive instead: " + copy.SettingsDriveMoves("HP Ultrium 15000", false),
		},
		"a third one": {
			to: seven, from: []drives.Drive{five, six},
			facts: []string{copy.SettingsDriveIsNew},
			keep:  "Keep all drives: Keep them all: this drive begins the new volumes. The HP Ultrium 3000 and HP Ultrium 6250 finish the open ones, make copies and read.",
			alone: "Use this drive instead: " + copy.SettingsDriveMoves("HP Ultrium 3000 and HP Ultrium 6250", true),
		},
	} {
		change := drives.Change{To: tt.to, From: tt.from}
		together := app.DriveChange{Change: drives.Change{To: tt.to}, Roles: drives.RolesTogether(tt.to, tt.from)}
		vm := newDecide(app.DriveChange{Change: change, Tapes: tt.tapes, CountBlank: tt.blank}, together, nil, tt.plan, drivesID)
		var facts, choices []string
		for _, n := range vm.Text {
			if n.Warn {
				n.Text = "! " + n.Text
			}
			facts = append(facts, n.Text)
		}
		for _, c := range vm.Choices {
			choices = append(choices, c.Use.Label+": "+strings.Join(c.Text, " "))
			if c.Blocked != "" {
				t.Errorf("%s: %s", name, c.Blocked)
			}
		}
		if want := slices.DeleteFunc([]string{tt.keep, tt.alone}, func(s string) bool { return s == "" }); !slices.Equal(facts, tt.facts) || !slices.Equal(choices, want) {
			t.Errorf("%s:\n%q\n%q\nwant\n%q\n%q", name, facts, choices, tt.facts, want)
		}
		if (vm.Changes.Href == "/migration?generation=7") != tt.plan {
			t.Errorf("%s: the plan is at %q", name, vm.Changes.Href)
		}
	}
}

// Nobody can write anything new must never be a state that the page keeps to itself.
func TestWarningsAboutRoles(t *testing.T) {
	for want, work := range map[string]app.DriveWork{
		"":                                   {Queued: map[string][]int64{"HU1": {57}}},
		"No drive begins new volumes.":       {NoNewVolumes: true},
		"Nothing is added to T008 any more,": {Stuck: []string{"T008"}},
		"Job #58 in the queue waits, because no drive that could run it":         {Nobody: []int64{58}},
		"Jobs #58, #59, #60 and 2 more in the queue wait, because no drive that": {Nobody: []int64{58, 59, 60, 61, 62}},
	} {
		if got := strings.Join(newWarnings(work), " "); !strings.HasPrefix(got, want) || (got == "") != (want == "") {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// The role can be chosen as soon as it matters, and says what is in the queue for the drive.
func TestRoles(t *testing.T) {
	five, seven := drive(t, 5, func(d *drives.Drive) { d.Role = drives.RoleFinishVolumes }), drive(t, 7, nil)
	work := app.DriveWork{Queued: map[string][]int64{five.Serial: {58, 61}}}
	vm := newDriveList(driveData{list: []drives.Drive{five, seven}, tapes: 11, work: work}, golden.Now)
	if len(vm.Meanings) != 4 || vm.Cards[0].Role.Queue != "In the queue for this drive: jobs #58 and #61." || vm.Cards[1].Role.Queue != copy.SettingsDriveQueueNone {
		t.Errorf("%+v, %+v, %+v", vm.Meanings, vm.Cards[0].Role, vm.Cards[1].Role)
	}
	if vm := newDriveList(driveData{list: []drives.Drive{seven, drive(t, 5, unchosen)}, tapes: 11, work: work}, golden.Now); vm.Cards[0].Role != nil || vm.Cards[1].Role != nil || vm.Meanings != nil {
		t.Errorf("with one drive that has all jobs: %+v", vm)
	}
	if vm := newDriveList(driveData{list: []drives.Drive{five}, tapes: 11, work: work}, golden.Now); vm.Cards[0].Role == nil {
		t.Error("nobody can give the only drive its other jobs back")
	}
	for _, m := range newMeanings() {
		if m.Role == "" || m.Means == "" {
			t.Errorf("a role without an explanation: %+v", m)
		}
	}
}

// The tapes that a drive has not read are offered only where a job could check them.
func TestTapesToCheck(t *testing.T) {
	left := func(next string) []app.DriveHistory {
		h := app.DriveHistory{Serial: "CZ17HK2041", ToCheck: []string{"T001", "T002"}}
		if next != "none" {
			h.Check = &app.DriveCheck{Files: 20, Next: next, Total: 4}
		}
		return []app.DriveHistory{h}
	}
	for _, tt := range []struct {
		drive drives.Drive
		next  string // of the check, if there is one
		want  bool
	}{
		{drive(t, 7, nil), "none", true},
		{drive(t, 7, nil), "", true},
		{drive(t, 7, nil), "T001", false},
		{drive(t, 7, unchosen), "none", false},
		{drive(t, 7, in(drives.StateGone)), "none", false},
	} {
		got := newDriveList(driveData{list: []drives.Drive{tt.drive}, histories: left(tt.next), tapes: 11}, golden.Now).Cards[0].ToCheck
		if (got.Start.URL == "/drives/CZ17HK2041/check") != tt.want || strings.HasPrefix(got.Text, "Another drive wrote T001 and T002.") != tt.want {
			t.Errorf("%s, %s: %+v", tt.drive.State, tt.next, got)
		}
	}
}

// deciding records what the page asks for.
type deciding struct {
	*fixture.App
	err   error
	asked []string
}

func (a *deciding) AdoptDrive(_ context.Context, serial string, mode app.AdoptMode) (drives.Drive, error) {
	a.asked = append(a.asked, serial+" "+string(mode))
	return drives.Drive{}, a.err
}

func (a *deciding) SetDriveRole(_ context.Context, serial string, version int64, role drives.Role) (drives.Drive, error) {
	a.asked = append(a.asked, fmt.Sprint(serial, " ", version, " ", role))
	return drives.Drive{}, a.err
}

func (a *deciding) CheckDrive(_ context.Context, serial string, tapes []string) (*job.Job, error) {
	a.asked = append(a.asked, fmt.Sprint(serial, " check ", tapes == nil))
	return nil, a.err
}

func TestDriveButtons(t *testing.T) {
	a := &deciding{App: fixture.Open(fixture.Migration)}
	h := handlers(a).drives
	mux := http.NewServeMux()
	mux.HandleFunc("POST /drives/{id}/adopt", h.Adopt)
	mux.HandleFunc("PATCH /drives/{id}", h.SetRole)
	mux.HandleFunc("POST /drives/{id}/check", h.Check)
	for _, tt := range []struct {
		method, url string
		form        url.Values
		asked       string
	}{
		{"POST", "/drives/CZ17HK2041/adopt", url.Values{"mode": {"replace"}}, "CZ17HK2041 replace"},
		{"POST", "/drives/CZ17HK2041/adopt", url.Values{"mode": {"add"}}, "CZ17HK2041 add"},
		{"PATCH", "/drives/CZ17HK2041", url.Values{"version": {"3"}, "role": {"read_only"}}, "CZ17HK2041 3 read_only"},
		{"POST", "/drives/CZ17HK2041/check", nil, "CZ17HK2041 check true"},
	} {
		a.err, a.asked = nil, nil
		if rec := ask(mux.ServeHTTP, tt.method, tt.url, tt.form); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="settings-drives-list"`) || !slices.Equal(a.asked, []string{tt.asked}) {
			t.Errorf("%s %s: %d %s, asked for %v", tt.method, tt.url, rec.Code, rec.Body, a.asked)
		}
		a.err = fault.New(fault.DriveBusy, "Job 57 is in the way.")
		if rec := ask(mux.ServeHTTP, tt.method, tt.url, tt.form); !strings.Contains(rec.Body.String(), "Job 57 is in the way.") {
			t.Errorf("%s %s: %d %s", tt.method, tt.url, rec.Code, rec.Body)
		}
	}
	// Somebody else was faster with the role: the page has the new one, and says so.
	a.err = fault.CheckVersion(3, 4)
	rec := ask(mux.ServeHTTP, "PATCH", "/drives/CZ17HK2041", url.Values{"version": {"3"}, "role": {"read_only"}})
	if body := rec.Body.String(); !strings.Contains(body, `id="settings-drives-list"`) || !strings.Contains(body, copy.SettingsDriveStale) {
		t.Errorf("an old version: %d %s", rec.Code, body)
	}
}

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
	t.Parallel()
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
		{&drives.Reads{Since: long, Uses: 3, Corrected: new(int64(1204))}, "1,204 corrected", false},
		{&drives.Reads{Since: long, Uses: 3, Corrected: new(int64(1204)), Failed: 2}, "1,204 corrected, 2 failed", true},
		{&drives.Reads{Since: long, Uses: 3}, "corrected: unknown, 0 failed", false},
	} {
		if got := readErrors(tt.reads, golden.Now); got.Value != tt.want || got.Bad != tt.bad {
			t.Errorf("%+v: %+v, want %q", tt.reads, got, tt.want)
		}
	}
}

func TestTapeLeaves(t *testing.T) {
	t.Parallel()
	d := drive(t, 5, func(d *drives.Drive) {
		d.Serial = "HU 1"
		d.Loaded = &drives.Loaded{Tape: "T008", Stay: "abc", Leaving: drives.Leaving{At: golden.Now.Add(30 * time.Minute)}}
	})
	vm := newDriveList(driveData{list: []drives.Drive{d}}, golden.Now)
	var body strings.Builder
	if err := DriveList(vm).Render(t.Context(), &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Comes out at 21:54, because no job needs it.",
		`hx-action="/drives/HU%201/keep" hx-method="post" hx-target="#settings-drives-list"`,
		`hx-vals="{&#34;stay&#34;:&#34;abc&#34;}"`,
		`aria-label="Keep it in, HU 1">Keep it in</button>`,
	} {
		if !strings.Contains(body.String(), want) {
			t.Errorf("the drive card lacks %q:\n%s", want, body.String())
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

// TestHeatOfADrive: only the drive itself knows what is too warm.
func TestHeatOfADrive(t *testing.T) {
	at := golden.Now.Add(-time.Minute)
	warned := []tape.Alert{tape.AlertTemperature}
	for _, tt := range []struct {
		temperature *tape.Temperature
		alerts      []tape.Alert
		want        string
	}{
		{nil, nil, ""},
		{nil, warned, "the drive has warned of it"},
		{&tape.Temperature{Celsius: 58, ReadAt: at}, []tape.Alert{tape.AlertCleanNow}, "58 °C " + format.At(at, golden.Now)},
		{&tape.Temperature{Celsius: 58, ReadAt: at.AddDate(0, 0, -1)}, nil, "58 °C " + format.At(at.AddDate(0, 0, -1), golden.Now)},
		{&tape.Temperature{Celsius: 58, ReadAt: at}, warned, "58 °C " + format.At(at, golden.Now) + "; the drive has warned of it"},
		{&tape.Temperature{Celsius: 60, Limit: new(60), ReadAt: at}, nil, "60 °C " + format.At(at, golden.Now) + ", the drive allows 60 °C"},
		{&tape.Temperature{Celsius: 61, Limit: new(60), ReadAt: at}, nil, "61 °C " + format.At(at, golden.Now) + ", above the 60 °C that the drive allows"},
	} {
		d := drive(t, 5, func(d *drives.Drive) { d.Temperature, d.Alerts = tt.temperature, tt.alerts })
		got := ""
		for _, f := range newFacts(d, app.DriveHistory{}, 0, golden.Now) {
			if f.Label == copy.SettingsDriveHeat {
				got = f.Value
				if f.Bad {
					t.Errorf("%q is shown as a fault", got)
				}
			}
		}
		if got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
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
		{busy, running(job.StepWrite), "Writing", ui.Info},
		{busy, running(job.StepVerify), "Reading back", ui.Info},
		{busy, running("other"), "Running", ui.Info},
		{busy, nil, "Busy", ui.Info}, // the job is not in the list yet
		{drive(t, 5, func(d *drives.Drive) { d.Loaded = loaded }), nil, "Idle", ui.Ok},
		{drive(t, 5, nil), nil, "Idle", ui.Ok},
		{drive(t, 5, func(d *drives.Drive) { d.State, d.Cleaning = drives.StateBusy, true }), nil, "Cleaning now", ui.Info},
		{drive(t, 5, in(drives.StateGone)), running(job.StepWrite), "Not connected", ui.Bad},
	} {
		card := newDriveList(driveData{list: []drives.Drive{tt.drive}, jobs: tt.jobs, tapes: 11}, golden.Now).Cards[0]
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
	vm := newDriveList(driveData{list: []drives.Drive{drive(t, 7, func(d *drives.Drive) {
		d.State, d.Generation, d.Calibrating = drives.StateBusy, 9, golden.Now.Add(-time.Hour)
	})}}, golden.Now)
	vm.Refused = newRefused([]drives.Refused{{DriveInfo: info, Why: tape.Refusal(info, nil)}, {DriveInfo: tape.DriveInfo{Vendor: "HP", Model: "DAT 160"}, Why: "This is no LTO drive."}})
	golden.Check(t, "drives-refused", DriveList(vm))

	body := ask(handlers(refusing{fixture.Open(fixture.Everyday)}).drives.Page, "GET", "/settings/drives", nil).Body.String()
	if !strings.Contains(body, "Why not") || !strings.Contains(body, "1 drive that cannot be used") {
		t.Errorf("the page does not tell about the refused drive: %s", body)
	}
}

type refusing struct{ *fixture.App }

func (refusing) RefusedDrives() []drives.Refused { return []drives.Refused{{Why: "Why not"}} }

// The role is text for somebody who may not change it. Nobody but an administrator decides about a
// new drive.
func TestDrivesForReaders(t *testing.T) {
	h := handlers(finishing{fixture.Open(fixture.Migration)}).drives
	body := askAs(access.Read, h.Page, "GET", "/settings/drives", nil).Body.String()
	if strings.Contains(body, "<form") || strings.Contains(body, `hx-action="/`) || !strings.Contains(body, "Role: Finish open volumes, copy and read") {
		t.Errorf("a reader gets %s", body)
	}
}

// finishing has a first drive that begins no new volumes.
type finishing struct{ *fixture.App }

func (a finishing) Drives() []drives.Drive {
	all := slices.Clone(a.App.Drives())
	all[0].Role = drives.RoleFinishVolumes
	return all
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
