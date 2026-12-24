package recovery

import (
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file is about a tape in a chain of snapshots on several tapes. Snapshots on later tapes can have files on
// it, so the pages speak about the whole chain, and not only about the snapshots on the tape.

// ChainVM says what becomes of the snapshots of a chain without one of its tapes.
type ChainVM struct {
	Title, Sub string
	Rows       []SourceVM
	Where      string // opens the list of the places where the files are
}

// chain is nil for a chain on one tape.
func (d data) chain() *library.ChainWithout {
	if e := d.plan.Snapshots; e != nil && e.Chain != nil && len(e.Chain.Snapshots) > 0 {
		return e.Chain
	}
	return nil
}

// losses are the snapshots of a chain without a tape, in groups. What another chain still has is not lost.
type losses struct {
	whole, saved, lacking, gone []library.SnapshotWithout
	// most means that each of lacking lacks more than half of its files, as if the first tape is lost.
	most bool
}

func lossesOf(c *library.ChainWithout) losses {
	l := losses{most: true}
	for _, s := range c.Snapshots {
		switch left := s.Lacks - s.Elsewhere; {
		case s.Whole():
			l.whole = append(l.whole, s)
		case left <= 0:
			l.saved = append(l.saved, s)
		case s.Gone() && s.Elsewhere == 0:
			l.gone = append(l.gone, s)
		default:
			l.lacking = append(l.lacking, s)
			l.most = l.most && 2*left > s.Files
		}
	}
	return l
}

// newChain is nil for a chain on one tape.
func newChain(d data, now time.Time) *ChainVM {
	c := d.chain()
	if c == nil {
		return nil
	}
	l, all := lossesOf(c), len(c.Snapshots)
	vm := &ChainVM{Title: copy.LostChainSnapshotsWithout(all, d.plan.Tape.ID), Where: copy.LostChainWhereFiles(files(d.plan.Files.Files), d.plan.Tape.ID)}
	if c.Lacks.Files > 0 {
		vm.Sub = copy.LostChainLacks(amount(c.Lacks))
	}
	row := func(title string, of []library.SnapshotWithout, note string, tone ui.Tone) {
		if len(of) == 0 {
			vm.Rows = append(vm.Rows, SourceVM{Title: title, Amount: copy.RecoveryNone, Tone: ui.Muted})
			return
		}
		vm.Rows = append(vm.Rows, SourceVM{Title: title, Note: join2(when(c, of, now)+".", note), Amount: snapshots(len(of)), Tone: tone})
	}
	row(copy.LostChainWhole, l.whole, "", ui.Ok)
	if len(l.saved) > 0 {
		row(copy.LostChainSaved, l.saved, copy.LostChainSavedNote, ui.Ok)
	}
	title, note := copy.LostChainLack, copy.LostChainLackNote
	if len(l.lacking) > 0 && l.most {
		title = copy.LostChainLackMost
	}
	if slices.ContainsFunc(l.lacking, func(s library.SnapshotWithout) bool { return s.Elsewhere > 0 }) {
		note += " " + copy.LostChainLackLess
	}
	row(title, l.lacking, note, ui.Warn)
	row(copy.LostChainGone, l.gone, "", ui.Bad)
	return vm
}

// when says of which days some snapshots of a chain are, and on which tapes. They are the oldest first.
func when(c *library.ChainWithout, of []library.SnapshotWithout, now time.Time) string {
	begin := slices.IndexFunc(c.Snapshots, func(s library.SnapshotWithout) bool { return s.TakenAt.Equal(of[0].TakenAt) })
	first, last := format.Date(of[0].TakenAt, now), format.Date(of[len(of)-1].TakenAt, now)
	inARow := c.Snapshots[begin+len(of)-1].TakenAt.Equal(of[len(of)-1].TakenAt)
	return copy.LostChainWhen(first, last, inARow, tapesOf(of))
}

func tapesOf(all []library.SnapshotWithout) (tapes []string) {
	for _, s := range all {
		if !slices.Contains(tapes, s.Tape) {
			tapes = append(tapes, s.Tape)
		}
	}
	return tapes
}

// chainSays has the numbers of the chain in words, for the page that says what to do now.
func (d data) chainSays() string {
	c := d.chain()
	var whole, lacking, gone []library.SnapshotWithout
	for _, s := range c.Snapshots {
		switch {
		case s.Whole():
			whole = append(whole, s)
		case s.Gone():
			gone = append(gone, s)
		default:
			lacking = append(lacking, s)
		}
	}
	var parts []string
	for _, one := range []struct {
		of  []library.SnapshotWithout
		say func(n int) string
	}{{gone, copy.LostChainAreGone}, {whole, copy.LostChainAreWhole}, {lacking, copy.LostChainLackFiles}} {
		if len(one.of) > 0 {
			parts = append(parts, copy.LostChainPart(snapshots(len(one.of)), tapesOf(one.of), one.say(len(one.of))))
		}
	}
	text := copy.TapeOfChain(d.plan.Tape.ID, c.Place, len(c.Tapes)) + " " + copy.LostChainWithout(parts)
	if c.Lacks.Files == 0 {
		return text
	}
	text += " " + copy.LostChainTogether(amount(c.Lacks))
	switch has := c.Elsewhere; {
	case has.Files >= c.Lacks.Files:
		text += " " + copy.LostChainElsewhereAll
	case has.Files > 0:
		text += " " + copy.LostChainElsewhere(amount(has))
	}
	return text
}

// kept says why the other tapes of the chain stay, or is empty if none of them counts.
func (d data) kept() string {
	c := d.chain()
	var tapes []string
	for _, t := range c.Tapes {
		if t.ID != d.plan.Tape.ID && t.Condition == library.OK {
			tapes = append(tapes, t.ID)
		}
	}
	if len(tapes) == 0 {
		return ""
	}
	return copy.LostChainKeep(tapes, len(lossesOf(c).whole) == 0)
}

// chainEnds says that the chain takes nothing more, and what the next snapshot is.
func (d data) chainEnds(now time.Time) string {
	e, again, t := d.plan.Snapshots, d.plan.Again, d.plan.Tape
	if len(e.Newest) > 0 && !e.Begins {
		return copy.LostChainOver(t.ID)
	}
	text := copy.LostChainEnd
	if t.Condition != library.OK {
		text = copy.LostChainHasEnded
	}
	tapes, gap, _ := d.newestWhole()
	if tapes != "" {
		text += " " + copy.SnapshotsLast(tapes, gap)
	}
	if again != nil && again.Job != nil {
		return text + " " + copy.SnapshotsTakenNow(number(again.Job.ID))
	}
	day := ""
	if again != nil && !again.At.IsZero() {
		day = format.Date(again.At, now)
	}
	return text + " " + copy.LostChainNext(day, again != nil && again.Refused == "", tapes == "")
}

// newestWhole names the other tapes with the last snapshot from which no lost tape has taken anything. gap is what they
// never got, and sure is false if something speaks against each of them.
func (d data) newestWhole() (tapes, gap string, sure bool) {
	e := *d.plan.Snapshots
	e.Newest = slices.DeleteFunc(slices.Clone(e.Newest), func(n library.SnapshotTape) bool { return n.Lost > 0 })
	d.plan.Snapshots = &e
	tapes, lacks, sure := d.newestOn()
	if lacks > 0 {
		gap = files(lacks)
	}
	return tapes, gap, sure
}

// chainHint says what somebody can do about files that are only on a tape in a condition.
func (d data) chainHint(is library.Condition) string {
	if c := d.chain(); c.Lacks.Files <= c.Elsewhere.Files {
		return ""
	}
	switch is {
	case library.Lost:
		return copy.SnapshotsIfFound(d.plan.Tape.ID)
	case library.Damaged:
		return copy.SnapshotsByHand(d.plan.Tape.ID)
	case library.Destroyed:
		return copy.SnapshotsGone
	}
	return ""
}

// amount is "1,204 files (31 GB)".
func amount(a catalog.Amount) string { return files(a.Files) + " (" + format.Bytes(a.Bytes) + ")" }

func snapshots(n int) string { return format.CountOf(n, "snapshot", "snapshots") }
