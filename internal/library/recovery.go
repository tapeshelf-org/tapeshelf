package library

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Recovery says what would be lost without a tape, or is lost with it, and what its
// volume has left.
type Recovery struct {
	Tape    Tape
	InDrive bool  // as far as anybody knows
	Job     int64 // the unfinished job that needs the tape, or 0
	// JobRests means that the job only waits for somebody, so the tape can be marked all the
	// same; see job.Use.
	JobRests bool
	// Can are the conditions that somebody can give the tape with Mark.
	Can []Condition
	// Successor is the tape that has taken its place, or is being made for it, or "".
	Successor string
	// Next is the number that a new tape in its place would get now.
	Next string

	// Files are on the tape. Each one is in one of the three after it, as in
	// catalog.Elsewhere.
	Files, OnNAS, OnTapes, Nowhere catalog.Amount
	// Others are the other tapes that count, with the files in OnTapes.
	Others []OtherTape
	// Copies are the other complete tapes of the same volume, also if the NAS has every
	// file.
	Copies []Tape
	// Folders are those of the files in Nowhere, the one with the most files first. Their
	// paths are below the storage folder.
	Folders []catalog.ElsewhereFolder
	// Damage is what a tape that is damaged or suspect still has, as a check has found. It is nil
	// for every other tape, and if no check has read it since something happened to it: then
	// nobody knows what still reads.
	Damage *Damage
}

// Damage is a catalog.Reading with the tapes of its files.
type Damage struct {
	catalog.Reading
	Others []OtherTape // those that have the files in OnTapes
}

// OtherTape is a tape that has files which the NAS does not have.
type OtherTape struct {
	Tape Tape
	catalog.Amount
}

// marks are what somebody can say about a tape.
var marks = []action{find, lose, damage, destroy}

// CanMark returns the conditions that somebody can give a tape that has one. Whether a
// lost tape can be found also depends on the other tapes: see Recovery.Can.
func CanMark(is Condition) (can []Condition) {
	for _, a := range marks {
		if slices.Contains(a.from, is) {
			can = append(can, a.to)
		}
	}
	return can
}

// Mark records what somebody says about a tape: that it is lost, damaged or destroyed,
// or with OK that a lost one was found. It is refused while a job works with the tape or is
// about to; one that only waits goes on without it, see job.Use. A tape in the drive
// is neither lost nor destroyed. Jobs use Damage and the like, which do not look at that.
func (t *Tx) Mark(id string, is Condition) (Tape, error) {
	i := slices.IndexFunc(marks, func(a action) bool { return a.to == is })
	if i < 0 {
		return Tape{}, fault.Invalid("reason", "must be lost, damaged or destroyed.")
	}
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if row.VolumeUuid == nil {
		return Tape{}, fault.New(fault.Conflict, "%s has not been written yet.", id)
	}
	if err := t.prepare(); err != nil {
		return Tape{}, err
	}
	if use := t.facts.inUse[id]; use.Job != 0 && !use.Rests && is != OK {
		return Tape{}, fault.New(fault.Conflict, "%s is needed by job #%d. Cancel or pause the job first.", id, use.Job)
	}
	if t.inDrive(row) && (is == Lost || is == Destroyed) {
		return Tape{}, fault.New(fault.Conflict, "%s is in the drive, so it is not %s.", id, is)
	}
	if err := t.move(marks[i], row); err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}

// Recovery looks for everything that is on a tape in the other places. It takes longer
// than the other methods, because it looks at each file.
func (t *Tx) Recovery(id string) (r Recovery, err error) {
	row, err := t.tape(id)
	if err != nil {
		return r, err
	}
	if row.VolumeUuid == nil {
		return r, fault.New(fault.NotFound, "%s has not been written yet.", id)
	}
	if err := t.prepare(); err != nil {
		return r, err
	}
	use := t.facts.inUse[id]
	r = Recovery{Tape: t.view(row), InDrive: t.inDrive(row), Job: use.Job, JobRests: use.Rests, Can: CanMark(Condition(row.Condition))}
	if other := t.successor(row); other != nil {
		r.Successor = number(other)
	}
	if t.inPlaceOf(row) != nil {
		r.Can = slices.DeleteFunc(r.Can, func(c Condition) bool { return c == OK })
	}
	if r.Next, err = t.Preview(Target{Collection: r.Tape.Collection, Volume: r.Tape.Volume, Copy: r.Tape.Copy}); err != nil {
		return r, err
	}

	for _, other := range t.tapes {
		if other != row && other.VolumeID != nil && *other.VolumeID == *row.VolumeID && t.complete(other) {
			r.Copies = append(r.Copies, t.view(other))
		}
	}

	e, err := catalog.In(t.ctx, t.q).Elsewhere(row.ID)
	if err != nil {
		return r, err
	}
	r.Files, r.OnNAS, r.OnTapes, r.Nowhere, r.Folders = e.Files, e.OnNAS, e.OnTapes, e.Nowhere, e.Folders
	r.Others = t.others(e.Tapes)
	is := Condition(row.Condition)
	if e.Reading != nil && (is == Damaged || is == OK && row.SuspectAt != nil) {
		r.Damage = &Damage{*e.Reading, t.others(e.Reading.Tapes)}
	}
	return r, nil
}

func (t *Tx) others(on []catalog.FolderOnTape) (all []OtherTape) {
	for _, o := range on {
		if other := t.row(&o.Tape); other != nil {
			all = append(all, OtherTape{t.view(other), o.Amount})
		}
	}
	return all
}

// successor returns the tape that has taken the place of another one or is going to, or
// nil.
func (t *Tx) successor(row *gen.Tape) *gen.Tape {
	if other := t.row(row.ReplacedBy); other != nil {
		return other
	}
	for _, other := range t.tapes {
		if other.Replaces != nil && *other.Replaces == row.ID && Condition(other.Condition) == OK {
			return other
		}
	}
	return nil
}

// Mark records what somebody says about a tape; see Tx.Mark.
func (l *Library) Mark(ctx context.Context, id string, is Condition) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) { return t.Mark(id, is) })
}

// Recovery looks for everything that is on a tape in the other places.
func (l *Library) Recovery(ctx context.Context, id string) (Recovery, error) {
	return query(ctx, l, func(t *Tx) (Recovery, error) { return t.Recovery(id) })
}

// NowhereElse returns the files that only this tape has, by their path below the storage
// folder.
func (l *Library) NowhereElse(ctx context.Context, id string) ([]catalog.NowhereElse, error) {
	return query(ctx, l, func(t *Tx) ([]catalog.NowhereElse, error) {
		row, err := t.tape(id)
		if err != nil {
			return nil, err
		}
		return catalog.In(t.ctx, t.q).NowhereElse(row.ID)
	})
}
