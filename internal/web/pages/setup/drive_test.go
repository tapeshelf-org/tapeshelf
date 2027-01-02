package setup

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
)

var now = time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)

func at(minutes int) *time.Time { return new(now.Add(time.Duration(minutes) * time.Minute)) }

// drive is an LTO-5 drive without a tape that can be used for everything.
func drive(change func(*drives.Drive)) drives.Drive {
	d := drives.Drive{
		DriveInfo: tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 3000", Firmware: "Z51U", Device: "/dev/nst0", Generation: 5},
		Role:      drives.RoleAll, State: drives.StateIdle, PowerOnHours: new(1284), Loads: new(3301), AlertsKnown: true,
	}
	if change != nil {
		change(&d)
	}
	return d
}

func with(t tape.Tape) drives.Drive {
	return drive(func(d *drives.Drive) {
		d.Loaded = &drives.Loaded{Blank: t.Content == tape.ContentBlank, WriteProtected: t.WriteProtected, LTFS: t.Content == tape.ContentVolume, Cartridge: t}
	})
}

func blank() tape.Tape {
	return tape.Tape{Cartridge: "C1", Generation: 5, Content: tape.ContentBlank}
}

// testJob is a test of the drive HU1 in which the first steps are done.
func testJob(state job.State, done int, current job.StepState, detail string) *job.Job {
	j := &job.Job{ID: 4, Kind: selftest.Name, Title: "Test of the drive HP Ultrium 3000", State: state, OnlyDrive: "HU1"}
	for i, name := range []string{job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize} {
		s := job.Step{Name: name, State: job.StepPending}
		switch {
		case i < done:
			s.State, s.StartedAt = job.StepDone, at(i)
			if name == job.StepWrite {
				s.Rate = 138_000_000
			}
			if name == job.StepVerify {
				s.Rate = 141_000_000
			}
		case i == done:
			s.State, s.Detail, s.StartedAt = current, detail, at(i)
		}
		j.Steps = append(j.Steps, s)
	}
	if state.Finished() {
		j.FinishedAt = at(5)
	}
	return j
}

func TestDrivePage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := fixture.Open(s)
		rd, live := newLive(a)
		rec := ask(NewDrive(rd, live, a, func() time.Time { return fixture.Now }).Page, "GET", "/setup")
		checkPage(t, "drive-page-"+string(s), rec, driveSummaryID, driveChecksID, driveCanID, driveTestsID)
	}
}

// What no scenario has.
func TestDriveChecks(t *testing.T) {
	second := func(change func(*drives.Drive)) drives.Drive {
		d := drive(func(d *drives.Drive) {
			d.Serial, d.Vendor, d.Model, d.Device, d.Generation, d.PowerOnHours = "IBM2", "IBM", "ULT3580-HH7", "/dev/nst1", 7, new(45_210)
		})
		if change != nil {
			change(&d)
		}
		return d
	}
	for name, list := range map[string][]drives.Drive{
		"none":      nil,
		"gone":      {drive(func(d *drives.Drive) { d.State, d.Device = drives.StateGone, "" })},
		"read-only": {drive(func(d *drives.Drive) { d.Role = drives.RoleReadOnly })},
		"two":       {drive(nil), second(func(d *drives.Drive) { d.Role, d.State = "", drives.StateNew })},
		"unhealthy": {
			drive(func(d *drives.Drive) {
				d.Alerts = []tape.Alert{tape.AlertReadFailure, tape.AlertCleanNow}
				d.State = drives.StateNeedsCleaning
			}),
			second(func(d *drives.Drive) { d.State = drives.StateNeedsCleaning }),
			drive(func(d *drives.Drive) { d.Serial, d.Alerts = "HU3", []tape.Alert{tape.AlertCleaningExpired} }),
			drive(func(d *drives.Drive) {
				d.Serial, d.State, d.PowerOnHours, d.Loads, d.AlertsKnown = "HU4", drives.StateBusy, nil, nil, false
			}),
			drive(func(d *drives.Drive) { d.Serial, d.AlertsKnown = "HU5", false }),
			drive(func(d *drives.Drive) {
				d.Serial, d.State, d.Cleaning, d.Alerts = "HU8", drives.StateBusy, true, []tape.Alert{tape.AlertCleanNow}
			}),
			drive(func(d *drives.Drive) { d.Serial, d.PowerOnHours, d.Firmware = "HU6", nil, "" }),
			drive(func(d *drives.Drive) { d.Serial, d.Alerts = "HU7", []tape.Alert{26, 62} }),
		},
	} {
		var tested []app.TestedDrive
		for _, d := range list {
			tested = append(tested, app.TestedDrive{Drive: d})
		}
		ltfs := "2.4.9.0"
		if name == "none" {
			ltfs = ""
		}
		check(t, "drive-checks-"+name, DriveChecks(newDriveChecks(tested, nil, ltfs, config.AnyDrive, settings.ComputerStates{})))
		if name == "none" || name == "two" {
			check(t, "drive-can-"+name, DriveCan(newDriveCan(tested)))
		}
		if summary := newDriveSummary(tested, 0, settings.ComputerStates{}); strings.Contains(summary, "found one drive") != (len(connected(tested)) == 1) {
			t.Errorf("%s: %q", name, summary)
		}
	}
}

