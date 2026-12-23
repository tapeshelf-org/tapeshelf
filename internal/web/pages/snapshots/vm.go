package snapshots

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/files"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// pageData is what the page shows.
type pageData struct {
	collection *collection.Collection
	all        app.Snapshots
	tapes      []library.Tape
	places     []library.Place
	trips      []library.Trip
	root       string // the storage folder
	want       wanted
	now        time.Time
}

// PageVM is the whole page.
type PageVM struct {
	Shell   layout.ShellVM
	Changed templ.Component

	Name, Intro string
	URL         string // of this page, to load it again
	Take        ui.Action
	// Status is what keeps the next snapshot away, or that a job takes one. Its title is empty if
	// there is nothing to say.
	Status StatusVM
	// Others say the same about the other chains, which follow the first one.
	Others   []StatusVM
	Empty    string    // if there is no chain and the status does not say why
	Chains   []ChainVM // the newest volume first
	Restore  *RestoreVM
	Settings SettingsVM
	Risk     RiskVM
}

// RiskVM says what would be lost with one tape. Its text is "" if every snapshot is on two.
type RiskVM struct{ Title, Text string }

type StatusVM struct {
	ID          string
	Kind        ui.BoxKind
	Title, Text string
	Pill        string
	PillTone    ui.Tone
	Links       []ui.Link
}

// ChainVM is the snapshots on one tape.
type ChainVM struct {
	ID         string
	Name       string // of the volume
	Copy       string // such as "copy 2", or "" for the first one
	Tape, URL  string
	Used       string
	Pill, Note string // what is wrong with the tape, or ""
	PillTone   ui.Tone
	Parts      []PartVM
	PartsLabel string // the bar in words
	Legend     []LegendVM
	Pace       string // only of the tape that the next one goes to
	NextVolume string // after Pace
	Rows       []RowVM
}

// Label tells the chains of one volume apart.
func (vm ChainVM) Label() string {
	if vm.Copy == "" {
		return vm.Name
	}
	return vm.Name + ", " + vm.Copy
}

// PartKind is the colour of a part of the bar.
type PartKind string

const (
	PartFull    PartKind = "full"
	PartChanges PartKind = "changes"
	PartNext    PartKind = "next"
)

// PartVM is one snapshot in the bar. X and Width are such as "21.47%".
type PartVM struct {
	Kind     PartKind
	X, Width string
	Title    string
}

type LegendVM struct {
	Kind PartKind
	Text string
}

type RowVM struct {
	ID               string
	Day              string
	Full             bool
	Written          string
	Changed, Deleted []NumberVM
	Files            []NumberVM
	Restore          string // link to this page with the snapshot in the form
}

// NumberVM is a number of files, which leads to the list of them.
type NumberVM struct {
	Text  string
	URL   string // "" without any
	Title string // more than Text for somebody who does not see the row
}

// RestoreVM is the form. It asks for PlanVM, which has the button for the restore.
type RestoreVM struct {
	Page, URL string // of the page, and of the plan
	AsOf      []OptionVM
	Folders   []OptionVM
	Note      string // if the address has a time without a snapshot
	Find      string // where to look for a single file
	Plan      *ui.LazyProps
}

type OptionVM struct {
	ID, Value, Label string
	Selected         bool
}

// PlanVM is what comes back from a snapshot, what that takes, and where it goes.
type PlanVM struct {
	PageURL string // the page with this choice
	Title   string
	Needs   files.RestorePlanVM
	// The rest is empty if nothing can come back.
	To     string
	Fields []FieldVM // of the request for the restore
	Queue  ui.Action
	Others string // the page that can restore a part of it, or to another place
}

type FieldVM struct{ Name, Value string }

type SettingsVM struct {
	URL     string
	Folders []string
	Every   string
	Write   string
	Copies  string
	Before  string // "" for nothing
	Next    string // when the next snapshot begins by itself
}

