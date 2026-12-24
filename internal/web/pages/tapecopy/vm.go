package tapecopy

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell           layout.ShellVM
	Head, Job, Plan templ.Component
}

type HeadVM struct {
	ID string
	ui.HeaderProps
}

// JobVM is the box about the job that makes the copy, or the one that asks for it. It is
// hidden for a tape that cannot be copied.
type JobVM struct {
	ID      string
	Hidden  bool
	Kind    ui.BoxKind
	Pill    string
	Tone    ui.Tone
	Text    string
	Link    ui.Link
	Actions []ui.Action
}

// PlanVM is what happens. If Block has a title, nothing does, and only that is there.
type PlanVM struct {
	ID        string
	Block     BlockVM
	From, To  TapeVM
	PlaceNote string
	PlaceURL  string // where the place can be changed
	Steps     StepsVM
	Blank     BlankVM
	Staging   StagingVM
	Why       string
}

type BlockVM struct {
	Title, Text string
	Links       []ui.Link
}

type TapeVM struct {
	Label, Name, Copy string
	New               string // in front of Number
	Number, Where     string
	Away              bool // it has to be brought first
}

type StepsVM struct {
	Title, Note string
	Steps       []StepVM
}

type StepVM struct {
	ui.StepProps
	Text  string
	Parts []PartVM // in place of Text, for a step with links
}

// PartVM is a sentence that ends with a link.
type PartVM struct {
	Text string
	Link ui.Link
}

type BlankVM struct {
	Title, Shelf, Buy, Safe string
}

type StagingVM struct {
	Dir   string // empty if the folder is not needed
	Pct   int
	Room  string
	Short string
	Note  string
}

// data is what the fragments need.
type data struct {
	plan       app.TapeCopyPlan
	collection collection.Collection
	places     []library.Place
}

func (d data) place(id string) library.Place {
	if i := slices.IndexFunc(d.places, func(p library.Place) bool { return p.ID == id }); i >= 0 {
		return d.places[i]
	}
	return library.Place{ID: id, Name: id}
}

// volume is "Vol. 2".
func (d data) volume() string { return copy.TapesVolume(d.plan.From.Volumes()) }

func countCopies(n int) string { return format.CountOf(n, "copy", "copies") }
func countBlank(n int) string  { return format.CountOf(n, "blank tape", "blank tapes") }

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

func newHead(d data) HeadVM {
	t, items, state := d.plan.From, "", copy.CopyNeverChanges
	if d.plan.Items > 0 {
		items = format.CountOf(d.plan.Items, "item", "items")
	}
	switch {
	case t.Condition != library.OK:
		state = ""
	case !t.Full:
		state = copy.CopyStillOpen
	}
	return HeadVM{sse.ID(headID, t.ID), ui.HeaderProps{
		Back:  ui.Link{Label: copy.Tapes, Href: routes.TapesWith(routes.TapesView{Tape: t.ID})},
		Title: copy.CopyTitle(t.Name), Sub: join(t.ID, format.Bytes(t.Usage.Used()), items, state),
	}}
}

