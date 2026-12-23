package overview

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                                                          layout.ShellVM
	Status, NewDrives, Tiles, Collections, Undecided, Drives, Next templ.Component
	Buffer, Away                                                   templ.Component
	// FirstDay is nil, except on the first day.
	FirstDay templ.Component
}

// StatusVM is the line under the title.
type StatusVM struct {
	Text string
	// NoChanges leaves out the link to what has changed since the last tape.
	NoChanges bool
}

// NewDrivesVM has a banner for each drive that waits for a decision. There is usually
// none.
type NewDrivesVM struct{ Drives []NewDriveVM }

type NewDriveVM struct {
	Warn                    string // what it cannot do, or ""
	ID, Title, Serial, Text string
	SeeURL                  string
	Actions                 []ui.Action
}

type TilesVM struct{ Tiles []ui.TileProps }

// CollectionsVM has a row for each collection.
type CollectionsVM struct {
	Note string
	Link ui.Link
	Rows []RowVM
}

type RowVM struct {
	ID, Name, URL string
	Stripe        ui.Fill
	Kind          string
	KindTone      ui.Tone
	Facts         string // "3 volumes · 4.20 TB · keeps 2 copies"
	VolumesLabel  string
	Volumes       []ui.VolumeProps
	StateVM
	Later ui.Link // to the choice, if items are kept for later
}

// StateVM is what a collection is doing or waits for. At most one of Pill, Link and
// Action is there.
type StateVM struct {
	State, Note string
	Tone        ui.Tone
	Pill        string
	Planned     bool // Pill is about a plan and not about a job
	Link        ui.Link
	Action      ui.Action // without a Label for none
}

// UndecidedVM are the folders outside of all collections. Title is empty without any.
type UndecidedVM struct{ Title, Facts string }

type DrivesVM struct {
	Status string // one sentence for each job, read out when it changes
	Drives []DriveVM
	Insert string // that the first tape is missing, or ""
}

type DriveVM struct {
	jobs.DriveVM
	Job string // "job #57, 62%"
}

// NextVM is what somebody has to do.
type NextVM struct {
	Entries []EntryVM
	More    string // how many more tapes the queue needs, or ""
}

type EntryVM struct {
	ID, Title, Text string
	Link            ui.Link
	Action          ui.Action // without a Label for none
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

// toneClass colours a text. The other tones look like the text around it.
func toneClass(t ui.Tone) string {
	switch t {
	case ui.Ok, ui.Warn, ui.Bad, ui.Info:
		return "text-" + string(t)
	}
	return ""
}

func countVolumes(n int) string { return format.CountOf(n, "volume", "volumes") }
func countCopies(n int) string  { return format.CountOf(n, "copy", "copies") }
func countTapes(n int) string   { return format.CountOf(n, "tape", "tapes") }
func countBlank(n int) string   { return format.CountOf(n, "blank tape", "blank tapes") }

func newStatus(o app.Overview, last scan.Status, now time.Time) StatusVM {
	synced := copy.OverviewNeverSynced
	switch {
	case last.State != scan.Idle:
		synced = copy.OverviewScanning
	case last.FinishedAt != nil:
		// Not "3 min ago", because the page may be open for hours.
		synced = copy.OverviewSynced(format.DateTime(*last.FinishedAt, now))
	}
	return StatusVM{Text: join(format.CountOf(o.Volumes+o.Copies+o.Begun, "tape", "tapes"), format.CountOf(o.Collections, "collection", "collections"), synced)}
}

// The banner for a new drive.

func newNewDrives(all []app.NewDrive) NewDrivesVM {
	var vm NewDrivesVM
	for _, d := range all {
		var others []string
		for _, g := range d.Others {
			if name := format.Generation(g); !slices.Contains(others, name) {
				others = append(others, name)
			}
		}
		text, warn := []string{copy.OverviewNewDriveBeside(copy.And(others...), len(d.Others) > 1)}, []string(nil)
		for _, t := range d.Tapes {
			generation := format.Generation(t.Generation)
			switch {
			case t.Writes:
				text = append(text, copy.OverviewDriveWrites(generation))
			case t.Reads:
				text = append(text, copy.OverviewDriveReads(generation))
			default:
				warn = append(warn, copy.OverviewDriveCannotRead(generation))
			}
		}
		one := NewDriveVM{
			ID: newDrivesID + "-" + d.Serial, Title: copy.OverviewNewDriveFound(strings.TrimSpace(d.Vendor+" "+d.Model), format.Generation(d.Generation)),
			Serial: d.Serial, Text: strings.Join(text, " "), Warn: strings.Join(warn, " "), SeeURL: routes.SettingsDrives(),
		}
		if d.HasPlan {
			one.SeeURL = routes.MigrationTo(int(d.Generation))
		}
		use := ui.Action{
			Label: copy.OverviewNewDriveSwap, Of: d.Model, URL: routes.DriveAdopt(d.Serial), Name: "mode", Value: string(app.AdoptReplace),
			Target: "#" + newDrivesID, Size: ui.Size40,
		}
		switch len(d.Others) {
		case 0:
			use.Label = copy.SettingsDriveUse
		case 1:
		default:
			use.Label = copy.OverviewNewDriveSwapAll
		}
		one.Actions = append(one.Actions, use)
		one.Actions = append(one.Actions, ui.Action{Label: copy.OverviewNewDriveLater, Of: d.Model, URL: routes.DriveDismiss(d.Serial), Target: "#" + newDrivesID, Size: ui.Size40})
		vm.Drives = append(vm.Drives, one)
	}
	return vm
}

// The tiles.

func newTiles(o app.Overview) TilesVM {
	return TilesVM{[]ui.TileProps{onTape(o), waiting(o), oneCopy(o), blankTapes(o)}}
}

func onTape(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewOnTape, Value: format.Bytes(o.OnTape), Note: countVolumes(o.Volumes)}
	if o.Copies > 0 {
		place := ""
		if len(o.CopyPlaces) == 1 {
			place = o.CopyPlaces[0]
		}
		t.Note += ", " + copy.OverviewCopies(countCopies(o.Copies), place)
	}
	if o.OnTape == 0 {
		t.Value, t.Note = copy.OverviewOnTapeNone, copy.OverviewOnTapeNoTape
		if o.Volumes+o.Begun > 0 {
			t.Note = copy.OverviewOnTapeBegun
		}
	}
	return t
}

