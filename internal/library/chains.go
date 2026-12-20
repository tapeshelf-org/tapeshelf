package library

import (
	"errors"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file is about the tapes of collections of snapshots. A copy of such a tape does not exist:
// copy 2 and 3 are chains of their own, with the same snapshots, each written from the NAS.
//
// The chains begin their tapes independently of each other, because one can be full earlier, or
// can have been lost. So a volume is here only the number that a tape has in its chain: copy 2 of
// Vol. 1 can have snapshots that copy 1 of Vol. 1 does not have, and the other way round, and a
// volume can exist without copy 1. What protects what follows from the snapshots and not from
// the volumes. The newest snapshot of a tape decides there: that is the state of the folders
// that somebody asks for after a fire. The page of the snapshots says which older ones only one
// tape has.

// chained is a complete snapshot with the tapes that have it.
type chained struct {
	id     int64
	copies int // that the collection kept when it was taken
	tapes  []chainedTape
}

type chainedTape struct {
	row   int64
	lacks int64
}

func (c chained) on(row *gen.Tape) (lacks int64, ok bool) {
	i := slices.IndexFunc(c.tapes, func(t chainedTape) bool { return t.row == row.ID })
	if i < 0 {
		return 0, false
	}
	return c.tapes[i].lacks, true
}

// loadChains reads the snapshots of all collections, by the number of the collection, the oldest
// first. prepare calls it.
func (t *Tx) loadChains() error {
	rows, err := t.q.ListSnapshotTapes(t.ctx, 0)
	t.facts.chains = map[int64][]chained{}
	for _, r := range rows {
		all := t.facts.chains[r.CollectionID]
		if len(all) == 0 || all[len(all)-1].id != r.SnapshotID {
			all = append(all, chained{id: r.SnapshotID, copies: int(r.Copies)})
		}
		last := &all[len(all)-1]
		last.tapes = append(last.tapes, chainedTape{r.TapeID, r.Lacks})
		t.facts.chains[r.CollectionID] = all
	}
	if err != nil {
		return err
	}
	t.facts.heldCopies = map[[2]int64]bool{}
	holds, err := t.q.ListSnapshotHolds(t.ctx)
	for _, h := range holds {
		t.facts.heldCopies[[2]int64{h.SnapshotID, h.Copy}] = true
	}
	return err
}

// isChain says whether a volume belongs to a collection of snapshots.
func (t *Tx) isChain(v gen.Volume) bool {
	return slices.ContainsFunc(t.collections, func(c collection) bool { return c.ID == v.CollectionID && c.Chains })
}

// hasSnapshot says whether a tape has a complete snapshot.
func (t *Tx) hasSnapshot(row *gen.Tape) bool {
	return slices.ContainsFunc(t.facts.chains[t.volume(row.VolumeID).CollectionID], func(c chained) bool {
		_, on := c.on(row)
		return on
	})
}

// awaits says whether the newest snapshot of its collection still has to be written to a tape of
// copy 2 or 3, so it has to be where the drive is. It does not if somebody has cancelled that.
func (t *Tx) awaits(row *gen.Tape) bool {
	v := t.volume(row.VolumeID)
	all := t.facts.chains[v.CollectionID]
	if len(all) == 0 || row.Copy < 2 || row.FullAt != nil || row.SuspectAt != nil || Condition(row.Condition) != OK {
		return false
	}
	newest := all[len(all)-1]
	kept := slices.ContainsFunc(t.collections, func(c collection) bool { return c.ID == v.CollectionID && c.Copies >= row.Copy })
	if !kept || newest.copies < int(row.Copy) || t.facts.heldCopies[[2]int64{newest.id, row.Copy}] {
		return false
	}
	for _, other := range t.tapes {
		if other.VolumeID == nil || other.Copy != row.Copy || other.VolumeUuid == nil {
			continue
		}
		if _, on := newest.on(other); on {
			return false
		}
		if w := t.volume(other.VolumeID); w.CollectionID == v.CollectionID && w.Number > v.Number {
			return false // the chain goes on there
		}
	}
	return true
}

// protects returns the tapes that protect what is on the tapes of a volume with snapshots: those
// that have its newest snapshot. It is nil if no tape of it that counts has one. elsewhere means
// that this snapshot is also on the first copy of another volume, which speaks for it.
func (t *Tx) protects(volume int64) (rows []*gen.Tape, elsewhere bool) {
	all := t.facts.chains[t.volume(&volume).CollectionID]
	for _, s := range slices.Backward(all) {
		mine, first := false, false
		rows, elsewhere = nil, false
		for _, row := range t.tapes {
			if _, on := s.on(row); !on || !t.complete(row) {
				continue
			}
			rows = append(rows, row)
			mine, first = mine || *row.VolumeID == volume, first || *row.VolumeID == volume && row.Copy == 1
			elsewhere = elsewhere || *row.VolumeID != volume && row.Copy == 1
		}
		if mine {
			return rows, elsewhere && !first
		}
	}
	return nil, false
}

// covers says whether a tape has every snapshot that another one has, with all files.
func (t *Tx) covers(row, other *gen.Tape) bool {
	if !t.hasSnapshot(other) {
		return false
	}
	return !slices.ContainsFunc(t.facts.chains[t.volume(other.VolumeID).CollectionID], func(s chained) bool {
		if _, on := s.on(other); !on {
			return false
		}
		lacks, on := s.on(row)
		return !on || lacks > 0
	})
}

// SnapshotsElsewhere is what there is without a tape of the snapshots on it. Nothing writes an old
// snapshot again. So only the next one makes the folders safe that had their last state there.
type SnapshotsElsewhere struct {
	// On is how many complete snapshots the tape has, and Also how many of these are on one of
	// Tapes without a gap.
	On, Also int
	Tapes    []Tape // that count
	// Newest are the other tapes that count and have the last snapshot of the collection.
	Newest []SnapshotTape
	// Begins means that the chain of the tape has not gone on on a later one. So without the tape
	// the next snapshot is a full copy on a new one.
	Begins bool
}

// SnapshotTape is a tape with a snapshot, and how many files of it are missing there.
type SnapshotTape struct {
	Tape  Tape
	Lacks int64
}

func (t *Tx) snapshotsElsewhere(row *gen.Tape) *SnapshotsElsewhere {
	r := &SnapshotsElsewhere{Begins: !slices.ContainsFunc(t.tapes, func(other *gen.Tape) bool { return t.follows(other, row) })}
	others := slices.DeleteFunc(slices.Clone(t.tapes), func(other *gen.Tape) bool {
		return other == row || other.VolumeID == nil || !t.complete(other)
	})
	all := t.facts.chains[t.volume(row.VolumeID).CollectionID]
	whole := map[int64]bool{} // the tapes that have one of them without a gap
	for i, s := range all {
		_, on := s.on(row)
		also := false
		for _, other := range others {
			lacks, there := s.on(other)
			if !there {
				continue
			}
			if i == len(all)-1 {
				r.Newest = append(r.Newest, SnapshotTape{t.view(other), lacks})
			}
			if on && lacks == 0 {
				also, whole[other.ID] = true, true
			}
		}
		if on {
			r.On++
		}
		if also {
			r.Also++
		}
	}
	for _, other := range others {
		if whole[other.ID] {
			r.Tapes = append(r.Tapes, t.view(other))
		}
	}
	return r
}

// follows says whether a tape with a snapshot comes after another one in the same chain.
func (t *Tx) follows(other, row *gen.Tape) bool {
	if other.VolumeID == nil || other.Copy != row.Copy || !t.hasSnapshot(other) {
		return false
	}
	v, w := t.volume(row.VolumeID), t.volume(other.VolumeID)
	return v.CollectionID == w.CollectionID && w.Number > v.Number
}

// ChainGoesOn is for a snapshot that is complete on a tape. If an earlier tape of this chain has
// failed its check, nobody has to decide anything about it any more: what is on the NAS is safe
// again. It stays suspect.
func (t *Tx) ChainGoesOn(number string) error {
	row, err := t.tape(number)
	if err != nil {
		return err
	}
	for _, other := range t.tapes {
		if other.VolumeID == nil || other.Copy != row.Copy {
			continue
		}
		v, w := t.volume(row.VolumeID), t.volume(other.VolumeID)
		if v.CollectionID == w.CollectionID && w.Number < v.Number {
			err = errors.Join(err, t.endProblem(id(other.Prefix, other.Number, other.Digits)))
		}
	}
	return err
}
