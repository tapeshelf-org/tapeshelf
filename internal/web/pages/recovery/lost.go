package recovery

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// LostVM is the page "Mark a tape as lost or damaged" below its title.
type LostVM struct {
	ID      string
	Safe    NoticeVM   // the first thing that somebody has to know
	Now     *NoticeVM  // what is so already; nil for a tape that counts
	Unread  []NoticeVM // about other tapes that somebody should check first
	Ask     AskVM
	Where   string // the heading of Sources
	Sources []SourceVM
	Chain   *ChainVM // of a tape in a chain on several tapes, and nil otherwise
	KeepTwo KeepTwoVM
}

// KeepTwoVM is the advice to keep a second copy, without a title if nobody needs it.
type KeepTwoVM struct {
	NoticeVM
	collections.KeepTwoVM // without a button for snapshots
}

// AskVM is the question what has happened. Blocked says why nobody can answer it now; then
// there are no reasons.
type AskVM struct {
	MarkURL    string // to find out whether the caller may
	Title, Sub string
	Blocked    string
	Link       ui.Link
	Hint       string // why there is only one reason
	Reasons    []ReasonVM
}

// ReasonVM is one answer, with what tapeshelf does then. The page shows Do only for the
// one that is chosen.
type ReasonVM struct {
	ui.ChoiceProps
	Do DoVM
}

// DoVM is what a button does. RebuildURL is that of the action behind the plan to which
// Rebuild leads: if the caller cannot do that, neither the button nor the step is there.
type DoVM struct {
	Class       string // which shows it for its reason
	Steps       []string
	RebuildURL  string
	RebuildStep string
	Rebuild     ui.Action
	Mark        ui.Action // next to Rebuild
	MarkAlone   ui.Action // without it
	Note        string
}

// The fields of the two forms.
const (
	fieldReason = "reason"
	fieldWait   = "wait_for_copy"
)

func newHeader(t library.Tape, snapshots bool, fragment string) ui.HeaderProps {
	h := ui.HeaderProps{Back: ui.Link{Label: copy.Tapes, Href: show(t.ID)}, Title: copy.TapeLost, Sub: copy.LostSub}
	if fragment == rebuildID {
		h.Title, h.Sub = copy.TapeRebuild, copy.RebuildSub
		if t.Condition == library.Lost || t.Condition == library.Destroyed {
			h.Title = copy.RebuildLostTape
		}
		if snapshots {
			h.Title, h.Sub = copy.SnapshotsLostTape, copy.SnapshotsLostSub
		}
	}
	return h
}

func newLost(d data, now time.Time) LostVM {
	p := d.plan
	vm := LostVM{
		ID: sse.ID(lostID, p.Tape.ID), Safe: newSafe(d), Now: newNow(d), Unread: newUnread(d, lostID), Ask: newAsk(d, now),
		Where: copy.LostWhere(files(p.Files.Files)), Chain: newChain(d, now), KeepTwo: newKeepTwo(d),
	}
	if p.Files.Files > 0 {
		vm.Sources = newLostSources(d, now)
	}
	return vm
}

