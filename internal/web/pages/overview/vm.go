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
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                                                                     layout.ShellVM
	Status, Decisions, NewDrives, Tiles, Collections, Undecided, Drives, Next templ.Component
	Buffer, Away                                                              templ.Component
	// FirstDay is nil, except on the first day.
	FirstDay templ.Component
}

// StatusVM is the line under the title.
type StatusVM struct {
	Text string
	// NoChanges leaves out the link to what has changed since the last tape.
	NoChanges bool
}

// DecisionsVM has a box for each job that asks about the tape in its drive, and the card of the page Problems for
// each tape without an end of data. There is usually none.
type DecisionsVM struct {
	Label  string
	Jobs   []DecisionVM
	NoEnds []jobs.ProblemVM
}

type DecisionVM struct {
	ID, Job, Tape string
	Link          ui.Link
}

// newDecisions gets the requests of the jobs that ask.
func newDecisions(all []app.TapeRequest, noEnds []app.Problem, now time.Time) DecisionsVM {
	vm := DecisionsVM{Label: copy.JobWaitsForAnswer, NoEnds: jobs.NoEnds(noEnds, now)}
	if len(noEnds) > 0 {
		vm.Label = copy.Problems
	}
	for _, r := range all {
		q := jobs.NewQuestion(r, decisionID)
		if q == nil {
			continue // somebody has taken out the tape, and the job asks for another one in a moment
		}
		number := strconv.FormatInt(r.Job.ID, 10)
		vm.Jobs = append(vm.Jobs, DecisionVM{
			ID: decisionID + "-" + number, Job: copy.OverviewAsks(r.Job.Title, number), Tape: copy.OverviewAsksAbout(q.Name, q.Files),
			Link: jobs.TapeLink(r.Job),
		})
	}
	return vm
}

// NewDrivesVM has a banner for each drive that waits for a decision. There is usually
// none.
type NewDrivesVM struct{ Drives []NewDriveVM }

type NewDriveVM struct {
	Warn                    string // what it cannot do, or ""
	ID, Title, Serial, Text string
	SeeURL                  string
	// Choose leads to the card of the drive on the page Drives, if SeeURL does not. Whether it replaces
	// another one is only decided there, beside what that closes for good.
	Choose  ui.Link
	Actions []ui.Action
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
	Status string         // one sentence for each job, read out when it changes
	Drives []jobs.DriveVM // Job also has how much is done
	Insert string         // that the first tape is missing, or ""
}

// NextVM is what somebody has to do.
type NextVM struct {
	Entries []EntryVM
	More    string // how many more tapes the queue needs, or ""
	None    string // in place of Entries
}

// noneNext is what to say if nobody has to do anything.
func noneNext(o app.Overview) string {
	if o.Unscanned > 0 {
		return copy.OverviewNextUnseen
	}
	return copy.OverviewNextNone
}

type EntryVM struct {
	ID, Title, Text string
	Link            ui.Link
	Action          ui.Action // without a Label for none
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
		at := format.DateTime(*last.FinishedAt, now)
		synced = copy.OverviewSynced(at)
		if n := len(last.Problems) + last.MoreProblems; n > 0 { // also if the scan is complete
			synced = copy.OverviewSyncedPartly(at, format.CountOf(n, "problem", "problems"))
		}
	}
	return StatusVM{Text: format.Dots(format.CountOf(o.Volumes+o.Copies+o.Begun, "tape", "tapes"), format.CountOf(o.Collections, "collection", "collections"), synced)}
}

// The banner for a new drive.

func newNewDrives(all []app.NewDrive) NewDrivesVM {
	var vm NewDrivesVM
	var list []drives.Drive
	for _, d := range all {
		list = append(list, d.Drive)
	}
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
			ID: newDrivesID + "-" + d.Serial, Title: copy.OverviewNewDriveFound(format.DriveName(d.Drive, list)),
			Serial: d.Serial, Text: strings.Join(text, " "), Warn: strings.Join(warn, " "), SeeURL: routes.DriveCard(d.Serial),
		}
		switch {
		case len(d.Others) == 0: // no drive gets jobs, so this closes no tape
			one.Actions = []ui.Action{{
				Label: copy.SettingsDriveUse, Of: d.Model, URL: routes.DriveAdopt(d.Serial), Name: "mode", Value: string(app.AdoptReplace),
				Target: "#" + newDrivesID, Size: ui.Size40,
			}}
		case d.HasPlan:
			one.Choose = ui.Link{Label: copy.OverviewNewDriveChoose, Href: one.SeeURL}
		}
		if d.HasPlan {
			one.SeeURL = routes.MigrationTo(int(d.Generation))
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
		if o.Volumes+o.Begun > 0 {
			t.Note = copy.OverviewOnTapeBegun
		}
		if o.NoneLeft {
			t.Value, t.Note = copy.OverviewOnTapeNoneLeft, copy.OverviewNoneLeft
		}
	}
	return t
}