func newJob(d data) JobVM {
	p, t := d.plan, d.plan.From
	vm := JobVM{ID: sse.ID(jobID, t.ID), Kind: ui.BoxInfo, Tone: ui.Info}
	if p.Block != "" {
		vm.Hidden = true
		return vm
	}
	target, keeps := "#"+vm.ID, countCopies(p.Keeps)

	if p.Job == nil {
		vm.Kind, vm.Tone, vm.Pill = ui.BoxRaised, ui.Muted, copy.CopyOneMore(keeps)
		vm.Text = copy.CopyOneMoreNote(d.collection.Name, keeps, d.volume())
		if p.Wanted {
			vm.Kind, vm.Tone, vm.Pill = ui.BoxWarn, ui.Warn, copy.CopyMissing(strconv.Itoa(p.Copy))
			vm.Text = copy.CopyMissingNote(d.collection.Name, keeps, d.volume())
		}
		switch {
		case p.Refused != "":
			vm.Kind, vm.Tone, vm.Pill, vm.Text = ui.BoxWarn, ui.Bad, copy.CopyRefused, p.Refused
			return vm
		case p.GoesOn:
			vm.Text += " " + copy.CopyGoesOnNote(p.To)
			vm.Actions = []ui.Action{{Label: copy.CopyGoOn, URL: routes.TapeCopy(t.ID), Target: target, Kind: ui.BtnPrimary, Size: ui.Size40}}
			return vm // its place is known since it was begun
		case p.Leaves != "":
			vm.Text += " " + copy.CopyLeavesNote(p.Leaves)
		}
		if !p.NotCounted && p.Blank <= p.BlankPlanned {
			vm.Text += " " + copy.CopyWaitsForBlank
		}
		add := func(place string, kind ui.BtnKind) {
			vm.Actions = append(vm.Actions, ui.Action{
				Label: copy.CopyMake(d.place(place).Name), URL: routes.TapeCopy(t.ID), Name: "place", Value: place, Target: target, Kind: kind, Size: ui.Size40,
			})
		}
		add(p.Place, ui.BtnPrimary)
		for _, other := range d.places {
			if !p.PlaceIsSet && other.ID != p.Place {
				add(other.ID, ui.BtnOutline)
			}
		}
		return vm
	}

	j := *p.Job
	if j.State != job.Queued && j.State != job.Scheduled {
		vm.Pill, vm.Tone = jobs.StateOf(j)
		vm.Text, vm.Link = copy.CopyUnderWay(strconv.FormatInt(j.ID, 10)), ui.Link{Label: copy.CopySeeJob, Href: routes.Jobs()}
		return vm
	}
	vm.Pill = copy.CopyQueued(format.Ordinal(j.Position))
	why := copy.CopyAddedBy(j.AddedBy)
	if j.Automatic || j.AddedBy == "" {
		why = copy.CopyByItself(d.collection.Name, keeps, d.volume())
	}
	in := ""
	if p.In > 0 {
		in = format.About(p.In)
	}
	vm.Text = why + " " + copy.CopyStarts(p.After, in, j.Position <= 1)
	if p.Notifies {
		vm.Text += " " + copy.CopyNotice(t.ID)
	}
	vm.Actions = []ui.Action{
		{Label: copy.CopyToFront, Of: j.Title, URL: routes.JobMove(j.ID), Name: "to", Value: string(job.ToFront), Target: target, Size: ui.Size40, Disabled: j.Position <= 1},
		{Label: copy.CopyRemove, Of: j.Title, URL: routes.Job(j.ID), Method: "DELETE", Target: target, Size: ui.Size40},
	}
	return vm
}

func newPlan(d data, now time.Time) PlanVM {
	p, t := d.plan, d.plan.From
	vm := PlanVM{ID: sse.ID(planID, t.ID), Block: newBlock(d)}
	if p.Block != "" {
		return vm
	}
	from, to := d.place(t.Place), d.place(p.Place)
	vm.From = TapeVM{Label: copy.CopyFrom, Name: t.Name, Number: t.ID, Where: copy.CopyStaysAt(from.Name)}
	if t.Copy > 1 {
		vm.From.Copy = copy.TapesCopyNumber(strconv.Itoa(t.Copy))
	}
	if !from.HasDrive {
		vm.From.Where, vm.From.Away = copy.CopyIsAway(from.Name), true
	}
	number, fresh := strconv.Itoa(p.Copy), copy.CopyNewTape
	if p.GoesOn {
		fresh = ""
	}
	vm.To = TapeVM{Label: copy.CopyTo, Name: t.Name, Copy: copy.TapesCopyNumber(number), New: fresh, Number: p.To, Where: copy.CopyGoesTo(to.Name)}
	vm.PlaceNote, vm.PlaceURL = copy.CopyPlaceIsOpen(d.collection.Name), routes.CollectionSettings(d.collection.ID)
	switch {
	case p.PlaceIsSet:
		vm.PlaceNote = copy.CopyPlaceIsSet(d.collection.Name, number, to.Name)
	case p.Job != nil && p.Place == "":
		vm.To.Where = copy.CopyNoPlace
	case p.Job != nil || p.GoesOn:
		vm.PlaceNote = "" // somebody has chosen the place for this copy
	default:
		vm.To.Where = copy.CopyGoesWhere
	}

	vm.Steps, vm.Staging = newSteps(d, now), newStaging(p)
	vm.Blank = newBlank(p)
	vm.Why = copy.CopyWhyNote(t.Name)
	return vm
}