func newPage(d pageData) PageVM {
	c, all, now := d.collection, d.all, d.now
	set := collection.SnapshotSettings{EveryMonths: 1}
	if c.Settings.Snapshot != nil {
		set = *c.Settings.Snapshot
	}
	full := set.Mode == collection.SnapshotFull
	every := copy.SnapshotsEvery(format.Count(set.EveryMonths), set.EveryMonths == 1)
	vm := PageVM{
		Name: c.Name, Intro: copy.SnapshotsIntro(every, full), URL: routes.Snapshots(c.ID),
		Take: ui.Action{
			Label: copy.SnapshotsTake, URL: routes.CollectionSnapshot(c.ID), Target: "#" + changedID, Kind: ui.BtnPrimary, Size: ui.Size44,
			Disabled: all.Job != nil || c.State == collection.Stopped, // Status says why
		},
		Status: newStatus(d),
		Settings: SettingsVM{
			URL: routes.CollectionSettings(c.ID), Every: every, Write: copy.SnapshotsOnlyChanges, Before: set.PreCommand, Next: copy.SnapshotsNoNext,
		},
	}
	if d.want.asOf != "" {
		vm.URL = routes.SnapshotsFolder(c.ID, d.want.asOf, files.FolderField(d.want.folder))
	}
	if full {
		vm.Settings.Write = copy.SnapshotsFullEach
	}
	switch {
	case all.Next != nil:
		vm.Settings.Next = format.DateTime(all.Next.At, now)
	case all.Job != nil:
		vm.Settings.Next = copy.SnapshotsNextAfter
	}
	for _, f := range c.Folders {
		vm.Settings.Folders = append(vm.Settings.Folders, format.Path(f.Path))
	}
	vm.Settings.Copies = newCopies(d)

	if len(all.Taken) == 0 {
		if vm.Status.Title == "" {
			vm.Empty = copy.SnapshotsFirst
		}
		return vm
	}
	vm.Chains = newChains(d, set.EveryMonths)
	vm.Restore = newRestore(d)
	vm.Others, vm.Risk = newOthers(d), newRisk(d)
	return vm
}

// newOthers says why other chains do not have the newest snapshot.
func newOthers(d pageData) (all []StatusVM) {
	if j := d.all.CopyJob; j != nil {
		vm := StatusVM{ID: "snapshots-copy-job", Kind: ui.BoxInfo, Title: copy.SnapshotsCopyJob, Text: copy.SnapshotsCopyJobNote, Pill: copy.SnapshotsJobQueued, PillTone: ui.Muted}
		if j.State != job.Queued {
			vm.Pill, vm.PillTone = jobs.StateOf(*j)
		}
		if w := j.Wait; j.State == job.Waiting && w != nil && (w.Reason == job.ReasonTape || w.Reason == job.ReasonBlankTape) {
			vm.Kind, vm.Links = ui.BoxWarn, []ui.Link{{Label: copy.SnapshotsInsert, Href: routes.JobInsertTape(j.ID)}}
		}
		vm.Links = append(vm.Links, ui.Link{Label: copy.SnapshotsJobs, Href: routes.Jobs()})
		return []StatusVM{vm}
	}
	for _, due := range d.all.Copies {
		why, number := jobs.WhyNoChain(due), format.Count(due.Copy)
		all = append(all, StatusVM{
			ID: "snapshots-copy-" + number, Kind: ui.BoxWarn, Title: copy.SnapshotsCopyMissing(number), Text: copy.SnapshotsCopyMissingNote(why.Note),
			Pill: why.Short, PillTone: why.Tone, Links: []ui.Link{{Label: copy.SnapshotsJobs, Href: routes.Jobs()}},
		})
	}
	return all
}

