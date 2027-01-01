package library

import (
	"context"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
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
	// KeepAs is the copy that a replaced tape can become with KeepReplaced, or 0. KeepRefused is the message
	// for the user then. If Tape.WasDamaged, the tape counts as that copy only after a check, and with
	// Tape.NoEndAt never.
	KeepAs      int
	KeepRefused string
	// Next is the number that a new tape in its place would get now.
	Next string

	// Files are on the tape. Each one is in one of the three after it, as in
	// catalog.Elsewhere.
	Files, OnNAS, OnTapes, Nowhere catalog.Amount
	// Others are the other tapes that count, with the files in OnTapes.
	Others []OtherTape
	// Copies are the other complete tapes of the same volume, also if the NAS has every
	// file. For a tape with snapshots, they are the tapes that have all of these without a gap.
	Copies []Tape
	// CopiesAway are those of Copies that somebody has to bring, by their numbers.
	CopiesAway []string
	// Folders are those of the files in Nowhere, the one with the most files first. Their
	// paths are below the storage folder.
	Folders []catalog.ElsewhereFolder
	// Damage is what a tape that is damaged or suspect still has, as a check has found. It is nil
	// for every other tape, and if no check has read it since something happened to it: then
	// nobody knows what still reads.
	Damage *Damage
	// Snapshots says what the other tapes have of the snapshots on this one. It is nil for a tape
	// of another kind of collection.
	Snapshots *SnapshotsElsewhere
}

// Damage is a catalog.Reading with the tapes of its files.
type Damage struct {
	catalog.Reading
	Others []OtherTape // those that have the files in OnTapes
}

// OtherTape is a tape that has files which the NAS does not have.
type OtherTape struct {
	Tape Tape
	// Away means that somebody has to bring it before a drive can read it.
	Away bool
	catalog.Amount
}

// Away says whether somebody has to bring a tape to the drive: it is at another place, or on the
// way. A tape in a drive is never away, whatever the catalog says about its place; only the caller
// knows that.
func Away(t Tape, places []Place) bool {
	return t.Trip != 0 || slices.ContainsFunc(places, func(p Place) bool { return p.ID == t.Place && !p.HasDrive })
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

// MarkAs is Mark for somebody who has seen the tape in a version of it. If it is another one by
// now, nothing happens. 0 means that nobody knows which.
func (t *Tx) MarkAs(id string, is Condition, version int64) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if version != 0 {
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return Tape{}, err
		}
	}
	return t.Mark(id, is)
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

// KeepReplaced makes a replaced tape count again, as the first copy of its volume that nobody has
// or makes: somebody has found it, or it can be read after all. It must be checked before anybody
// relies on it. One that was marked as damaged before is Damaged again, as an older copy, so that nobody makes
// another one in its place: only a check that reads everything makes it count. So is one without an end of data,
// and nothing makes that count. version is as for MarkAs.
func (t *Tx) KeepReplaced(id string, version int64) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	if version != 0 {
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return Tape{}, err
		}
	}
	if err := t.prepare(); err != nil {
		return Tape{}, err
	}
	if Condition(row.Condition) != Replaced {
		return Tape{}, t.move(keep, row) // which says why not
	}
	n, by, refused := t.keepAs(row)
	if refused != nil {
		return Tape{}, refused
	}
	row.Copy = int64(n)
	damaged := row.WasDamaged == 1 || row.NoEndAt != nil
	if damaged || !equal(row, by) || by.FullAt == nil || !same(row, by) {
		// It has only a part. If files were added to the other tape since, it lacks them.
		if row.PartOf = &by.ID; !same(row, by) || row.ReplacedBy == nil || *row.ReplacedBy != by.ID {
			row.PartAt = nil
		}
	} else {
		row.PartAt = nil
	}
	row.ReplacedBy = nil
	if row.FullAt == nil {
		row.FullAt = new(t.now.Unix()) // it gets no more files
	}
	if damaged {
		err = t.move(regain, row)
	} else {
		err = errors.Join(t.move(keep, row), t.suspect(row))
	}
	if err != nil {
		return Tape{}, err
	}
	if _, marked := t.marks[row.ID]; marked {
		if err := t.newMark(row); err != nil {
			return Tape{}, err
		}
	}
	return t.view(row), nil
}

