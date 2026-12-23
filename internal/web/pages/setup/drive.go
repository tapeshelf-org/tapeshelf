package setup

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// DriveApp is what the step Drive needs.
type DriveApp interface {
	DriveTests(ctx context.Context) ([]app.TestedDrive, error)
	RefusedDrives() []drives.Refused
	TestDrive(ctx context.Context, serial string) (*job.Job, error)
	Versions() app.Versions
	DriveDevice() string
	DriveAgents() remote.HubState
}

var _ DriveApp = (*app.App)(nil)

// The fragments of the step Drive. The names are also the ids of their elements.
const (
	driveSummaryID = "setup-drive-summary"
	driveChecksID  = "setup-drive-checks"
	driveTestsID   = "setup-drive-tests"
	driveCanID     = "setup-drive-can"
)

// DriveHandler has the first step.
type DriveHandler struct {
	render render.Renderer
	live   *sse.Live
	app    DriveApp
	now    func() time.Time
}

// NewDrive registers the fragments of the step Drive.
func NewDrive(rd render.Renderer, live *sse.Live, a DriveApp, now func() time.Time) *DriveHandler {
	h := &DriveHandler{render: rd, live: live, app: a, now: now}
	live.Add(driveSummaryID, access.Read, h.summary, events.DriveUpdated{})
	live.Add(driveChecksID, access.Read, h.checks, events.DriveUpdated{})
	live.Add(driveCanID, access.Read, h.can, events.DriveUpdated{})
	live.Add(driveTestsID, access.Read, h.tests, events.DriveUpdated{}, events.JobUpdated{}, events.JobProgress{})
	return h
}

func (h *DriveHandler) Page(w http.ResponseWriter, r *http.Request) {
	p := h.live.Page(r)
	vm := DrivePageVM{
		Summary: p.Fragment(driveSummaryID), Checks: p.Fragment(driveChecksID), Tests: p.Fragment(driveTestsID), Can: p.Fragment(driveCanID),
	}
	vm.Shell = shell(p, copy.Setup, layout.StepDrive)
	h.render.OK(w, r, DrivePage(vm))
}

// Test starts the test of a drive. The job asks for a blank tape if none is in it.
func (h *DriveHandler) Test(w http.ResponseWriter, r *http.Request) {
	_, err := h.app.TestDrive(r.Context(), r.PathValue("id"))
	h.live.Answer(w, r, driveTestsID, err)
}

func (h *DriveHandler) summary(ctx context.Context) (templ.Component, error) {
	list, err := h.app.DriveTests(ctx)
	if err != nil {
		return nil, err
	}
	return DriveSummary(newDriveSummary(list, len(h.app.RefusedDrives()), h.computers(list))), nil
}

func (h *DriveHandler) checks(ctx context.Context) (templ.Component, error) {
	list, err := h.app.DriveTests(ctx)
	if err != nil {
		return nil, err
	}
	return DriveChecks(newDriveChecks(list, h.app.RefusedDrives(), h.app.Versions().LTFS, h.app.DriveDevice(), h.computers(list))), nil
}

func (h *DriveHandler) computers(list []app.TestedDrive) settings.ComputerStates {
	return settings.StatesOf(h.app.DriveAgents(), drivesOf(list), h.now())
}

func (h *DriveHandler) can(ctx context.Context) (templ.Component, error) {
	list, err := h.app.DriveTests(ctx)
	if err != nil {
		return nil, err
	}
	return DriveCan(newDriveCan(list)), nil
}

func (h *DriveHandler) tests(ctx context.Context) (templ.Component, error) {
	list, err := h.app.DriveTests(ctx)
	if err != nil {
		return nil, err
	}
	return DriveTests(newDriveTests(list, h.now())), nil
}

// DrivePageVM has the fragments, which load themselves.
type DrivePageVM struct {
	Shell                       layout.SetupVM
	Summary, Checks, Tests, Can templ.Component
}