// newRisk counts the snapshots that are on one tape only.
func newRisk(d pageData) RiskVM {
	taken, only, on := d.all.Taken, 0, map[string]bool{}
	for _, s := range taken {
		var usable []string
		for _, tape := range tapesWith(s) {
			if tapeOf(d.tapes, tape).Condition == library.OK {
				usable = append(usable, tape)
			}
		}
		if len(usable) == 1 {
			only++
			on[usable[0]] = true
		}
	}
	switch newest := taken[0].Tape; {
	case only == 0:
		return RiskVM{}
	case d.collection.Copies < 2 && !hasCopy(d):
		if tapeOf(d.tapes, newest).Condition != library.OK {
			return RiskVM{} // the chain says so
		}
		n := len(chain(taken, newest))
		return RiskVM{copy.SnapshotsOneTape, copy.SnapshotsIfLost(newest, format.Count(n), n == 1)}
	}
	return RiskVM{copy.SnapshotsSomeOneTape, copy.SnapshotsOnlyOn(strings.Join(slices.Sorted(maps.Keys(on)), ", "), format.CountOf(only, "snapshot", "snapshots"))}
}

// newStatus looks for the first of these: a job that takes a snapshot, what the user has decided,
// what is missing, and what has happened to the last one.
func newStatus(d pageData) StatusVM {
	c, all := d.collection, d.all
	settings := []ui.Link{{Label: copy.SnapshotsOpenSetting, Href: routes.CollectionSettings(c.ID)}}
	unseen := slices.IndexFunc(c.Folders, func(f collection.Folder) bool { return f.Unseen })
	switch {
	case all.Job != nil:
		vm := StatusVM{Kind: ui.BoxInfo, Title: copy.SnapshotsJob, Text: copy.SnapshotsJobNote, Pill: copy.SnapshotsJobQueued, PillTone: ui.Muted}
		if all.Job.State != job.Queued {
			vm.Pill, vm.PillTone = jobs.StateOf(*all.Job)
		}
		switch w := all.Job.Wait; {
		case all.Job.State == job.Stopped:
			vm.Kind = ui.BoxBad
		case all.Job.State == job.Waiting && w != nil && (w.Reason == job.ReasonTape || w.Reason == job.ReasonBlankTape):
			vm.Kind, vm.Links = ui.BoxWarn, []ui.Link{{Label: copy.SnapshotsInsert, Href: routes.JobInsertTape(all.Job.ID)}}
		case all.Job.State == job.Waiting:
			vm.Kind = ui.BoxWarn
		}
		vm.Links = append(vm.Links, ui.Link{Label: copy.SnapshotsJobs, Href: routes.Jobs()})
		return vm
	case c.State == collection.Stopped:
		return StatusVM{Kind: ui.BoxInset, Title: copy.SnapshotsStopped, Text: copy.SnapshotsStoppedNote, Links: settings}
	case c.Statistics.Files == 0:
		return StatusVM{Kind: ui.BoxInset, Title: copy.SnapshotsNoFiles, Text: copy.SnapshotsNoFilesNote, Links: settings}
	case c.State == collection.Later:
		return StatusVM{Kind: ui.BoxInset, Title: copy.SnapshotsLater, Text: copy.SnapshotsLaterNote}
	case unseen >= 0:
		return StatusVM{Kind: ui.BoxWarn, Title: copy.SnapshotsUnseen, Text: copy.SnapshotsUnseenNote(format.Path(c.Folders[unseen].Path))}
	case all.First != nil:
		why := jobs.WhyNot(*all.First)
		return StatusVM{Kind: ui.BoxInset, Title: copy.SnapshotsNotYet, Text: copy.SnapshotsFirst, Pill: why.Short, PillTone: why.Tone}
	case !all.Skipped.IsZero():
		day := format.DateTime(all.Skipped, d.now)
		vm := StatusVM{Kind: ui.BoxInset, Title: copy.SnapshotsSkipped, Text: copy.SnapshotsSkippedNote(day, all.Skipped.After(d.now))}
		if !all.Skipped.After(d.now) { // the job is there, and says why
			vm.Links = []ui.Link{{Label: copy.SnapshotsJobs, Href: routes.Jobs()}}
		}
		return vm
	}
	return StatusVM{}
}

