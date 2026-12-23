package collections

import (
	"cmp"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM is the list of collections. Its fragments load themselves.
type PageVM struct {
	Shell           layout.ShellVM
	List, Undecided templ.Component
}

// ListVM has a card for every collection, the oldest first.
type ListVM struct {
	Status string // of those that a job works for, read out when it changes
	Cards  []CardVM
	// Unscanned is above them.
	Unscanned UnscannedVM
}

type CardVM struct {
	ID, Name, Kind        string
	KindTone              ui.Tone
	Folders               []string // the paths that are shown
	MoreFolders           string   // "+ 2 more folders", or ""
	Amounts, Settings     string
	FilesURL, SettingsURL string
	SummaryURL            string   // "" without an exporter
	ItemsURL              string   // where the user chooses items, or "" without a choice
	Later, LaterAmount    string   // what is kept for later, or ""
	Problems              []string // of the folders, from the last scan
	SuggestTwo            *SuggestVM

	State   string
	Tone    ui.Tone
	Note    string // why, or what comes next
	Job     JobVM  // the job that has begun, which has the state and the note then
	Pill    string // the place in the queue
	Links   []ui.Link
	Actions []ui.Action

	VolumesLabel string
	Older        []ui.VolumeProps // complete volumes, folded up if there are many
	OlderLabel   string
	Volumes      []ui.VolumeProps
}

// JobVM is what the job of a collection does and how far it is. It is a fragment inside the
// card, because its progress comes every second, and the list is long. Its State is "" if no
// job of the collection has begun.
type JobVM struct {
	ID          string
	State, Note string
	Tone        ui.Tone
}

// StateClass is the colour of the state.
func (vm JobVM) StateClass() string { return CardVM{Tone: vm.Tone}.StateClass() }

// newJob is about the job of c that has begun, which is in jobs if there is one.
func newJob(c collection.Collection, jobs []job.Job) JobVM {
	vm := JobVM{ID: sse.ID(jobID, c.ID)}
	j := jobOf(c.ID, jobs)
	if j == nil || !begun(*j) {
		return vm
	}
	vm.State, vm.Tone = jobState(*j)
	if done := jobspage.DonePart(*j); done != "" {
		vm.State = copy.CollectionDone(vm.State, done)
	}
	vm.Note = strings.Join(slices.DeleteFunc([]string{jobspage.TitleIn(j.Title, c.Name), jobspage.Left(*j)}, func(s string) bool { return s == "" }), " · ")
	return vm
}

// listFacts are what the cards say besides the collections and their jobs. Each is only
// loaded if a card needs it.
type listFacts struct {
	places    map[string]string // the names of the places, by their ids
	previews  map[string]int64  // the bytes of the previews kept here, by collection
	snapshots map[string]int    // how many each tape has, by its number
	copies    []app.CopyDue     // those that no job makes, with the reason
}

// newList gets all jobs that have not ended, in the order of the queue, what waits without
// a job, and what the last scan could not judge.
func newList(all []collection.Collection, choices map[string]app.ItemChoice, jobs []job.Job, waits []collection.NotQueued, problems []scan.Problem, f listFacts, now time.Time) ListVM {
	var vm ListVM
	var states []string
	for _, c := range all {
		card := newCard(c, all, choices[c.ID], jobs, waits, problems, f, now)
		vm.Cards = append(vm.Cards, card)
		if j := jobOf(c.ID, jobs); j != nil && begun(*j) {
			state, _ := jobState(*j) // without the percentage, which is no news
			states = append(states, copy.CollectionStatus(card.Name, state))
		}
	}
	vm.Status = strings.Join(states, " ")
	return vm
}

func newCard(c collection.Collection, all []collection.Collection, choice app.ItemChoice, jobs []job.Job, waits []collection.NotQueued, problems []scan.Problem, f listFacts, now time.Time) CardVM {
	card := CardVM{
		ID: listID + "-" + c.ID, Name: c.Name, Kind: copy.CollectionKind(string(c.Kind)), KindTone: kindTone(c.Kind),
		Amounts: amounts(c), Settings: settings(c, f),
		FilesURL: routes.CollectionFiles(c.ID), SettingsURL: routes.CollectionSettings(c.ID),
		VolumesLabel: copy.CollectionVolumes(c.Name), SuggestTwo: newSuggestTwo(c.Kind, c.Copies),
	}
	if c.Settings.Exporter != nil {
		card.SummaryURL = routes.CollectionSummary(c.ID)
	}
	if c.Settings.Archive != nil {
		card.ItemsURL = routes.CollectionItems(c.ID)
	}
	for _, f := range c.Folders {
		card.Folders = append(card.Folders, f.Path)
		for _, p := range problems {
			if p.Path == f.Path || strings.HasPrefix(p.Path, f.Path+"/") {
				card.Problems = append(card.Problems, p.Message)
			}
		}
	}
	if n := len(c.Folders); n > 2 {
		card.Folders, card.MoreFolders = card.Folders[:1], copy.CollectionMoreFolders(format.Count(n-1))
	}
	card.state(c, all, jobs, waits, now)
	if choice.Later > 0 {
		card.Later, card.LaterAmount = laterItems(choice.Later), format.Bytes(choice.LaterBytes)
		if choice.Since != nil {
			card.LaterAmount = copy.CollectionNewSince(card.LaterAmount, format.Date(*choice.Since, now))
		}
	}
	card.volumes(c, jobs, f)
	return card
}

func laterItems(n int64) string {
	return copy.CollectionForLater(format.CountOf(n, copy.CollectionItem, copy.CollectionItems))
}

func amounts(c collection.Collection) string {
	if unscanned(c) {
		return ""
	}
	parts := []string{format.Bytes(c.Statistics.Bytes)}
	if c.Kind != collection.Snapshot {
		parts = append(parts, format.CountOf(c.Statistics.Items, copy.CollectionItem, copy.CollectionItems))
	}
	if c.Kind == collection.Photos {
		parts = append(parts, format.CountOf(c.Statistics.Files, copy.CollectionFile, copy.CollectionFileMany))
	}
	return strings.Join(parts, " · ")
}

// unscanned says that no scan has gone through any folder of the collection.
func unscanned(c collection.Collection) bool {
	return c.Statistics.Files == 0 && slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil })
}

