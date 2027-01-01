package recovery

import (
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file is about a tape of snapshots. Nothing rebuilds it: docs/product.md, "When a tape of
// snapshots is lost or damaged", says why. So the pages say which state of the folders is safe, and
// offer what helps.

// newestOn names the other tapes with the last snapshot. sure is false if something speaks against
// each of them.
func (d data) newestOn() (tapes string, lacks int64, sure bool) {
	var names []string
	for i, n := range d.plan.Snapshots.Newest {
		names = append(names, n.Tape.ID)
		if i == 0 || n.Lacks < lacks {
			lacks = n.Lacks
		}
		sure = sure || n.Lacks == 0 && !n.Tape.Suspect && !n.Doubtful
	}
	return copy.And(names...), lacks, sure
}

// lastSnapshot says whether the folders are on another tape as they were at the last snapshot, and
// when they are on a new one.
func (d data) lastSnapshot(now time.Time) string {
	e, again := d.plan.Snapshots, d.plan.Again
	tapes, lacks, _ := d.newestOn()
	gap := ""
	if lacks > 0 {
		gap = files(lacks)
	}
	text := copy.SnapshotsLast(tapes, gap)
	if slices.ContainsFunc(e.Newest, func(n library.SnapshotTape) bool { return n.Lost > 0 }) {
		text = copy.SnapshotsLastWithout(tapes, gap)
	}
	if again != nil && again.Job != nil {
		return text + " " + copy.SnapshotsTakenNow(number(again.Job.ID))
	}
	if tapes != "" && !e.Begins {
		return text + " " + copy.SnapshotsGoOn(d.plan.Tape.ID)
	}
	day := ""
	if again != nil && !again.At.IsZero() {
		day = format.Date(again.At, now)
	}
	return text + " " + copy.SnapshotsNextFull(day, tapes == "")
}

// olderSnapshots says how many of the snapshots on the tape are on another one, and what becomes of
// the others if the tape is in a condition.
func (d data) olderSnapshots(is library.Condition) string {
	e, t := d.plan.Snapshots, d.plan.Tape
	var names []string
	for _, other := range e.Tapes {
		names = append(names, other.ID)
	}
	text := copy.SnapshotsAlso(t.ID, e.On, e.Also, copy.And(names...))
	if e.On == e.Also {
		return text
	}
	switch is {
	case library.Lost:
		text += " " + copy.SnapshotsIfFound(t.ID)
	case library.Damaged:
		text += " " + d.onlyHere()
	case library.Destroyed:
		text += " " + copy.SnapshotsGone
	}
	return text
}

// onlyHere says how what only a damaged tape has can still come back.
func (d data) onlyHere() string {
	if d.plan.Tape.NoEndAt != nil {
		return copy.SnapshotsNoEnd(d.plan.Tape.ID)
	}
	return copy.SnapshotsByHand(d.plan.Tape.ID)
}

// newSnapshots is what the page Rebuild says in place of a plan.
func newSnapshots(d data, now time.Time) *NoticeVM {
	p, t := d.plan, d.plan.Tape
	tapes, _, sure := d.newestOn()
	n := &NoticeVM{Kind: ui.BoxInfo, Title: copy.SnapshotsSafe, Text: d.lastSnapshot(now)}
	switch {
	case tapes == "":
		n.Kind, n.Title = ui.BoxBad, copy.SnapshotsNotSafe
	case !sure:
		n.Kind, n.Title = ui.BoxWarn, copy.SnapshotsUnsure
	}
	only := p.Snapshots.On > p.Snapshots.Also
	if c := d.chain(); c != nil {
		if tapes, _, sure = d.newestWhole(); tapes == "" { // later tapes of this chain lack what is on this one
			n.Kind, n.Title = ui.BoxBad, copy.SnapshotsNotSafe
		}
		n.Text, only = join2(d.chainSays()+" "+d.chainEnds(now), d.chainHint(t.Condition)), c.Lacks.Files > c.Elsewhere.Files
	} else {
		n.Text = join2(n.Text, d.olderSnapshots(t.Condition))
	}
	if t.Condition == library.OK && only {
		n.Text += " " + copy.SnapshotsRestoreNow(t.ID)
	}
	n.Text = join2(n.Text, d.suspects())
	if p.Snapshots.Also > 0 || t.Condition == library.OK {
		n.Text += " " + copy.SnapshotsOnce
	}
	if t.Unlisted {
		n.Text += " " + unlistedNote(d)
	}
	n.Links = []ui.Link{{Label: copy.RecoverySeeSnapshots, Href: routes.Snapshots(t.Collection)}}
	if t.Condition == library.OK { // otherwise it is in the box above
		n.Links = append(n.Links, ui.Link{Label: copy.RebuildAboutLoss, Href: routes.TapeLost(t.ID)})
	}
	switch {
	case p.Again == nil:
	case p.Again.Job != nil:
		n.Links = append(n.Links, ui.Link{Label: copy.RecoverySeeJob, Href: routes.Jobs()})
	case tapes != "" && !p.Snapshots.Begins: // nothing more is safe after it
	case p.Again.Refused != "":
		n.Text += " " + copy.SnapshotsNotNow(p.Again.Refused)
	default:
		kind := ui.BtnOutline
		if !sure {
			kind = ui.BtnPrimary
		}
		n.Actions = append(n.Actions, ui.Action{
			Label: copy.SnapshotsTake, URL: routes.CollectionSnapshot(t.Collection), Target: "#" + sse.ID(rebuildID, t.ID), Kind: kind, Size: ui.Size40,
		})
	}
	// Without an end of data, a check would change nothing, and a restore tries every file all the same.
	if hasTape(d) && t.NoEndAt == nil && (p.Damage == nil || p.Damage.NotRead.Files > 0) {
		offerCheck(d, n)
	}
	return n
}