// The page quotes the box of a tape with the numbers of the maker, as the box has them (the
// decision of the owner of 2026-12-21).
func TestTheBoxOfATape(t *testing.T) {
	t.Parallel()
	for g, want := range map[tape.Generation]string{
		5: "Buy LTO-5 tapes labelled 1.5 TB. The “3 TB” on the box",
		6: "Buy LTO-6 tapes labelled 2.5 TB. The “6.25 TB” on the box",
		9: "Buy LTO-9 tapes labelled 18 TB. The “45 TB” on the box",
	} {
		can := newDriveCan([]app.TestedDrive{{Drive: drive(func(d *drives.Drive) { d.Generation = g })}})
		if len(can.Drives) != 1 || !strings.HasPrefix(can.Drives[0].Buy, want) {
			t.Errorf("LTO-%d: %+v, want %q", g, can.Drives, want)
		}
	}
}

// TestWhereToLookForADrive: the help begins with what is wrong, and only one drive works.
func TestWhereToLookForADrive(t *testing.T) {
	for device, want := range map[string]string{"": copy.SetupDriveNotSet, config.AnyDrive: copy.SetupDriveNoneNow, "/dev/sg3": copy.SetupDriveNotAt("/dev/sg3")} {
		if got := newDriveChecks(nil, nil, "2.4", device, settings.ComputerStates{}).Help.Here; got != want {
			t.Errorf("%q: %q, want %q", device, got, want)
		}
	}
	tested := []app.TestedDrive{{Drive: drive(nil)}, {Drive: drive(func(d *drives.Drive) { d.Serial, d.Role, d.State = "HU2", "", drives.StateNew })}}
	second := newDriveChecks(tested, nil, "2.4", config.AnyDrive, settings.ComputerStates{}).Checks[1]
	if tests := newDriveTests(tested, now).Tests; second.Text != copy.SetupDriveSecond || second.Link.Href != "" || len(tests) != 1 ||
		len(second.Do) != 1 || second.Do[0].Label != copy.SettingsDriveInstead || second.Do[0].Target != "#"+driveChecksID || !strings.HasSuffix(second.Do[0].URL, "/adopt") {
		t.Errorf("the second drive: %+v, and there are %d tests", second, len(tests))
	}

	// A broken drive that another one has replaced is of no interest here.
	for i := range tested {
		tested[i].Role, tested[i].State = "", drives.StateNew
	}
	tested[0].State = drives.StateGone
	checks := newDriveChecks(tested, nil, "2.4", config.AnyDrive, settings.ComputerStates{}).Checks
	if strings.HasSuffix(checks[0].ID, tested[0].Serial) || checks[0].Text != copy.SetupDriveChoose || checks[0].Do[0].Label != copy.SettingsDriveUse {
		t.Errorf("without a drive that gets jobs: %+v", checks[0])
	}
	tested[1].Role, tested[1].State = drives.RoleAll, drives.StateIdle
	tested[0].State = drives.StateNew
	check(t, "drive-checks-instead", DriveChecks(newDriveChecks(tested, nil, "2.4.9.0", config.AnyDrive, settings.ComputerStates{})))
}