// newSafe says with numbers what is left without the tape. It is green only if nothing is known
// that speaks against it.
func newSafe(d data) (n NoticeVM) {
	p, all := d.plan, files(d.plan.Files.Files)
	n.Text = copy.LostSafeOn(filesOrNone(p.OnNAS), filesOrNone(p.OnTapes))
	doubts := d.doubts()
	switch {
	case p.Files.Files == 0:
		n = NoticeVM{Kind: ui.BoxInfo, Title: copy.RecoveryNoFiles}
	case p.Nowhere.Files == p.Files.Files:
		n = NoticeVM{Kind: ui.BoxBad, Title: copy.LostNoneSafe(all, p.Tape.ID)}
	case p.Nowhere.Files > 0:
		n.Kind, n.Title = ui.BoxBad, copy.LostSomeSafe(format.Count(p.Nowhere.Files), all, p.Tape.ID, p.Nowhere.Files == 1)
	case doubts != "":
		n.Kind, n.Title = ui.BoxWarn, copy.LostMaybeSafe(all, p.Tape.ID)
	default:
		n.Kind, n.Title = ui.BoxOk, copy.LostAllSafe(all, p.Tape.ID)
	}
	c := d.chain()
	if c != nil && p.Files.Files > 0 {
		n = safeInChain(d, lossesOf(c), n.Kind)
	}
	n.Text = join2(n.Text, doubts)
	if t := p.Tape; t.Unlisted {
		if n.Kind != ui.BoxBad {
			n.Kind, n.Title = ui.BoxWarn, copy.UnlistedTitle(t.ID)
		}
		n.Text = join2(n.Text, copy.UnlistedNote(t.ID)+" "+copy.UnlistedNumbers)
	}
	// The same files are not the same as a snapshot, which says when there were which of them.
	if e := p.Snapshots; e != nil && e.On > 0 && c == nil {
		n.Text = join2(n.Text, d.olderSnapshots(library.OK))
		if n.Kind == ui.BoxOk && e.Also < e.On {
			n.Kind = ui.BoxWarn
		}
	}
	if e := p.Snapshots; e != nil && e.Chain != nil && n.Kind == ui.BoxOk && e.Chain.Lacks.Files > e.Chain.Elsewhere.Files {
		n.Kind = ui.BoxWarn // snapshots on other tapes of the chain lack files too
	}
	if missing := p.Tape.Missing; missing > 0 {
		if n.Kind == ui.BoxOk {
			n.Kind = ui.BoxWarn
		}
		n.Text = join2(n.Text, copy.RecoveryTapeLacks(p.Tape.ID, files(missing)))
		n.Links = []ui.Link{{Label: copy.RebuildLacksList, Href: routes.TapeMissing(p.Tape.ID, "")}}
	}
	return n
}

// safeInChain says it for a tape in a chain on several tapes, where the snapshots matter more than the files on the tape.
func safeInChain(d data, l losses, kind ui.BoxKind) NoticeVM {
	p := d.plan
	n := NoticeVM{Kind: kind, Title: copy.LostOfChain(p.Tape.ID, len(d.chain().Snapshots), len(l.gone), len(l.lacking), l.most), Text: copy.RecoveryEverythingElsewhere}
	if p.Nowhere.Files > 0 {
		n.Text = copy.LostNowhere(amount(p.Nowhere), p.Nowhere.Files == 1)
	}
	if len(l.saved) > 0 {
		n.Text += " " + copy.LostFromAnotherChain(len(l.saved))
	}
	doubtful := len(l.saved) > 0 && slices.ContainsFunc(p.Snapshots.Newest, func(n library.SnapshotTape) bool { return n.Doubtful })
	if n.Kind == ui.BoxOk && doubtful {
		n.Kind = ui.BoxWarn
	}
	return n
}

// doubts says why files may not be where the catalog has them, or is empty.
func (d data) doubts() string {
	text := d.notSeen()
	if d.plan.OnNAS.Files > 0 && d.plan.ScannedAt == nil {
		text = join2(text, copy.RecoveryScanNotEnded)
	}
	return join2(text, d.suspects())
}

// suspects is about the other tapes that have to be checked themselves, or empty.
func (d data) suspects() string {
	var suspect []string
	add := func(t library.Tape) {
		if t.Suspect && !slices.Contains(suspect, t.ID) {
			suspect = append(suspect, t.ID)
		}
	}
	for _, o := range d.plan.Others {
		add(o.Tape)
	}
	if e := d.plan.Snapshots; e != nil {
		for _, t := range e.Tapes {
			add(t)
		}
		for _, n := range e.Newest {
			add(n.Tape)
		}
	}
	if len(suspect) == 0 {
		return ""
	}
	return copy.RecoverySuspect(copy.And(suspect...), len(suspect) > 1)
}