func waiting(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewWaiting}
	if o.Waiting == 0 {
		t.Value, t.Note = copy.OverviewWaitingNone, copy.OverviewWaitingAllDone
		switch {
		case o.Unscanned > 0:
			t.Value, t.Note = copy.OverviewWaitingUnknown, copy.SomeUnscanned
			if o.Later > 0 {
				t.Note = format.Dots(t.Note, copy.OverviewWaitingLater(copy.AtLeast(format.Bytes(o.Later))))
			}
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
		t.Note = format.Dots(t.Note, copy.OverviewNewVolumes(format.CountOf(o.NewVolumes, "new volume", "new volumes")))
	}
	return partly(t, o)
}

// partly is for the amount of what waits. While a folder was not scanned, it is only what is known.
func partly(t ui.TileProps, o app.Overview) ui.TileProps {
	if o.Unscanned > 0 {
		t.Value, t.Note = copy.AtLeast(t.Value), format.Dots(t.Note, copy.SomeUnscanned)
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
		if o.NoneLeft {
			t.Note = copy.OverviewNoneLeft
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
		t.Note = format.Dots(t.Note, copy.OverviewOnePlace(format.Bytes(o.OnlyAtHome)))
	}
	return t
}

func blankTapes(o app.Overview) ui.TileProps {
	t := ui.TileProps{Label: copy.OverviewBlank, Value: format.Count(o.Blank)}
	if o.NotCounted {
		t.Value, t.Note = copy.OverviewNotCounted, format.Dots(notCounted(o.Blank, o.InDrives), copy.OverviewNobodyCounted)
		if n := o.Needed(); n > 0 {
			t.Note = format.Dots(t.Note, copy.OverviewTapesNeeded(format.Count(n)))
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
		t.Note = format.Dots(t.Note, buy)
	}
	t.Note = format.Dots(notCounted(o.Blank, o.InDrives), t.Note)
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
	known    jobs.Known
	drives   []drives.Drive
	previews *preview.Status // nil if this instance makes none
	// snapshots are how many each tape has, by its number. They are only loaded if a collection
	// of snapshots has a volume.
	snapshots map[string]int
}

func newCollections(d rowData) CollectionsVM {
	vm := CollectionsVM{Note: copy.OverviewCollectionsNote, Link: ui.Link{Label: copy.OverviewManage, Href: routes.Collections()}}
	for _, c := range d.known.All {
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
		row.Volumes = append(row.Volumes, newVolume(c, v, d))
	}
	// There is little room, so only a volume that needs more waiting is here.
	if next, ok := d.known.NextVolume(c); ok && next.ByAmount {
		row.Volumes = append(row.Volumes, ui.VolumeProps{Title: next.Title, State: ui.VolumePlanned, Note: next.Note})
	}
	if c.Kind != collection.Snapshot {
		if written == 0 {
			facts = append(facts, copy.OverviewNew)
		} else {
			facts = append(facts, countVolumes(written))
		}
	}
	switch size := format.Bytes(c.Statistics.Bytes); {
	case d.known.Scanning || jobs.NeverScanned(c): // the state has it, or nobody knows it
	case c.Unscanned():
		facts = append(facts, copy.ScanSoFar(size))
	default:
		facts = append(facts, size)
	}
	if c.Copies > 1 {
		facts = append(facts, copy.OverviewKeeps(countCopies(c.Copies)))
	}
	row.Facts = format.Dots(facts...)
	return row
}

// newVolume has how many copies there are, and in words what becomes of the others.
func newVolume(c collection.Collection, v library.Volume, d rowData) ui.VolumeProps {
	s := d.known.Volume(c, v)
	p := ui.VolumeProps{Title: s.Title, Code: s.Tape, Note: format.Dots(s.Used, s.Is), Pct: s.Pct, Fill: s.Fill, BarLabel: copy.OverviewFull(strconv.Itoa(s.Pct))}
	if s.Planned {
		p.State, p.BarLabel = ui.VolumePlanned, ""
		return p
	}
	if s.Used == "" {
		p.BarLabel = s.Is
	}
	if i := slices.IndexFunc(v.Copies, func(one library.Copy) bool {
		return one.State == library.CopyWritten && slices.ContainsFunc(d.drives, func(d drives.Drive) bool { return d.Loaded != nil && d.Loaded.Tape == one.Tape })
	}); i >= 0 {
		p.State, p.Code, p.NoteStrong = ui.VolumeCurrent, v.Copies[i].Tape, copy.OverviewInDrive
	}
	p.Badge = copy.OverviewCopiesShort(format.Count(s.Have), format.Count(s.Want))
	p.BadgeMeaning, p.BadgeTone, p.BadgeURL = copy.OverviewCopiesOf(format.Count(s.Have), countCopies(s.Want)), s.CopyTone(), s.CopyURL()
	if lacks := s.CopyText(); lacks != "" {
		p.BadgeMeaning += ", " + lacks
	}
	if n := d.snapshots[p.Code]; v.Chains && n > 0 {
		// The number of snapshots says more than "open", and the bar says how full it is.
		snaps := format.CountOf(n, copy.OverviewSnap, copy.OverviewSnaps)
		if p.Note = format.Dots(s.Used, s.Is, snaps); v.State == library.VolumeOpen {
			p.Note = format.Dots(s.Used, snaps)
		}
	}
	if p.NoteStrong != "" {
		p.Note = cmp.Or(s.Used, s.Is) + " · "
	}
	return p
}

// newState adds to what every page says about a collection what only this row has: how far the
// previews are, and the copies, because the chip of a volume has only their number.
func newState(c collection.Collection, d rowData) StateVM {
	s := d.known.State(c, collectionsID)
	vm := StateVM{State: s.State, Tone: s.Tone, Pill: s.Place, Link: s.Link, Action: s.Action}
	previews := ""
	if c.Kind == collection.Photos && c.State == collection.Active && c.Statistics.WaitingBytes > 0 && s.Link.Label == "" {
		previews = previewsNote(c, d.previews)
	}
	notes := []string{s.Note, previews}
	for _, note := range d.known.CopyNotes(c, true) {
		notes = append(notes, copy.CollectionVolumesLack(note.Volumes, note.Copy))
	}
	vm.Note = format.Dots(notes...)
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

func working(j job.Job) bool { return j.State == job.Running && !j.Cancelling }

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
		vm.Facts = format.Dots(vm.Facts, format.Bytes(u.Bytes))
	}
	if slices.ContainsFunc(u.Folders, func(f collection.UnassignedFolder) bool { return f.Amount == nil }) {
		vm.Facts = format.Dots(vm.Facts, copy.ChangesUndecidedSizes)
	}
	return vm
}

// The drives.

func newDrives(list []drives.Drive, hub remote.HubState, under []job.Job, now time.Time) DrivesVM {
	vm := DrivesVM{Drives: jobs.NewDrives(list, hub, under, now, drivesID).Drives}
	for i := range vm.Drives {
		if at := slices.IndexFunc(under, func(j job.Job) bool { return j.ID == list[i].Job || j.Holds(list[i].Serial) }); at >= 0 {
			if percent := jobs.DonePart(under[at]); percent != "" {
				vm.Drives[i].Job += ", " + percent
			}
		}
	}
	var states []string
	for _, j := range under {
		state, _ := jobs.Work(j, "")
		states = append(states, copy.JobStatus(j.Title, state))
	}
	vm.Status = cmp.Or(strings.Join(states, " "), copy.JobsNone)
	return vm
}

// What comes next.

// shownEntries is how many entries there are of each sort.
const shownEntries = 3

func newNext(o app.Overview, now time.Time) NextVM {
	vm := NextVM{None: noneNext(o)}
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
			Label: copy.TapeCheckAdd, Of: t.ID, URL: routes.TapeCheck(t.ID), Target: "#" + nextID, Size: ui.Size32,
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
		text = format.Dots(text, copy.OverviewWithSpare)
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
	if c.Blank && c.Tape != "" && !c.Asks {
		what = copy.OverviewBecomes(c.Tape, what)
	}
	if c.Trip != nil {
		what += ", " + copy.OverviewForTrip(format.Date(*c.Trip, now))
	}
	e := EntryVM{Title: copy.OverviewNextTapes(tapes, when, first, c.Due), Text: what}
	if c.Due {
		e.Link = ui.Link{Label: copy.JobOpenInsert, Href: routes.JobInsertTape(c.Job)}
	}
	if c.Asks {
		e.Title, e.Link.Label = copy.OverviewNextDecide, copy.DecideTape
	}
	return e
}