func TestDriveTests(t *testing.T) {
	moving := testJob(job.Running, 1, job.StepRunning, "Writing test data that cannot be compressed.")
	moving.Progress = &job.Progress{Done: job.Amount{Bytes: 600_000_000}, Total: job.Amount{Bytes: 2_000_000_000}, Rate: 138_000_000}
	waiting := testJob(job.Waiting, 0, job.StepRunning, "The tape “PS4 Vol. 2” is not blank. It was ejected, and nothing was written to it. Insert a blank LTO-5 tape.")
	waiting.Wait = &job.Wait{Reason: job.ReasonBlankTape, Generation: 5, WrongTape: "PS4 Vol. 2"}
	asking := testJob(job.Waiting, 0, job.StepRunning, "The tape “BACKUP” is not blank. Type ERASE to erase it and use it.")
	asking.Wait, asking.Problem = &job.Wait{Reason: job.ReasonDecision, Problem: 6, Otherwise: job.ReasonBlankTape}, new(int64(6))
	queued := testJob(job.Queued, 0, job.StepPending, "")
	queued.Steps[0].StartedAt = nil
	dropped := testJob(job.Cancelled, 0, job.StepPending, "")
	dropped.Steps[0].StartedAt = nil

	for name, tt := range map[string]struct {
		test *job.Job
		want []string
		not  []string
	}{
		"queued":    {queued, []string{"Waits for its turn", "Cancel test"}, []string{"Run test", "hx-confirm"}},
		"waiting":   {waiting, []string{"PS4 Vol. 2", "Insert a blank LTO-5 tape.", "Cancel test"}, []string{"hx-confirm", "Run test"}},
		"asking":    {asking, []string{"is not blank", "Decide about this tape", `href="/jobs/`, "/insert-tape"}, []string{"hx-confirm", "/resolve"}},
		"running":   {moving, []string{"600 MB of 2 GB · ", "138 MB/s", `value="30"`, "not blank any more"}, []string{"Run test", "Run again"}},
		"passed":    {testJob(job.Done, 4, "", ""), []string{"Passed", "Wrote at 138 MB/s, read at 141 MB/s.", "blank again", "Run again"}, []string{"Cancel test"}},
		"failed":    {testJob(job.Failed, 2, job.StepFailed, "The drive test failed: what was read back from the tape is not what was written."), []string{"Failed", "is not what was written", "Run again"}, []string{"blank again"}},
		"broken":    {testJob(job.Failed, 2, job.StepFailed, ""), []string{"The page Jobs has the details"}, nil},
		"cancelled": {testJob(job.Cancelled, 1, job.StepCancelled, ""), []string{"Cancelled", "has test data now", "Run again"}, []string{"blank again"}},
		"dropped":   {dropped, []string{"Cancelled"}, []string{"has test data now"}},
	} {
		html := check(t, "drive-test-"+name, DriveTests(newDriveTests([]app.TestedDrive{{Drive: with(blank()), Test: tt.test}}, now)))
		for _, part := range tt.want {
			if name == "running" {
				part = strings.Replace(part, "600 MB of 2 GB · ", "600 MB of 2", 1)
			}
			if !strings.Contains(html, part) {
				t.Errorf("%s lacks %q", name, part)
			}
		}
		for _, part := range tt.not {
			if strings.Contains(html, part) {
				t.Errorf("%s has %q", name, part)
			}
		}
		if !strings.Contains(html, "certainly blank") {
			t.Errorf("%s does not say which tape the test takes", name)
		}
	}
}

// A button that would only be refused is not there, and the page says why.
func TestWhyThereIsNoTest(t *testing.T) {
	for want, change := range map[string]func(*drives.Drive){
		"Decide first what the drive is for":   func(d *drives.Drive) { d.Role, d.State = "", drives.StateNew },
		"The drive only reads":                 func(d *drives.Drive) { d.Role = drives.RoleReadOnly },
		"Job #57 is using the drive.":          func(d *drives.Drive) { d.Job, d.State = 57, drives.StateBusy },
		"The drive is not connected":           func(d *drives.Drive) { d.State = drives.StateGone },
		"":                                     nil,
		"Insert a blank tape now, or when the": nil,
	} {
		vm := newTest(app.TestedDrive{Drive: drive(change)}, "HP", now)
		if blocked := change != nil; blocked != (len(vm.Actions) == 0) || blocked && !strings.HasPrefix(vm.Blocked, want) ||
			!blocked && !strings.HasPrefix(strings.Join(vm.Text, " "), want) {
			t.Errorf("%q: the page has %d buttons and says %q %q", want, len(vm.Actions), vm.Blocked, vm.Text)
		}
	}
	gone := drive(func(d *drives.Drive) { d.State = drives.StateGone })
	if vm := newDriveTests([]app.TestedDrive{{Drive: gone}}, now); len(vm.Tests) != 0 {
		t.Errorf("a drive that is gone can be tested: %+v", vm.Tests)
	}
	if vm := newDriveTests([]app.TestedDrive{{Drive: gone, Test: testJob(job.Waiting, 1, job.StepRunning, "The drive was gone.")}}, now); len(vm.Tests) != 1 {
		t.Error("the test of a drive that is gone cannot be cancelled")
	}
}