func waiting(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewWaiting}
	if o.Waiting == 0 {
		t.Value, t.Note = copy.OverviewWaitingNone, copy.OverviewWaitingAllDone
		switch {
		case o.Later > 0:
			t.Note = copy.OverviewWaitingLater(format.Bytes(o.Later))
		case o.Collections == 0:
			t.Note = copy.OverviewWaitingNowhere
		}
		return t
	}
	t.Warn, t.Value = true, format.Bytes(o.Waiting)
	t.Note = copy.OverviewWaitingIn(format.CountOf(o.WaitingIn, "collection", "collections"))
	if o.NewVolumes > 0 {
		t.Note = join(t.Note, copy.OverviewNewVolumes(format.CountOf(o.NewVolumes, "new volume", "new volumes")))
	}
	return t
}

func oneCopy(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewOneCopy}
	switch {
	case o.OnTape == 0:
		t.Value, t.Note = copy.OverviewOneCopyEmpty, copy.OverviewOnTapeNoTape
		if o.Volumes+o.Begun > 0 {
			t.Note = copy.OverviewOnTapeBegun
		}
		return t
	case o.OneCopy == 0:
		t.Value, t.Note = copy.OverviewOneCopyNone, copy.OverviewOneCopyAll
	default:
		t.Value = copy.OverviewOneCopyOf(format.Count(o.OneCopy), countVolumes(o.Volumes))
		if o.ShouldHaveMore > 0 {
			t.Note = copy.OverviewShouldHaveMore(format.Count(o.ShouldHaveMore))
		}
	}
	if o.OnlyAtHome > 0 {
		t.Note = join(t.Note, copy.OverviewOnePlace(format.Bytes(o.OnlyAtHome)))
	}
	return t
}

func blankTapes(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewBlank, Value: format.Count(o.Blank)}
	if o.NotCounted {
		t.Value, t.Note = copy.OverviewNotCounted, join(notCounted(o.Blank, o.InDrives), copy.OverviewNobodyCounted)
		if n := o.Needed(); n > 0 {
			t.Note = join(t.Note, copy.OverviewTapesNeeded(format.Count(n)))
		}
		return t
	}
	planned := min(o.Planned, o.Blank)
	if planned == 0 {
		t.Note = copy.OverviewPlannedNone
	} else {
		t.Note = copy.OverviewPlanned(format.Count(planned), planned == o.Blank)
	}
	if o.ToBuy > 0 {
		buy := copy.OverviewBuyMore(format.Count(o.ToBuy))
		if c, only := onlyForOneCopy(o); only && o.Spare == 0 {
			buy = copy.OverviewBuyMoreFor(format.Count(o.ToBuy), c.Name)
		} else if o.ToBuy == o.Spare {
			buy += " " + copy.OverviewForSpare
		}
		t.Note = join(t.Note, buy)
	}
	t.Note = join(notCounted(o.Blank, o.InDrives), t.Note)
	return t
}