// DriveChecksVM is what tapeshelf has found out by itself.
type DriveChecksVM struct {
	Help   *DriveHelpVM // nil if a drive is connected
	Checks []CheckVM
}

// DriveHelpVM says what to do without a drive.
type DriveHelpVM struct {
	Title string
	// There means that another computer is connected and has no drive. The help is about that one then.
	There bool
	Here  string // why tapeshelf finds no drive in its own computer
	Open  bool   // the steps for this computer are open, because somebody has begun with them
}

// CheckVM is one thing that tapeshelf has looked at. Tone is what the mark in front of it
// stands for; Title or Text says the same in words.
type CheckVM struct {
	ID    string
	Tone  ui.Tone
	Title string
	Text  string
	Code  string // a device, after Text
	More  string // after Code
	Link  ui.Link
	Do    []ui.Action // one at most
}

// DriveCanVM has a part for each model.
type DriveCanVM struct{ Drives []CanVM }

type CanVM struct {
	Title, Writes, Reads, Speed, Buy string
	Needs                            string // how fast data has to come
}

// DriveTestsVM has the test of each drive.
type DriveTestsVM struct {
	Status string // read out when a state changes
	Tests  []TestVM
}

type TestVM struct {
	ID, Title, Caption string
	State              string // in a pill; empty if there was no test
	Tone               ui.Tone
	Box                ui.BoxKind
	Text               []string
	Problem            string // why a test has failed, or what a running one needs
	Steps              []ui.StepProps
	Bar                *BarVM
	Actions            []ui.Action
	Blocked            string  // why there is no button, or ""
	More               ui.Link // to the page Jobs, while the test runs, or to the question about the tape
}

// BarVM is below the step that is under way.
type BarVM struct {
	Pct   int
	Text  string
	Label string
}

func connected(list []app.TestedDrive) []app.TestedDrive {
	return slices.DeleteFunc(slices.Clone(list), func(d app.TestedDrive) bool { return d.State == drives.StateGone })
}

// refused is how many drives are connected that cannot be used, and there are the other computers.
func newDriveSummary(list []app.TestedDrive, refused int, there settings.ComputerStates) string {
	switch n := len(connected(list)); n {
	case 0:
		if refused > 0 {
			return copy.SetupDriveRefused
		}
		var names []string
		for _, c := range there.All {
			if c.Agent != nil && !c.Agent.Connecting {
				names = append(names, c.Name)
			}
		}
		if len(names) > 0 {
			return copy.SetupDriveThere(copy.ElsewhereJoin(names), len(names) > 1)
		}
		return copy.SetupDriveSearching
	case 1:
		return copy.SetupDriveOne
	default:
		return copy.SetupDriveSeveral(format.Count(n))
	}
}

func modelOf(d drives.Drive) string { return strings.TrimSpace(d.Vendor + " " + d.Model) }

// nameDrives returns a name for each drive, with the serial number if two are the same
// model.
func nameDrives(list []drives.Drive) []string {
	names := make([]string, len(list))
	for i, d := range list {
		names[i] = modelOf(d)
		if slices.ContainsFunc(list, func(o drives.Drive) bool { return o.Serial != d.Serial && modelOf(o) == names[i] }) {
			names[i] += " " + d.Serial
		}
	}
	return names
}

func drivesOf(list []app.TestedDrive) []drives.Drive {
	all := make([]drives.Drive, len(list))
	for i, d := range list {
		all[i] = d.Drive
	}
	return all
}