// newNow is about a tape that does not count any more.
func newNow(d data) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	n := &NoticeVM{Kind: ui.BoxWarn}
	rebuild := ui.Link{Label: copy.LostRebuild, Href: routes.TapeRebuild(t.ID)}
	damaged := copy.LostIsDamagedNote
	if d.alone() {
		rebuild.Label, damaged = copy.SnapshotsWhatNow, copy.LostIsDamagedSnapshots
	}
	if t.NoEndAt != nil {
		damaged = d.noEndNote()
	}
	switch t.Condition {
	case library.OK:
		return newFound(d)
	case library.Lost:
		n.Title, n.Text = copy.LostIsLost(t.ID), copy.LostIsLostNote
		if t.NoEndAt != nil {
			n.Text = copy.LostIsLostNoEnd
		}
		if !slices.Contains(p.Can, library.OK) {
			n.Text = copy.LostTooLate(p.Successor)
			break
		}
		kind := ui.BtnOutline
		if p.InDrive {
			n.Text, kind = copy.LostIsThere(t.ID), ui.BtnPrimary
		}
		n.Actions = []ui.Action{{Label: copy.LostFound(t.ID), URL: routes.TapeFound(t.ID), Version: t.Version, Target: "#" + sse.ID(lostID, t.ID), Kind: kind, Size: ui.Size40}}
		n.Links = []ui.Link{rebuild}
	case library.Damaged:
		n.Title, n.Text, n.Links = copy.LostIsDamaged(t.ID), damaged, []ui.Link{rebuild}
	case library.Destroyed:
		n.Kind, n.Title, n.Text, n.Links = ui.BoxInfo, copy.LostIsDestroyed(t.ID), copy.LostIsDestroyedNote, []ui.Link{rebuild}
	case library.Replaced:
		n.Kind, n.Title, n.Text = ui.BoxInfo, copy.LostIsReplaced(t.ID), copy.LostIsReplacedNote(t.ReplacedBy)
		if p.KeepAs > 0 {
			as := strconv.Itoa(p.KeepAs)
			label, note := copy.LostKeep(t.ID, as), copy.LostKeepNote(as)
			if t.WasDamaged {
				label, note = copy.LostKeepDamaged(t.ID), copy.LostKeepDamagedNote(as)
			}
			if t.NoEndAt != nil {
				label, note = copy.LostKeepDamaged(t.ID), copy.LostKeepNoEndNote
			}
			n.Text += " " + note
			n.Actions = []ui.Action{{Label: label, URL: routes.TapeKeep(t.ID), Version: t.Version, Target: "#" + sse.ID(lostID, t.ID), Kind: ui.BtnOutline, Size: ui.Size40}}
		} else {
			n.Text = join2(n.Text, p.KeepRefused)
		}
	case library.Standby:
		n.Kind, n.Title, n.Text = ui.BoxInfo, copy.LostIsStandby(t.ID), copy.CaseStandby
	default: // library.Retired
		n.Kind, n.Title, n.Text = ui.BoxInfo, copy.LostIsRetired(t.ID), copy.LostIsRetiredNote
	}
	if p.Successor != "" {
		n.Links = []ui.Link{{Label: copy.LostSeeNew, Href: show(p.Successor)}}
		if t.ReplacedBy == "" && slices.Contains(p.Can, library.OK) {
			n.Text += " " + copy.LostBeingReplaced(p.Successor)
		}
	}
	return n
}

// noEndNote is about a damaged tape without an end of data.
func (d data) noEndNote() string {
	if d.alone() {
		return copy.LostIsNoEndSnapshots
	}
	return copy.LostIsNoEndNote
}

// newFound is about a tape that counts while a new one is made in its place, or nil.
func newFound(d data) *NoticeVM {
	p, t, id := d.plan, d.plan.Tape, ""
	if p.Rebuild == nil && p.Successor == "" {
		return nil
	}
	n := &NoticeVM{Kind: ui.BoxInfo, Title: copy.LostStillCounts(t.ID)}
	if p.Rebuild != nil {
		id = number(p.Rebuild.ID)
		n.Links = []ui.Link{{Label: copy.RecoverySeeJob, Href: routes.Jobs()}}
	}
	n.Text = copy.LostStillCountsNote(t.ID, p.Successor, id)
	return n
}

