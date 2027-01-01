package recovery

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// RebuildVM is the page "Rebuild a damaged tape" below its title. If Stop is set, there is
// nothing to rebuild now, and only Now and Stop are there.
type RebuildVM struct {
	ID      string
	Now     *NoticeVM // what has happened to the tape
	Stop    *NoticeVM
	Unread  []NoticeVM // about other tapes that somebody should check first
	Job     JobVM
	Where   string
	Sources []SourceVM
	Away    []NoticeVM // about the other tapes
	Refused string     // why there is no button, or ""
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
	Count                     ui.Link // if nobody has counted the blank tapes
	Old, OldNote              string
}

// JobVM is what the job that rebuilds the volume is doing. It is a fragment of its own, because a
// job changes often and to look for every file takes seconds. Without a job it is empty.
type JobVM struct {
	ID          string
	State, Text string
	Tone        ui.Tone
}

func newJob(tape string, j *job.Job) JobVM {
	vm := JobVM{ID: sse.ID(jobID, tape)}
	switch {
	case j == nil:
	case j.State == job.Queued:
		vm.State, vm.Tone = copy.RebuildQueued, ui.Muted
	default:
		vm.State, vm.Tone = jobs.StateOf(*j)
		vm.Text = jobs.Doing(*j)
	}
	return vm
}

func newRebuild(d data, now time.Time) RebuildVM {
	p, t := d.plan, d.plan.Tape
	vm := RebuildVM{ID: sse.ID(rebuildID, t.ID), Now: newNow(d), RebuildURL: routes.TapeRebuild(t.ID), Job: newJob(t.ID, p.Rebuild), Unread: newUnread(d, rebuildID)}
	if t.Condition == library.OK {
		vm.Now = nil // Stop says it
	}
	if vm.Now != nil {
		vm.Now.Actions, vm.Now.Links = nil, []ui.Link{{Label: copy.RebuildAboutLoss, Href: routes.TapeLost(t.ID)}}
	}
	if p.Damage != nil {
		vm.Now = newFailed(d)
		if t.NoEndAt != nil && t.Condition == library.Damaged {
			vm.Now.Text += " " + d.noEndNote() // a check has said what it still has, and it does not count all the same
		}
	}
	if vm.Stop = newStop(d, now); vm.Stop != nil {
		return vm
	}
	if vm.Now != nil && t.Unlisted {
		vm.Now.Text = join2(vm.Now.Text, unlistedNote(d))
	}
	if vm.Now != nil && hasTape(d) && (p.Damage == nil || p.Damage.NotRead.Files > 0) {
		offerCheck(d, vm.Now)
	}
	vm.Where = copy.RebuildWhere(files(p.Files.Files))
	vm.Sources = newRebuildSources(d, now)
	vm.New = newTape(d)
	vm.Away, vm.Actions, vm.Trips = newActions(d)
	if p.Refused != "" {
		vm.Away, vm.Actions, vm.Trips, vm.Refused = nil, nil, ui.Link{}, p.Refused
	}
	vm.Aside = newAside(d, now)
	return vm
}

// unlistedNote is about a tape of which the catalog may not know everything. One that counts and that is rebuilt has
// to be checked first, which newStop says.
func unlistedNote(d data) string {
	p, id := d.plan, d.plan.Tape.ID
	tried := p.Damage != nil && p.Damage.NotRead.Files == 0 // by a check
	switch counts := p.Tape.Condition == library.OK; {
	case !counts && p.Tape.Condition != library.Damaged:
		return copy.UnlistedNote(id)
	case tried && counts:
		return copy.UnlistedUnreadAlone
	case tried && d.alone():
		if p.Tape.NoEndAt != nil {
			return copy.UnlistedUnreadNoEnd
		}
		return copy.UnlistedUnreadDamaged
	case tried:
		return copy.UnlistedUnread
	case counts:
		return copy.UnlistedNote(id) + " " + copy.UnlistedCheck
	case d.alone() && p.Tape.NoEndAt != nil:
		return copy.UnlistedNote(id) + " " + copy.UnlistedAloneNoEnd
	case d.alone():
		return copy.UnlistedNote(id) + " " + copy.UnlistedAlone
	}
	return copy.UnlistedNote(id) + " " + copy.UnlistedDamaged
}