// newDriveChecks begins with the drives, and ends with what is only advice.
// device is app.App.DriveDevice, and there are the other computers.
func newDriveChecks(list []app.TestedDrive, refused []drives.Refused, ltfs, device string, there settings.ComputerStates) DriveChecksVM {
	var vm DriveChecksVM
	// A drive that another computer offers and that cannot be used yet is in the row of the computer,
	// and one whose computer is away has a row that says so.
	away := slices.ContainsFunc(list, func(d app.TestedDrive) bool { return there.IsAway(d.Computer) })
	if len(connected(list))+len(refused) == 0 && !there.Offered() && !away {
		vm.Help = newDriveHelp(device, there)
	}
	vm.Checks = newRefusedChecks(refused)
	names := nameDrives(drivesOf(list))
	for i, d := range list {
		if d.Forgotten() {
			continue
		}
		c := newDriveCheck(d.Drive, names[i])
		if d.State == drives.StateGone && there.IsAway(d.Computer) {
			c.Text = copy.SetupDriveGoneWith(d.Computer)
		}
		if d.State == drives.StateNew {
			use := ui.Action{
				Label: copy.SettingsDriveInstead, Of: names[i], URL: routes.DriveAdopt(d.Serial), Name: "mode", Value: string(app.AdoptReplace),
				Target: "#" + driveChecksID, Kind: ui.BtnPrimary,
			}
			c.Link, c.Text = ui.Link{}, copy.SetupDriveSecond
			if !slices.ContainsFunc(drivesOf(list), drives.Drive.Chosen) {
				c.Text, use.Label = copy.SetupDriveChoose, copy.SettingsDriveUse
			}
			c.Do = []ui.Action{use}
		}
		vm.Checks = append(vm.Checks, c)
	}
	vm.Checks = append(vm.Checks, newComputerChecks(there)...)
	program := CheckVM{ID: driveChecksID + "-ltfs", Tone: ui.Ok, Title: copy.SetupDriveLTFS, Text: copy.SetupDriveLTFSVersion(ltfs) + " " + copy.SetupDriveLTFSOpen}
	if ltfs == "" {
		program.Tone, program.Title, program.Text = ui.Warn, copy.SetupDriveNoLTFS, copy.SetupDriveNoLTFSNote
		here := slices.ContainsFunc(connected(list), func(d app.TestedDrive) bool { return d.Computer == "" })
		i := slices.IndexFunc(there.All, func(c settings.ComputerState) bool { return c.Agent != nil && c.Agent.Computer.LTFS != "" })
		if i >= 0 && !here {
			c := there.All[i]
			program.Tone, program.Title = ui.Ok, copy.SetupDriveLTFSOn(c.Name)
			program.Text = copy.SetupDriveLTFSVersion(c.Agent.Computer.LTFS) + " " + copy.SetupDriveLTFSOpen + " " + copy.SetupDriveLTFSOnly
		}
	}
	vm.Checks = append(vm.Checks, program)
	for i, d := range list {
		if d.State == drives.StateGone {
			continue
		}
		c := newHealth(d.Drive)
		if len(list) > 1 {
			c.Title = copy.SetupDriveAbout(names[i], c.Title)
		}
		vm.Checks = append(vm.Checks, c)
	}
	vm.Checks = append(vm.Checks, CheckVM{ID: driveChecksID + "-cleaning", Tone: ui.Info, Title: copy.SetupDriveCleaning, Text: copy.SetupDriveCleaningNote})
	return vm
}

func newDriveHelp(device string, there settings.ComputerStates) *DriveHelpVM {
	help := &DriveHelpVM{Title: copy.SetupDriveNone, Here: copy.SetupDriveNoneNow, Open: device != ""}
	switch device {
	case config.AnyDrive:
	case "":
		help.Here = copy.SetupDriveNotSet
	default:
		help.Here = copy.SetupDriveNotAt(device)
	}
	if names := there.WithoutDrive(); len(names) > 0 {
		help.There, help.Open = true, false
		help.Title = copy.SetupDriveNoneThere(copy.ElsewhereJoin(names), len(names) > 1)
	}
	return help
}