// settings has those that tell one collection from another. f has where the copies are and how
// large the previews are; without them, these are left out.
func settings(c collection.Collection, f listFacts) string {
	var parts []string
	if a := c.Settings.Archive; a != nil {
		parts = append(parts, copy.CollectionDepth(format.Count(a.ItemDepth), a.ItemDepth == 1))
		if a.NewItems == collection.ItemsLater {
			parts = append(parts, copy.CollectionNewWait)
		}
		if a.PackBelow == 0 {
			parts = append(parts, copy.CollectionUnpacked)
		}
	}
	if s := c.Settings.Snapshot; s != nil {
		mode := copy.CollectionOnlyDiffs
		if s.Mode == "full" {
			mode = copy.CollectionFullEach
		}
		parts = append(parts, copy.CollectionEvery(format.Count(s.EveryMonths), s.EveryMonths == 1)+", "+mode)
	}
	if p := c.Settings.Photos; p != nil {
		size := ""
		if n := f.previews[c.ID]; n > 0 {
			size = format.Bytes(n)
		}
		parts = append(parts, copy.CollectionPreviews(p.KeepLocal, copy.CollectionKeep(p.KeepLocal), size))
	}
	keeps := []string{copy.CollectionKeeps(copy.CollectionCopies(format.Count(c.Copies), c.Copies == 1))}
	for i, id := range c.CopyPlaces {
		if place := f.places[id]; place != "" && i+2 <= c.Copies {
			keeps = append(keeps, copy.CollectionCopyAt(strconv.Itoa(i+2), place))
		}
	}
	return strings.Join(append(parts, strings.Join(keeps, ", ")), " · ")
}