// Whatever is not certainly blank counts as a tape with data, as in the package selftest.
func TestInspect(t *testing.T) {
	change := func(f func(*tape.Tape)) drives.Drive {
		in := blank()
		f(&in)
		return with(in)
	}
	numbered := with(blank())
	numbered.Loaded.Tape = "T007"
	for name, tt := range map[string]struct {
		drive drives.Drive
		want  slot
	}{
		"blank":            {with(blank()), slotBlank},
		"nothing":          {drive(nil), slotEmpty},
		"not known yet":    {drive(func(d *drives.Drive) { d.State = drives.StateBusy }), slotMoving},
		"no drive":         {drive(func(d *drives.Drive) { d.State = drives.StateGone }), slotGone},
		"write-protected":  {change(func(t *tape.Tape) { t.WriteProtected = true }), slotProtected},
		"LTO-4":            {change(func(t *tape.Tape) { t.Generation = 4 }), slotRefused},
		"LTO-6":            {change(func(t *tape.Tape) { t.Generation = 6 }), slotRefused},
		"WORM":             {change(func(t *tape.Tape) { t.Variant = tape.VariantWORM }), slotRefused},
		"M8 in this drive": {change(func(t *tape.Tape) { t.Generation, t.Variant = 0, tape.VariantM8 }), slotRefused},
		"calibrating": {drive(func(d *drives.Drive) {
			d.State, d.Generation, d.Calibrating = drives.StateBusy, 9, now
		}), slotCalibrating},
		"no generation":        {change(func(t *tape.Tape) { t.Generation = 0 }), slotUnreadable},
		"no chip":              {change(func(t *tape.Tape) { t.Cartridge = "" }), slotUnreadable},
		"cannot be read":       {change(func(t *tape.Tape) { t.Content = tape.ContentUnknown }), slotUnreadable},
		"volume":               {change(func(t *tape.Tape) { t.Content = tape.ContentVolume }), slotUsed},
		"other data":           {change(func(t *tape.Tape) { t.Content = tape.ContentOther }), slotUsed},
		"only its label":       {change(func(t *tape.Tape) { t.Content, t.LabelUUID = tape.ContentUnknown, "uuid" }), slotUsed},
		"of the library":       {numbered, slotUsed},
		"volume without chip":  {change(func(t *tape.Tape) { t.Content, t.Cartridge = tape.ContentVolume, "" }), slotUsed},
		"blank and wrong kind": {change(func(t *tape.Tape) { t.Generation, t.WriteProtected = 6, true }), slotRefused},
	} {
		if got := inspect(tt.drive); got != tt.want {
			t.Errorf("%s: %d, want %d", name, got, tt.want)
		}
		// Only a blank tape is announced as one that the test would use.
		if text := beforeTest(tt.drive); strings.Contains(text, "would use the blank tape") != (tt.want == slotBlank || tt.want == slotCalibrating) {
			t.Errorf("%s: the test says %q", name, text)
		}
	}
}

