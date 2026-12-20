package recovery

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// LostVM is the page "Mark a tape as lost or damaged" below its title.
type LostVM struct {
	ID      string
	Safe    NoticeVM  // the first thing that somebody has to know
	Now     *NoticeVM // what is so already; nil for a tape that counts
	Ask     AskVM
	Where   string // the heading of Sources
	Sources []SourceVM
	KeepTwo NoticeVM // without a title if nobody needs the advice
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

func newHeader(d data, fragment string) ui.HeaderProps {
	h := ui.HeaderProps{Back: ui.Link{Label: copy.Tapes, Href: show(d.plan.Tape.ID)}, Title: copy.TapeLost, Sub: copy.LostSub}
	if fragment == rebuildID {
		h.Title, h.Sub = copy.TapeRebuild, copy.RebuildSub
		if d.plan.Damage == nil && (d.plan.Tape.Condition == library.Lost || d.plan.Tape.Condition == library.Destroyed) {
			h.Title = copy.RebuildLostTape
		}
	}
	return h
}

func newLost(d data, now time.Time) LostVM {
	p := d.plan
	vm := LostVM{
		ID: sse.ID(lostID, p.Tape.ID), Safe: newSafe(d), Now: newNow(d), Ask: newAsk(d),
		Where: copy.LostWhere(files(p.Files.Files)), KeepTwo: newKeepTwo(d),
	}
	if p.Files.Files > 0 {
		vm.Sources = newLostSources(d, now)
	}
	return vm
}

// newSafe says with numbers what is left without the tape.
func newSafe(d data) NoticeVM {
	p, all := d.plan, files(d.plan.Files.Files)
	elsewhere := copy.LostSafeOn(filesOrNone(p.OnNAS), filesOrNone(p.OnTapes))
	switch {
	case p.Files.Files == 0:
		return NoticeVM{Kind: ui.BoxInfo, Title: copy.RecoveryNoFiles}
	case p.Nowhere.Files == 0:
		return NoticeVM{Kind: ui.BoxOk, Title: copy.LostAllSafe(all, p.Tape.ID), Text: elsewhere}
	case p.Nowhere.Files == p.Files.Files:
		return NoticeVM{Kind: ui.BoxBad, Title: copy.LostNoneSafe(all, p.Tape.ID)}
	}
	return NoticeVM{Kind: ui.BoxBad, Title: copy.LostSomeSafe(format.Count(p.Nowhere.Files), all, p.Tape.ID, p.Nowhere.Files == 1), Text: elsewhere}
}

// newNow is about a tape that does not count any more.
func newNow(d data) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	n := &NoticeVM{Kind: ui.BoxWarn}
	rebuild := ui.Link{Label: copy.LostRebuild, Href: routes.TapeRebuild(t.ID)}
	switch t.Condition {
	case library.OK:
		return nil
	case library.Lost:
		n.Title, n.Text = copy.LostIsLost(t.ID), copy.LostIsLostNote
		if !slices.Contains(p.Can, library.OK) {
			n.Text = copy.LostTooLate(p.Successor)
			break
		}
		kind := ui.BtnOutline
		if p.InDrive {
			n.Text, kind = copy.LostIsThere(t.ID), ui.BtnPrimary
		}
		n.Actions = []ui.Action{{Label: copy.LostFound(t.ID), URL: routes.TapeFound(t.ID), Target: "#" + sse.ID(lostID, t.ID), Kind: kind, Size: ui.Size40}}
		n.Links = []ui.Link{rebuild}
	case library.Damaged:
		n.Title, n.Text, n.Links = copy.LostIsDamaged(t.ID), copy.LostIsDamagedNote, []ui.Link{rebuild}
	case library.Destroyed:
		n.Kind, n.Title, n.Text, n.Links = ui.BoxInfo, copy.LostIsDestroyed(t.ID), copy.LostIsDestroyedNote, []ui.Link{rebuild}
	case library.Replaced:
		n.Kind, n.Title, n.Text = ui.BoxInfo, copy.LostIsReplaced(t.ID), copy.LostIsReplacedNote(t.ReplacedBy)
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
	library.Destroyed: {title: copy.LostDestroyed, note: copy.LostDestroyNote, verb: "destroyed", keep: copy.LostStepKeepDestroyed, confirm: copy.LostConfirmDestroyed},
}

func newAsk(d data) AskVM {
	p, t := d.plan, d.plan.Tape
	ask := AskVM{MarkURL: routes.TapeLost(t.ID), Title: copy.LostWhat(t.ID)}
	ask.Sub = join(t.Name, format.Bytes(t.Usage.Used()))
	if t.Place != "" && t.Condition != library.Destroyed {
		ask.Sub = join(ask.Sub, copy.LostLastSeen(d.place(t.Place).Name))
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
			Do:          newDo(d, is, r),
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

func newDo(d data, is library.Condition, r reason) DoVM {
	p, t := d.plan, d.plan.Tape
	mark := ui.Action{Name: fieldReason, Value: string(is), URL: routes.TapeLost(t.ID), Target: "#" + sse.ID(lostID, t.ID), Size: ui.Size44}
	if r.confirm != nil {
		mark.Confirm = r.confirm(t.ID)
	}
	do := DoVM{Class: "recovery-for-" + string(is), Steps: []string{copy.LostStepMark(t.ID, r.verb), r.keep(t.ID)}, Note: copy.LostOnly}
	if p.OnNAS.Files > 0 && len(p.Copies) == 0 {
		do.Note = copy.LostOnly + " " + copy.LostWaitsAgain
	}
	do.Mark, do.MarkAlone = mark, mark
	do.Mark.Label, do.MarkAlone.Label = copy.LostOnlyMark(r.verb), copy.LostMark(r.verb)
	do.MarkAlone.Kind, do.MarkAlone.Key = ui.BtnPrimary, string(is)+"-alone"
	if p.Successor == "" && p.Rebuild == nil && p.Nowhere.Files < p.Files.Files {
		do.RebuildURL = routes.TapeRebuild(t.ID)
		do.RebuildStep = copy.LostStepRebuild(t.Name, p.Next, times(p))
		do.Rebuild = mark
		do.Rebuild.Label, do.Rebuild.URL, do.Rebuild.Kind = copy.LostAndRebuild(r.verb), routes.TapeLostAndRebuild(t.ID), ui.BtnPrimary
	}
	return do
}

// newLostSources are the places where the files are without the tape.
func newLostSources(d data, now time.Time) []SourceVM {
	p, t := d.plan, d.plan.Tape
	nas := SourceVM{Title: copy.RecoveryNAS, Note: copy.RecoveryNotOnNAS, Amount: copy.RecoveryNone, Tone: ui.Muted}
	if p.OnNAS.Files > 0 {
		nas.Note, nas.Amount, nas.Tone = copy.RecoveryOnNAS(t.ID, seen(p, now)), files(p.OnNAS.Files), ui.Ok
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

// copies are the other tapes, as far as they have what the NAS does not, or else the
// copies of the volume in one entry.
func copies(d data, now time.Time) (all []SourceVM) {
	p := d.plan
	for _, o := range p.Others {
		all = append(all, SourceVM{Title: d.copyAt(o.Tape), Note: copy.RecoveryOnCopy(day(o.Tape.CheckedAt, now)), Amount: files(o.Files), Tone: ui.Ok})
	}
	if len(all) > 0 {
		return all
	}
	one := SourceVM{Title: copy.RecoveryOtherTape, Amount: copy.RecoveryNone, Tone: ui.Muted}
	if len(p.Copies) > 0 {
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
func newKeepTwo(d data) NoticeVM {
	c, volumes := d.collection, 0
	for _, v := range c.Volumes {
		if v.State != library.VolumePlanned && v.State != library.VolumeReplaced {
			volumes++
		}
	}
	if c.Copies > 1 || volumes == 0 || c.State != collection.Active {
		return NoticeVM{}
	}
	return NoticeVM{
		Kind: ui.BoxRaised, Title: copy.LostAgain, Text: copy.LostKeepTwoNote(c.Name, strconv.Itoa(volumes)+" more "+plural(volumes, "tape", "tapes")),
		Links: []ui.Link{{Label: copy.LostKeepTwo(c.Name), Href: routes.CollectionSettings(c.ID)}},
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