// newComputerChecks has a row for each other computer with a drive agent, and one for the last that was
// refused.
func newComputerChecks(there settings.ComputerStates) (checks []CheckVM) {
	more := ui.Link{Label: copy.SetupComputerSettings, Href: routes.SettingsDrives()}
	for i, c := range there.All {
		row := CheckVM{ID: driveChecksID + "-computer-" + strconv.Itoa(i+1), Link: more}
		switch {
		case c.Off:
			row.Tone, row.Title, row.Text = ui.Info, copy.SetupComputerOff(c.Name), c.Away
		case c.Agent == nil:
			row.Tone, row.Title, row.Text = ui.Bad, copy.SetupComputerAway(c.Name), c.Away
		case c.Agent.Connecting:
			row.Tone, row.Title, row.Text = ui.Info, copy.SetupComputerConnecting(c.Name), copy.ElsewhereSaysDrives
		default:
			row.Tone, row.Title = ui.Ok, copy.SetupComputerOn(c.Name)
			row.Text = sayDrives(c.Agent.Drives)
			if c.Agent.Computer.LTFS == "" && !slices.ContainsFunc(c.Agent.Drives, func(o remote.OfferState) bool { return o.Info.Simulated }) {
				row.Tone, row.Text = ui.Warn, row.Text+" "+copy.SetupComputerNoLTFS
			}
		}
		row.Text += " "
		checks = append(checks, row)
	}
	if r := there.Refused; r != nil {
		checks = append(checks, CheckVM{ID: driveChecksID + "-computer-refused", Tone: ui.Warn, Title: copy.ElsewhereRefused, Text: r.At + " " + r.Reason + " ", Link: more})
	}
	return checks
}

// sayDrives names the drives of a computer that is connected, and why the jobs do not get one.
func sayDrives(all []remote.OfferState) string {
	if len(all) == 0 {
		return copy.ElsewhereNoDrive
	}
	var names, left []string
	for _, o := range all {
		name := copy.SetupDriveName(strings.TrimSpace(o.Info.Vendor+" "+o.Info.Model), format.Generation(o.Info.Generation))
		names = append(names, name)
		if o.Left != "" {
			left = append(left, o.Left)
		}
	}
	return strings.Join(append([]string{copy.SetupComputerDrives(names)}, left...), " ")
}

// newRefusedChecks is about the drives that tapeshelf cannot use.
func newRefusedChecks(list []drives.Refused) (checks []CheckVM) {
	for i, d := range list {
		title := strings.TrimSpace(d.Vendor + " " + d.Model)
		if d.Generation > 0 {
			title = copy.SetupDriveName(title, format.Generation(d.Generation))
		}
		checks = append(checks, CheckVM{ID: driveChecksID + "-refused-" + strconv.Itoa(i+1), Tone: ui.Bad, Title: title, Text: d.Why})
	}
	return checks
}

// newDriveCheck says whether the drive can be used for what comes next.
func newDriveCheck(d drives.Drive, name string) CheckVM {
	c := CheckVM{ID: driveChecksID + "-" + d.Serial, Tone: ui.Warn, Title: copy.SetupDriveName(name, format.Generation(d.Generation))}
	roles := ui.Link{Label: copy.SetupDriveRoles, Href: routes.SettingsDrives()}
	switch {
	case d.State == drives.StateGone:
		c.Tone, c.Text = ui.Bad, copy.SetupDriveGone
		return c
	case d.State == drives.StateNew:
		c.Text, c.Link = copy.SetupDriveNew, roles
		return c
	case d.Role == drives.RoleReadOnly:
		c.Text, c.Link = copy.SetupDriveReadOnly, roles
		return c
	}
	c.Tone, c.Text, c.Code = ui.Ok, copy.SetupDriveOn, d.Device
	c.More = " · " + copy.SetupDriveSerial + " " + d.Serial
	if d.Firmware != "" {
		c.More += " · " + copy.SetupDriveFirmware + " " + d.Firmware
	}
	return c
}

// manyHours is a little more than two years of work without a break. Below it, a used
// drive is not remarkable.
const manyHours = 20_000

