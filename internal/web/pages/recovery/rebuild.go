package recovery

import (
	"strconv"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/jobs"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// RebuildVM is the page "Rebuild a damaged tape" below its title. If Stop is set, there is
// nothing to rebuild now, and only Now and Stop are there.
type RebuildVM struct {
	ID      string
	Now     *NoticeVM // what has happened to the tape
	Stop    *NoticeVM
	Where   string
	Sources []SourceVM
	Away    NoticeVM // without a text if every source is there
	New     NewTapeVM
	// RebuildURL is to find out whether the caller may do it.
	RebuildURL string
	Actions    []ui.Action
	Trips      ui.Link // for a copy that is away
	Aside      []NoticeVM
}

// NewTapeVM is what the new tape is going to be.
type NewTapeVM struct {
	Label, Number, NumberNote string
	Time, Blank               string
	Old, OldNote              string
}

func newRebuild(d data, now time.Time) RebuildVM {
	p, t := d.plan, d.plan.Tape
	vm := RebuildVM{ID: sse.ID(rebuildID, t.ID), Now: newNow(d), RebuildURL: routes.TapeRebuild(t.ID)}
	if vm.Now != nil {
		vm.Now.Actions, vm.Now.Links = nil, []ui.Link{{Label: copy.RebuildAboutLoss, Href: routes.TapeLost(t.ID)}}
	}
	if p.Damage != nil {
		vm.Now = newFailed(d)
	}
	if vm.Stop = newStop(d); vm.Stop != nil {
		return vm
	}
	if vm.Now != nil && hasTape(d) && (p.Damage == nil || p.Damage.NotRead.Files > 0) {
		offerCheck(d, vm.Now)
	}
	vm.Where = copy.RebuildWhere(files(p.Files.Files))
	vm.Sources = newRebuildSources(d, now)
	vm.New = newTape(d)
	vm.Away, vm.Actions, vm.Trips = newActions(d)
	vm.Aside = newAside(d, now)
	return vm
}

// hasTape says whether somebody can still insert the old tape.
func hasTape(d data) bool {
	is := d.plan.Tape.Condition
	return is == library.OK || is == library.Damaged
}

// offerCheck lets the user find out what the tape still has. Without that, the job that
// rebuilds the volume finds it out.
func offerCheck(d data, n *NoticeVM) {
	id := d.plan.Tape.ID
	if job := d.plan.Job; job != 0 {
		n.Text += " " + copy.RebuildInUse(id, number(job))
		n.Links = append(n.Links, ui.Link{Label: copy.RecoverySeeJob, Href: routes.Jobs()})
		return
	}
	n.Text += " " + copy.RebuildCheckNote
	n.Actions = append(n.Actions, ui.Action{Label: copy.RebuildCheck, URL: routes.TapeCheck(id), Target: "#" + sse.ID(rebuildID, id), Kind: ui.BtnOutline, Size: ui.Size40})
}

// newFailed is about a tape that a check has read, or a part of it.
func newFailed(d data) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	n := &NoticeVM{Kind: ui.BoxBad, Title: copy.RebuildFailed(t.ID, t.Name), Tone: ui.Bad}
	switch of := files(p.Files.Files); {
	case p.Damage.Unreadable.Files > 0:
		n.Text = copy.RebuildErrors(strconv.Itoa(p.Damage.Percent), copy.RebuildUnreadable(format.Count(p.Damage.Unreadable.Files), of))
		if p.Damage.NotRead.Files > 0 {
			n.Text += " " + copy.RebuildOthersNotRead(files(p.Damage.NotRead.Files))
		}
	case p.Damage.NotRead.Files > 0:
		n.Kind, n.Title = ui.BoxWarn, copy.RebuildNotToTheEnd(t.ID)
		n.Text = copy.RebuildSoFar(copy.RebuildUnreadable(format.Count(p.Damage.Readable.Files), of))
	default:
		n.Text = copy.RebuildOnlyDescription
	}
	for _, c := range p.Copies {
		number, at := copy.TapesCopyNumber(strconv.Itoa(c.Copy)), d.place(c.Place)
		n.Text += " " + copy.RebuildCopyIs(number, c.ID, at.Name)
		if !at.HasDrive {
			n.Pill = copy.RebuildCopyAway(number)
		}
	}
	return n
}