// newOlder is what the page says about an older copy in place of a plan.
func newOlder(d data) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	n := &NoticeVM{Kind: ui.BoxWarn, Title: copy.RebuildOlder(t.ID), Text: p.Refused, Links: []ui.Link{{Label: copy.RecoveryShowTape, Href: show(t.ID)}}}
	unknown := ""
	if t.Unlisted {
		unknown = unlistedNote(d)
	}
	if only := p.Nowhere.Files; only > 0 {
		n.Kind = ui.BoxBad
		n.Links = append([]ui.Link{{Label: copy.RecoverySeeFiles(files(only)), Href: routes.TapeLostFiles(t.ID)}}, n.Links...)
		n.Text = join2(n.Text, copy.RebuildOlderHas(files(only), only == 1))
		switch {
		case strings.Contains(unknown, copy.RecoveryWithoutNote): // it says the same
		case t.Condition == library.OK:
			n.Text += " " + copy.RebuildOlderRestore
		case t.Condition == library.Damaged && t.NoEndAt != nil:
			n.Text += " " + copy.RebuildOlderNoEnd
		case t.Condition == library.Damaged:
			n.Text += " " + copy.RebuildOlderDamaged
		}
	}
	n.Text = join2(n.Text, unknown)
	// The notice about files that could not be read has the button already.
	if hasTape(d) && !slices.ContainsFunc(d.unread, func(u rebuilding.Unread) bool { return u.Tape.ID == t.ID }) {
		offerCheck(d, n)
	}
	return n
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
	if d.cannotRead {
		n.Text += " " + copy.TapeCannotCheck(id)
		return
	}
	n.Text += " " + copy.RebuildCheckNote
	n.Actions = append(n.Actions, ui.Action{Label: copy.TapeCheckAdd, URL: routes.TapeCheck(id), Target: "#" + sse.ID(rebuildID, id), Kind: ui.BtnOutline, Size: ui.Size40})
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
		if slices.Contains(p.CopiesAway, c.ID) {
			n.Pill = copy.RebuildCopyAway(number)
		}
	}
	return n
}