func newHealth(d drives.Drive) CheckVM {
	c := CheckVM{ID: driveChecksID + "-" + d.Serial + "-health", Tone: ui.Ok, Title: copy.SetupDriveHealthy}
	var reports []string
	problem, expired, dirty := false, false, d.State == drives.StateNeedsCleaning
	for _, a := range d.Alerts {
		switch a {
		case tape.AlertCleanNow, tape.AlertCleanPeriodic:
			dirty = true
			continue
		case tape.AlertCleaningExpired:
			expired = true // the cartridge, not the drive
			continue
		}
		problem = true
		reports = append(reports, copy.SettingsDriveAlert(int(a), scsi.TapeAlert(a).String()))
	}
	if d.PowerOnHours != nil {
		c.Text = copy.SetupDriveHours(format.CountOf(*d.PowerOnHours, "hour", "hours")) + " "
		if *d.PowerOnHours < manyHours {
			c.Text += copy.SetupDriveUsed + " "
		}
	}
	switch {
	case d.Cleaning:
		c.Tone, c.Title, c.Text = ui.Info, copy.SetupDriveCleans, copy.SetupDriveWait
	case problem:
		c.Tone, c.Title = ui.Bad, copy.SetupDriveProblem
		c.Text = copy.SetupDriveReports + " " + strings.Join(reports, ", ") + ". "
		if dirty {
			c.Text += copy.SetupDriveDirty + ". " + copy.SetupDriveClean + " "
		}
		c.Text += copy.SetupDriveTestFirst
	case expired:
		c.Tone, c.Title, c.Text = ui.Warn, copy.SetupDriveDirty, copy.SettingsDriveExpired
	case dirty:
		c.Tone, c.Title, c.Text = ui.Warn, copy.SetupDriveDirty, copy.SetupDriveClean
	case d.AlertsKnown:
		c.Text += copy.SetupDriveNoWarning
	case d.PowerOnHours == nil && d.Loads == nil:
		c.Tone, c.Title, c.Text = ui.Info, copy.SetupDriveUnknown, copy.SetupDriveAsks
	default:
		c.Tone, c.Title = ui.Info, copy.SetupDriveNoHealth
		c.Text += copy.SetupDriveTestTells
	}
	return c
}

// gigabit is what a network of one gigabit per second gives at best, in bytes per second.
const gigabit = 110e6

// newDriveCan has every generation once. Without a drive there is nothing in it.
func newDriveCan(list []app.TestedDrive) DriveCanVM {
	var vm DriveCanVM
	var seen []tape.Generation
	here := connected(list)
	for _, d := range here {
		if !slices.Contains(seen, d.Generation) {
			seen = append(seen, d.Generation)
		}
	}
	for _, g := range seen {
		c := CanVM{Title: copy.SetupDriveCan, Writes: copy.SetupDriveNoTapes, Reads: copy.SetupDriveNoTapes}
		if len(seen) > 1 {
			c.Title = copy.SetupDriveCanOf(format.Generation(g))
		}
		var writes, reads []string
		for _, of := range slices.Backward(tape.Generations) {
			capacity, _ := of.Native()
			if g.Writes(of) {
				writes = append(writes, copy.SetupDriveTapesEach(format.Generation(of), format.Bytes(capacity)))
			}
			if g.Reads(of) {
				reads = append(reads, format.Generation(of))
			}
		}
		if len(writes) > 0 {
			c.Writes = strings.Join(writes, ", ")
		}
		if len(reads) > 0 {
			c.Reads = strings.Join(reads, ", ")
		}
		if capacity, speed := g.Native(); speed > 0 {
			c.Speed = copy.SetupDriveUpTo(format.Rate(speed), format.About(atSpeed(capacity, speed)))
			slowest := g.Slowest()
			c.Needs = copy.SetupDriveNeedsSpeed(format.Generation(g), format.Rate(slowest), format.Rate(gigabit), slowest <= gigabit)
			c.Buy = copy.SetupDriveBuy(format.Generation(g), format.Boxed(capacity), format.Boxed(promised(g, capacity)))
		}
		vm.Drives = append(vm.Drives, c)
	}
	return vm
}