func tapeOf(tapes []library.Tape, id string) library.Tape {
	if i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == id }); i >= 0 {
		return tapes[i]
	}
	return library.Tape{}
}

// hasCopy says whether one of the chains is a second copy.
func hasCopy(d pageData) bool {
	return slices.ContainsFunc(d.all.Taken, func(s app.Snapshot) bool { return len(s.Copies) > 0 })
}

// tapesWith returns the tapes that have a snapshot, that of the first chain first.
func tapesWith(s app.Snapshot) []string {
	tapes := []string{s.Tape}
	for _, c := range s.Copies {
		tapes = append(tapes, c.Tape)
	}
	return tapes
}

// newCopies says how many chains there are, and where.
func newCopies(d pageData) string {
	c, home := d.collection, ""
	names := map[string]string{}
	for _, p := range d.places {
		names[p.ID] = p.Name
		if p.HasDrive {
			home = p.Name
		}
	}
	if c.Copies < 2 {
		return copy.SnapshotsOneCopy(home)
	}
	if !hasCopy(d) {
		return copy.SnapshotsOnlyOne(format.Count(c.Copies), d.all.CopyJob != nil || len(d.all.Copies) > 0)
	}
	var where []string
	for _, id := range c.CopyPlaces {
		where = append(where, names[id])
	}
	if len(where) == 0 {
		return format.Count(c.Copies)
	}
	return copy.SnapshotsMoreCopies(format.Count(c.Copies), strings.Join(where, ", "))
}

// onTape is a snapshot as one tape has it.
type onTape struct {
	app.Snapshot
	copy  int
	lacks int64
}

// chain returns the snapshots on one tape, the newest first.
func chain(all []app.Snapshot, tape string) (found []onTape) {
	for _, s := range all {
		if s.Tape == tape {
			found = append(found, onTape{Snapshot: s, copy: 1})
			continue
		}
		for _, c := range s.Copies {
			if c.Tape == tape {
				s.Full, s.SizeBytes = c.Full, c.SizeBytes
				found = append(found, onTape{Snapshot: s, copy: c.Copy, lacks: c.Lacks})
			}
		}
	}
	return found
}

// newChains puts the snapshots of each tape together. A second copy is a chain of its
// own. The tape of the newest snapshot also gets the next one.
func newChains(d pageData, months int) []ChainVM {
	var vms []ChainVM
	c, all, now := d.collection, d.all, d.now
	labels := labelsOf(all.Taken, now)
	for _, tape := range d.tapes {
		taken := chain(all.Taken, tape.ID)
		if len(taken) == 0 {
			continue
		}
		vm := ChainVM{
			ID: "snapshots-" + tape.ID, Name: tape.Name, Tape: tape.ID, URL: routes.Tape(tape.ID),
			Used: format.BytesOf(tape.Usage.Used(), tape.Usage.Capacity),
		}
		if tape.Copy > 1 {
			vm.Copy = copy.SnapshotsCopy(format.Count(tape.Copy))
		}
		vm.Pill, vm.PillTone, vm.Note = conditionOf(tape)
		usable := tape.Condition == library.OK
		if at := files.Where(tape, d.places, d.trips); usable && at != "" {
			vm.Used += " · " + at
		}
		end := int64(0)
		part := func(kind PartKind, size int64, title string) {
			vm.Parts = append(vm.Parts, PartVM{Kind: kind, X: percent(end, tape.Usage.Capacity), Width: percent(size, tape.Usage.Capacity), Title: title})
			end += size
		}
		for _, s := range slices.Backward(taken) {
			day, size := format.Date(s.TakenAt, now), format.Bytes(s.SizeBytes)
			if s.Full {
				part(PartFull, s.SizeBytes, copy.SnapshotsOneFull(day, size))
			} else {
				part(PartChanges, s.SizeBytes, copy.SnapshotsOneChange(day, size))
			}
		}
		vm.Legend = newLegend(taken, now)
		newest := tape.ID == all.Taken[0].Tape
		if next := all.Next; next != nil && newest {
			day := format.Date(next.At, now)
			if all.Room > 0 {
				part(PartNext, next.SizeBytes, copy.SnapshotsNextPart(day, format.Bytes(next.SizeBytes)))
			}
			vm.Legend = append(vm.Legend, LegendVM{PartNext, copy.SnapshotsNext(day, format.RelDate(next.At, now))})
		}
		if more := usable && !tape.Full; newest && (all.EachBytes > 0 || !more) {
			vm.Pace = copy.SnapshotsNoMore
			if more {
				vm.Pace = pace(all.Room, months)
			}
			vm.NextVolume = fmt.Sprintf("%s Vol. %d", c.LabelName, tape.Volume+1)
		}
		var titles []string
		for _, p := range vm.Parts {
			titles = append(titles, p.Title)
		}
		vm.PartsLabel = strings.Join(titles, "; ")
		for _, s := range taken {
			vm.Rows = append(vm.Rows, newRow(c.ID, s, before(all.Taken, s.ID), labels))
		}
		vms = append(vms, vm)
	}
	slices.SortStableFunc(vms, func(a, b ChainVM) int {
		newest := func(vm ChainVM) time.Time { return chain(all.Taken, vm.Tape)[0].TakenAt }
		return newest(b).Compare(newest(a))
	})
	return vms
}