// newStop says why nothing is rebuilt now, or returns nil.
func newStop(d data) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	tape := ui.Link{Label: copy.RecoveryShowTape, Href: show(t.ID)}
	switch {
	case p.Rebuild != nil:
		pill, tone := copy.RebuildQueued, ui.Muted
		if p.Rebuild.State != job.Queued {
			pill, tone = jobs.StateOf(*p.Rebuild)
		}
		return &NoticeVM{
			Kind: ui.BoxInfo, Title: copy.RebuildUnderWay(number(p.Rebuild.ID)), Text: copy.RebuildUnderWayNote, Pill: pill, Tone: tone,
			Links: []ui.Link{{Label: copy.RecoverySeeJob, Href: routes.Jobs()}},
		}
	case p.Successor != "":
		n := &NoticeVM{
			Kind: ui.BoxInfo, Title: copy.RebuildHasSuccessor(p.Successor), Text: copy.RebuildHasSuccessorNote,
			Links: []ui.Link{{Label: copy.LostSeeNew, Href: show(p.Successor)}},
		}
		if t.Condition == library.Replaced {
			n.Text = copy.RebuildReplacedNote
		}
		return n
	case t.Condition == library.Replaced || t.Condition == library.Retired:
		return &NoticeVM{Kind: ui.BoxPanel, Title: copy.RebuildNotNeeded, Text: copy.RebuildNotNeededNote, Links: []ui.Link{tape}}
	case t.Condition == library.OK && t.Suspect && p.Damage == nil:
		n := &NoticeVM{Kind: ui.BoxWarn, Title: copy.RebuildUnsure(t.ID), Text: copy.RebuildUnsureNote, Links: []ui.Link{tape}}
		offerCheck(d, n)
		return n
	case t.Condition == library.OK && p.Damage == nil && t.Missing > 0:
		return &NoticeVM{
			Kind: ui.BoxWarn, Title: copy.RebuildLacks(t.ID, files(t.Missing)), Text: copy.RebuildLacksNote,
			Actions: []ui.Action{{Label: copy.RebuildLacksLook, URL: routes.TapeRebuild(t.ID), Name: fieldWait, Value: "true", Target: "#" + sse.ID(rebuildID, t.ID), Kind: ui.BtnOutline, Size: ui.Size40}},
			Links:   []ui.Link{{Label: copy.RebuildLacksList, Href: routes.TapeMissing(t.ID, "")}, tape},
		}
	case t.Condition == library.OK && p.Damage == nil:
		return &NoticeVM{
			Kind: ui.BoxPanel, Title: copy.RebuildFine(t.ID), Text: copy.RebuildFineNote,
			Links: []ui.Link{{Label: copy.RebuildMarkLost, Href: routes.TapeLost(t.ID)}, tape},
		}
	case p.Files.Files == 0:
		return &NoticeVM{Kind: ui.BoxPanel, Title: copy.RebuildNotNeeded, Text: copy.RecoveryNoFiles, Links: []ui.Link{tape}}
	case p.Nowhere.Files == p.Files.Files && !hasTape(d):
		return &NoticeVM{
			Kind: ui.BoxBad, Title: copy.RebuildNothing, Text: copy.RebuildNothingNote(t.ID),
			Links: []ui.Link{{Label: copy.RecoverySeeFiles(files(p.Files.Files)), Href: routes.TapeLostFiles(t.ID)}, tape},
		}
	}
	return nil
}

// newRebuildSources are where the files of the new tape come from, the closest first.
func newRebuildSources(d data, now time.Time) []SourceVM {
	p, t := d.plan, d.plan.Tape
	onNAS, gone, others := p.OnNAS, p.Nowhere, d.others()
	var all []SourceVM
	switch {
	case p.Damage != nil:
		onNAS, gone = p.Damage.OnNAS, p.Damage.Nowhere
		if still := p.Damage.Readable.Files; still > 0 {
			all = append(all, SourceVM{Title: copy.RebuildStillReads(t.ID), Note: copy.RebuildReadOn(format.Date(p.Damage.At, now)), Amount: files(still), Tone: ui.Ok})
		}
	case hasTape(d):
		one := SourceVM{Title: copy.RebuildStillReads(t.ID), Note: copy.RebuildUnknownReads(t.ID, filesOrNone(gone)), Amount: copy.RebuildNotRead, Tone: ui.Muted}
		if gone.Files > 0 {
			one.Tone, one.Link = ui.Warn, ui.Link{Label: copy.RecoverySeeFiles(files(gone.Files)), Href: routes.TapeLostFiles(t.ID)}
		}
		all, gone = append(all, one), catalog.Amount{}
	}
	if onNAS.Files > 0 {
		all = append(all, SourceVM{Title: copy.RecoveryNAS, Note: copy.RecoveryOnNAS(t.ID, seen(p, now)), Amount: files(onNAS.Files), Tone: ui.Ok})
	}
	for _, o := range others {
		one := SourceVM{Title: d.copyAt(o.Tape), Note: copy.RecoveryOnCopy(day(o.Tape.CheckedAt, now)), Amount: files(o.Files), Tone: ui.Ok}
		if !d.place(o.Tape.Place).HasDrive {
			one.Tone = ui.Warn
		}
		all = append(all, one)
	}
	for i := range all {
		all[i].Number = strconv.Itoa(i + 1)
	}
	if p.Damage != nil && p.Damage.OnlyHere.Files > 0 {
		all = append(all, SourceVM{Title: copy.RebuildUnknown, Note: copy.RebuildOnlyHere(t.ID), Amount: files(p.Damage.OnlyHere.Files), Tone: ui.Warn})
	}
	switch {
	case gone.Files == 0:
	case p.Damage != nil:
		one := nowhere(p, copy.RebuildNowhere, copy.RebuildGone(gone.Files > 1), gone)
		one.Link = ui.Link{Label: copy.RecoverySeeFiles(files(gone.Files)), Href: routes.TapeUnreadable(t.ID, true, "")}
		all = append(all, one)
	case t.Condition == library.Lost:
		all = append(all, nowhere(p, copy.RecoveryNowhere, copy.RebuildOnlyLost(t.ID), gone))
	default:
		all = append(all, nowhere(p, copy.RebuildNowhere, copy.RebuildGone(gone.Files > 1), gone))
	}
	return all
}

