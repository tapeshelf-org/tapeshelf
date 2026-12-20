package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/jobs"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

type DrivesPageVM struct {
	Frame         FrameVM
	Drives, Tapes templ.Component
	Eject         templ.Component
	Writing       templ.Component
	Device        string // of the drive that the page shows first, as an example
	Finds         bool   // every drive is found already
}

// EjectVM is the form for tapes that come out by themselves. It is one setting with two fields.
type EjectVM struct {
	SaveURL, Version, Saved string

	On    TickVM
	After FieldVM
}

func newEject(s config.Settings, e entry) EjectVM {
	after := s.Drives.EjectAfterMinutes
	vm := EjectVM{
		SaveURL: routes.SettingsChange(), Version: versionOf(s, ejectPlaces), Saved: e.saved,
		On: newTick(fieldEject, copy.SettingsEjectTick, config.Setting[bool]{Value: after.Value != 0, Source: after.Source, EnvVar: after.EnvVar}, e),
	}
	if after.Value == 0 {
		after.Value = config.EjectAfterUsual
	}
	vm.After = newNumber(ejectID, fieldEjectAfter, copy.SettingsEjectAfter, after, e)
	return vm
}

// DriveListVM has a card for each drive. How says what to do if there is none.
type DriveListVM struct {
	Cards   []DriveCardVM
	Refused []RefusedVM
	How     string
}

// RefusedVM is a drive that tapeshelf cannot use, with the reason.
type RefusedVM struct{ ID, Generation, Name, Why string }

func newRefused(list []drives.Refused) (all []RefusedVM) {
	for i, d := range list {
		one := RefusedVM{ID: drivesID + "-refused-" + strconv.Itoa(i+1), Generation: "–", Name: strings.TrimSpace(d.Vendor + " " + d.Model), Why: d.Why}
		if d.Generation > 0 {
			one.Generation = format.Generation(d.Generation)
		}
		all = append(all, one)
	}
	return all
}

type DriveCardVM struct {
	ID, Generation, Name, Serial string
	State                        string
	Tone                         ui.Tone
	Note                         string // what is going on, if that needs an explanation
	Leaves                       jobs.LeavesVM
	Facts                        []FactVM
	Gone                         bool
	Chosen                       bool
	New                          bool
	Switch                       *SwitchVM   // for a drive that can take the place of another one
	Decide                       []ui.Action // about a new drive, if several can work
	ChangesURL                   string
	Role                         *RoleVM  // nil if there is nothing to say about it
	Limits                       []string // what cannot be done with the tape in the drive
	Check                        *CheckVM
	Clean, Expired               bool
}

// SwitchVM says what changes if a drive gets the jobs.
type SwitchVM struct {
	Text    []string
	Use     ui.Action
	Blocked string // why it cannot be now, or ""
}

type FactVM struct {
	Label, Value string
	Code         bool
	Bad          bool
}

// RoleVM is the form for the role of a drive.
type RoleVM struct {
	ID, URL, Target, Version string
	Current                  string // in words, for somebody who may not change it
	Options                  []OptionVM
}

type OptionVM struct {
	Value, Label string
	Selected     bool
}

// CheckVM is how far a drive has read the tapes of the other ones.
type CheckVM struct {
	Reads    string
	Pct      int
	BarLabel string
	Tapes    []CheckedVM // the last ones
	Before   string      // how many there were before them, or ""
	Next     string
	Done     bool
	All      bool   // the drive can read every tape that it should
	Bad      string // what to do about the tapes that the drive cannot read, or ""
}

type CheckedVM struct {
	Text string
	OK   bool
}

// TapeTableVM says which tapes each drive can use.
type TapeTableVM struct {
	Caption string
	Drives  []string
	Rows    []TapeRowVM
	Limit   string // about generations to come, or ""
}

type TapeRowVM struct {
	Label string
	Yours bool
	Uses  []UseVM // for each of Drives
}

type UseVM struct {
	Text          string
	Writes, Reads bool
}