func newBlank(p app.TapeCopyPlan) BlankVM {
	vm := BlankVM{Title: copy.CopyBlank, Safe: copy.CopyBlankSafe(p.From.ID)}
	planned := format.Count(p.BlankPlanned)
	switch {
	case p.GoesOn:
		return BlankVM{Title: copy.CopyBlankNone, Shelf: copy.CopyBlankNoneNote(p.To)}
	case p.NotCounted && p.BlankPlanned == 0:
		vm.Shelf = copy.CopyBlankUncounted("")
	case p.NotCounted:
		vm.Shelf = copy.CopyBlankUncounted(planned)
	case p.Job != nil:
		vm.Shelf = copy.CopyBlankShelfWithThis(countBlank(p.Blank), planned)
	default:
		vm.Shelf = copy.CopyBlankShelf(countBlank(p.Blank), planned)
	}
	if p.ToBuy() > 0 {
		vm.Buy = copy.CopyBlankBuy
	}
	return vm
}

func newBlock(d data) BlockVM {
	t := d.plan.From
	tapeLink := ui.Link{Label: copy.CopyShowTape, Href: routes.TapesWith(routes.TapesView{Tape: t.ID})}
	settings := ui.Link{Label: copy.CopySettings, Href: routes.CollectionSettings(d.collection.ID)}
	switch d.plan.Block {
	case "":
		return BlockVM{}
	case app.CopyWhenFull:
		keeps := ""
		if d.plan.Keeps > 1 {
			keeps = countCopies(d.plan.Keeps)
		}
		return BlockVM{copy.CopyOpenTitle(t.Name), copy.CopyOpenNote(keeps), []ui.Link{tapeLink, settings}}
	case app.CopyOwnChain:
		return BlockVM{copy.CopyChainTitle(d.collection.Name), copy.CopyChainNote(mayTakeSeveral(d.collection.Settings.Snapshot)), []ui.Link{settings, tapeLink}}
	case app.CopySuspect:
		if t.Unlisted {
			return BlockVM{copy.CopySuspectTitle(t.ID), copy.UnlistedNote(t.ID) + " " + copy.UnlistedCheck, []ui.Link{tapeLink}}
		}
		return BlockVM{copy.CopySuspectTitle(t.ID), copy.CopySuspectNote, []ui.Link{tapeLink}}
	case app.CopyOlder:
		whole := ui.Link{Label: copy.CopyShowTape, Href: routes.TapesWith(routes.TapesView{Tape: t.PartOf})}
		note, links := copy.CopyOlderNote(t.PartOf), []ui.Link{whole}
		if t.Outlived() {
			note = copy.CopyLeftNote(t.PartOf, string(t.PartOfIs), t.CanRebuildNewer())
			if t.CanRebuildNewer() {
				links = append(links, ui.Link{Label: copy.CopyRebuild, Href: routes.TapeRebuild(t.PartOf)})
			}
		} else if t.Kept() {
			note = copy.CopyKeptNote(t.PartOf)
		}
		return BlockVM{copy.CopyOlderTitle(t.ID), note, links}
	case app.CopyEnough:
		return BlockVM{copy.CopyEnoughTitle(t.Name, countCopies(d.plan.Has)), copy.CopyEnoughNote, []ui.Link{tapeLink}}
	}
	if t.Condition == library.Standby {
		return BlockVM{copy.CopyStandbyTitle(t.ID), copy.CaseStandby, []ui.Link{tapeLink}}
	}
	note, rebuild := copy.CopyGoneNote, ui.Link{Label: copy.CopyRebuild, Href: routes.TapeRebuild(t.ID)}
	if d.collection.Kind == collection.Snapshot || t.PartOf != "" {
		note, rebuild.Label = copy.CopyGoneAlone, copy.SnapshotsWhatNow
	}
	return BlockVM{copy.CopyGoneTitle(t.ID), note, []ui.Link{tapeLink, rebuild}}
}