// jobOf returns the job that matters most for a collection: the one that has begun, or
// else the first in the queue.
func jobOf(id string, jobs []job.Job) *job.Job {
	var first *job.Job
	for i, j := range jobs {
		switch {
		case j.Collection != id:
		case begun(j):
			return &jobs[i]
		case first == nil:
			first = &jobs[i]
		}
	}
	return first
}

func begun(j job.Job) bool { return j.State != job.Queued && j.State != job.Scheduled }

// state says what happens with a collection now, or what it waits for.
func (card *CardVM) state(c collection.Collection, all []collection.Collection, jobs []job.Job, waits []collection.NotQueued, now time.Time) {
	switch c.Kind {
	case collection.Photos:
		card.Links = []ui.Link{{Label: copy.CollectionBrowse, Href: routes.Photos(c.ID)}}
	case collection.Snapshot:
		card.Links = []ui.Link{{Label: copy.CollectionOpen, Href: routes.Snapshots(c.ID)}}
	}
	waiting := c.Statistics.WaitingBytes
	card.State, card.Tone = copy.CollectionNothingNew, ui.Ok
	if c.Statistics.LaterItems > 0 {
		card.State = copy.CollectionNothingWaits // something is new, but nobody has ticked it
	}
	if waiting > 0 {
		card.State, card.Tone = copy.CollectionWaiting(format.Bytes(waiting)), ui.Muted
		if c.Kind == collection.Snapshot {
			card.State = copy.CollectionChanged(format.Bytes(waiting))
		}
	}

	j := jobOf(c.ID, jobs)
	card.Job = newJob(c, jobs)
	switch {
	case j != nil && begun(*j):
		card.State, card.Tone, card.Note = card.Job.State, card.Job.Tone, card.Job.Note
		card.Links = []ui.Link{{Label: copy.CollectionOpenJob, Href: routes.Jobs()}}
	case c.State == collection.Stopped:
		card.State, card.Tone, card.Note = copy.CollectionStopped, ui.Muted, copy.CollectionStoppedNote
	case j != nil && j.State == job.Queued:
		place := queuePlace(j.ID, jobs)
		card.Pill = copy.CollectionQueued(copy.CollectionNext)
		if place > 1 {
			card.Pill = copy.CollectionQueued(format.Ordinal(place))
		}
		if waiting > 0 {
			card.Tone = ui.Warn
		}
		card.Note = queueNote(c, *j, place, all, jobs)
	case c.State == collection.Later:
		card.State, card.Tone, card.Note = copy.CollectionLater, ui.Muted, copy.CollectionLaterNote
	case unscanned(c):
		card.State, card.Tone, card.Note = copy.CollectionUnscanned, ui.Muted, copy.CollectionUnscannedNote
	case j != nil && j.ScheduledAt != nil:
		if c.Kind == collection.Snapshot {
			card.Note = copy.CollectionNextSnap(format.Date(*j.ScheduledAt, now))
		}
	case waiting > 0 && c.Settings.Archive != nil:
		card.Note = waitingFor(c)
		card.Note = cmp.Or(held(waits, c.ID).Note, card.Note)
		if i := slices.IndexFunc(waits, func(n collection.NotQueued) bool { return n.Collection == c.ID }); i >= 0 && waits[i].CanForce() {
			start := jobspage.Archive(waits[i], listID)
			start.Size = ui.Size44
			card.Actions = []ui.Action{start}
		}
	}
}

// StateClass is the colour of the state.
func (card CardVM) StateClass() string {
	if card.Tone == ui.Muted {
		return "soft"
	}
	return "text-" + string(card.Tone)
}

func jobState(j job.Job) (string, ui.Tone) {
	switch j.State {
	case job.Waiting:
		return copy.CollectionJobWaits, ui.Warn
	case job.Paused:
		return copy.CollectionJobPaused, ui.Muted
	case job.Stopped:
		return copy.CollectionJobStopped, ui.Bad
	}
	switch j.Kind { // job.Running or job.Pausing
	case "copy":
		return copy.CollectionCopying, ui.Info
	case "check":
		return copy.CollectionChecking, ui.Info
	}
	return copy.CollectionWriting, ui.Info
}