// newSummary is the line below the title.
// refused is how many more drives cannot be used, and many whether more than one can work.
func newSummary(list []drives.Drive, refused int, many bool) string {
	here := slices.DeleteFunc(slices.Clone(list), func(d drives.Drive) bool { return d.State == drives.StateGone })
	var text []string
	if refused > 0 {
		text = append(text, copy.SettingsDrivesRefused(format.CountOf(refused, "drive", "drives")))
	}
	if len(here) == 0 {
		return cmp.Or(strings.Join(text, ""), copy.SettingsDrivesNone)
	}
	text = slices.Insert(text, 0, format.CountOf(len(here), "drive", "drives"))
	ready := slices.DeleteFunc(slices.Clone(here), func(d drives.Drive) bool { return d.State == drives.StateNew })
	switch {
	case !many && len(ready) == 0 && len(here) == 1:
		text = append(text, copy.SettingsDrivesUnused)
	case !many && len(ready) == 0:
		text = append(text, copy.SettingsDrivesChoose)
	case !many && len(here) > 1 && len(ready) == 1:
		text = append(text, copy.SettingsDrivesOneUsed)
	case !many:
	case len(ready) < len(here):
		text = append(text, copy.SettingsDrivesNewOne)
	case copiesDirectly(ready):
		text = append(text, copy.SettingsDrivesDirect)
	default:
		text = append(text, copy.SettingsDrivesStaging)
	}
	return strings.Join(text, " · ")
}

// copiesDirectly reports whether one drive can write a tape while another one reads a
// tape of the same generation.
func copiesDirectly(list []drives.Drive) bool {
	for i, from := range list {
		for j, to := range list {
			if i != j && to.Role != drives.RoleReadOnly && from.Generation.Reads(to.Generation) {
				return true
			}
		}
	}
	return false
}

// howToConnect is for a page without drives. device is app.App.DriveDevice.
func howToConnect(device string) string {
	switch device {
	case "":
		return copy.SettingsDrivesNotSet
	case config.AnyDrive:
		return copy.SettingsDrivesHow
	}
	return copy.SettingsDrivesAt(device)
}

func newDriveList(list []drives.Drive, histories []app.DriveHistory, under []job.Job, tapes int, now time.Time, many bool) DriveListVM {
	var vm DriveListVM
	states := jobs.NewDrives(list, under, now, drivesID).Drives
	for i, d := range list {
		history := app.DriveHistory{Serial: d.Serial}
		if at := slices.IndexFunc(histories, func(h app.DriveHistory) bool { return h.Serial == d.Serial }); at >= 0 {
			history = histories[at]
		}
		c := DriveCardVM{
			ID: drivesID + "-" + d.Serial, Generation: format.Generation(d.Generation), Name: strings.TrimSpace(d.Vendor + " " + d.Model),
			Serial: d.Serial, Facts: newFacts(d, history, tapes, now), Gone: d.State == drives.StateGone, Chosen: d.Chosen(), New: d.State == drives.StateNew,
			Limits: newLimits(d), Check: newCheck(d, history.Check),
			Clean:   d.WantsCleaning() && !d.Cleaning,
			Expired: !d.Cleaning && slices.Contains(d.Alerts, tape.AlertCleaningExpired),
		}
		c.Note, c.Leaves = states[i].Note, states[i].Leaves
		c.State, c.Tone = newState(states[i], d, history.Check, under)
		if c.New && many {
			c.Decide, c.ChangesURL = decisions(d, list), routes.Migration()
		}
		if many || d.Chosen() && d.Role != drives.RoleAll {
			c.Role = new(newRole(d))
		}
		vm.Cards = append(vm.Cards, c)
	}
	return vm
}

// newState is the state of a drive with what it works on: "Writing · T008, job #57".
func newState(shown jobs.DriveVM, d drives.Drive, check *app.DriveCheck, under []job.Job) (string, ui.Tone) {
	i := slices.IndexFunc(under, func(j job.Job) bool { return j.ID == d.Job || j.HoldsDrive && j.Drive == d.Serial })
	switch {
	case d.State == drives.StateGone || d.State == drives.StateNew:
		return shown.State, shown.Tone
	case d.Cleaning && d.Job == 0:
		return shown.State, shown.Tone
	case check != nil && check.Next != "" && shown.Note == "":
		return copy.SettingsDriveChecking + " · " + format.Count(len(check.Checked)) + " of " + format.Count(check.Total), ui.Info
	case i >= 0 && shown.Note == "":
		state, tone := working(under[i])
		return state + " · " + copy.SettingsDriveJob(shown.Code, strconv.FormatInt(under[i].ID, 10)), tone
	case shown.Note != "":
		return shown.State, shown.Tone
	case shown.Job != "":
		return shown.State + " · " + shown.Job, shown.Tone
	case shown.Code != "":
		return shown.State + " · " + shown.Code, shown.Tone
	}
	return shown.State, shown.Tone
}