// notCounted says where blank tapes are that the number does not have, or nothing.
func notCounted(blank, inDrives int) string {
	if inDrives <= blank {
		return ""
	}
	return copy.OverviewBlankInDrive(format.Count(inDrives), inDrives == 1)
}

// onlyForOneCopy returns the copy for which the only missing tape is, besides one to spare.
// Without it, there would be enough tapes.
func onlyForOneCopy(o app.Overview) (app.MissingCopy, bool) {
	if o.ToBuy-o.Spare != 1 || len(o.MissingCopies) != 1 {
		return app.MissingCopy{}, false
	}
	return o.MissingCopies[0], true
}

// The collections.

// rowData is what the rows are made from.
type rowData struct {
	all      []collection.Collection
	jobs     []job.Job // that have not ended
	waits    []collection.NotQueued
	drives   []drives.Drive
	previews *preview.Status // nil if this instance makes none
	// snapshots are how many each tape has, by its number. They are only loaded if a collection
	// of snapshots has a volume.
	snapshots map[string]int
	// copies are those that no job makes, with the reason. They are only loaded if a volume
	// misses a copy.
	copies []app.CopyDue
	now    time.Time
}

func newCollections(d rowData) CollectionsVM {
	vm := CollectionsVM{Note: copy.OverviewCollectionsNote, Link: ui.Link{Label: copy.OverviewManage, Href: routes.Collections()}}
	for _, c := range d.all {
		vm.Rows = append(vm.Rows, newRow(c, d))
	}
	return vm
}

func newRow(c collection.Collection, d rowData) RowVM {
	row := RowVM{ID: collectionsID + "-" + c.ID, Name: c.Name, VolumesLabel: copy.OverviewVolumesOf(c.Name), StateVM: newState(c, d)}
	facts := []string{}
	switch c.Kind {
	case collection.Photos:
		row.Kind, row.KindTone, row.Stripe, row.URL = copy.OverviewPhotos, ui.Violet, ui.FillViolet, routes.Photos(c.ID)
	case collection.Snapshot:
		row.Kind, row.KindTone, row.Stripe, row.URL = copy.OverviewSnapshot, ui.Warn, ui.FillAccent, routes.Snapshots(c.ID)
		if s := c.Settings.Snapshot; s != nil {
			every := copy.OverviewEveryMonth
			if s.EveryMonths != 1 {
				every = copy.OverviewEvery(format.CountOf(s.EveryMonths, "month", "months"))
			}
			facts = append(facts, every)
		}
	default: // collection.Archive
		row.Kind, row.KindTone, row.Stripe, row.URL = copy.OverviewArchive, ui.Ok, ui.FillGreen, routes.Collections()
	}

	if choice, ok := app.ItemChoiceOf(c); ok && choice.Later > 0 {
		row.Later = ui.Link{Label: copy.CollectionForLater(format.CountOf(choice.Later, copy.CollectionItem, copy.CollectionItems)), Href: routes.CollectionItems(c.ID)}
	}

	written := 0
	for _, v := range c.Volumes {
		switch v.State {
		case library.VolumeReplaced:
			continue // its files are in another volume
		case library.VolumePlanned:
		default:
			written++
		}
		row.Volumes = append(row.Volumes, newVolume(v, c.Copies, d))
	}
	if next, ok := nextVolume(c); ok {
		row.Volumes = append(row.Volumes, next)
	}
	if c.Kind != collection.Snapshot {
		if written == 0 {
			facts = append(facts, copy.OverviewNew)
		} else {
			facts = append(facts, countVolumes(written))
		}
	}
	facts = append(facts, format.Bytes(c.Statistics.Bytes))
	if c.Copies > 1 {
		facts = append(facts, copy.OverviewKeeps(countCopies(c.Copies)))
	}
	row.Facts = join(facts...)
	return row
}