// promised is the capacity that is printed on the box of a tape. It assumes that data
// shrinks to a half, and from LTO-6 on to two fifths.
func promised(g tape.Generation, capacity int64) int64 {
	if g >= 6 {
		return capacity * 5 / 2
	}
	return capacity * 2
}

// atSpeed returns how long an amount takes.
func atSpeed(bytes, perSecond int64) time.Duration {
	if perSecond <= 0 {
		return 0
	}
	return time.Duration(float64(bytes) / float64(perSecond) * float64(time.Second))
}

func newDriveTests(list []app.TestedDrive, now time.Time) DriveTestsVM {
	var vm DriveTestsVM
	var status []string
	names := nameDrives(drivesOf(list))
	for i, d := range list {
		if d.State == drives.StateGone && (d.Test == nil || d.Test.State.Finished()) {
			continue // nothing can be done, and the card above says why
		}
		if d.State == drives.StateNew {
			continue // the same
		}
		t := newTest(d, names[i], now)
		if len(list) > 1 {
			t.Caption = names[i]
		}
		if t.State != "" {
			status = append(status, copy.SetupTestStatus(names[i], t.State))
		}
		vm.Tests = append(vm.Tests, t)
	}
	vm.Status = strings.Join(status, " ")
	return vm
}

func newTest(d app.TestedDrive, name string, now time.Time) TestVM {
	t := TestVM{ID: driveTestsID + "-" + d.Serial, Title: copy.SetupTest, Box: ui.BoxDashed}
	run := ui.Action{Label: copy.SetupTestRun, Of: name, URL: routes.DriveTest(d.Serial), Target: "#" + driveTestsID, Size: ui.Size44}
	j := d.Test
	if j != nil && !j.State.Finished() {
		underWay(&t, *j)
		if note := jobs.Calibrates(d.Drive, now); note != "" {
			t.Box, t.State, t.Tone, t.Problem = ui.BoxInfo, copy.DriveCalibrating, ui.Info, ""
			t.Text = append([]string{note}, t.Text...)
		}
		return t
	}

	if j != nil {
		ended(&t, *j, now)
		run.Label, run.Size = copy.SetupTestAgain, 0
	}
	t.Blocked = whyNoTest(d.Drive)
	if t.Blocked == "" {
		t.Actions = []ui.Action{run}
		t.Text = append(t.Text, beforeTest(d.Drive))
	}
	if j == nil {
		t.Text = append(t.Text, copy.SetupTestHow)
	}
	t.Text = append(t.Text, copy.SetupTestOnly)
	return t
}

// whyNoTest says why a drive cannot be tested now. It follows the rules of the package
// selftest, so that nobody presses a button only to be refused.
func whyNoTest(d drives.Drive) string {
	switch {
	case d.State == drives.StateGone:
		return copy.SetupTestGone
	case d.Role == "":
		return copy.SetupTestNew
	case d.Role == drives.RoleReadOnly:
		return copy.SetupTestReadOnly
	case d.Job != 0:
		return copy.SetupTestJob(strconv.FormatInt(d.Job, 10))
	}
	return ""
}

// beforeTest says what the test would do with the tape that is in the drive now.
func beforeTest(d drives.Drive) string {
	switch inspect(d) {
	case slotEmpty, slotMoving:
		return copy.SetupTestInsert
	case slotBlank, slotCalibrating: // only a new tape needs that
		return copy.SetupTestBlank
	}
	return copy.SetupTestWrong
}