// newStop says why nothing is rebuilt now, or returns nil.
func newStop(d data, now time.Time) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	tape := ui.Link{Label: copy.RecoveryShowTape, Href: show(t.ID)}
	switch {
	case p.Rebuild != nil:
		n := &NoticeVM{Kind: ui.BoxInfo, Title: copy.RebuildUnderWay(number(p.Rebuild.ID)), Links: []ui.Link{{Label: copy.RecoverySeeJob, Href: routes.Jobs()}}}
		if p.Successor != "" {
			n.Text = copy.RebuildMakes(p.Successor)
		}
		n.Text = join2(n.Text, copy.RebuildUnderWayNote)
		if t.Condition == library.OK && !t.Suspect && t.Missing == 0 {
			n.Text = join2(n.Text, copy.RebuildFound(t.ID))
		}
		return n
	case p.Successor != "":
		n := &NoticeVM{
			Kind: ui.BoxInfo, Title: copy.RebuildHasSuccessor(p.Successor), Text: copy.RebuildHasSuccessorNote,
			Links: []ui.Link{{Label: copy.LostSeeNew, Href: show(p.Successor)}},
		}
		if t.Condition == library.Replaced {
			n.Text = copy.RebuildReplacedNote
		}
		return n
	case t.Replaces != "":
		return &NoticeVM{
			Kind: ui.BoxPanel, Title: copy.RebuildNeverWhole, Text: copy.RecoveryNeverComplete(t.ID, t.Replaces),
			Links: []ui.Link{{Label: copy.LostRebuild, Href: routes.TapeRebuild(t.Replaces)}, tape},
		}
	case t.Condition == library.Standby:
		return &NoticeVM{Kind: ui.BoxPanel, Title: copy.RebuildNotNeeded, Text: copy.RebuildStandbyNote, Links: []ui.Link{tape}}
	case t.Condition == library.Replaced || t.Condition == library.Retired:
		return &NoticeVM{Kind: ui.BoxPanel, Title: copy.RebuildNotNeeded, Text: copy.RebuildNotNeededNote, Links: []ui.Link{tape}}
	case d.snapshots() && p.Files.Files > 0 && (t.Condition != library.OK || t.Suspect):
		return newSnapshots(d, now)
	case t.PartOf != "" && p.Files.Files > 0 && (t.Condition != library.OK || p.Damage != nil):
		return newOlder(d)
	case t.Condition == library.OK && t.Unlisted:
		n := &NoticeVM{Kind: ui.BoxWarn, Title: copy.UnlistedCheckFirst(t.ID), Text: copy.UnlistedNote(t.ID) + " " + copy.UnlistedCheck, Links: []ui.Link{tape}}
		offerCheck(d, n)
		return n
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
	case p.Files.Files == 0 && t.Unlisted:
		n := &NoticeVM{Kind: ui.BoxBad, Title: copy.UnlistedTitle(t.ID), Text: unlistedNote(d), Links: []ui.Link{tape}}
		if hasTape(d) { // also after a check that has failed, because there is nothing else to do here
			offerCheck(d, n)
		}
		return n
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
	case t.NoEndAt != nil:
		if gone = (catalog.Amount{}); p.Damage != nil {
			gone = p.Damage.Nowhere
		}
	case p.Damage != nil:
		onNAS, gone = p.Damage.OnNAS, p.Damage.Nowhere
		if still := p.Damage.Readable.Files; still > 0 {
			one := SourceVM{Title: copy.RebuildStillReads(t.ID), Note: copy.RebuildReadOn(format.Date(p.Damage.At, now)), Amount: files(still), Tone: ui.Ok}
			if d.cannotRead {
				one.Note, one.Tone = copy.RebuildTooOld(t.ID, ""), ui.Warn
			}
			all = append(all, one)
		}
	case hasTape(d):
		one := SourceVM{Title: copy.RebuildStillReads(t.ID), Note: copy.RebuildUnknownReads(t.ID, filesOrNone(gone)), Amount: copy.RebuildNotRead, Tone: ui.Muted}
		if d.cannotRead {
			one.Note = copy.RebuildTooOld(t.ID, filesOrNone(gone))
		}
		if gone.Files > 0 {
			one.Tone, one.Link = ui.Warn, ui.Link{Label: copy.RecoverySeeFiles(files(gone.Files)), Href: routes.TapeLostFiles(t.ID)}
		}
		all, gone = append(all, one), catalog.Amount{}
	}
	if onNAS.Files > 0 {
		all = append(all, SourceVM{Title: copy.RecoveryNAS, Note: d.onNAS(now), Amount: files(onNAS.Files), Tone: ui.Ok})
		if d.notSeen() != "" {
			all[len(all)-1].Tone = ui.Warn
		}
	}
	for _, o := range others {
		one := SourceVM{Title: d.copyAt(o.Tape), Note: onCopy(o.Tape, now), Amount: files(o.Files), Tone: ui.Ok}
		if o.Away || o.Tape.Suspect || slices.Contains(p.CannotRead, o.Tape.ID) {
			one.Tone = ui.Warn
		}
		all = append(all, one)
	}
	if only := p.OnlyOld().Files; only > 0 && t.NoEndAt != nil {
		if hasTape(d) {
			one := SourceVM{
				Title: copy.RebuildReadLast(t.ID), Note: copy.RebuildNoEndReads, Amount: files(only), Tone: ui.Warn,
				Link: ui.Link{Label: copy.RecoverySeeFiles(files(p.Nowhere.Files)), Href: routes.TapeLostFiles(t.ID)},
			}
			if d.cannotRead {
				one.Note = copy.RebuildTooOld(t.ID, files(only))
			}
			all = append(all, one)
		} else {
			gone = p.Nowhere
		}
	}
	for i := range all {
		all[i].Number = strconv.Itoa(i + 1)
	}
	if p.Damage != nil && p.Damage.OnlyHere.Files > 0 && t.NoEndAt == nil {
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
	vm := NewTapeVM{Label: t.Name, Number: p.Next, NumberNote: copy.RebuildNumberNote(t.ID), Time: timesWithWait(p), Old: t.ID, OldNote: copy.RebuildOldDestroyed}
	switch t.Condition {
	case library.OK, library.Damaged:
		vm.OldNote = copy.RebuildOldDamaged(p.Next)
	case library.Lost:
		vm.OldNote = copy.RebuildOldLost(p.Next)
		if t.NoEndAt != nil {
			vm.OldNote = copy.RebuildOldNoEnd
		}
	}
	vm.Blank, vm.Count = blank(p)
	return vm
}

