package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

type DrivesPageVM struct {
	Frame         FrameVM
	Computers     templ.Component // the other computers with drives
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

// DriveListVM has a card for each drive that is not shown with its computer. How says what to
// do if there is no drive at all.
type DriveListVM struct {
	Warnings []string // about the roles of all drives together
	Cards    []DriveCardVM
	Meanings []MeaningVM // of the roles, if somebody can choose one
	Refused  []RefusedVM
	How      string
	// Elsewhere means that the cards of other computers show drives, so there is one.
	Elsewhere bool
}

// MeaningVM is what a role lets a drive do.
type MeaningVM struct{ Role, Means string }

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
	Off                          bool // gone, because tapeshelf has switched off its computer
	Chosen                       bool
	Decide                       *DecideVM // for a drive that gets no jobs, and nil for the others
	Role                         *RoleVM   // nil if there is nothing to say about it
	Limits                       []string  // what cannot be done with the tape in the drive
	Check                        *CheckVM
	ToCheck                      ToCheckVM
	Clean, Expired               bool
	Spool                        *SpoolVM // of a drive in another computer that is connected, or nil
}

// DecideVM asks what a drive is for that gets no jobs.
type DecideVM struct {
	Text    []NoticeVM
	Changes ui.Link // the page about the new generation, if there is something to say
	Choices []AdoptVM
}

type NoticeVM struct {
	Text string
	Warn bool
}

// AdoptVM is one way to give jobs to a drive, with what it changes.
type AdoptVM struct {
	Text    []string
	Use     ui.Action
	Blocked string // why it cannot be now, or ""
}