// keepAs returns which copy of its volume a replaced tape can become, and the tape that has its place
// now, or why it cannot. If that one has other files too, it becomes an older copy of it.
func (t *Tx) keepAs(row *gen.Tape) (int, *gen.Tape, *fault.Error) {
	refuse := func(why string) (int, *gen.Tape, *fault.Error) {
		return 0, nil, fault.New(fault.Conflict, "%s cannot count as a copy again: %s", number(row), why)
	}
	by := t.row(row.ReplacedBy)
	for range t.tapes { // the one that has taken its place can be replaced too
		if by == nil || by.ReplacedBy == nil {
			break
		}
		by = t.row(by.ReplacedBy)
	}
	switch {
	case by == nil || by.VolumeID == nil || t.volume(by.VolumeID).CollectionID != t.volume(row.VolumeID).CollectionID || !t.has(by, t.volume(row.VolumeID).Number):
		return refuse("its files are in another volume now.")
	case t.isChain(t.volume(row.VolumeID)):
		return refuse("it has snapshots, and the new tape goes on with them.")
	case row.WrittenAt == nil || row.Copy > 1 && row.FullAt == nil:
		return refuse("it was never complete.")
	}
	if n := t.copyNumber(row); n != 0 {
		return int(n), by, nil
	}
	return refuse("the volume has every copy that it can have.")
}

// sameOrMore says whether a tape that is complete has everything that another one has.
func (t *Tx) sameOrMore(other, row *gen.Tape) bool {
	return *other.VolumeID == *row.VolumeID || row.PartOf != nil && *row.PartOf == other.ID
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
	if Condition(row.Condition) == Replaced {
		n, _, refused := t.keepAs(row)
		if r.KeepAs = n; refused != nil {
			r.KeepRefused = refused.Message
		}
	}
	if t.inPlaceOf(row) != nil {
		r.Can = slices.DeleteFunc(r.Can, func(c Condition) bool { return c == OK })
	}
	if r.Next, err = t.Preview(Target{Collection: r.Tape.Collection, Volume: r.Tape.Volume, Copy: r.Tape.Copy}); err != nil {
		return r, err
	}

	for _, other := range t.tapes {
		if other == row || other.VolumeID == nil || !t.complete(other) || other.PartOf != nil {
			continue // an older copy need not have everything
		}
		if t.isChain(t.volume(row.VolumeID)) && t.covers(other, row) || !t.isChain(t.volume(row.VolumeID)) && t.sameOrMore(other, row) {
			r.Copies = append(r.Copies, t.view(other))
			if t.away(other) {
				r.CopiesAway = append(r.CopiesAway, number(other))
			}
		}
	}

	e, err := catalog.In(t.ctx, t.q).Elsewhere(row.ID)
	if err != nil {
		return r, err
	}
	r.Files, r.OnNAS, r.OnTapes, r.Nowhere, r.Folders = e.Files, e.OnNAS, e.OnTapes, e.Nowhere, e.Folders
	r.Others = t.others(e.Tapes, row)
	if t.isChain(t.volume(row.VolumeID)) {
		r.Snapshots = t.snapshotsElsewhere(row)
		if r.Snapshots.Chain, err = t.chainWithout(row); err != nil {
			return r, err
		}
	}
	is := Condition(row.Condition)
	if e.Reading != nil && (is == Damaged || is == OK && row.SuspectAt != nil) {
		r.Damage = &Damage{*e.Reading, t.others(e.Reading.Tapes, row)}
	}
	return r, nil
}

func (t *Tx) away(row *gen.Tape) bool { return !t.inDrive(row) && Away(t.view(row), t.Places()) }

// others are the tapes with files. The catalog names only the first tape for each file, and that
// can be one that is far away. So a closer tape with the same volume, which has the same files,
// takes its place. In a chain on several tapes, two tapes with the same number need not have the same files.
func (t *Tx) others(on []catalog.FolderOnTape, except *gen.Tape) (all []OtherTape) {
	whole := func(row *gen.Tape) bool {
		return t.reliable(row) && row.PartOf == nil
	}
	for _, o := range on {
		row := t.row(&o.Tape)
		if row == nil {
			continue
		}
		if t.away(row) && len(t.chainOf(row)) < 2 {
			for _, other := range t.tapes {
				if other != except && other.VolumeID != nil && *other.VolumeID == *row.VolumeID && whole(other) && len(t.chainOf(other)) < 2 && !t.away(other) {
					row = other
					break
				}
			}
		}
		one := t.view(row)
		if i := slices.IndexFunc(all, func(known OtherTape) bool { return known.Tape.ID == one.ID }); i >= 0 {
			all[i].Amount.Add(o.Amount)
			continue
		}
		all = append(all, OtherTape{one, t.away(row), o.Amount})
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

// MarkAs records it only if the tape has still the given version; see Tx.MarkAs.
func (l *Library) MarkAs(ctx context.Context, id string, is Condition, version int64) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) { return t.MarkAs(id, is, version) })
}

// KeepReplaced makes a replaced tape count again; see Tx.KeepReplaced.
func (l *Library) KeepReplaced(ctx context.Context, id string, version int64) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) { return t.KeepReplaced(id, version) })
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