// newVolume has how many copies there are. keeps is how many the collection keeps.
func newVolume(v library.Volume, keeps int, d rowData) ui.VolumeProps {
	connected := d.drives
	p := ui.VolumeProps{Title: copy.OverviewVolume(v.Numbers())}
	have, lost, making, queued := v.GoodCopies(), false, false, ""
	for _, c := range v.Copies {
		making = making || c.Number > 1 && c.Works
		switch c.State {
		case library.CopyWritten:
			p.Code = cmp.Or(p.Code, c.Tape)
			if slices.ContainsFunc(connected, func(d drives.Drive) bool { return d.Loaded != nil && d.Loaded.Tape == c.Tape }) {
				p.State, p.Code, p.NoteStrong = ui.VolumeCurrent, c.Tape, copy.OverviewInDrive
			}
		case library.CopyLost:
			lost = true
		case library.CopyQueued:
			if c.Queued() || c.Job != 0 { // else somebody has cancelled it halfway
				queued = cmp.Or(queued, c.Tape)
			}
		}
	}
	if v.State == library.VolumePlanned {
		p.State, p.Note = ui.VolumePlanned, copy.OverviewVolumeQueued(queued)
		return p
	}

	want := len(v.Copies) + v.OlderSets
	if v.Chains {
		want = max(have, keeps)
	}
	p.Badge = copy.OverviewCopiesShort(format.Count(have), format.Count(want))
	p.BadgeMeaning = copy.OverviewCopiesOf(format.Count(have), countCopies(want))
	closed := v.State == library.VolumeClosed
	if empty := v.Empty(); empty != nil {
		p.BarLabel, p.Note = copy.OverviewFull("0"), copy.OverviewIsEmpty
		if empty.Works {
			p.Note = copy.OverviewIsWritten
		}
		if p.NoteStrong != "" {
			p.Note += " · "
		}
		return p
	}
	switch {
	case have >= want:
		if want > 1 {
			p.BadgeTone = ui.Ok
		}
	case v.Chains && have > 0:
		p.BadgeTone = ui.Muted // nothing is copied, and only the newest snapshot still goes on another tape
		if queued != "" {
			p.BadgeMeaning += ", " + copy.OverviewCopyQueued
		}
	case !lost && !closed:
		p.BadgeMeaning += ", " + copy.OverviewCopyWhenFull
	default:
		p.BadgeTone = ui.Bad
		if making {
			p.BadgeMeaning += ", " + copy.OverviewCopyMaking
		} else if queued != "" {
			p.BadgeMeaning += ", " + copy.OverviewCopyQueued
		}
	}

	if v.OnlyOlder {
		p.Code, p.Pct, p.Fill = v.Older[0].Tape, format.Percent(v.Usage.Used(), v.Usage.Capacity), ui.FillGrey
		p.BarLabel, p.Note = copy.OverviewFull(strconv.Itoa(p.Pct)), join(format.Bytes(v.Usage.Used()), copy.OverviewIsLeft)
		return p
	}
	if have == 0 {
		p.Note, p.BarLabel, p.Fill = copy.OverviewIsLost, copy.OverviewIsLost, ui.FillRed
		return p
	}
	p.Pct = format.Percent(v.Usage.Used(), v.Usage.Capacity)
	p.BarLabel = copy.OverviewFull(strconv.Itoa(p.Pct))
	state, snaps := copy.OverviewIsOpen, ""
	if n := d.snapshots[p.Code]; v.Chains && n > 0 {
		// The number of snapshots says more than "open", and the bar says how full it is.
		state, snaps = "", format.CountOf(n, copy.OverviewSnap, copy.OverviewSnaps)
	}
	if closed {
		state, p.Fill = copy.OverviewIsFull, ui.FillGrey
	}
	p.Note = join(format.Bytes(v.Usage.Used()), state, snaps)
	if p.NoteStrong != "" {
		p.Note = format.Bytes(v.Usage.Used()) + " · "
	}
	return p
}

// nextVolume is the volume that begins when enough is waiting.
func nextVolume(c collection.Collection) (ui.VolumeProps, bool) {
	a, last := c.Settings.Archive, 0
	for _, v := range c.Volumes {
		last = max(last, v.Number)
		if v.GetsMore() || v.State == library.VolumePlanned {
			return ui.VolumeProps{}, false
		}
	}
	if a == nil || c.State != collection.Active || c.Statistics.WaitingBytes == 0 || c.Statistics.WaitingBytes >= a.StartVolumeAt {
		return ui.VolumeProps{}, false
	}
	return ui.VolumeProps{
		Title: copy.OverviewVolume(format.Count(last + 1)), State: ui.VolumePlanned, Note: copy.OverviewVolumeStartsAt(format.Bytes(a.StartVolumeAt)),
	}, true
}