// working says what a job does with the drive. The words are those of Overview.
func working(j job.Job) (string, ui.Tone) {
	state, tone := jobs.StateOf(j)
	if j.State != job.Running || j.Cancelling {
		return state, tone
	}
	switch jobs.CurrentStep(j).Name {
	case job.StepSummary:
		state = copy.OverviewAsking
	case job.StepPrepare:
		state = copy.OverviewPreparing
	case job.StepFormat:
		state = copy.OverviewFormatting
	case job.StepRead:
		state = copy.OverviewReading
	case job.StepWrite:
		state = copy.OverviewWriting
	case job.StepVerify:
		state = copy.OverviewReadingBack
	case job.StepFinalize:
		state = copy.OverviewFinishing
	case job.StepClean:
		state = copy.OverviewCleaning
	}
	return state, tone
}

func newFacts(d drives.Drive, history app.DriveHistory, tapes int, now time.Time) []FactVM {
	device := FactVM{Label: copy.SettingsDriveDevice, Value: d.Device, Code: true}
	if d.State == drives.StateGone || d.Device == "" {
		device.Value, device.Code = copy.SettingsDriveNoDevice, false
	}
	hours := count(d.PowerOnHours)
	if d.PowerOnHours != nil && float64(*d.PowerOnHours) > now.Sub(d.AddedAt).Hours()+factoryHours {
		hours = copy.SettingsDriveUsed(hours)
	}
	cleaned := copy.SettingsDriveNever
	if !d.CleanedAt.IsZero() {
		cleaned = format.RelDate(d.CleanedAt, now)
	}
	alerts := FactVM{Label: copy.SettingsDriveAlerts, Value: copy.SettingsDriveNoAlert}
	var names []string
	for _, a := range d.Alerts {
		names = append(names, copy.SettingsDriveAlert(int(a), scsi.TapeAlert(a).String()))
		alerts.Bad = alerts.Bad || !aboutCleaning(a) && scsi.TapeAlert(a).Severity() == scsi.Critical
	}
	switch {
	case len(names) > 0:
		alerts.Value = strings.Join(names, ", ")
	case !d.AlertsKnown:
		alerts.Value = copy.SettingsDriveUnknown
	}
	wrote := format.Count(history.TapesWritten)
	if history.TapesWritten > 0 {
		wrote = copy.SettingsDriveOf(wrote, format.Count(tapes))
	}
	facts := []FactVM{
		device,
		{Label: copy.SettingsDriveFirmware, Value: cmp.Or(d.Firmware, copy.SettingsDriveUnknown)},
		{Label: copy.SettingsDriveHours, Value: hours},
		{Label: copy.SettingsDriveLoads, Value: count(d.Loads)},
		{Label: copy.SettingsDriveCleaned, Value: cleaned},
		alerts,
		{Label: copy.SettingsDriveWrote, Value: wrote},
	}
	if _, speed := d.Generation.Native(); d.State == drives.StateNew && speed > 0 {
		return append(facts, FactVM{Label: copy.SettingsDriveSpeed, Value: format.Rate(speed)})
	}
	return append(facts, readErrors(history.Reads, now))
}

// factoryHours is how long a new drive may have run before somebody bought it.
const factoryHours = 100

// count writes a number that the drive may not have said.
func count(n *int) string {
	if n == nil {
		return copy.SettingsDriveUnknown
	}
	return format.Count(*n)
}

func aboutCleaning(a tape.Alert) bool {
	return a == tape.AlertCleanNow || a == tape.AlertCleanPeriodic || a == tape.AlertCleaningExpired
}

// readErrors says since when the errors are counted, until that is longer ago than the time
// that the label names.
func readErrors(r *drives.Reads, now time.Time) FactVM {
	f := FactVM{Label: copy.SettingsDriveErrors}
	switch {
	case r == nil:
		f.Value = copy.SettingsDriveNotCounted
		return f
	case r.Uses == 0:
		f.Value = copy.SettingsDriveNotRead
		return f
	case r.Corrected == nil:
		f.Value = copy.SettingsDriveNoCount
	default:
		f.Value = copy.SettingsDriveCorrected(format.Count(*r.Corrected))
	}
	if r.Failed > 0 || r.Corrected == nil {
		f.Value += ", " + copy.SettingsDriveFailed(format.Count(r.Failed))
	}
	f.Bad = r.Failed > 0
	if now.Sub(r.Since) < drives.ReadsWithin {
		f.Value = copy.SettingsDriveSince(f.Value, format.Date(r.Since, now))
	}
	return f
}