// reason is one of the things that can happen to a tape.
type reason struct {
	title, note string
	verb        string // in "Mark lost and rebuild"
	keep        func(tape string) string
	confirm     func(tape string) string
}

var reasons = map[library.Condition]reason{
	library.Lost:      {title: copy.LostLost, note: copy.LostLostNote, verb: "lost", keep: copy.LostStepKeepLost},
	library.Damaged:   {title: copy.LostDamaged, note: copy.LostDamagedNote, verb: "damaged", keep: copy.LostStepKeepDamaged, confirm: copy.LostConfirmDamaged},
	library.Destroyed: {title: copy.LostDestroyed, note: copy.LostDestroyNote, verb: "destroyed", keep: copy.LostStepKeepDestroyed},
}

func newAsk(d data, now time.Time) AskVM {
	p, t := d.plan, d.plan.Tape
	ask := AskVM{MarkURL: routes.TapeLost(t.ID), Title: copy.LostWhat(t.ID)}
	ask.Sub = format.Dots(t.Name, format.Bytes(t.Usage.Used()))
	if c := d.chain(); c != nil {
		ask.Sub = format.Dots(t.Name, copy.LostChainOfTape(c.Place, len(c.Tapes)), format.Bytes(t.Usage.Used()))
	}
	switch to := d.goesTo(t); {
	case to != "":
		ask.Sub = format.Dots(ask.Sub, copy.LostOnTheWay(to))
	case t.Place != "" && t.Condition != library.Destroyed:
		ask.Sub = format.Dots(ask.Sub, copy.LostLastSeen(d.place(t.Place).Name))
	}
	if t.Condition != library.OK {
		ask.Title = copy.LostWhatElse(t.ID)
	}
	if p.Job != 0 && !p.JobRests {
		ask.Blocked, ask.Link = copy.LostInUse(t.ID, number(p.Job)), ui.Link{Label: copy.RecoverySeeJob, Href: routes.Jobs()}
		return ask
	}
	for _, is := range p.Can {
		r, ok := reasons[is]
		if !ok {
			continue // found, which has a button of its own
		}
		if p.InDrive && is != library.Damaged {
			ask.Hint = copy.LostInDrive(t.ID)
			continue
		}
		ask.Reasons = append(ask.Reasons, ReasonVM{
			ChoiceProps: ui.ChoiceProps{Radio: true, Card: true, Name: fieldReason, Value: string(is), Title: r.title, Note: r.note},
			Do:          newDo(d, is, r, now),
		})
	}
	// A check that has failed answers the question.
	i := 0
	if p.Damage != nil {
		i = max(0, slices.IndexFunc(ask.Reasons, func(r ReasonVM) bool { return r.Value == string(library.Damaged) }))
	}
	if len(ask.Reasons) > 0 {
		ask.Reasons[i].Checked = true
	}
	return ask
}

