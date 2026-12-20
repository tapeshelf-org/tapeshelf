package library

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is for the tapes to which a collection moves. "Moving a collection to new tapes" in
// docs/product.md has the rules.
//
// Such a tape can have the files of several volumes. It belongs to the last one of them, so that the
// next new volume gets the number after it, and FirstVolume says where they begin. As long as it is on
// Standby, the old tapes are the copies of these volumes, and the catalog counts nothing on the new
// one. In the database, it is a tape with the condition ok that has moved_by, so that jobs can write to
// it like to any other one.

// moved is what a tape has in the columns moved_by and first_volume.
type moved struct{ by, first *int64 }

func (target Target) moved(job int64) (m moved) {
	if !target.Moves {
		return m
	}
	m.by = &job
	if target.From > 0 && target.From < target.Volume {
		m.first = new(int64(target.From))
	}
	return m
}

// standby says in the condition of a row from the database that the tape does not count yet.
func standby(row *gen.Tape) *gen.Tape {
	if row.MovedBy != nil && Condition(row.Condition) == OK {
		row.Condition = string(Standby)
	}
	return row
}

// InUse says whether a tape counts, or is on Standby and will. Jobs write only to such a tape.
func (t Tape) InUse() bool { return t.Condition == OK || t.Condition == Standby }

// Standby returns the tapes that wait to take the place of the old ones of a collection, also those
// that a job still writes.
func (t *Tx) Standby(collection string) (all []Tape) {
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && Condition(row.Condition) == Standby && t.slug(t.volume(row.VolumeID).CollectionID) == collection {
			all = append(all, t.view(row))
		}
	}
	return all
}

// OnStandby returns the numbers of the tapes on Standby by their collections, in a transaction of
// the caller.
func OnStandby(ctx context.Context, q *gen.Queries) (map[string][]string, error) {
	rows, err := q.ListMovedTapes(ctx)
	if err != nil {
		return nil, err
	}
	all := map[string][]string{}
	for _, r := range rows {
		all[r.Slug] = append(all[r.Slug], id(r.Prefix, r.Number, r.Digits))
	}
	return all, nil
}

// covered returns the tapes whose place another one takes. One that has only a single volume leaves
// its other copies as they are, because they have the same files. With several volumes, only a tape
// with the same volumes is a copy of it.
func (t *Tx) covered(by *gen.Tape) (all []*gen.Tape) {
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && row.VolumeID != nil && row.ReplacedBy == nil && t.hasPlaceOf(by, row) &&
			slices.Contains([]Condition{OK, Lost, Damaged, Destroyed}, Condition(row.Condition)) {
			all = append(all, row)
		}
	}
	return all
}

// hasPlaceOf says whether a tape has what another one was made for, as covered describes it.
func (t *Tx) hasPlaceOf(by, row *gen.Tape) bool {
	v, of := t.volume(by.VolumeID), t.volume(row.VolumeID)
	same := of.ID == v.ID && (by.FirstVolume == nil) == (row.FirstVolume == nil)
	switch {
	case row == by || of.CollectionID != v.CollectionID:
		return false
	case same:
		return row.Copy == by.Copy
	}
	return by.FirstVolume != nil && *by.FirstVolume <= of.Number && of.Number <= v.Number
}

// coveredBy returns the tape with several volumes that has taken the place of a tape, or nil. It is
// for a tape that the catalog learns of only after that one.
func (t *Tx) coveredBy(row *gen.Tape) *gen.Tape {
	for _, by := range t.tapes {
		if by.FirstVolume != nil && by.VolumeUuid != nil && Condition(by.Condition) == OK && row.FirstVolume == nil && t.hasPlaceOf(by, row) {
			return by
		}
	}
	return nil
}

// Merged is what goes on one new tape when a collection moves: whole volumes, one after the other.
type Merged struct {
	Name        string // such as "PS5 Vol. 1–3"
	First, Last int    // volumes
	Tapes       []Tape // one for each of them
	Bytes       int64
}

// Merge divides the old tapes of a collection among new ones that have so much room: all tapes that
// count and are older than a generation, in the order of the volumes. Each volume comes from its first
// copy, or from another one if that one does not count. A volume is never divided. The volumes on a new
// tape follow each other without a gap, because its name says so: what is lost stays a volume of its
// own. One that is larger than a tape is alone, and whoever writes it has to find that out.
func Merge(all []Tape, collection, label string, to tape.Generation, room int64) (made []Merged) {
	sources := map[int]Tape{}
	for _, t := range all {
		if t.Collection != collection || t.Condition != OK || t.Generation >= to || t.Usage.Used() == 0 {
			continue
		}
		if best, ok := sources[t.Volume]; !ok || better(t, best) {
			sources[t.Volume] = t
		}
	}
	for _, n := range slices.Sorted(maps.Keys(sources)) {
		t := sources[n]
		i, first := len(made)-1, n
		if t.FirstVolume > 0 {
			first = t.FirstVolume
		}
		if i < 0 || made[i].Last+1 != first || made[i].Bytes+t.Usage.Used() > room {
			made = append(made, Merged{First: first})
			i++
		}
		m := &made[i]
		m.Last, m.Tapes, m.Bytes = n, append(m.Tapes, t), m.Bytes+t.Usage.Used()
		m.Name = MergedName(label, m.First, m.Last)
	}
	return made
}

// better says whether to copy from a tape instead of from another copy of the same volume. One with
// everything on it comes first.
func better(t, than Tape) bool {
	missing := func(t Tape) int { return min(int(t.Missing), 1) }
	return cmp.Or(cmp.Compare(missing(t), missing(than)), cmp.Compare(t.Copy, than.Copy)) < 0
}

// Covered returns the tapes whose place a tape on Standby will take.
func (t *Tx) Covered(id string) (all []Tape, err error) {
	row, err := t.tape(id)
	if err != nil {
		return nil, err
	}
	for _, old := range t.covered(row) {
		all = append(all, t.view(old))
	}
	return all, nil
}

// TakePlace lets a tape on Standby count in the place of the old ones, which are Replaced from now on.
// The caller makes sure that everything on it was read back. The tape stays open unless it is full.
func (t *Tx) TakePlace(id string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if Condition(row.Condition) != Standby {
		return fault.New(fault.Conflict, "%s is %s, so it cannot take the place of other tapes.", id, row.Condition)
	}
	old := t.covered(row)
	// The files are on both for a moment, so none of them begins to wait.
	if err := catalog.In(t.ctx, t.q).SetReadable(row.ID, true); err != nil {
		return err
	}
	row.Condition, row.MovedBy, row.Replaces = string(OK), nil, nil
	for _, one := range old {
		if err := t.Replace(number(one), id); err != nil {
			return err
		}
	}
	// The last volume has only one tape for each copy, so the new one comes after that.
	if err := t.q.SetTapeInPlace(t.ctx, row.ID); err != nil {
		return err
	}
	row.Version++
	return t.save(row)
}