// queuePlace returns the place of a job among those that wait for a drive, from 1.
func queuePlace(id int64, jobs []job.Job) int {
	place := 0
	for _, j := range jobs {
		if j.State == job.Queued {
			place++
		}
		if j.ID == id {
			break
		}
	}
	return place
}

func queueNote(c collection.Collection, j job.Job, place int, all []collection.Collection, jobs []job.Job) string {
	if c.Statistics.WaitingBytes == 0 || j.Kind == "copy" || j.Kind == collection.SnapshotCopyJob {
		return j.Title
	}
	if a := c.Settings.Archive; j.Automatic && a != nil && a.StartVolumeAt > 0 && c.Statistics.WaitingBytes >= a.StartVolumeAt {
		return copy.CollectionOver(format.Bytes(a.StartVolumeAt))
	}
	if i := slices.IndexFunc(jobs, begun); place == 1 && i >= 0 {
		name := jobs[i].Title
		if k := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == jobs[i].Collection }); k >= 0 {
			name = all[k].Name
		}
		return copy.CollectionStartsAfter(name)
	}
	return ""
}

// held says why what waits in a collection is not in the queue, although there is enough of
// it. It is empty if there is not enough, or if the job is there in a moment.
func held(waits []collection.NotQueued, id string) jobspage.Why {
	i := slices.IndexFunc(waits, func(n collection.NotQueued) bool { return n.Collection == id })
	if i < 0 || waits[i].Reason == collection.NotEnough || waits[i].Reason == collection.NotYet {
		return jobspage.Why{}
	}
	return jobspage.WhyNot(waits[i])
}

// waitingFor says where what waits is going to be, for a collection without a job.
func waitingFor(c collection.Collection) string {
	if v := openVolume(c.Volumes); v != nil {
		return copy.CollectionGoesTo(copy.CollectionVolumeName(v.Numbers()))
	}
	if at := c.Settings.Archive.StartVolumeAt; c.Statistics.WaitingBytes < at {
		return copy.CollectionStartsAt(format.Bytes(at))
	}
	return copy.CollectionEnough
}

func openVolume(all []library.Volume) *library.Volume {
	i := slices.IndexFunc(all, library.Volume.GetsMore)
	if i < 0 {
		return nil
	}
	return &all[i]
}

// shownVolumes is how many of the newest volumes a card always shows. With more, it folds
// up the older ones for which nobody has to do anything.
const shownVolumes = 8

func (card *CardVM) volumes(c collection.Collection, jobs []job.Job, f listFacts) {
	for i, v := range c.Volumes {
		chip := newVolume(c, v, jobs, f)
		complete := v.State == library.VolumeClosed || v.State == library.VolumeReplaced
		if i < len(c.Volumes)-shownVolumes && complete && chip.BadgeTone != ui.Bad && chip.BadgeTone != ui.Warn {
			card.Older = append(card.Older, chip)
		} else {
			card.Volumes = append(card.Volumes, chip)
		}
	}
	if n := len(card.Older); n > 0 {
		card.OlderLabel = copy.CollectionVolumesMore(format.Count(n), n == 1)
	}
	if next, ok := nextVolume(c); ok {
		card.Volumes = append(card.Volumes, next)
	}
}

