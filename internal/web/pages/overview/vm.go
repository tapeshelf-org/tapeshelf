package overview

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/jobs"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                                                          layout.ShellVM
	Status, NewDrives, Tiles, Collections, Undecided, Drives, Next templ.Component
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
func countBlank(n int) string   { return format.CountOf(n, "blank tape", "blank tapes") }

func newStatus(o app.Overview, collections int, last scan.Status, now time.Time) StatusVM {
	synced := copy.OverviewNeverSynced
	switch {
	case last.State != scan.Idle:
		synced = copy.OverviewScanning
	case last.FinishedAt != nil:
		// Not "3 min ago", because the page may be open for hours.
		synced = copy.OverviewSynced(format.DateTime(*last.FinishedAt, now))
	}
	return StatusVM{Text: join(format.CountOf(o.Volumes+o.Copies, "tape", "tapes"), format.CountOf(collections, "collection", "collections"), synced)}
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
		text := []string{copy.OverviewNewDriveBeside(strings.Join(others, " and "))}
		for _, t := range d.Tapes {
			generation := format.Generation(t.Generation)
			switch {
			case t.Writes:
				text = append(text, copy.OverviewDriveWrites(generation))
			case t.Reads:
				text = append(text, copy.OverviewDriveReads(generation))
			default:
				text = append(text, copy.OverviewDriveCannotRead(generation))
			}
		}
		one := NewDriveVM{
			ID: newDrivesID + "-" + d.Serial, Title: copy.OverviewNewDriveFound(strings.TrimSpace(d.Vendor+" "+d.Model), format.Generation(d.Generation)),
			Serial: d.Serial, Text: strings.Join(text, " "), SeeURL: routes.Migration(),
		}
		if len(d.Others) > 0 {
			one.Actions = append(one.Actions, ui.Action{
				Label: copy.OverviewNewDriveSwap, Of: d.Model, URL: routes.DriveAdopt(d.Serial), Name: "mode", Value: "replace",
				Target: "#" + newDrivesID, Size: ui.Size40,
			})
		}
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
		if o.Volumes > 0 {
			t.Note = copy.OverviewOnTapeBegun
		}
	}
	return t
}