// copyJobs are the kinds of the jobs for copies 2 and 3. docs/api.md has them.
var copyJobs = []string{"copy", "snapshot_copy"}

// newState looks for the first of these: a job that has begun, the decision not to
// write, a job in the queue, what waits.
func newState(c collection.Collection, d rowData) StateVM {
	var begun []job.Job // of any collection
	var mine, queued, scheduled *job.Job
	for i, j := range d.jobs {
		own := j.Collection == c.ID
		switch j.State {
		case job.Queued:
			if own && queued == nil && !slices.Contains(copyJobs, j.Kind) {
				queued = &d.jobs[i]
			}
		case job.Scheduled:
			if own && scheduled == nil {
				scheduled = &d.jobs[i]
			}
		default:
			begun = append(begun, j)
			if own && (mine == nil || mine.State != job.Running && j.State == job.Running) {
				mine = &d.jobs[i]
			}
		}
	}

	waits, copies := c.Statistics.WaitingBytes, copiesNote(c, d.copies)
	switch {
	case mine != nil:
		return stateOfJob(*mine, c.Name, copies)
	case c.State == collection.Stopped:
		return StateVM{State: copy.OverviewStopped, Note: copy.OverviewStoppedNote, Tone: ui.Muted}
	case queued != nil:
		vm := StateVM{State: copy.OverviewToAdd(format.Bytes(waits)), Tone: ui.Warn, Pill: copy.OverviewQueuedAs(format.Ordinal(queued.Position))}
		if queued.Position <= 1 {
			vm.Pill = copy.OverviewQueuedNext
		}
		vm.Note = join(whyQueued(c, d.all, *queued, begun), previewsNote(c, d.previews), copies)
		return vm
	case c.Kind == collection.Snapshot:
		vm := StateVM{State: copy.OverviewChanged(format.Bytes(waits)), Note: copy.OverviewNoSnapshot}
		if waits == 0 {
			vm.State, vm.Tone = copy.OverviewNoChanges, ui.Ok
		}
		if len(c.Volumes) == 0 {
			vm.Note = copy.OverviewFirstSnapshot
		}
		if c.State == collection.Later {
			vm = StateVM{State: copy.OverviewLater, Note: copy.OverviewLaterSnapshot, Tone: ui.Muted}
		}
		if scheduled != nil && scheduled.ScheduledAt != nil {
			vm.Note = copy.OverviewNextSnapshot(format.Date(*scheduled.ScheduledAt, d.now), format.RelDate(*scheduled.ScheduledAt, d.now))
		}
		vm.Note = join(vm.Note, copies)
		vm.Action = ui.Action{Label: copy.OverviewSnapshotNow, Of: c.Name, URL: routes.CollectionSnapshot(c.ID), Target: "#" + collectionsID}
		return vm
	case waits == 0:
		return StateVM{State: copy.OverviewNothingToAdd, Note: copies, Tone: ui.Ok}
	}

	// Why nothing is queued, and whether a button helps, is what Jobs and Collections say.
	vm := StateVM{State: copy.OverviewToAdd(format.Bytes(waits))}
	i := slices.IndexFunc(d.waits, func(n collection.NotQueued) bool { return n.Collection == c.ID })
	if i < 0 { // a job for it has come or gone a moment ago
		vm.Note = copies
		return vm
	}
	n := d.waits[i]
	why := jobs.WhyNot(n)
	switch {
	case c.State == collection.Later:
		return StateVM{State: copy.OverviewLater, Note: why.Note, Tone: ui.Muted, Action: jobs.Archive(n, collectionsID)}
	case n.Reason == collection.NotEnough:
		vm.Note = copy.OverviewBelowThreshold(format.Bytes(n.Waiting+n.Missing), format.Bytes(n.Missing))
	default:
		vm.Note = why.Note
		if why.Tone == ui.Bad || why.Tone == ui.Warn {
			vm.Tone = why.Tone
		}
	}
	vm.Note = join(vm.Note, previewsNote(c, d.previews), copies)
	if n.CanForce() {
		vm.Action = jobs.Archive(n, collectionsID)
	}
	return vm
}