// conditionOf says what is wrong with the tape of a chain.
func conditionOf(t library.Tape) (pill string, tone ui.Tone, note string) {
	switch t.Condition {
	case library.Lost:
		return copy.TapesLost, ui.Bad, copy.SnapshotsTapeLost
	case library.Damaged:
		return copy.TapesDamaged, ui.Bad, copy.SnapshotsTapeDamaged
	case library.Destroyed:
		return copy.TapesDestroyed, ui.Muted, copy.SnapshotsTapeGone
	case library.Retired:
		return copy.TapesRetired, ui.Muted, copy.SnapshotsTapeGone
	case library.Replaced:
		return copy.TapesReplaced, ui.Muted, copy.SnapshotsTapeMoved
	case library.Standby:
		return copy.TapesStandby, ui.Muted, copy.SnapshotsTapeStandby
	}
	if t.Suspect {
		return copy.TapesSuspect, ui.Bad, copy.SnapshotsTapeSuspect
	}
	return "", "", ""
}

// muchRoom is for how many more snapshots nobody needs a number.
const muchRoom = 100

func pace(room, months int) string {
	switch {
	case room > muchRoom:
		return copy.SnapshotsMuchRoom(format.Count(muchRoom))
	case room > 0:
		return copy.SnapshotsRoom(format.CountOf(room, "more snapshot", "more snapshots"), span(room*months))
	}
	return copy.SnapshotsNoRoom
}

// before returns the snapshot before another one, or nil for the first.
func before(all []app.Snapshot, id int64) *app.Snapshot {
	i := slices.IndexFunc(all, func(o app.Snapshot) bool { return o.ID == id })
	for ; i < len(all); i++ {
		if all[i].ID != id {
			return &all[i]
		}
	}
	return nil
}