func waiting(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewWaiting}
	if o.Waiting == 0 {
		t.Value, t.Note = copy.OverviewWaitingNone, copy.OverviewWaitingAllDone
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
		if o.Volumes > 0 {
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
	planned := min(o.Planned, o.Blank)
	if planned == 0 {
		t.Note = copy.OverviewPlannedNone
	} else {
		t.Note = copy.OverviewPlanned(format.Count(planned), planned == o.Blank)
	}
	if o.ToBuy > 0 {
		buy := copy.OverviewBuyMore(format.Count(o.ToBuy))
		if c, only := onlyForOneCopy(o); only {
			buy = copy.OverviewBuyMoreFor(format.Count(o.ToBuy), c.Name)
		}
		t.Note = join(t.Note, buy)
	}
	return t
}

// onlyForOneCopy returns the copy for which the only missing tape is. Without it, there
// would be enough tapes.
func onlyForOneCopy(o app.Overview) (app.MissingCopy, bool) {
	if o.ToBuy != 1 || len(o.MissingCopies) != 1 {
		return app.MissingCopy{}, false
	}
	return o.MissingCopies[0], true
}

// The collections.

func newCollections(all []collection.Collection, list []job.Job, connected []drives.Drive, now time.Time) CollectionsVM {
	vm := CollectionsVM{Note: copy.OverviewCollectionsNote, Link: ui.Link{Label: copy.OverviewManage, Href: routes.Collections()}}
	for _, c := range all {
		vm.Rows = append(vm.Rows, newRow(c, all, list, connected, now))
	}
	return vm
}

func newRow(c collection.Collection, all []collection.Collection, list []job.Job, connected []drives.Drive, now time.Time) RowVM {
	row := RowVM{ID: collectionsID + "-" + c.ID, Name: c.Name, VolumesLabel: copy.OverviewVolumesOf(c.Name), StateVM: newState(c, all, list, now)}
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
		row.Volumes = append(row.Volumes, newVolume(v, connected))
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

func newVolume(v library.Volume, connected []drives.Drive) ui.VolumeProps {
	p := ui.VolumeProps{Title: copy.OverviewVolume(format.Count(v.Number))}
	have, lost, queued := 0, false, ""
	for _, c := range v.Copies {
		switch c.State {
		case library.CopyWritten:
			have++
			p.Code = cmp.Or(p.Code, c.Tape)
			if slices.ContainsFunc(connected, func(d drives.Drive) bool { return d.Loaded != nil && d.Loaded.Tape == c.Tape }) {
				p.State, p.Code, p.NoteStrong = ui.VolumeCurrent, c.Tape, copy.OverviewInDrive
			}
		case library.CopyLost:
			lost = true
		case library.CopyQueued:
			queued = cmp.Or(queued, c.Tape)
		}
	}
	if v.State == library.VolumePlanned {
		p.State, p.Note = ui.VolumePlanned, copy.OverviewVolumeQueued(queued)
		return p
	}

	want := len(v.Copies)
	p.Badge = copy.OverviewCopiesShort(format.Count(have), format.Count(want))
	p.BadgeMeaning = copy.OverviewCopiesOf(format.Count(have), countCopies(want))
	closed := v.State == library.VolumeClosed
	switch {
	case have >= want:
		if want > 1 {
			p.BadgeTone = ui.Ok
		}
	case !lost && !closed:
		p.BadgeMeaning += ", " + copy.OverviewCopyWhenFull
	default:
		p.BadgeTone = ui.Bad
		if queued != "" {
			p.BadgeMeaning += ", " + copy.OverviewCopyQueued
		}
	}

	if have == 0 {
		p.Note, p.BarLabel, p.Fill = copy.OverviewIsLost, copy.OverviewIsLost, ui.FillRed
		return p
	}
	p.Pct = format.Percent(v.Usage.Used(), v.Usage.Capacity)
	p.BarLabel = copy.OverviewFull(strconv.Itoa(p.Pct))
	state := copy.OverviewIsOpen
	if closed {
		state, p.Fill = copy.OverviewIsFull, ui.FillGrey
	}
	p.Note = join(format.Bytes(v.Usage.Used()), state)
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
		if v.State == library.VolumeOpen || v.State == library.VolumePlanned {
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

// copyJob is the kind of a job that makes another copy of a tape. docs/api.md has it.
const copyJob = "copy"

// newState looks for the first of these: a job that has begun, the decision not to
// write, a job in the queue, what waits.
func newState(c collection.Collection, all []collection.Collection, list []job.Job, now time.Time) StateVM {
	var begun []job.Job // of any collection
	var mine, queued, scheduled *job.Job
	for i, j := range list {
		own := j.Collection == c.ID
		switch j.State {
		case job.Queued:
			if own && queued == nil && j.Kind != copyJob {
				queued = &list[i]
			}
		case job.Scheduled:
			if own && scheduled == nil {
				scheduled = &list[i]
			}
		default:
			begun = append(begun, j)
			if own && (mine == nil || mine.State != job.Running && j.State == job.Running) {
				mine = &list[i]
			}
		}
	}

	waits, copies := c.Statistics.WaitingBytes, copiesNote(c)
	switch {
	case mine != nil:
		return stateOfJob(*mine, copies)
	case c.State == collection.Stopped:
		return StateVM{State: copy.OverviewStopped, Note: copy.OverviewStoppedNote, Tone: ui.Muted}
	case queued != nil:
		vm := StateVM{State: copy.OverviewToAdd(format.Bytes(waits)), Tone: ui.Warn, Pill: copy.OverviewQueuedAs(format.Ordinal(queued.Position))}
		if queued.Position <= 1 {
			vm.Pill = copy.OverviewQueuedNext
		}
		vm.Note = join(whyQueued(c, all, *queued, begun), copies)
		return vm
	case c.Kind == collection.Snapshot:
		vm := StateVM{State: copy.OverviewChanged(format.Bytes(waits)), Note: copy.OverviewNoSnapshot}
		if waits == 0 {
			vm.State, vm.Tone = copy.OverviewNoChanges, ui.Ok
		}
		if scheduled != nil && scheduled.ScheduledAt != nil {
			vm.Note = copy.OverviewNextSnapshot(format.Date(*scheduled.ScheduledAt, now), format.RelDate(*scheduled.ScheduledAt, now))
		}
		vm.Note = join(vm.Note, copies)
		vm.Action = ui.Action{Label: copy.OverviewSnapshotNow, Of: c.Name, URL: routes.CollectionSnapshot(c.ID), Target: "#" + collectionsID}
		return vm
	case waits == 0:
		return StateVM{State: copy.OverviewNothingToAdd, Note: copies, Tone: ui.Ok}
	case c.State == collection.Later:
		vm := StateVM{State: copy.OverviewLater, Note: copy.OverviewLaterNote, Tone: ui.Muted}
		vm.Action = ui.Action{Label: copy.OverviewAddToQueue, Of: c.Name, URL: routes.CollectionArchive(c.ID), Name: "force", Value: "true", Target: "#" + collectionsID}
		return vm
	}

	vm := StateVM{State: copy.OverviewToAdd(format.Bytes(waits)), Note: copy.OverviewAnyTime}
	label := copy.OverviewAddToQueue
	if i := slices.IndexFunc(c.Volumes, func(v library.Volume) bool { return v.State == library.VolumeOpen }); i >= 0 {
		vm.Note = copy.OverviewGoesTo(copy.OverviewVolume(format.Count(c.Volumes[i].Number)))
	} else if a := c.Settings.Archive; a != nil && waits < a.StartVolumeAt {
		vm.Note = copy.OverviewBelowThreshold(format.Bytes(a.StartVolumeAt), format.Bytes(a.StartVolumeAt-waits))
		label = copy.OverviewStartNow
	}
	vm.Note = join(vm.Note, copies)
	vm.Action = ui.Action{Label: label, Of: c.Name, URL: routes.CollectionArchive(c.ID), Name: "force", Value: "true", Target: "#" + collectionsID}
	return vm
}

func stateOfJob(j job.Job, copies string) StateVM {
	state, tone, percent := doing(j)
	if working(j) {
		state = copy.OverviewNow(state)
	}
	vm := StateVM{State: state, Tone: tone, Note: j.Title, Link: ui.Link{Label: copy.OverviewOpenJob, Href: routes.Jobs()}}
	if percent != "" {
		vm.State = copy.OverviewAt(state, percent)
	}
	if p := j.Progress; working(j) && percent != "" && p.Remaining > 0 {
		left := copy.JobLeft(format.About(p.Remaining))
		if slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepPending }) {
			left += copy.OverviewThenReadBack
		}
		vm.Note = join(vm.Note, left)
	}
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
	step := jobs.CurrentStep(j).Name
	// Between two steps, the progress is still that of the step before.
	if p := j.Progress; p != nil && p.Total.Bytes > 0 && step != "" {
		percent = strconv.Itoa(format.Percent(p.Done.Bytes, p.Total.Bytes)) + "%"
	}
	if !working(j) {
		return state, tone, percent
	}
	switch step {
	case job.StepPlan:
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

// copiesNote says what happens to the copies that a full volume should have.
func copiesNote(c collection.Collection) string {
	var queued, missing []string // each has the sentence for one
	for _, v := range c.Volumes {
		volume := copy.OverviewVolume(format.Count(v.Number))
		for _, one := range v.Copies {
			switch {
			case v.State == library.VolumePlanned || v.State == library.VolumeReplaced:
			case one.State == library.CopyQueued:
				queued = append(queued, copy.OverviewOneCopyQueued(volume))
			case one.State == library.CopyLost, one.State == library.CopyPlanned && v.State == library.VolumeClosed:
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
	return join(note(queued, copy.OverviewCopiesQueued), note(missing, copy.OverviewCopiesMissing))
}

// namedFolders is how many folders are named.
const namedFolders = 4

func newUndecided(o app.Overview) UndecidedVM {
	if len(o.Undecided) == 0 {
		return UndecidedVM{}
	}
	say := copy.OverviewUndecidedMany
	if len(o.Undecided) == 1 {
		say = copy.OverviewUndecidedOne
	}
	var names []string
	for _, f := range o.Undecided[:min(namedFolders, len(o.Undecided))] {
		names = append(names, f.Name)
	}
	if more := len(o.Undecided) - namedFolders; more > 0 {
		names = append(names, copy.OverviewAndMore(format.Count(more)))
	}
	vm := UndecidedVM{Title: say(format.CountOf(len(o.Undecided), "folder", "folders")), Facts: strings.Join(names, ", ")}
	if o.UndecidedBytes > 0 {
		vm.Facts = join(vm.Facts, format.Bytes(o.UndecidedBytes))
	}
	return vm
}

// The drives.

func newDrives(list []drives.Drive, under []job.Job) DrivesVM {
	var vm DrivesVM
	for i, d := range jobs.NewDrives(list, under).Drives {
		one := DriveVM{DriveVM: d}
		if list[i].State == drives.StateNew {
			one.Tape, one.Code, one.Job = "", "", copy.OverviewNotSetUp
		}
		if at := slices.IndexFunc(under, func(j job.Job) bool { return j.Drive == list[i].Serial && (j.HoldsDrive || j.ID == list[i].Job) }); at >= 0 {
			state, tone, percent := doing(under[at])
			one.Job = copy.OverviewDriveJob(strconv.FormatInt(under[at].ID, 10))
			if percent != "" {
				one.Job += ", " + percent
			}
			if list[i].State != drives.StateGone {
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
		add("job-"+strconv.FormatInt(c.Job, 10), newTapeChange(c, i == 0, before, now))
		before = c.In
	}
	if more := len(o.TapeChanges) - shownEntries; more > 0 {
		vm.More = copy.OverviewMoreTapes(format.CountOf(more, "more tape", "more tapes"))
	}

	if o.ToBuy > 0 {
		text := ""
		if c, only := onlyForOneCopy(o); only {
			text = copy.OverviewNeeds(c.Name, format.Count(c.Copy))
		} else {
			missing := ""
			if n := len(o.MissingCopies); n > 0 {
				missing = format.CountOf(n, "copy is missing", "copies are missing")
			}
			text = copy.OverviewBuyWhy(format.Count(o.Planned), missing, format.Count(o.Blank))
		}
		add("buy", EntryVM{Title: copy.OverviewBuy(countBlank(o.ToBuy)), Text: text})
	} else {
		for _, c := range o.MissingCopies[:min(shownEntries, len(o.MissingCopies))] {
			add("copy-"+c.From, EntryVM{
				Title: copy.OverviewMakeCopy(format.Count(c.Copy), c.Name),
				Link:  ui.Link{Label: copy.OverviewCopyNow, Href: routes.TapeCopy(c.From)},
			})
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
		add("check-"+t.ID, EntryVM{Title: copy.OverviewCheck(volume), Text: text, Action: ui.Action{
			Label: copy.OverviewAddToQueue, Of: t.ID, URL: routes.TapeCheck(t.ID), Target: "#" + nextID, Size: ui.Size32,
		}})
	}
	return vm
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
	if c.Blank {
		what = copy.OverviewBecomes(c.Tape, what)
	}
	if c.Trip != nil {
		what += ", " + copy.OverviewForTrip(format.Date(*c.Trip, now))
	}
	e := EntryVM{Title: copy.OverviewNextTapes(tapes, when, first, c.Due), Text: what}
	switch {
	case c.Due:
		e.Link = ui.Link{Label: copy.OverviewInsertTape, Href: routes.JobInsertTape(c.Job)}
	case first:
		e.Text += ". " + copy.OverviewNotified
	}
	return e
}