// underWay is a test that waits or runs.
func underWay(t *TestVM, j job.Job) {
	number := strconv.FormatInt(j.ID, 10)
	t.Title, t.Box, t.More = copy.SetupTestDone, ui.BoxInfo, ui.Link{Label: copy.SetupTestSee, Href: routes.Jobs()}
	switch j.State {
	case job.Queued, job.Scheduled:
		t.State, t.Tone, t.Text = copy.SetupTestQueued, ui.Info, []string{copy.SetupTestNext}
	default:
		t.State, t.Tone = jobs.StateOf(j)
	}
	current := jobs.CurrentStep(j)
	if j.State == job.Waiting || j.State == job.Stopped {
		t.Box, t.Problem = ui.BoxWarn, current.Detail
		if t.Problem == "" {
			t.Problem = copy.SetupTestSeeJob(number)
		}
		if j.Problem != nil {
			t.More = ui.Link{Label: copy.ProblemLookAtTape, Href: routes.JobInsertTape(j.ID)}
		}
	}
	t.Text = append(t.Text, copy.SetupTestOnly)
	for _, s := range j.Steps {
		step := ui.StepProps{Title: testStep(s.Name), State: ui.StepTodo}
		switch s.State {
		case job.StepRunning:
			step.State = ui.StepCurrent
		case job.StepDone:
			step.State = ui.StepDone
			if s.Rate > 0 {
				step.Aside = format.Rate(s.Rate)
			}
		}
		t.Steps = append(t.Steps, step)
	}
	if p := j.Progress; p != nil && p.Total.Bytes > 0 && j.State == job.Running && current.Name != "" {
		t.Bar = &BarVM{
			Pct: format.Percent(p.Done.Bytes, p.Total.Bytes), Text: format.BytesOf(p.Done.Bytes, p.Total.Bytes),
			Label: copy.SetupTestBar(testStep(current.Name)),
		}
		if p.Rate > 0 {
			t.Bar.Text += " · " + format.Rate(p.Rate)
		}
	}
	// The question is only about a tape that the test has begun to use.
	cancel := ui.Action{Label: copy.SetupTestCancel, URL: routes.JobCancel(j.ID), Target: "#" + driveTestsID, Busy: j.Cancelling}
	if slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepFormat && s.State == job.StepDone }) || j.State == job.Running {
		cancel.Confirm = copy.SetupTestCancelAsk
	}
	t.Actions = []ui.Action{cancel}
}

// ended is the result of the last test.
func ended(t *TestVM, j job.Job, now time.Time) {
	t.Title = copy.SetupTestDone
	if j.FinishedAt != nil {
		t.Text = append(t.Text, copy.SetupTestAt(format.DateTime(*j.FinishedAt, now)))
	}
	switch j.State {
	case job.Done:
		t.State, t.Tone, t.Box = copy.SetupTestPassed, ui.Ok, ui.BoxOk
		var write, read string
		for _, s := range j.Steps {
			switch {
			case s.Rate == 0:
			case s.Name == job.StepWrite:
				write = format.Rate(s.Rate)
			case s.Name == job.StepVerify:
				read = format.Rate(s.Rate)
			}
		}
		if rates := copy.SetupTestRates(write, read); rates != "" {
			t.Text = append(t.Text, rates)
		}
		t.Text = append(t.Text, copy.SetupTestSame)
	case job.Cancelled:
		t.State, t.Tone, t.Box = copy.SetupTestCancelled, ui.Muted, ui.BoxPanel
		t.Text = append(t.Text, copy.SetupTestNotRun)
		if formatted(j) {
			t.Text = append(t.Text, copy.SetupTestLeftovers)
		}
	default: // job.Failed
		t.State, t.Tone, t.Box = copy.SetupTestFailed, ui.Bad, ui.BoxBad
		t.Problem = copy.SetupTestBroken
		for _, s := range j.Steps {
			if s.State == job.StepFailed && s.Detail != "" {
				t.Problem = s.Detail // it says what to do with the tape
			}
		}
	}
}

// formatted reports whether a test has begun to use a tape.
func formatted(j job.Job) bool {
	return len(j.Steps) > 0 && j.Steps[0].StartedAt != nil
}

func testStep(name string) string {
	switch name {
	case job.StepFormat:
		return copy.JobFormat
	case job.StepWrite:
		return copy.SetupTestWrite
	case job.StepVerify:
		return copy.SetupTestRead
	case job.StepFinalize:
		return copy.SetupTestErase
	}
	return name
}
