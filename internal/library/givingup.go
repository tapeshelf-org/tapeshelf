package library

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about the button "Nobody needs it" on the page of an old tape. It has more rules than
// Discard, which is what the API does: a script has read the API, and somebody with a button has not.

// NotGivenUp says why nobody can give up a tape with the button.
type NotGivenUp string

const (
	// NotOld is for every tape that is neither replaced nor an older copy that counts.
	NotOld NotGivenUp = "not_old"
	// AllThatIsLeft means that no newer tape with the same volumes counts any more. Then a new tape comes
	// first, because its files may have to come from this one.
	AllThatIsLeft NotGivenUp = "all_that_is_left"
	// HasSnapshots means that a snapshot on the tape is on no other one. The number of files that exist
	// nowhere else does not say that, because the files of an old snapshot can all be somewhere.
	HasSnapshots NotGivenUp = "has_snapshots"
	// NeededByJob means that a job that is not finished needs the tape.
	NeededByJob NotGivenUp = "needed_by_job"
)

// GivingUp is what somebody has to know before saying that nobody needs an old tape any more.
type GivingUp struct {
	Tape    Tape
	Newer   string     // the tape that has the place of this one now; "" with NotOld
	Refused NotGivenUp // "" if somebody can give it up
	Job     int64      // with NeededByJob

	// Only BeforeGivingUp has these, and only if nothing is Refused. Elsewhere says where the files of the
	// tape are without it, and Others are the tapes with what the NAS does not have.
	Elsewhere catalog.Elsewhere
	Others    []OtherTape
}

// Superseded says whether a tape is one of those that somebody can give up: another tape has its place, or it
// counts as an older copy of another one.
func (t Tape) Superseded() bool {
	return t.Condition == Replaced || t.Condition == OK && t.PartOf != ""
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

// GiveUp is Discard for the button: it looks once more at everything that the question said, in the
// transaction that retires the tape.
func (t *Tx) GiveUp(id string, d Discarded) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if err := fault.CheckVersion(row.Version, d.Version); err != nil {
		return Tape{}, err
	}
	g, err := t.givingUp(row)
	if err != nil {
		return Tape{}, err
	}
	switch g.Refused {
	case NotOld:
		return Tape{}, fault.New(fault.Conflict, "%s is neither a replaced tape nor an older copy, so nobody can give it up here.", id)
	case AllThatIsLeft:
		return Tape{}, fault.New(fault.Conflict, "No newer tape with the volume of %s counts any more, so it may be all that is left. Make a new tape first.", id)
	case HasSnapshots:
		return Tape{}, fault.New(fault.Conflict, "%s has snapshots that are on no other tape that counts.", id)
	}
	return t.Discard(id, d) // which refuses it if a job needs the tape, or if the number is another one
}

// GiveUp says for somebody at the button that nobody needs an old tape any more; see Tx.GiveUp.
func (l *Library) GiveUp(ctx context.Context, id string, d Discarded) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) { return t.GiveUp(id, d) })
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