func newDo(d data, is library.Condition, r reason, now time.Time) DoVM {
	p, t := d.plan, d.plan.Tape
	if t.NoEndAt != nil && is == library.Damaged {
		r.confirm = copy.LostConfirmNoEnd
	}
	if d.alone() && is == library.Damaged {
		only, first := filesOrNone(p.Nowhere), filesOrNone(p.Nowhere)
		if t.NoEndAt != nil {
			first = "" // it does not count either when it is found, so nothing has to come first
		}
		r.keep = func(id string) string {
			return copy.LostStepKeepAlone(id, first, t.Condition == library.Lost, t.Unlisted)
		}
		r.confirm = func(id string) string { return copy.LostConfirmDamagedAlone(id, only, t.Unlisted, t.NoEndAt != nil) }
	}
	if is == library.Destroyed {
		doubts := d.notSeen()
		if t.Unlisted {
			doubts = join2(doubts, copy.UnlistedNote(t.ID))
		}
		r.confirm = func(id string) string { return copy.LostConfirmDestroyed(id, doubts) }
	}
	mark := ui.Action{Name: fieldReason, Value: string(is), URL: routes.TapeLost(t.ID), Version: t.Version, Target: "#" + sse.ID(lostID, t.ID), Size: ui.Size44}
	if r.confirm != nil {
		mark.Confirm = r.confirm(t.ID)
	}
	do := DoVM{Class: "recovery-for-" + string(is), Steps: []string{copy.LostStepMark(t.ID, r.verb), r.keep(t.ID)}, Note: copy.LostOnly}
	if to := d.goesTo(t); to != "" && is == library.Lost {
		do.Steps = append(do.Steps, copy.LostStepTrip(t.ID, to))
	}
	if t.Condition == library.OK && !t.Full && len(p.Copies) == 0 && !d.snapshots() {
		do.Steps = append(do.Steps, copy.LostStepOpen(t.ID))
	}
	if d.chain() != nil {
		do.Steps = d.chainSteps(is, r, do.Steps[2:], now)
	} else if d.snapshots() {
		do.Steps = append(do.Steps, d.lastSnapshot(now), d.olderSnapshots(is))
	} else if p.OnNAS.Files > 0 && len(p.Copies) == 0 {
		do.Note = copy.LostOnly + " " + copy.LostWaitsAgain
	}
	do.Mark, do.MarkAlone = mark, mark
	do.Mark.Label, do.MarkAlone.Label = copy.LostOnlyMark(r.verb), copy.LostMark(r.verb)
	do.MarkAlone.Kind, do.MarkAlone.Key = ui.BtnPrimary, string(is)+"-alone"
	if p.Successor == "" && p.Rebuild == nil && p.Nowhere.Files < p.Files.Files && !d.snapshots() && t.Replaces == "" && t.PartOf == "" {
		do.RebuildURL = routes.TapeRebuild(t.ID)
		// The job reads the old tape only if it is damaged, as app.RecoveryPlan.TimeReads says.
		after := p
		if is != library.Damaged {
			after.Read = slices.DeleteFunc(slices.Clone(p.Read), func(r app.RebuildRead) bool { return r.Tape == t.ID })
		}
		do.RebuildStep = copy.LostStepRebuild(t.Name, p.Next, times(after))
		do.Rebuild = mark
		do.Rebuild.Label, do.Rebuild.URL, do.Rebuild.Kind = copy.LostAndRebuild(r.verb), routes.TapeLostAndRebuild(t.ID), ui.BtnPrimary
	}
	return do
}

// chainSteps are the steps for a tape in a chain on several tapes. more are those that have nothing to do with it.
func (d data) chainSteps(is library.Condition, r reason, more []string, now time.Time) []string {
	id := d.plan.Tape.ID
	steps := []string{copy.LostStepMarkShort(id, r.verb)}
	if is == library.Damaged {
		steps = append(steps, r.keep(id))
	}
	steps = append(append(steps, more...), d.chainEnds(now), d.kept())
	if is != library.Lost { // its answer says that nothing changes if it turns up
		steps = append(steps, d.chainHint(is))
	}
	return slices.DeleteFunc(steps, func(s string) bool { return s == "" })
}

// newLostSources are the places where the files are without the tape.
func newLostSources(d data, now time.Time) []SourceVM {
	p := d.plan
	nas := SourceVM{Title: copy.RecoveryNAS, Note: copy.RecoveryNotOnNAS, Amount: copy.RecoveryNone, Tone: ui.Muted}
	if p.OnNAS.Files > 0 {
		nas.Note, nas.Amount, nas.Tone = d.onNAS(now), files(p.OnNAS.Files), ui.Ok
		if d.notSeen() != "" {
			nas.Tone = ui.Warn
		}
		if d.chain() != nil && d.plan.Snapshots.Begins {
			nas.Note += " " + copy.LostChainPutsOnTape
		}
	}
	all := append([]SourceVM{nas}, copies(d, now)...)
	if p.Nowhere.Files == 0 {
		return append(all, SourceVM{Title: copy.RecoveryNowhere, Note: copy.RecoveryEverythingElsewhere, Amount: copy.RecoveryNone, Tone: ui.Muted})
	}
	note := copy.RecoveryStayInCatalog
	if len(p.Folders) > 0 {
		note = copy.RecoveryOnlyThere(p.Folders[0].Path, len(p.Folders) > 1)
	}
	return append(all, nowhere(p, copy.RecoveryNowhere, note, p.Nowhere))
}