func newVolume(c collection.Collection, v library.Volume, jobs []job.Job, f listFacts) ui.VolumeProps {
	name := copy.CollectionVolumeName(v.Numbers())
	chip := ui.VolumeProps{Title: name, Large: true}
	first := library.Copy{}
	if len(v.Copies) > 0 {
		first = v.Copies[0]
	}
	// The tape of the first copy that counts, whose Usage the volume has. A lost one is no copy.
	if i := slices.IndexFunc(v.Copies, func(c library.Copy) bool { return c.State == library.CopyWritten }); i >= 0 && v.State != library.VolumePlanned {
		first = v.Copies[i]
	} else if v.OnlyOlder {
		first = v.Older[0].Copy
	}
	if v.State == library.VolumePlanned {
		chip.State, chip.Note = ui.VolumePlanned, copy.CollectionVolumeQueued
		if first.Tape != "" {
			chip.Note = copy.CollectionVolumeQueuedOn(first.Tape)
		}
		return chip
	}
	chip.Code, chip.Fill, chip.BarLabel = first.Tape, ui.FillGrey, copy.CollectionVolumeUsed(name)
	chip.Pct = format.Percent(v.Usage.Used(), v.Usage.Capacity)
	state := copy.CollectionVolumeFull
	switch v.State {
	case library.VolumeOpen:
		state, chip.Fill = copy.CollectionVolumeOpen, ui.FillAccent
		if j := jobOf(c.ID, jobs); j != nil && begun(*j) && slices.Contains(j.Tapes, first.Tape) {
			chip.State = ui.VolumeCurrent
		}
	case library.VolumeReplaced:
		state = copy.CollectionVolumeReplaced
	}
	if v.OnlyOlder {
		state = copy.CollectionVolumeLeft
	}
	chip.Note = copy.CollectionVolumeHas(format.Bytes(v.Usage.Used()), state)
	if v.Chains {
		chip.Note = copy.CollectionVolumeOfSnapshots(chip.Note)
	}
	chip.Badge, chip.BadgeTone = copiesBadge(c, v, f.copies)
	if n := f.snapshots[first.Tape]; v.Chains && n > 0 && (chip.BadgeTone == ui.Muted || chip.BadgeTone == ui.Ok) { // not after a problem
		chip.Badge = copy.CollectionVolumeSnapshots(chip.Badge, format.Count(n), n == 1)
	}
	if empty := v.Empty(); empty != nil {
		chip.Note, chip.Badge = copy.CollectionVolumeEmpty, ""
		if empty.Works {
			chip.Note = copy.CollectionVolumeWritten
		}
	}
	return chip
}

// copiesBadge says how many copies of a volume there are, or which one is missing. That
// one is more important. due are the copies that no job makes, with the reason, or nil if
// nobody has asked.
func copiesBadge(c collection.Collection, v library.Volume, due []app.CopyDue) (string, ui.Tone) {
	if v.State == library.VolumeReplaced {
		return "", ""
	}
	written := v.GoodCopies()
	var missing *library.Copy
	for i, one := range v.Copies {
		number := strconv.Itoa(one.Number)
		switch one.State {
		case library.CopyWritten:
			if one.Incomplete && one.Number > 1 && missing == nil {
				missing = &v.Copies[i]
			}
		case library.CopyLost:
			if v.Chains && written > 0 {
				continue // no copy replaces this tape; the next snapshot begins another one
			}
			return copy.CollectionVolumeCopyLost(number), ui.Bad
		default: // library.CopyQueued, library.CopyPlanned
			if missing == nil {
				missing = &v.Copies[i]
			}
		}
	}
	if missing == nil || written >= c.Copies {
		tone := ui.Muted
		if written > 1 {
			tone = ui.Ok
		}
		return copy.CollectionCopies(format.Count(written), written == 1), tone
	}
	number := strconv.Itoa(missing.Number)
	switch {
	case missing.Works:
		return copy.CollectionVolumeCopyMaking(number), ui.Warn
	case missing.Incomplete:
		return copy.CollectionVolumeCopyBegun(number), ui.Warn
	case missing.State == library.CopyQueued:
		return copy.CollectionVolumeCopyQueued(number, missing.Tape), ui.Warn
	case v.State == library.VolumeOpen:
		return copy.CollectionVolumeCopyLater(number), ui.Muted
	}
	if jobspage.NeedsBlank(due, c.ID, v, missing.Number) {
		return copy.CollectionVolumeCopyNeedsBlank(number), ui.Bad
	}
	return copy.CollectionVolumeCopyMissing(number), ui.Bad
}