func newTape(d data) NewTapeVM {
	p, t := d.plan, d.plan.Tape
	vm := NewTapeVM{Label: t.Name, Number: p.Next, NumberNote: copy.RebuildNumberNote(t.ID), Time: times(p), Old: t.ID, OldNote: copy.RebuildOldDestroyed}
	switch t.Condition {
	case library.OK, library.Damaged:
		vm.OldNote = copy.RebuildOldDamaged(p.Next)
	case library.Lost:
		vm.OldNote = copy.RebuildOldLost(p.Next)
	}
	if p.Blank != nil {
		vm.Blank = copy.RebuildNeedsNoBlank
		if p.ToBuy() > 0 {
			vm.Blank = copy.RebuildShelf(format.CountOf(*p.Blank, "blank tape", "blank tapes"), format.Count(p.BlankPlanned))
		}
	}
	return vm
}

// newActions offers to rebuild now, and to wait for a copy that is away if it has files
// that nothing closer has.
func newActions(d data) (away NoticeVM, actions []ui.Action, trips ui.Link) {
	p, others := d.plan, d.others()
	rebuild := ui.Action{Label: copy.RebuildNow, URL: routes.TapeRebuild(p.Tape.ID), Name: fieldWait, Value: "false", Target: "#" + sse.ID(rebuildID, p.Tape.ID), Kind: ui.BtnPrimary, Size: ui.Size44}
	actions = []ui.Action{rebuild}
	var missing int64
	var first library.Tape
	for _, o := range others {
		if !d.place(o.Tape.Place).HasDrive {
			if missing += o.Files; first.ID == "" {
				first = o.Tape
			}
		}
	}
	if missing == 0 {
		for _, o := range others {
			away = NoticeVM{Kind: ui.BoxInfo, Text: copy.RebuildAsks(o.Tape.ID)}
		}
		return away, actions, trips
	}
	// Of a tape that nobody has read since it was damaged, the rest is not known.
	without := ""
	if p.Damage != nil || !hasTape(d) {
		gone := p.Nowhere.Files
		if p.Damage != nil {
			gone = p.Damage.Nowhere.Files + p.Damage.OnlyHere.Files
		}
		without = files(p.Files.Files - gone - missing)
	}
	away = NoticeVM{Kind: ui.BoxWarn, Text: copy.RebuildWithout(without, files(missing), first.ID)}
	wait := rebuild
	wait.Label, wait.Value, wait.Kind = copy.RebuildWait(first.ID), "true", ui.BtnOutline
	return away, append(actions, wait), ui.Link{Label: copy.RebuildToTrips, Href: routes.Trips()}
}

func newAside(d data, now time.Time) (all []NoticeVM) {
	p, t := d.plan, d.plan.Tape
	switch {
	case p.Damage != nil && p.CleanedAt != nil:
		all = append(all, NoticeVM{Title: copy.RebuildClean, Text: copy.RebuildCleaned(format.Date(*p.CleanedAt, now), p.OthersRead)})
	case hasTape(d):
		all = append(all, NoticeVM{Title: copy.RebuildCleanFirst, Text: copy.RebuildCleanHint})
	}
	after := NoticeVM{Title: copy.RebuildAfter, Text: copy.RebuildAfterNote(t.Name)}
	if hasTape(d) {
		after.Text += " " + copy.RebuildKeepOld(t.ID)
	}
	return append(all, after)
}