// newRow compares a snapshot with the one before, also if it is the full copy on a new tape. What
// was deleted is still in the one before, so its list is one of that.
func newRow(collection string, s onTape, before *app.Snapshot, labels map[int64]string) RowVM {
	day := labels[s.ID]
	row := RowVM{
		ID: fmt.Sprintf("snapshots-row-%d", s.ID), Day: day, Full: s.Full, Written: format.Bytes(s.SizeBytes),
		Restore: routes.SnapshotsAsOf(collection, stamp(s.TakenAt)) + "#snapshots-restore",
	}
	if s.copy > 1 {
		row.ID += "-" + s.Tape + "-" + strconv.Itoa(s.copy)
	}
	list := func(of app.Snapshot, only catalog.Only, count int64, text string) NumberVM {
		n := NumberVM{Text: text}
		if count > 0 {
			n.URL = routes.RestoreWith(routes.RestoreView{Collection: collection, AsOf: stamp(of.TakenAt), Only: string(only)})
			if n.Title = copy.SnapshotsByDay(day); only == catalog.AllOfSnapshot || only == catalog.OnlyLeftOut {
				n.Title = copy.SnapshotsOnDay(day)
			}
		}
		return n
	}
	has := format.CountOf(s.Files-s.lacks, "file", "files")
	if s.lacks > 0 {
		has += copy.SnapshotsLacks(format.Count(s.lacks))
	}
	row.Files = []NumberVM{list(s.Snapshot, catalog.AllOfSnapshot, s.Files, has)}
	if s.LeftOut > 0 {
		row.Files = append(row.Files, list(s.Snapshot, catalog.OnlyLeftOut, s.LeftOut, copy.SnapshotsWithout(format.Count(s.LeftOut))))
	}
	if before == nil {
		row.Changed, row.Deleted = []NumberVM{{Text: copy.SnapshotsEverything}}, []NumberVM{{Text: copy.SnapshotsNothing}}
		return row
	}
	row.Changed = []NumberVM{
		list(s.Snapshot, catalog.OnlyChanged, s.Changed, copy.SnapshotsRowChanged(format.Count(s.Changed))),
		list(s.Snapshot, catalog.OnlyNew, s.New, copy.SnapshotsRowNew(format.Count(s.New))),
	}
	row.Deleted = []NumberVM{list(*before, catalog.OnlyDeleted, s.Deleted, copy.SnapshotsRowDeleted(format.Count(s.Deleted)))}
	return row
}

// newLegend has one entry for the full copies and one for the changes.
func newLegend(taken []onTape, now time.Time) []LegendVM {
	var legend []LegendVM
	for _, kind := range []PartKind{PartFull, PartChanges} {
		var days []string
		size := int64(0)
		for _, s := range slices.Backward(taken) {
			if s.Full == (kind == PartFull) {
				days = append(days, format.Date(s.TakenAt, now))
				size += s.SizeBytes
			}
		}
		n := len(days)
		if n == 0 {
			continue
		}
		when, each := days[0], format.Bytes(size/int64(n))
		switch {
		case n > 1 && days[0] == days[n-1]:
			when = copy.SnapshotsSameDay(format.Count(n), days[0])
		case n == 2:
			when = copy.SnapshotsTwoDays(days[0], days[1])
		case n > 2:
			when = copy.SnapshotsDays(format.Count(n), days[0], days[n-1])
		}
		text := copy.SnapshotsOneFull
		switch {
		case kind == PartFull && n > 1:
			text = copy.SnapshotsFulls
		case kind == PartChanges && n > 1:
			text = copy.SnapshotsAllChanges
		case kind == PartChanges:
			text = copy.SnapshotsOneChange
		}
		legend = append(legend, LegendVM{kind, text(when, each)})
	}
	return legend
}

// countsAt returns the place of the snapshot that counts for a time, as
// collection.Collections.SnapshotAt finds it, or -1.
func countsAt(taken []app.Snapshot, at time.Time) int {
	if i := slices.IndexFunc(taken, func(s app.Snapshot) bool { return s.TakenAt.Equal(at) }); i >= 0 {
		return i
	}
	return slices.IndexFunc(taken, func(s app.Snapshot) bool { return !s.TakenAt.After(at) })
}