// nextVolume describes the volume after the last one, if the settings say when it begins.
func nextVolume(c collection.Collection) (ui.VolumeProps, bool) {
	a := c.Settings.Archive
	if a == nil || c.State == collection.Stopped || len(c.Folders) == 0 {
		return ui.VolumeProps{}, false
	}
	number := 1
	if n := len(c.Volumes); n > 0 {
		if c.Volumes[n-1].State == library.VolumePlanned {
			return ui.VolumeProps{}, false
		}
		number = c.Volumes[n-1].Number + 1
	}
	next := ui.VolumeProps{Title: copy.CollectionVolumeName(strconv.Itoa(number)), State: ui.VolumePlanned, Large: true}
	switch open := openVolume(c.Volumes); {
	case open != nil:
		next.Note = copy.CollectionVolumeAfter(copy.CollectionVolumeName(open.Numbers()))
	case c.State == collection.Later:
		next.Note = copy.CollectionVolumeAfterOther
	case c.Statistics.WaitingBytes == 0 && a.NewItems == collection.ItemsLater:
		next.Note = copy.CollectionVolumeNextTick
	case c.Statistics.WaitingBytes < a.StartVolumeAt:
		next.Note = copy.CollectionVolumeAt(format.Bytes(a.StartVolumeAt))
	case c.Statistics.WaitingBytes > 0:
		next.Note = copy.CollectionVolumeEnough
	default:
		next.Note = copy.CollectionVolumeNextItem
	}
	return next, true
}

// UndecidedVM has the folders that belong to nobody, and those that are left out.
type UndecidedVM struct {
	ID           string
	None         string // in place of Rows, if there are none
	Rows         []UndecidedRowVM
	LeftOut      []LeftOutVM
	LeftOutLabel string
	More         string // how many folders are not in Rows
	// Loose is about the files directly in the storage folder, for which there is no button.
	Loose string
}

type UndecidedRowVM struct {
	ID, Path, Amounts, Note string
	Add                     []ui.Action
	NewURL                  string
	LeaveOut                ui.Action

	// What only another page has; see UndecidedOn.
	Choose *ui.DialogBtnProps // in place of Add and NewURL
	Guess  string
	Scan   *ui.Action // for a folder that a scan leaves out until somebody asks for it
}

type LeftOutVM struct {
	ID, Path string
	PutBack  ui.Action
}

// The fields of the list of folders that are left out, and of the patterns of names.
const (
	fieldLeaveOut      = "leave_out"
	fieldPutBack       = "put_back"
	fieldAddPattern    = "add_pattern"
	fieldRemovePattern = "remove_pattern"
)