// swap is how long it takes to change the tapes, once somebody is there.
const swap = time.Minute

func newSteps(d data, now time.Time) StepsVM {
	p, from := d.plan, d.plan.From.ID
	vm := StepsVM{Title: copy.CopySteps(p.Direct)}
	if work := p.Read + p.Write + p.Check; work > 0 {
		vm.Note = copy.CopyTakes(format.About(work + swap))
	}
	takes := func(step time.Duration) string {
		if step == 0 {
			return "" // nobody can say
		}
		return format.About(step)
	}
	add := func(title, text, aside string) {
		vm.Steps = append(vm.Steps, StepVM{StepProps: ui.StepProps{Title: title, Number: strconv.Itoa(len(vm.Steps) + 1), Aside: aside}, Text: text})
	}
	check := copy.CopyStepCheckNote
	if p.Direct {
		add(copy.CopyStepInsert(from), copy.CopyStepInsertNote, copy.CopyMinute)
	} else {
		room := copy.CopyStagingRoom(format.Bytes(p.Staging.Needed), format.Bytes(p.Staging.Free))
		add(copy.CopyStepRead(from, p.Staging.Dir), copy.CopyStepReadNote(room), takes(p.Read))
		change := copy.CopyStepSwapNote(from)
		if p.GoesOn {
			change = copy.CopyStepSwapBegun(from, p.To)
		}
		if p.Notifies {
			change += " " + copy.CopyStepNotice
		}
		add(copy.CopyStepSwap, change, copy.CopyMinute)
		check = copy.CopyStepCheckStaged(p.Staging.Dir)
	}
	write := copy.CopyStepWriteNote(p.To, from)
	if p.GoesOn {
		write = copy.CopyStepGoOnNote(p.To, from)
	}
	add(copy.CopyStepWrite, write, takes(p.Write))
	add(copy.CopyStepCheck, check, takes(p.Check))
	add(copy.CopyStepLabel(p.To), "", "")
	label := &vm.Steps[len(vm.Steps)-1]
	label.Parts = []PartVM{{copy.CopyLabelFrom, ui.Link{Label: copy.Labels, Href: routes.Labels()}}}
	trips := ui.Link{Label: copy.Trips, Href: routes.Trips()}
	switch to := d.place(p.Place); {
	case p.Trip != nil:
		label.Parts = append(label.Parts, PartVM{copy.CopyJoins(format.Date(*p.Trip, now)), trips})
	case p.Place != "" && !to.HasDrive && (p.PlaceIsSet || p.Job != nil || p.GoesOn):
		label.Parts = append(label.Parts, PartVM{copy.CopyTakeAlong(to.Name), trips})
	}
	return vm
}

func newStaging(p app.TapeCopyPlan) StagingVM {
	if p.Direct {
		return StagingVM{Note: copy.CopyStagingDirect}
	}
	needed, free := p.Staging.Needed, p.Staging.Free
	vm := StagingVM{
		Dir: p.Staging.Dir, Pct: format.Percent(needed, free), Note: copy.CopyStagingKept,
		Room: copy.CopyStagingNeeds(format.Bytes(needed), format.Bytes(free)),
	}
	// A job that has begun has put its files there already.
	if needed > free && (p.Job == nil || p.Job.State == job.Queued) {
		vm.Pct, vm.Short = 100, copy.CopyStagingShort(format.Bytes(needed-free))
	}
	return vm
}

func mayTakeSeveral(s *collection.SnapshotSettings) bool { return s != nil && s.ChainTapes > 1 }