// ToCheckVM offers to check the tapes that a drive has never read. It is empty without any.
type ToCheckVM struct {
	Text  string
	Start ui.Action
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
	Queue                    string // which jobs in the queue may go to the drive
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
// refused is how many more drives cannot be used. A drive on the card of another computer counts
// also while it is gone, because it comes back when that computer is on, and the line names the
// computer. What the drives do is only about those that are here.
func newSummary(hub remote.HubState, list []drives.Drive, refused int) string {
	here := slices.DeleteFunc(slices.Clone(list), func(d drives.Drive) bool { return d.State == drives.StateGone })
	on := onComputers(hub, list)
	counted := slices.DeleteFunc(slices.Clone(list), func(d drives.Drive) bool {
		_, elsewhere := on[d.Serial]
		return d.State == drives.StateGone && !elsewhere
	})
	var text []string
	if refused > 0 {
		text = append(text, copy.SettingsDrivesRefused(format.CountOf(refused, "drive", "drives")))
	}
	if len(counted) == 0 {
		return cmp.Or(strings.Join(text, ""), copy.SettingsDrivesNone)
	}
	text = slices.Insert(text, 0, newWhere(hub, list, counted, on))
	if len(here) == 0 {
		return strings.Join(text, " · ")
	}
	ready := slices.DeleteFunc(slices.Clone(here), func(d drives.Drive) bool { return !d.Chosen() })
	switch {
	case len(ready) == 0 && len(here) == 1:
		text = append(text, copy.SettingsDrivesUnused)
	case len(ready) == 0:
		text = append(text, copy.SettingsDrivesChoose)
	case slices.ContainsFunc(here, func(d drives.Drive) bool { return !d.Chosen() && !d.Replaced() && !d.Dismissed }):
		text = append(text, copy.SettingsDrivesNewOne)
	case len(ready) < len(here):
		text = append(text, copy.SettingsDrivesSomeUsed(format.Count(len(ready)), len(ready) == 1))
	case app.CopiesDirectly(ready):
		text = append(text, copy.SettingsDrivesDirect)
	default:
		text = append(text, copy.SettingsDrivesStaging)
	}
	return strings.Join(text, " · ")
}

// newWhere is how many drives counted has, and on which other computers they are: "2 drives, 1 on the
// computer workshop". on is onComputers.
func newWhere(hub remote.HubState, list, counted []drives.Drive, on map[string]int) string {
	text := []string{format.CountOf(len(counted), "drive", "drives")}
	var names [2][]string // of the computers that are connected, and of those that are not
	var n [2]int
	for i, c := range computersOf(hub, list) {
		k := 0
		for _, d := range counted {
			if at, ok := on[d.Serial]; ok && at == i {
				k++
			}
		}
		if k == 0 {
			continue
		}
		off, name := 1, c.name
		if c.agent != nil {
			off, name = 0, cmp.Or(c.name, c.agent.From)
		}
		names[off], n[off] = append(names[off], name), n[off]+k
	}
	for off := range names {
		if n[off] == 0 {
			continue
		}
		some := ""
		if n[off] < len(counted) {
			some = format.Count(n[off])
		}
		text = append(text, copy.SettingsDrivesOn(some, copy.ElsewhereJoin(names[off]), len(names[off]) > 1, off == 1))
	}
	return strings.Join(text, ", ")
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

// driveData is what the cards of the drives need. A drive is either on the card of its computer, in
// the fragment of the computers, or in the list; see onComputers.
type driveData struct {
	hub       remote.HubState
	list      []drives.Drive
	histories []app.DriveHistory
	jobs      []job.Job // that have begun
	tapes     int       // how many the library has
	version   string    // of this tapeshelf, beside that of a computer with drives
	work      app.DriveWork
	decide    map[string]decision // by serial, for those that get no jobs
}

// decision is what newDecide needs.
type decision struct {
	instead, together app.DriveChange
	busy              *fault.Error
	plan              bool
}

func newDriveList(d driveData, now time.Time) DriveListVM {
	vm := DriveListVM{Warnings: newWarnings(d.work)}
	elsewhere := onComputers(d.hub, d.list)
	vm.Cards = d.cards(func(one drives.Drive) bool { _, ok := elsewhere[one.Serial]; return !ok }, drivesID, now)
	vm.Elsewhere = len(elsewhere) > 0
	if chosen := chosenOf(d.list); slices.ContainsFunc(d.list, func(one drives.Drive) bool { return hasRole(one, chosen) }) {
		vm.Meanings = newMeanings()
	}
	return vm
}

// chosenOf counts the drives that get jobs.
func chosenOf(list []drives.Drive) (n int) {
	for _, d := range list {
		if d.Chosen() {
			n++
		}
	}
	return n
}

// hasRole says whether the role of a drive matters, so that somebody can choose it.
func hasRole(d drives.Drive, chosen int) bool {
	return d.Chosen() && (chosen > 1 || d.Role != drives.RoleAll)
}

// cards are the full cards of the drives that show says, in the order of the registry. fragment
// is the one that they are in, for their buttons.
func (d driveData) cards(show func(drives.Drive) bool, fragment string, now time.Time) []DriveCardVM {
	chosen := chosenOf(d.list)
	states := jobs.NewDrives(d.list, d.jobs, now, fragment).Drives
	var all []DriveCardVM
	for i, one := range d.list {
		if !show(one) {
			continue
		}
		history := app.DriveHistory{Serial: one.Serial}
		if at := slices.IndexFunc(d.histories, func(h app.DriveHistory) bool { return h.Serial == one.Serial }); at >= 0 {
			history = d.histories[at]
		}
		c := DriveCardVM{
			ID: fragment + "-" + one.Serial, Generation: format.Generation(one.Generation), Name: strings.TrimSpace(one.Vendor + " " + one.Model),
			Serial: one.Serial, Facts: newFacts(one, history, d.tapes, now), Gone: one.State == drives.StateGone, Off: !one.OffSince.IsZero(), Chosen: one.Chosen(),
			Limits: newLimits(one), Check: newCheck(one, history.Check),
			Clean:   one.WantsCleaning() && !one.Cleaning,
			Expired: !one.Cleaning && slices.Contains(one.Alerts, tape.AlertCleaningExpired),
		}
		c.Note, c.Leaves = states[i].Note, states[i].Leaves
		c.State, c.Tone = newState(states[i], one, history.Check, d.jobs)
		if hasRole(one, chosen) {
			c.Role = new(newRole(one, d.work.Queued[one.Serial], fragment))
		}
		if one.Chosen() && !c.Gone && len(history.ToCheck) > 0 && (history.Check == nil || history.Check.Next == "") {
			c.ToCheck = ToCheckVM{Text: copy.SettingsDriveToCheck(tapeNames(history.ToCheck)), Start: ui.Action{
				Label: copy.SettingsDriveCheckStart, Of: one.Serial, URL: routes.DriveCheck(one.Serial), Target: "#" + fragment,
			}}
		}
		if x, ok := d.decide[one.Serial]; ok {
			c.Decide = new(newDecide(x.instead, x.together, x.busy, x.plan, fragment))
		}
		all = append(all, c)
	}
	return all
}

// newState is the state of a drive with what it works on: "Writing · T008, job #57".
func newState(shown jobs.DriveVM, d drives.Drive, check *app.DriveCheck, under []job.Job) (string, ui.Tone) {
	i := slices.IndexFunc(under, func(j job.Job) bool { return j.ID == d.Job || j.Holds(d.Serial) })
	switch {
	case d.State == drives.StateGone || d.State == drives.StateNew:
		return shown.State, shown.Tone
	case d.Cleaning && d.Job == 0:
		return shown.State, shown.Tone
	case check != nil && check.Next != "" && shown.Note == "":
		return copy.SettingsDriveChecking + " · " + format.Count(len(check.Checked)) + " of " + format.Count(check.Total), ui.Info
	case i >= 0 && shown.Note == "":
		state, tone := working(under[i])
		if jobs.OnlyReads(under[i], d.Serial) {
			state = copy.OverviewReading
		}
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
	facts := []FactVM{device}
	if d.Computer != "" {
		facts = append(facts, FactVM{Label: copy.ElsewhereComputerFact, Value: d.Computer})
	}
	facts = append(facts, []FactVM{
		{Label: copy.SettingsDriveFirmware, Value: cmp.Or(d.Firmware, copy.SettingsDriveUnknown)},
		{Label: copy.SettingsDriveHours, Value: hours},
		{Label: copy.SettingsDriveLoads, Value: count(d.Loads)},
		{Label: copy.SettingsDriveCleaned, Value: cleaned},
		alerts,
		{Label: copy.SettingsDriveWrote, Value: wrote},
	}...)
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

// roles are those that somebody can choose.
var roles = []drives.Role{drives.RoleAll, drives.RoleNewVolumes, drives.RoleFinishVolumes, drives.RoleReadOnly}

// newRole has the jobs in the queue that may go to the drive. fragment is the one of its card.
func newRole(d drives.Drive, queued []int64, fragment string) RoleVM {
	vm := RoleVM{
		ID: fragment + "-" + d.Serial + "-role", URL: routes.Drive(d.Serial), Target: "#" + fragment,
		Version: strconv.FormatInt(d.Version, 10), Queue: copy.SettingsDriveQueueNone,
	}
	if len(queued) > 0 {
		vm.Queue = copy.SettingsDriveQueue(jobNumbers(queued), len(queued) == 1)
	}
	for _, role := range roles {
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

// newDecide describes what becomes of a drive that gets no jobs. Nothing asks again after its buttons, so
// it says what they change. busy is the error if a job is in the way of instead, or nil. plan means that there is
// a page about the new generation, and fragment is the one of its card.
func newDecide(instead, together app.DriveChange, busy *fault.Error, plan bool, fragment string) DecideVM {
	to, t := instead.To, instead.Tapes
	var vm DecideVM
	say := func(text string) { vm.Text = append(vm.Text, NoticeVM{Text: text}) }
	others := otherNames(instead)
	switch {
	case len(instead.From) == 0:
		say(copy.SettingsDriveNoneYet)
	case to.Replaced() || to.Dismissed:
		say(copy.SettingsDriveSecond(others))
	default:
		say(copy.SettingsDriveIsNew)
	}
	if plan {
		vm.Changes = ui.Link{Label: copy.SettingsDriveChanges, Href: routes.MigrationTo(int(to.Generation))}
	}
	if len(t.Writes) > 1 && len(t.ReadsOnly)+len(t.Unreadable) == 0 {
		say(copy.SettingsDriveWritesAll(format.CountOf(len(t.Writes), "tape", "tapes")))
	} else if len(t.Writes) > 0 {
		say(copy.SettingsDriveWrites(tapeNames(t.Writes)))
	}
	if len(t.ReadsOnly) > 0 {
		say(copy.SettingsDriveOnlyReads(tapeNames(t.ReadsOnly), len(t.ReadsOnly) > 1))
	}
	if len(t.Unreadable) > 0 {
		vm.Text = append(vm.Text, NoticeVM{copy.SettingsDriveCannotRead(tapeNames(t.Unreadable)), true})
	}

	use := func(label string, mode app.AdoptMode) ui.Action {
		return ui.Action{Label: label, Of: to.Serial, URL: routes.DriveAdopt(to.Serial), Name: "mode", Value: string(mode), Target: "#" + fragment}
	}
	one := AdoptVM{Use: use(copy.SettingsDriveInstead, app.AdoptReplace)}
	if len(instead.From) == 0 {
		one.Use.Label, one.Use.Kind = copy.SettingsDriveUse, ui.BtnPrimary
		vm.Choices = []AdoptVM{one}
		return vm
	}
	one.Text = []string{copy.SettingsDriveMoves(others, len(instead.From) > 1)}
	if len(t.Closes) > 0 {
		one.Text = append(one.Text, copy.SettingsDriveCloses(tapeNames(t.Closes), format.Generation(to.Generation)))
	}
	if instead.CountBlank {
		one.Text = append(one.Text, copy.SettingsDriveCountsNew)
	}
	if busy != nil {
		job, _ := busy.Details["job"].(int64)
		one.Blocked = copy.SettingsDriveBusy(strconv.FormatInt(job, 10))
	}
	keep := AdoptVM{Use: use(copy.SettingsDriveKeep, app.AdoptAdd), Text: []string{allTogether(instead, together)}}
	if len(instead.From) > 1 {
		keep.Use.Label = copy.SettingsDriveKeepAll
	}
	if together.CountBlank {
		keep.Text = append(keep.Text, copy.SettingsDriveCountsNew)
	}
	vm.Choices = []AdoptVM{keep, one}
	return vm
}

// allTogether says what each drive does if all of them work. instead knows which ones there are.
func allTogether(instead, together app.DriveChange) string {
	role := drives.RoleAll
	var finish []drives.Drive
	for _, r := range together.Roles {
		if r.Serial == instead.To.Serial {
			role = r.Role
			continue
		}
		for _, d := range instead.From {
			if d.Serial == r.Serial {
				finish = append(finish, d)
			}
		}
	}
	switch {
	case role != drives.RoleAll:
		begin := slices.DeleteFunc(slices.Clone(instead.From), func(d drives.Drive) bool { return !d.Role.Allows(drives.NewVolumes) })
		return copy.SettingsDriveKeepOld(namesOf(begin, instead.To), len(begin) > 1)
	case len(finish) > 0:
		return copy.SettingsDriveKeepNew(namesOf(finish, instead.To), len(finish) > 1)
	}
	return copy.SettingsDriveKeepSame(otherNames(instead))
}

func otherNames(c app.DriveChange) string { return namesOf(c.From, c.To) }

// namesOf names drives. Those of the same model as another one have their serial number, too.
func namesOf(list []drives.Drive, to drives.Drive) string {
	var names []string
	for _, d := range list {
		name := strings.TrimSpace(d.Vendor + " " + d.Model)
		if slices.ContainsFunc(append([]drives.Drive{to}, list...), func(o drives.Drive) bool { return o.Model == d.Model && o.Serial != d.Serial }) {
			name += " " + d.Serial
		}
		names = append(names, name)
	}
	return copy.And(names...)
}

// newWarnings say what nobody can write, with the role that helps.
func newWarnings(w app.DriveWork) (all []string) {
	if w.NoNewVolumes {
		all = append(all, copy.SettingsRolesNoNew)
	}
	if len(w.Stuck) > 0 {
		all = append(all, copy.SettingsRolesStuck(tapeNames(w.Stuck), len(w.Stuck) > 1))
	}
	if len(w.Nobody) > 0 {
		all = append(all, copy.SettingsRolesNobody(jobNumbers(w.Nobody), len(w.Nobody) == 1))
	}
	return all
}

// newMeanings explain the roles in the order of the list.
func newMeanings() (all []MeaningVM) {
	for _, role := range roles {
		all = append(all, MeaningVM{roleName(role), copy.SettingsRoleMeans(string(role))})
	}
	return all
}

// jobNumbers names a few jobs: "#58, #59, #60 and 4 more".
func jobNumbers(ids []int64) string {
	const some = 3
	var names []string
	for _, id := range ids {
		names = append(names, "#"+strconv.FormatInt(id, 10))
	}
	if len(names) <= some+1 {
		return copy.And(names...)
	}
	return copy.AndMore(names[:some], format.Count(len(names)-some))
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