// newLimits says why the tape in the drive cannot be used as usual.
func newLimits(d drives.Drive) []string {
	switch why := d.Refusal(); {
	case why != "":
		return []string{why}
	case d.Loaded != nil && d.Loaded.Foreign && d.Loaded.Cartridge.Content == tape.ContentUnknown:
		return []string{copy.SettingsDriveTapeUnread}
	}
	return nil
}

func newRole(d drives.Drive) RoleVM {
	vm := RoleVM{
		ID: drivesID + "-" + d.Serial + "-role", URL: routes.Drive(d.Serial), Target: "#" + drivesID,
		Version: strconv.FormatInt(d.Version, 10), Current: copy.SettingsDriveRoleNothing,
	}
	for _, role := range []drives.Role{drives.RoleAll, drives.RoleNewVolumes, drives.RoleFinishVolumes, drives.RoleReadOnly} {
		o := OptionVM{Value: string(role), Label: roleName(role), Selected: role == d.Role}
		if o.Selected {
			vm.Current = o.Label
		}
		vm.Options = append(vm.Options, o)
	}
	return vm
}

func roleName(role drives.Role) string {
	switch role {
	case drives.RoleNewVolumes:
		return copy.SettingsDriveRoleNew
	case drives.RoleFinishVolumes:
		return copy.SettingsDriveRoleFinish
	case drives.RoleReadOnly:
		return copy.SettingsDriveRoleRead
	}
	return copy.SettingsDriveRoleAll
}

// decisions are the buttons for a new drive.
func decisions(d drives.Drive, all []drives.Drive) []ui.Action {
	adopt := func(label, mode string, kind ui.BtnKind) ui.Action {
		return ui.Action{Label: label, Of: d.Model, URL: routes.DriveAdopt(d.Serial), Name: "mode", Value: mode, Target: "#" + drivesID, Kind: kind}
	}
	if !slices.ContainsFunc(all, func(other drives.Drive) bool { return other.Serial != d.Serial && other.State != drives.StateNew }) {
		return []ui.Action{adopt(copy.SettingsDriveUse, "add", ui.BtnPrimary)}
	}
	return []ui.Action{adopt(copy.SettingsDriveKeep, "add", ""), adopt(copy.SettingsDriveReplace, "replace", "")}
}

// newSwitch describes a change that only needs a press of the button. busy is the error if a
// job is in the way, or nil.
func newSwitch(c app.DriveChange, busy *fault.Error) SwitchVM {
	vm := SwitchVM{Use: ui.Action{
		Label: copy.SettingsDriveUse, Of: c.To.Serial, URL: routes.DriveAdopt(c.To.Serial), Name: "mode", Value: string(app.AdoptReplace),
		Target: "#" + drivesID, Kind: ui.BtnPrimary,
	}}
	if len(c.From) == 0 {
		vm.Text = []string{copy.SettingsDriveNoneYet}
	} else {
		other := strings.TrimSpace(c.From[0].Vendor + " " + c.From[0].Model)
		if c.From[0].Model == c.To.Model {
			other += " " + c.From[0].Serial
		}
		vm.Use.Label = copy.SettingsDriveInstead
		vm.Text = []string{copy.SettingsDriveSecond(other), copy.SettingsDriveMoves(other)}
	}
	t := c.Tapes
	if len(t.Writes) > 1 && len(t.ReadsOnly)+len(t.Unreadable) == 0 {
		vm.Text = append(vm.Text, copy.SettingsDriveWritesAll(format.CountOf(len(t.Writes), "tape", "tapes")))
	} else if len(t.Writes) > 0 {
		vm.Text = append(vm.Text, copy.SettingsDriveWrites(tapeNames(t.Writes)))
	}
	if len(t.ReadsOnly) > 0 {
		vm.Text = append(vm.Text, copy.SettingsDriveOnlyReads(tapeNames(t.ReadsOnly)))
	}
	if len(t.Closes) > 0 {
		vm.Text = append(vm.Text, copy.SettingsDriveCloses(tapeNames(t.Closes), format.Generation(c.To.Generation)))
	}
	if len(t.Unreadable) > 0 {
		vm.Text = append(vm.Text, copy.SettingsDriveCannotRead(tapeNames(t.Unreadable)))
	}
	if c.CountBlank {
		vm.Text = append(vm.Text, copy.SettingsDriveCountsNew)
	}
	if busy != nil {
		job, _ := busy.Details["job"].(int64)
		vm.Blocked = copy.SettingsDriveBusy(strconv.FormatInt(job, 10))
	}
	return vm
}