func TestRefusedDrives(t *testing.T) {
	var refused []drives.Refused
	for _, info := range []tape.DriveInfo{{Serial: "HU4", Vendor: "HP", Model: "Ultrium 1840", Generation: 4}, {Vendor: "HP", Model: "DAT 160"}} {
		refused = append(refused, drives.Refused{DriveInfo: info, Why: tape.Refusal(info, nil)})
	}
	if got := newDriveSummary(nil, 2, settings.ComputerStates{}); got != copy.SetupDriveRefused {
		t.Errorf("the page begins with %q", got)
	}
	html := check(t, "drive-checks-refused", DriveChecks(newDriveChecks(nil, refused, "2.4.9.0", config.AnyDrive, settings.ComputerStates{})))
	for _, want := range []string{"HP Ultrium 1840 · LTO-4", "This is an LTO-4 drive. tapeshelf keeps everything in LTFS, which needs LTO-5 or newer.", "HP DAT 160", "no LTO drive"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

// TestDriveTestWhileCalibrating is the test of an LTO-9 drive with a new tape.
func TestDriveTestWhileCalibrating(t *testing.T) {
	waiting := testJob(job.Waiting, 0, job.StepRunning, "Insert a blank LTO-9 tape.")
	waiting.Wait = &job.Wait{Reason: job.ReasonBlankTape, Generation: 9}
	d := drive(func(d *drives.Drive) { d.State, d.Generation, d.Calibrating = drives.StateBusy, 9, *at(-30) })
	vm := newTest(app.TestedDrive{Drive: d, Test: waiting}, "HP", now)
	if vm.State != "Calibrating a new tape" || vm.Problem != "" || !strings.Contains(vm.Text[0], "since Dec 18, 20:30") {
		t.Errorf("%+v", vm)
	}
}

func TestNameDrives(t *testing.T) {
	a, b, c := drive(nil), drive(func(d *drives.Drive) { d.Serial = "HU2" }), drive(func(d *drives.Drive) { d.Serial, d.Model = "X", "Ultrium 5" })
	if got := nameDrives([]drives.Drive{a, b, c}); !slices.Equal(got, []string{"HP Ultrium 3000 HU1", "HP Ultrium 3000 HU2", "HP Ultrium 5"}) {
		t.Errorf("%q", got)
	}
}

// tester is an application whose drive can be tested.
type tester struct {
	*fixture.App
	err    error
	tested []string
}

func (a *tester) TestDrive(_ context.Context, serial string) (*job.Job, error) {
	a.tested = append(a.tested, serial)
	return nil, a.err
}

func TestStartOfATest(t *testing.T) {
	a := &tester{App: fixture.Open(fixture.FreshInstall)}
	rd, live := newLive(a.App)
	h := NewDrive(rd, live, a, func() time.Time { return fixture.Now })
	start := func(w *fault.Error) (int, string) {
		a.err = nil
		if w != nil {
			a.err = w
		}
		rec := askWith(h.Test, "POST", "/drives/HU1/test", "id", "HU1")
		return rec.Code, rec.Body.String()
	}
	if code, body := start(nil); code != 200 || !strings.HasPrefix(body, `<section id="`+driveTestsID+`"`) {
		t.Errorf("%d %s", code, body)
	}
	if code, body := start(fault.New(fault.DriveBusy, "Job 57 is using the drive.")); code != 409 || !strings.Contains(body, "Job 57 is using the drive.") {
		t.Errorf("%d %s", code, body)
	}
	if !slices.Equal(a.tested, []string{"HU1", "HU1"}) {
		t.Errorf("tested %q", a.tested)
	}
}

// Nothing on the pages of the setup offers to erase a tape.
func TestNothingErases(t *testing.T) {
	a := fixture.Open(fixture.FreshInstall)
	rd, live := newLive(a)
	first := func() string {
		html := ""
		for _, d := range []drives.Drive{with(tape.Tape{Cartridge: "C", Generation: 5, Content: tape.ContentVolume}), with(tape.Tape{Cartridge: "C", Generation: 5, Content: tape.ContentOther})} {
			vm := newFirstTape(app.FirstTape{Drives: []drives.Drive{d}, Next: nextTape(t)}, settings.ComputerStates{}, now)
			html += check(t, "first-tape-used-"+d.Loaded.Cartridge.Content.String(), FirstTape(vm)) + check(t, "first-tape-start-disabled", FirstStart(vm))
			vm = newFirstTape(app.FirstTape{Drives: []drives.Drive{d}, Asks: []string{d.Serial}, Next: nextTape(t)}, settings.ComputerStates{}, now)
			html += check(t, "first-tape-decide-"+d.Loaded.Cartridge.Content.String(), FirstTape(vm)) + check(t, "first-tape-start-undecided", FirstStart(vm))
		}
		return html
	}()
	for _, html := range []string{ask(NewDrive(rd, live, a, func() time.Time { return fixture.Now }).Page, "GET", "/setup").Body.String(), first} {
		for _, b := range buttons(html) {
			if strings.Contains(strings.ToLower(b), "erase") || strings.Contains(strings.ToLower(b), "format") {
				t.Errorf("there is the button %s", b)
			}
		}
	}
	if strings.Contains(first, "<a") && strings.Contains(first, "Start writing") && strings.Contains(first, `href="/"`) {
		t.Error("a tape with data can be started")
	}
}
