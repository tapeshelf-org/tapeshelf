package library

import (
	"context"
	"fmt"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about giving up an old tape: with the button "Nobody needs it" on its page, or with
// POST /tapes/{id}/retire and discard. Both have the rules of Tx.Discard. The button asks first, and a script
// has to say what somebody confirms there.

// NotGivenUp says why nobody can give up a tape.
type NotGivenUp string

const (
	// NotOld is for every tape that is not Superseded.
	NotOld NotGivenUp = "not_old"
	// AllThatIsLeft means that no newer tape with the same volumes counts any more. Then a new tape comes
	// first, because its files may have to come from this one.
	AllThatIsLeft NotGivenUp = "all_that_is_left"
	// HasSnapshots means that a snapshot on the tape is on no other one. The number of files that exist
	// nowhere else does not say that, because the files of an old snapshot can all be somewhere.
	HasSnapshots NotGivenUp = "has_snapshots"
	// NeededBySnapshots means that a snapshot on a later tape of the chain has files on the tape, also if another
	// chain has that snapshot too.
	NeededBySnapshots NotGivenUp = "needed_by_snapshots"
	// NeededByJob means that a job that is not finished needs the tape.
	NeededByJob NotGivenUp = "needed_by_job"
)

// GivingUp is what somebody has to know before saying that nobody needs an old tape any more.
type GivingUp struct {
	Tape    Tape
	Newer   string     // the tape that has the place of this one now; "" with NotOld
	Refused NotGivenUp // "" if somebody can give it up
	Job     int64      // with NeededByJob
	For     []string   // the tapes with these snapshots, with NeededBySnapshots

	// Only BeforeGivingUp has these, and only if nothing is Refused. Elsewhere says where the files of the
	// tape are without it, and Others are the tapes with what the NAS does not have.
	Elsewhere catalog.Elsewhere
	Others    []OtherTape
}

// Unknown says that nobody knows everything that is on the tape, so Elsewhere is not about all of it: the
// tape is Unlisted, or something was written to it and the catalog knows no file there.
func (g GivingUp) Unknown() bool { return notAllKnown(g.Tape, g.Elsewhere) }

func notAllKnown(t Tape, e catalog.Elsewhere) bool {
	return t.Unlisted || e.Files.Files == 0 && t.WrittenAt != nil
}

// Superseded says whether a tape is one of those that somebody can give up: another tape has its place, or it is
// an older copy of another one, also a damaged one.
func (t Tape) Superseded() bool {
	return t.Condition == Replaced || (t.Condition == OK || t.Condition == Damaged) && t.PartOf != ""
}

func (t *Tx) givingUp(row *gen.Tape) (GivingUp, error) {
	g := GivingUp{Tape: t.view(row)}
	if !g.Tape.Superseded() {
		g.Refused = NotOld
		return g, nil
	}
	if err := t.prepare(); err != nil {
		return g, err
	}
	newer := t.row(row.PartOf)
	if newer == nil {
		newer = t.row(row.ReplacedBy)
	}
	for range t.tapes { // the one that has taken its place can be replaced too
		if newer == nil || newer.ReplacedBy == nil {
			break
		}
		newer = t.row(newer.ReplacedBy)
	}
	if newer != nil {
		g.Newer = number(newer)
	}
	switch use := t.facts.inUse[g.Tape.ID]; {
	case !t.hasNewer(row):
		g.Refused = AllThatIsLeft
	case t.onlySnapshots(row):
		g.Refused = HasSnapshots
	case t.isNeeded(row):
		g.Refused = NeededBySnapshots
		for _, other := range t.needing(row) {
			g.For = append(g.For, number(other))
		}
	case use.Job != 0:
		g.Refused, g.Job = NeededByJob, use.Job
	}
	return g, nil
}

// hasNewer says whether a tape that is no older copy counts and has every volume of an old one. Which files
// it has is another question, and Elsewhere answers it.
func (t *Tx) hasNewer(old *gen.Tape) bool {
	for _, row := range t.tapes {
		if in, _ := t.contains(row, old); in && row != old && row.PartOf == nil && counted(row) && row.WrittenAt != nil && (row.Copy == 1 || t.complete(row)) {
			return true
		}
	}
	return false
}

func (t *Tx) onlySnapshots(row *gen.Tape) bool {
	if !t.isChain(t.volume(row.VolumeID)) {
		return false
	}
	e := t.snapshotsElsewhere(row)
	return e.Also < e.On
}

// Discarded is what Discard needs to know from the user.
type Discarded struct {
	Version int64 // of the tape, as for MarkAs
	// Nowhere is how many files the user knows about that exist on no other tape that counts and not
	// on the NAS.
	Nowhere int64
	// Unknown means that the user gives up the tape although nobody knows everything that is on it; see
	// GivingUp.Unknown. It allows nothing else.
	Unknown bool
}

// Discard says that nobody needs an old tape any more, so that its cartridge can be used again. It
// erases nothing. The API and the button "Nobody needs it" both end here, so they have the same rules.
// All of them are looked at in the transaction that retires the tape, whatever a question has said before.
func (t *Tx) Discard(id string, d Discarded) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if d.Version != 0 {
		if err := fault.CheckVersion(row.Version, d.Version); err != nil {
			return Tape{}, err
		}
	}
	g, err := t.givingUp(row)
	if err != nil {
		return Tape{}, err
	}
	if err := t.refusal(g, row); err != nil {
		return Tape{}, err
	}
	if g.Elsewhere, err = catalog.In(t.ctx, t.q).Elsewhere(row.ID); err != nil {
		return Tape{}, err
	}
	if g.Unknown() && !d.Unknown {
		return Tape{}, fault.New(fault.Conflict, "%s can have files that the catalog does not know, so nobody can say whether they exist anywhere else. %s If you give up these files too, say so with give_up_unknown_files.", id, findOut(g.Tape))
	}
	if n := g.Elsewhere.Nowhere.Files; n != d.Nowhere {
		refused := fault.New(fault.Conflict, "Files on %s that are neither on the NAS nor on another tape that counts: %d. Keep the tape, or say that you know this number.", id, n)
		if n == 0 {
			refused = fault.New(fault.Conflict, "Every file on %s is on the NAS or on another tape that counts now. Look at the tape again.", id)
		}
		refused.Details = map[string]any{"missing_files": n}
		return Tape{}, refused
	}
	if row.PartOf != nil {
		row.ReplacedBy, row.PartOf = row.PartOf, nil
	}
	if err := t.move(retire, row); err != nil {
		return Tape{}, err
	}
	if err := t.newMark(row); err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}