// blank says whether there is a tape for the new one. The jobs in the queue come first.
func blank(p app.RecoveryPlan) (text string, count ui.Link) {
	kind := ""
	if p.New != 0 {
		kind = format.Generation(p.New) + " "
	}
	tapes := func(n int) string { return format.CountOf(n, "blank "+kind+"tape", "blank "+kind+"tapes") }
	if p.Blank == nil {
		return copy.RebuildNotCounted(tapes(1)), ui.Link{Label: copy.RebuildCount, Href: routes.Tapes()}
	}
	planned := ""
	if p.BlankPlanned > 0 {
		planned = format.Count(p.BlankPlanned)
	}
	shelf := copy.RebuildShelf(tapes(*p.Blank), planned, p.BlankPlanned == 1)
	if buy := p.ToBuy(); buy > 0 {
		return copy.RebuildShort(shelf, tapes(buy)), count
	}
	return copy.RebuildEnough(shelf), count
}

// newActions offers to rebuild now, and to wait for the tapes that are away if they have files
// that nothing closer has.
func newActions(d data) (notes []NoticeVM, actions []ui.Action, trips ui.Link) {
	p := d.plan
	rebuild := ui.Action{Label: copy.RebuildNow, URL: routes.TapeRebuild(p.Tape.ID), Name: fieldWait, Value: "false", Target: "#" + sse.ID(rebuildID, p.Tape.ID), Kind: ui.BtnPrimary, Size: ui.Size44}
	actions = []ui.Action{rebuild}
	var here, away, where, unread []string
	var later, never int64 // files
	for _, o := range d.others() {
		switch {
		case slices.Contains(p.CannotRead, o.Tape.ID):
			unread, never = append(unread, o.Tape.ID), never+o.Files
		case o.Away:
			away, where, later = append(away, o.Tape.ID), append(where, d.copyAt(o.Tape)), later+o.Files
		default:
			here = append(here, o.Tape.ID)
		}
	}
	if len(here) > 0 {
		notes = append(notes, NoticeVM{Kind: ui.BoxInfo, Text: copy.RebuildAsks(copy.And(here...), len(here) > 1)})
	}
	if len(unread) > 0 {
		notes = append(notes, NoticeVM{Kind: ui.BoxWarn, Text: copy.RebuildCannotRead(copy.And(unread...), files(never))})
	}
	if len(away) == 0 {
		return notes, actions, trips
	}
	// Of a tape that nobody has read since it was damaged, the rest is not known.
	without := ""
	if p.Damage != nil || !hasTape(d) {
		gone := p.Nowhere.Files
		if p.Damage != nil {
			gone = p.Damage.Nowhere.Files + p.Damage.OnlyHere.Files
		}
		without = files(p.Files.Files - gone - later - never)
	}
	names := copy.And(away...)
	notes = append(notes, NoticeVM{Kind: ui.BoxWarn, Text: copy.RebuildWithout(without, files(later), names, len(away) > 1) + " " + copy.RebuildOrWait(copy.And(where...))})
	wait := rebuild
	wait.Label, wait.Value, wait.Kind = copy.RebuildWait(names), "true", ui.BtnOutline
	return notes, append(actions, wait), ui.Link{Label: copy.RebuildToTrips, Href: routes.Trips()}
}

func newAside(d data, now time.Time) (all []NoticeVM) {
	p, t := d.plan, d.plan.Tape
	switch {
	case p.Damage != nil && p.CleanedAt != nil:
		all = append(all, NoticeVM{Title: copy.RebuildClean, Text: copy.RebuildCleaned(format.Date(*p.CleanedAt, now), p.OthersRead)})
	case hasTape(d) && t.NoEndAt == nil:
		all = append(all, NoticeVM{Title: copy.RebuildCleanFirst, Text: copy.RebuildCleanHint})
	}
	after := NoticeVM{Title: copy.RebuildAfter, Text: copy.RebuildAfterNote(t.Name)}
	if !t.Full {
		after.Text += " " + copy.RebuildNoMoreFiles(t.ID)
	}
	if hasTape(d) {
		after.Text += " " + copy.RebuildKeepOld(t.ID)
	}
	return append(all, after)
}