// tapeNames names a few tapes, and counts more.
func tapeNames(ids []string) string {
	if len(ids) > 5 {
		return format.CountOf(len(ids), "tape", "tapes")
	}
	return copy.And(ids...)
}

// checkedShown is how many tapes a running check lists.
const checkedShown = 3

func newCheck(d drives.Drive, c *app.DriveCheck) *CheckVM {
	if c == nil {
		return nil
	}
	vm := &CheckVM{
		Reads: copy.SettingsDriveCheckReads(format.CountOf(c.Files, "file", "files")), Pct: format.Percent(int64(len(c.Checked)), int64(c.Total)),
		BarLabel: copy.SettingsDriveCheckBar(d.Model), Done: c.Next == "",
	}
	var bad []string
	for _, t := range c.Checked {
		if !t.Readable {
			bad = append(bad, t.Tape)
		}
	}
	if len(bad) > 0 {
		vm.Bad = copy.SettingsDriveCheckBad(strings.Join(bad, ", "))
	}
	vm.All = vm.Done && len(bad) == 0 && len(c.Left) == 0
	last := c.Checked
	if before := len(last) - checkedShown; before > 0 {
		last, vm.Before = last[before:], copy.SettingsDriveCheckMore(format.Count(before))
	}
	for _, t := range last {
		vm.Tapes = append(vm.Tapes, CheckedVM{Text: t.Tape + " " + t.Name, OK: t.Readable})
	}
	if !vm.Done {
		vm.Next = copy.SettingsDriveCheckNext(c.Next)
	}
	return vm
}

// newTapeTable compares all generations with the drives that are connected. What a drive
// can do comes from tape.Generation.
func newTapeTable(list []drives.Drive, tapes []library.Tape) TapeTableVM {
	var columns []tape.Generation
	for _, d := range list {
		if d.State != drives.StateGone && d.Generation > 0 && !slices.Contains(columns, d.Generation) {
			columns = append(columns, d.Generation)
		}
	}
	slices.Sort(columns)
	number := map[tape.Generation]int{}
	for _, t := range tapes {
		if t.Condition != library.Destroyed && t.Condition != library.Retired {
			number[t.Generation]++
		}
	}

	var vm TapeTableVM
	for _, g := range columns {
		vm.Drives = append(vm.Drives, copy.SettingsTapesDrive(format.Generation(g)))
	}
	var yours []string
	var oldest tape.Generation
	for _, g := range tape.Generations {
		capacity, _ := g.Native()
		row := TapeRowVM{Label: copy.SettingsTapesRow(format.Generation(g), format.Bytes(capacity)), Yours: number[g] > 0}
		if row.Yours {
			yours = append(yours, format.Count(number[g])+" "+format.Generation(g))
			if oldest == 0 {
				oldest = g
			}
		}
		for _, drive := range columns {
			switch {
			case drive.Writes(g):
				row.Uses = append(row.Uses, UseVM{Text: copy.SettingsTapesWrites, Writes: true})
			case drive.Reads(g):
				row.Uses = append(row.Uses, UseVM{Text: copy.SettingsTapesReads, Reads: true})
			default:
				row.Uses = append(row.Uses, UseVM{Text: copy.SettingsTapesNothing})
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	switch len(yours) {
	case 0:
		vm.Caption = copy.SettingsTapesNone
	case 1:
		n, generation, _ := strings.Cut(yours[0], " ")
		vm.Caption = copy.SettingsTapesOne(n, generation)
	default:
		vm.Caption = copy.SettingsTapesSeveral(strings.Join(yours, ", "))
	}
	vm.Limit = limit(oldest)
	return vm
}

// limit names the first drives that cannot read the oldest tapes of the library.
func limit(oldest tape.Generation) string {
	if oldest == 0 {
		return ""
	}
	last := oldest
	for _, g := range tape.Generations {
		switch {
		case g < oldest:
		case g.Reads(oldest):
			last = g
		default:
			return copy.SettingsTapesLimit(format.Generation(g), format.Generation(oldest), format.Generation(last))
		}
	}
	return ""
}

// deviceOf is the device of the first drive that has a real one.
func deviceOf(list []drives.Drive) string {
	for _, d := range list {
		if d.State != drives.StateGone && !d.Simulated && strings.HasPrefix(d.Device, "/dev/") {
			return d.Device
		}
	}
	return copy.SettingsHotplugDevice
}