func newRestore(d pageData) *RestoreVM {
	c, taken := d.collection, d.all.Taken
	vm := &RestoreVM{
		Page: routes.Snapshots(c.ID), URL: routes.SnapshotsRestore(c.ID),
		Find: routes.RestoreWith(routes.RestoreView{Collection: c.ID}),
	}
	chosen := -1
	if at, err := time.Parse(time.RFC3339, d.want.asOf); err == nil {
		chosen = countsAt(taken, at)
		switch when := format.DateTime(at, d.now); {
		case chosen < 0:
			vm.Note = copy.SnapshotsTooEarly(when)
		case !taken[chosen].TakenAt.Equal(at):
			vm.Note = copy.SnapshotsNearest(when)
		}
	}
	several := hasCopy(d) || len(chain(taken, taken[0].Tape)) < len(taken)
	labels := labelsOf(taken, d.now)
	for i, s := range taken {
		one := OptionVM{ID: fmt.Sprintf("snapshots-as-of-%d", s.ID), Value: stamp(s.TakenAt), Label: labels[s.ID], Selected: i == chosen}
		if several {
			one.Label = copy.SnapshotsOnTape(one.Label, strings.Join(tapesWith(s), ", "))
		}
		vm.AsOf = append(vm.AsOf, one)
	}
	folder := ""
	vm.Folders = []OptionVM{{Value: files.FolderField(d.root), Label: copy.SnapshotsAll}}
	for _, f := range c.Folders {
		one := OptionVM{Value: files.FolderField(f.Path), Label: format.Path(f.Path) + "/", Selected: f.Path == d.want.folder}
		if one.Selected {
			folder = one.Value
		}
		vm.Folders = append(vm.Folders, one)
	}
	if chosen >= 0 {
		vm.Plan = &ui.LazyProps{ID: planID, URL: routes.SnapshotsRestoreOf(c.ID, stamp(taken[chosen].TakenAt), folder)}
	}
	return vm
}

// newPlan is about the snapshot of the time at, or about a refusal.
func newPlan(c *collection.Collection, taken []app.Snapshot, plan files.AsOfVM, folder, root string, at, now time.Time) PlanVM {
	label := format.DateTime(at, now)
	if i := countsAt(taken, at); i >= 0 {
		label = labelsOf(taken, now)[taken[i].ID]
	}
	vm := PlanVM{PageURL: routes.SnapshotsAsOf(c.ID, stamp(at)), Title: copy.SnapshotsAllAsOf(label), Needs: plan.RestorePlanVM}
	if folder != root {
		vm.PageURL = routes.SnapshotsFolder(c.ID, stamp(at), files.FolderField(folder))
		vm.Title = copy.SnapshotsFolderAsOf(format.Path(folder)+"/", label)
	}
	if plan.Plan == nil || plan.Never != "" {
		return vm
	}
	vm.To = format.Path(plan.Plan.To)
	vm.Fields = []FieldVM{{"as_of", plan.AsOf}, {"folder", plan.Folder}}
	view := routes.RestoreView{Collection: c.ID, AsOf: plan.AsOf}
	if folder != root {
		view.Path = folder
	}
	vm.Others = routes.RestoreWith(view)
	if plan.OnlyDamaged {
		return vm // the button that asks first is in Needs
	}
	vm.Queue = ui.Action{Label: copy.SnapshotsRestore, URL: routes.QueueJob(), Target: "#" + planID, Kind: ui.BtnPrimary, Size: ui.Size44}
	switch n := len(plan.Bring); n {
	case 0:
	case 1:
		vm.Queue.Label = copy.SnapshotsRestoreInsert(plan.Bring[0], "")
	case 2:
		vm.Queue.Label = copy.SnapshotsRestoreInsert(plan.Bring[0], plan.Bring[1])
	default:
		vm.Queue.Label = copy.SnapshotsRestoreMany(format.Count(n))
	}
	return vm
}

// stamp is a time as the API writes it.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// labelsOf names each snapshot by its day.
func labelsOf(taken []app.Snapshot, now time.Time) map[int64]string {
	times := map[int64]time.Time{}
	for _, s := range taken {
		times[s.ID] = s.TakenAt
	}
	return format.Moments(times, now)
}

func percent(part, whole int64) string {
	if whole <= 0 {
		return "0%"
	}
	return strconv.FormatFloat(100*float64(part)/float64(whole), 'f', 2, 64) + "%"
}

// span writes a number of months: "9 years", "6 months".
func span(months int) string {
	if months < 12 {
		return format.CountOf(months, "month", "months")
	}
	return format.CountOf((months+6)/12, "year", "years")
}