// UndecidedOn makes the list for a page. id is the name of its fragment, which the buttons
// change. The page can then add to the rows what only it has.
func UndecidedOn(id string, u collection.Unassigned, all []collection.Collection, excluded []string) UndecidedVM {
	vm := UndecidedVM{ID: id, None: copy.CollectionUndecidedNone}
	if u.More > 0 {
		vm.More = copy.CollectionUndecidedMore(format.Count(u.More), u.More == 1)
	}
	if n := u.Loose.Files; n > 0 {
		vm.Loose = copy.CollectionUndecidedLoose(folderAmounts(n, u.Loose.Bytes), n == 1)
	}
	change := func(label, field, path string) ui.Action {
		return ui.Action{Label: label, Of: format.Path(path), URL: routes.Exclusions(), Method: "PUT", Name: field, Value: path, Target: "#" + id}
	}
	for _, f := range u.Folders {
		row := UndecidedRowVM{
			ID: id + "-" + url.PathEscape(f.Path), Path: format.Path(f.Path), Amounts: copy.CollectionNewUnscanned,
			NewURL:   routes.CollectionNewWith(f.Path),
			LeaveOut: change(copy.CollectionUndecidedLeaveOut, fieldLeaveOut, f.Path),
		}
		if f.Amount != nil {
			row.Amounts = folderAmounts(f.Amount.Files, f.Amount.Bytes)
		}
		if !f.Whole {
			row.Note = copy.CollectionUndecidedRest
		}
		for _, c := range all {
			if c.State != collection.Stopped {
				row.Add = append(row.Add, ui.Action{
					Label: c.Name, Of: format.Path(f.Path), URL: routes.CollectionFolders(c.ID), Name: fieldFolder, Value: f.Path, Target: "#" + id,
				})
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	for _, path := range excluded {
		vm.LeftOut = append(vm.LeftOut, LeftOutVM{
			ID: id + "-out-" + url.PathEscape(path), Path: format.Path(path), PutBack: change(copy.CollectionUndecidedPutBack, fieldPutBack, path),
		})
	}
	vm.LeftOutLabel = copy.CollectionUndecidedLeftOut(format.Count(len(excluded)), len(excluded) == 1)
	return vm
}

func folderAmounts(files, bytes int64) string {
	size := format.Bytes(bytes)
	if files == 0 && bytes > 0 { // nobody has counted them
		return size
	}
	return size + " · " + format.CountOf(files, copy.CollectionFile, copy.CollectionFileMany)
}

// NewPageVM is the page with the form for a new collection, which is a fragment.
type NewPageVM struct {
	Shell layout.ShellVM
	Form  templ.Component
}

// NewVM is the form. Everything that somebody has typed is in it again.
type NewVM struct {
	URL, CancelURL string
	Kinds          []KindVM
	Fields         FieldsVM
	Folders        []FolderVM // chosen
	MoreFolders    []FolderVM // those that nobody has
	FolderError    string
	// OtherID is another one for each number of folders, so that the field is empty again
	// after its folder has got a line.
	OtherID   string
	Add       ui.Action
	TapesOpen bool // because an error is there
	// SuggestTwo is for the kinds Archive and Photos, which have the same suggestion.
	SuggestTwo  *SuggestVM
	Preview     PreviewVM
	ShowPreview ui.Action
}

type FolderVM struct {
	ID, Path, Note string
	Bad            bool
}

// PreviewVM is what the settings in the form would do.
type PreviewVM struct {
	Text  string // instead of numbers, or about them
	Facts []FactVM
}

type FactVM struct{ Label, Value string }

// folder is what is known about a folder that is chosen. Without a node, and if it is not
// missing, nobody could look.
type folder struct {
	path    string
	node    *storage.Node
	missing bool
}

func newNew(v url.Values, chosen []folder, undecided []collection.UnassignedFolder, all []collection.Collection, preview *app.CollectionPreview, wrong problem) NewVM {
	used, names := map[string][]string{}, map[string]string{}
	for _, c := range all {
		used[string(c.Colour)] = append(used[string(c.Colour)], c.Name)
		names[c.ID] = c.Name
	}
	vm := NewVM{
		URL: routes.Collections(), CancelURL: routes.Collections(),
		Kinds: newKinds(kindOf(v)), Fields: newFields(newID, v, used, wrong),
		FolderError: wrong.in(fieldFolder, ""),
		OtherID:     newID + "-other-" + strconv.Itoa(len(chosen)),
		Preview:     newPreview(preview, kindOf(v)),
		SuggestTwo:  newSuggestTwo(collection.Archive, 1),
	}
	if preview == nil && len(chosen) > 0 { // there was an error
		vm.Preview.Text = copy.CollectionPreviewStale
	}
	act := func(label, value string) ui.Action {
		return ui.Action{Label: label, URL: routes.CollectionPreview(), Name: "button", Value: value, Target: "#" + newID}
	}
	vm.Add = act(copy.CollectionNewOtherAdd, "add")
	vm.ShowPreview = act(copy.CollectionPreviewShow, "preview")
	if preview != nil {
		vm.ShowPreview.Label = copy.CollectionPreviewAgain
	}
	for _, f := range []FieldVM{vm.Fields.Copies, vm.Fields.Depth, vm.Fields.Pack, vm.Fields.PackMax, vm.Fields.Start, vm.Fields.KeepOpen, vm.Fields.Fill} {
		vm.TapesOpen = vm.TapesOpen || f.Error != ""
	}
	for _, f := range chosen {
		vm.Folders = append(vm.Folders, newFolder(f, names))
	}
	for _, f := range undecided {
		if !slices.ContainsFunc(chosen, func(c folder) bool { return c.path == f.Path }) {
			row := FolderVM{ID: folderID(f.Path), Path: f.Path, Note: copy.CollectionNewUnscanned}
			if f.Amount != nil {
				row.Note = folderAmounts(f.Amount.Files, f.Amount.Bytes)
			}
			vm.MoreFolders = append(vm.MoreFolders, row)
		}
	}
	return vm
}

func folderID(path string) string { return newID + "-" + url.PathEscape(path) }

func newFolder(f folder, names map[string]string) FolderVM {
	vm := FolderVM{ID: folderID(f.path), Path: f.path}
	if f.missing {
		vm.Note, vm.Bad = copy.CollectionNewFolderGone, true
		return vm
	}
	if f.node == nil {
		return vm
	}
	parts := []string{copy.CollectionNewUnscanned}
	if t := f.node.Totals; t != nil {
		parts[0] = folderAmounts(t.Files, t.Bytes)
	}
	name := func(id string) string { return cmp.Or(names[id], id) }
	switch inside := f.node.CollectionsInside; {
	case f.node.Collection != "":
		vm.Bad = true
		parts = append(parts, copy.CollectionNewFolderOf(name(f.node.Collection)))
	case len(inside) > 0:
		var others []string
		for _, id := range inside {
			others = append(others, name(id))
		}
		parts = append(parts, copy.CollectionNewFolderAround(strings.Join(others, ", ")))
	default:
		parts = append(parts, copy.CollectionNewFolderFree)
	}
	vm.Note = strings.Join(parts, " · ")
	return vm
}

// parent returns the folder around one.
func parent(folder string) string { return path.Dir(folder) }

func newPreview(p *app.CollectionPreview, kind collection.Kind) PreviewVM {
	if p == nil || len(p.Folders) == 0 {
		return PreviewVM{Text: copy.CollectionPreviewEmpty}
	}
	var vm PreviewVM
	add := func(label, value string) { vm.Facts = append(vm.Facts, FactVM{label, value}) }
	if p.Files != nil && p.Bytes != nil {
		files := format.CountOf(*p.Files, copy.CollectionFile, copy.CollectionFileMany)
		add(copy.CollectionPreviewFiles, copy.CollectionPreviewAmount(files, format.Bytes(*p.Bytes)))
		switch {
		case p.Waiting == nil:
		case p.Later != nil && *p.Later > 0:
			add(copy.ChooseNow, format.Bytes(*p.Waiting))
			add(copy.ChooseLater, format.Bytes(*p.Later))
		case *p.Waiting != *p.Bytes:
			add(copy.CollectionPreviewWaiting, format.Bytes(*p.Waiting))
		}
	}
	if kind != collection.Snapshot { // which has neither items nor packs
		if p.Items != nil {
			items := format.Count(*p.Items)
			if p.Marked != nil && *p.Marked > 0 {
				items = copy.CollectionPreviewMarked(items, format.Count(*p.Marked))
			}
			add(copy.CollectionPreviewItems, items)
		}
		if p.LargestItem != nil {
			add(copy.CollectionPreviewLargest, format.Bytes(*p.LargestItem))
		}
		if p.Packed != nil && p.Packs != nil && *p.Packs > 0 {
			files := format.CountOf(*p.Packed, copy.CollectionFile, copy.CollectionFileMany)
			add(copy.CollectionPreviewPacks, copy.CollectionPreviewInPacks(files, format.CountOf(*p.Packs, copy.CollectionPreviewPack, copy.CollectionPreviewPackN)))
		}
	}
	if p.TapesNeeded != nil && p.Generation > 0 {
		tapes := format.CountOf(*p.TapesNeeded, copy.CollectionPreviewTape, copy.CollectionPreviewTapeN)
		add(copy.CollectionPreviewTapes, copy.CollectionPreviewNeeds(tapes, format.Generation(p.Generation)))
	}
	switch {
	case len(vm.Facts) == 0:
		vm.Text = copy.CollectionPreviewUnknown
	case !p.Exact():
		vm.Text = copy.CollectionPreviewGuess
	}
	return vm
}