// previewsNote says how far the previews of a Photos collection are, or "" if all are there.
func previewsNote(c collection.Collection, s *preview.Status) string {
	if s == nil {
		return ""
	}
	p := s.Of(c.ID) // only collections of the kind Photos have numbers
	if p.Done >= p.Files {
		return ""
	}
	percent := strconv.Itoa(format.Percent(p.Done, p.Files))
	switch {
	case s.WaitsForJob != 0:
		return copy.OverviewPreviewsAfter(percent, strconv.FormatInt(s.WaitsForJob, 10))
	case s.State == preview.Making:
		return copy.OverviewPreviewsMaking(percent)
	}
	return "" // what is left could not be read, which the page Photos explains
}

// stateOfJob is about the job of the collection with the name, which the row has already.
func stateOfJob(j job.Job, name, copies string) StateVM {
	state, tone, percent := doing(j)
	if working(j) {
		state = copy.OverviewNow(state)
	}
	vm := StateVM{State: state, Tone: tone, Note: jobs.TitleIn(j.Title, name), Link: ui.Link{Label: copy.OverviewOpenJob, Href: routes.Jobs()}}
	if percent != "" {
		vm.State = copy.OverviewAt(state, percent)
	}
	vm.Note = join(vm.Note, jobs.Left(j))
	if waitsForTape(j) {
		vm.Link = ui.Link{Label: copy.OverviewInsertTape, Href: routes.JobInsertTape(j.ID)}
	}
	vm.Note = join(vm.Note, copies)
	return vm
}

func working(j job.Job) bool { return j.State == job.Running && !j.Cancelling }

func waitsForTape(j job.Job) bool {
	return j.State == job.Waiting && !j.Cancelling && j.Wait != nil &&
		(j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape || j.Wait.Otherwise == job.ReasonBlankTape)
}