// refusal says why nobody can give up a tape, and what to do instead, or nil.
func (t *Tx) refusal(g GivingUp, row *gen.Tape) error {
	var refused *fault.Error
	switch id := g.Tape.ID; g.Refused {
	case "":
		return nil
	case NotOld:
		switch g.Tape.Condition {
		case Retired, Destroyed:
			refused = fault.New(fault.Conflict, "%s is %s already, so there is nothing to decide.", id, g.Tape.Condition)
		case Lost:
			refused = fault.New(fault.Conflict, "%s is lost, so it cannot be retired. Mark it as found first, or as destroyed if nobody needs it any more.", id)
		default:
			refused = fault.New(fault.Conflict, "No other tape has taken the place of %s, so it cannot be retired. If nobody needs it all the same, mark it as destroyed.", id)
		}
		refused.Details = map[string]any{"state": string(t.state(row))}
	case AllThatIsLeft:
		refused = fault.New(fault.Conflict, "No newer tape with the volume of %s counts any more, so it may be all that is left. Make a new tape first.", id)
	case HasSnapshots:
		refused = fault.New(fault.Conflict, "%s has snapshots that are on no other tape that counts. Keep the tape, because nothing can write them again.", id)
	case NeededBySnapshots:
		refused = fault.New(fault.Conflict, "%s has files that the snapshots on %s need. Keep the tape, because nothing can write them again.", id, strings.Join(g.For, ", "))
		refused.Details = map[string]any{"needed_by": g.For}
	case NeededByJob:
		refused = fault.New(fault.Conflict, "%s is needed by job #%d. Cancel the job first, or wait until it is done.", id, g.Job)
		refused.Details = map[string]any{"job": g.Job}
	default:
		return fmt.Errorf("giving up %s is refused as %q, which has no sentence", id, g.Refused)
	}
	return refused
}

// findOut says how the catalog can learn what is on a tape of which it may not know everything.
func findOut(t Tape) string {
	const check = "a check reads what the catalog does not know and adds it."
	switch {
	case t.Condition == Replaced && t.NoEndAt != nil:
		return "Keep the tape and check it: " + check
	case t.NoEndAt != nil: // it never counts again
	case t.Condition == Replaced:
		return "Keep the tape, so that it counts again, and check it: " + check
	case t.Condition == Damaged:
		return "Check the tape first: if nothing is wrong with it, it counts again, and then " + check
	}
	return "Check the tape first: " + check
}

// GiveUp is Discard for somebody who has answered the question of the button, which says what BeforeGivingUp has
// found. So the version of the tape has to be the one of the question. If nobody knows everything that is on the
// tape, the question has said so, and that cannot change without a new version.
func (l *Library) GiveUp(ctx context.Context, id string, d Discarded) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) {
		row, err := t.tape(id)
		if err != nil {
			return Tape{}, err
		}
		if err := fault.CheckVersion(row.Version, d.Version); err != nil { // also if there is none
			return Tape{}, err
		}
		d.Unknown = true
		return t.Discard(id, d)
	})
}

// MayGiveUp says whether somebody can give up a tape. It looks at no files, so it is quick.
func (l *Library) MayGiveUp(ctx context.Context, id string) (GivingUp, error) {
	return query(ctx, l, func(t *Tx) (GivingUp, error) {
		row, err := t.tape(id)
		if err != nil {
			return GivingUp{}, err
		}
		return t.givingUp(row)
	})
}

// BeforeGivingUp is MayGiveUp with where the files of the tape are without it. It looks at each of them, so it
// can take as long as Recovery.
func (l *Library) BeforeGivingUp(ctx context.Context, id string) (GivingUp, error) {
	return query(ctx, l, func(t *Tx) (GivingUp, error) {
		row, err := t.tape(id)
		if err != nil {
			return GivingUp{}, err
		}
		g, err := t.givingUp(row)
		if err != nil || g.Refused != "" {
			return g, err
		}
		if g.Elsewhere, err = catalog.In(t.ctx, t.q).Elsewhere(row.ID); err != nil {
			return g, err
		}
		g.Others = t.others(g.Elsewhere.Tapes, row)
		return g, nil
	})
}