// onCopy is about the files that another tape has. When a suspect tape was read back says nothing
// about what it still has.
func onCopy(t library.Tape, now time.Time) string {
	if t.Suspect {
		return join2(copy.RecoveryOnCopy(""), copy.RecoverySuspect(t.ID, false))
	}
	return copy.RecoveryOnCopy(day(t.CheckedAt, now))
}

// copies are the other tapes, as far as they have what the NAS does not, or else the
// copies of the volume in one entry.
func copies(d data, now time.Time) (all []SourceVM) {
	p := d.plan
	for _, o := range p.Others {
		one := SourceVM{Title: d.copyAt(o.Tape), Note: onCopy(o.Tape, now), Amount: files(o.Files), Tone: ui.Ok}
		if o.Tape.Suspect {
			one.Tone = ui.Warn
		}
		all = append(all, one)
	}
	if len(all) > 0 {
		return all
	}
	one := SourceVM{Title: copy.RecoveryOtherTape, Amount: copy.RecoveryNone, Tone: ui.Muted}
	if d.chain() != nil && d.collection.Copies <= 1 {
		one.Note = copy.LostChainKeepsCopies(d.collection.Name, format.CountOf(d.collection.Copies, "copy", "copies"))
	} else if d.snapshots() && len(p.Copies) == 0 {
		one.Note = d.olderSnapshots(library.OK)
	} else if len(p.Copies) > 0 {
		names := make([]string, len(p.Copies))
		for i, c := range p.Copies {
			names[i] = d.copyAt(c)
		}
		one.Note, one.Amount = copy.RecoveryNotNeeded(strings.Join(names, ", ")), copy.RecoveryNoneNeeded
		if p.OnNAS.Files < p.Files.Files {
			one.Note = copy.RecoveryCopyLacks(strings.Join(names, ", "))
			one.Amount = copy.RecoveryNone
		}
	} else {
		one.Note = copy.RecoveryNoOtherTape(d.collection.Name, format.CountOf(d.collection.Copies, "copy", "copies"), p.Tape.ID, d.collection.Copies <= 1)
	}
	return []SourceVM{one}
}

// newKeepTwo suggests a second copy to a collection that keeps one.
func newKeepTwo(d data) (vm KeepTwoVM) {
	c, volumes := d.collection, 0
	for _, v := range c.Volumes {
		if v.State != library.VolumePlanned && v.State != library.VolumeReplaced {
			volumes++
		}
	}
	if c.Copies > 1 || volumes == 0 || c.State != collection.Active {
		return vm
	}
	if c.Kind == collection.Snapshot {
		volumes = 1 // the second chain begins with a full copy, and gets no older snapshot
	}
	vm.NoticeVM = NoticeVM{Kind: ui.BoxRaised, Title: copy.LostAgain, Text: copy.LostKeepTwoNote(c.Name, strconv.Itoa(volumes)+" more "+plural(volumes, "tape", "tapes"))}
	if d.second != nil {
		vm.KeepTwoVM = collections.NewKeepTwo(c, *d.second, d.places, sse.ID(lostID, d.plan.Tape.ID))
	} else { // the second copy of snapshots is a chain of its own, which the settings explain
		vm.Links = []ui.Link{{Label: copy.TapeKeepTwo(c.Name), Href: routes.CollectionSettings(c.ID)}}
	}
	return vm
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