// doing returns what a job does, in one or two words, and how much of it is done.
func doing(j job.Job) (state string, tone ui.Tone, percent string) {
	state, tone = jobs.StateOf(j)
	step, percent := jobs.CurrentStep(j).Name, jobs.DonePart(j)
	if !working(j) {
		return state, tone, percent
	}
	switch step {
	case job.StepSummary:
		state = copy.OverviewAsking
	case job.StepPrepare, job.StepPlan:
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
	return state, tone, percent
}

func whyQueued(c collection.Collection, all []collection.Collection, j job.Job, begun []job.Job) string {
	if j.Position == 1 && len(begun) == 1 {
		if i := slices.IndexFunc(all, func(other collection.Collection) bool { return other.ID == begun[0].Collection }); i >= 0 {
			return copy.OverviewStartsAfter(all[i].Name)
		}
	}
	if a := c.Settings.Archive; j.Automatic && a != nil && a.StartVolumeAt > 0 && c.Statistics.WaitingBytes >= a.StartVolumeAt {
		return copy.OverviewOverThreshold(format.Bytes(a.StartVolumeAt))
	}
	return copy.OverviewInTurn
}

// copiesNote says what happens to the copies that a full volume should have. due are the
// copies that no job makes, with the reason.
func copiesNote(c collection.Collection, due []app.CopyDue) string {
	var queued, blank, missing []string // each has the sentence for one
	for _, v := range c.Volumes {
		volume := copy.OverviewVolume(v.Numbers())
		for _, one := range v.Copies {
			if one.Queued() && v.State != library.VolumePlanned {
				queued = append(queued, copy.OverviewOneCopyQueued(volume))
			}
		}
		for _, one := range v.MissingCopies() {
			if jobs.NeedsBlank(due, c.ID, v, one.Number) {
				blank = append(blank, copy.OverviewOneCopyBlank(volume))
			} else {
				missing = append(missing, copy.OverviewOneCopyMissing(volume, format.Count(one.Number)))
			}
		}
	}
	note := func(sentences []string, several func(string) string) string {
		if len(sentences) > 1 {
			return several(countCopies(len(sentences)))
		}
		return strings.Join(sentences, "")
	}
	return join(note(queued, copy.OverviewCopiesQueued), note(blank, copy.OverviewCopiesBlank), note(missing, copy.OverviewCopiesMissing))
}

// namedFolders is how many folders are named.
const namedFolders = 4

// newUndecided has the same amount as What changed, so files directly in the storage folder are
// in it. Without a folder there is nothing to decide, and they are no reason for the box.
func newUndecided(o app.Overview) UndecidedVM {
	u := o.Undecided
	count := len(u.Folders) + u.More
	if count == 0 {
		return UndecidedVM{}
	}
	say := copy.OverviewUndecidedMany
	if count == 1 {
		say = copy.OverviewUndecidedOne
	}
	var names []string
	for _, f := range u.Folders[:min(namedFolders, len(u.Folders))] {
		names = append(names, format.Folder(u.Storage, f.Path))
	}
	if more := count - len(names); more > 0 {
		names = append(names, copy.OverviewAndMore(format.Count(more)))
	}
	if u.Loose.Files > 0 {
		names = append(names, copy.ChangesLoose(format.CountOf(u.Loose.Files, copy.CollectionFile, copy.CollectionFileMany), format.Path(u.Storage)))
	}
	vm := UndecidedVM{Title: say(format.CountOf(count, "folder", "folders"), format.Path(u.Storage)), Facts: strings.Join(names, ", ")}
	if u.Bytes > 0 {
		vm.Facts = join(vm.Facts, format.Bytes(u.Bytes))
	}
	if slices.ContainsFunc(u.Folders, func(f collection.UnassignedFolder) bool { return f.Amount == nil }) {
		vm.Facts = join(vm.Facts, copy.ChangesUndecidedSizes)
	}
	return vm
}

// The drives.

func newDrives(list []drives.Drive, under []job.Job, now time.Time) DrivesVM {
	var vm DrivesVM
	for i, d := range jobs.NewDrives(list, under, now, drivesID).Drives {
		one := DriveVM{DriveVM: d}
		if len(list) == 1 {
			// The card of one drive has room for its whole name.
			one.Model = copy.OverviewDriveModel(strings.TrimSpace(list[i].Vendor+" "+list[i].Model), format.Generation(list[i].Generation))
		}
		if !list[i].OffSince.IsZero() {
			one.Tape = strings.TrimSuffix(copy.PowerOffAt(format.At(list[i].OffSince, now)), ".") // more can follow
		}
		if list[i].State == drives.StateNew {
			one.Job = copy.OverviewNotSetUp
			if list[i].Loaded == nil {
				one.Tape = copy.OverviewDriveEmpty
			}
			if list[i].Replaced() {
				one.Job = copy.OverviewReplaced
			}
		}
		if at := slices.IndexFunc(under, func(j job.Job) bool {
			return j.Holds(list[i].Serial) || j.Drive == list[i].Serial && j.ID == list[i].Job
		}); at >= 0 {
			state, tone, percent := doing(under[at])
			if jobs.OnlyReads(under[at], list[i].Serial) {
				state = copy.OverviewReading
			}
			one.Job = copy.OverviewDriveJob(strconv.FormatInt(under[at].ID, 10))
			if percent != "" {
				one.Job += ", " + percent
			}
			if list[i].State != drives.StateGone && d.Note == "" {
				one.State, one.Tone = state, tone
			}
		}
		vm.Drives = append(vm.Drives, one)
	}
	var states []string
	for _, j := range under {
		state, _, _ := doing(j)
		states = append(states, copy.JobStatus(j.Title, state))
	}
	vm.Status = cmp.Or(strings.Join(states, " "), copy.JobsNone)
	return vm
}

// What comes next.

// shownEntries is how many entries there are of each sort.
const shownEntries = 3

func newNext(o app.Overview, now time.Time) NextVM {
	var vm NextVM
	add := func(id string, e EntryVM) {
		e.ID = nextID + "-" + id
		vm.Entries = append(vm.Entries, e)
	}
	var before time.Duration
	for i, c := range o.TapeChanges[:min(shownEntries, len(o.TapeChanges))] {
		e := newTapeChange(c, i == 0, before, now)
		if i == 0 && !c.Due && o.Notifies {
			e.Text += ". " + copy.OverviewNotified
		}
		add("job-"+strconv.FormatInt(c.Job, 10), e)
		before = c.In
	}
	if more := len(o.TapeChanges) - shownEntries; more > 0 {
		vm.More = copy.OverviewMoreTapes(format.CountOf(more, "more tape", "more tapes"))
	}

	if o.NotCounted && o.Needed() > 0 {
		add("buy", countThem(o.Needed()))
	}
	if o.ToBuy > 0 {
		add("buy", EntryVM{Title: copy.OverviewBuy(countBlank(o.ToBuy)), Text: whyBuy(o)})
	} else {
		for _, c := range o.MissingCopies[:min(shownEntries, len(o.MissingCopies))] {
			e := EntryVM{Title: copy.OverviewMissingCopy(c.Name, format.Count(c.Copy))}
			if o.MakesCopies {
				e = EntryVM{Title: copy.OverviewMakeCopy(format.Count(c.Copy), c.Name), Link: ui.Link{Label: copy.OverviewCopyNow, Href: routes.TapeCopy(c.From)}}
			}
			add("copy-"+c.From+"-"+strconv.Itoa(c.Copy), e)
		}
	}

	for _, t := range o.ChecksDue[:min(shownEntries, len(o.ChecksDue))] {
		volume := t.Name
		if t.Copy > 1 {
			volume = copy.OverviewCopyOf(format.Count(t.Copy), t.Name)
		}
		text := copy.OverviewNeverRead(t.ID, format.Date(t.FormattedAt, now))
		if t.CheckedAt != nil {
			text = copy.OverviewLastRead(t.ID, format.Date(*t.CheckedAt, now))
		}
		if t.Suspect {
			text = copy.OverviewSuspect(t.ID)
		}
		if t.CannotRead {
			add("check-"+t.ID, EntryVM{Title: copy.OverviewCheck(volume), Text: text + copy.OverviewCannotRead})
			continue
		}
		if t.At != "" {
			text += copy.OverviewAway(t.At)
		}
		add("check-"+t.ID, EntryVM{Title: copy.OverviewCheck(volume), Text: text, Action: ui.Action{
			Label: copy.OverviewAddToQueue, Of: t.ID, URL: routes.TapeCheck(t.ID), Target: "#" + nextID, Size: ui.Size32,
		}})
	}
	return vm
}

// countThem asks for the number of blank tapes, without which nobody can say what to buy.
func countThem(needed int) EntryVM {
	return EntryVM{
		Title: copy.OverviewCountThem, Text: copy.OverviewCountWhy(countTapes(needed)),
		Link: ui.Link{Label: copy.OverviewCountNow, Href: routes.Tapes()},
	}
}

// whyBuy says what the tapes to buy are for.
func whyBuy(o app.Overview) string {
	if o.ToBuy == o.Spare {
		return copy.FirstDayBuySpare
	}
	text := ""
	if c, only := onlyForOneCopy(o); only {
		text = copy.OverviewNeeds(c.Name, format.Count(c.Copy))
	} else {
		var needs []string
		if o.Planned > 0 {
			needs = append(needs, copy.OverviewQueueNeeds(format.Count(o.Planned)))
		}
		if o.ForWaiting > 0 {
			needs = append(needs, copy.OverviewWaitingNeeds(format.Count(o.ForWaiting), o.Planned > 0))
		}
		if o.ForCopies > 0 {
			needs = append(needs, format.CountOf(o.ForCopies, "copy is missing", "copies are missing"))
		}
		text = copy.OverviewBuyWhy(strings.Join(needs, ", "), format.Count(o.Blank))
	}
	if o.Spare > 0 {
		text = join(text, copy.OverviewWithSpare)
	}
	return text
}

// newTapeChange counts the time from the change before, unless it is the first one.
func newTapeChange(c app.TapeChange, first bool, before time.Duration, now time.Time) EntryVM {
	tapes := c.Tape
	if c.Blank {
		tapes = copy.OverviewOneBlank
		if !first && c.From == "" {
			tapes = copy.OverviewOtherBlank
		}
	}
	if c.From != "" {
		tapes = copy.OverviewTapeAnd(c.From, tapes)
	}
	when := ""
	if c.In > before {
		when = format.About(c.In - before)
	}

	what := c.Name
	if c.Copy > 1 {
		what = copy.OverviewCopyOf(format.Count(c.Copy), c.Name)
	}
	if c.Blank && c.Tape != "" {
		what = copy.OverviewBecomes(c.Tape, what)
	}
	if c.Trip != nil {
		what += ", " + copy.OverviewForTrip(format.Date(*c.Trip, now))
	}
	e := EntryVM{Title: copy.OverviewNextTapes(tapes, when, first, c.Due), Text: what}
	if c.Due {
		e.Link = ui.Link{Label: copy.OverviewInsertTape, Href: routes.JobInsertTape(c.Job)}
	}
	return e
}
