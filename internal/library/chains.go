package library

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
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
//
// A chain can be on several tapes. Then a snapshot also needs earlier tapes of its chain, and it is whole there
// only as long as all of them count. So a chain protects something as a whole or not at all, however many
// tapes it has, and it is gone with each place where one of them is. What the snapshots need is in
// the catalog and is never counted again when a tape is lost, so a tape that is found brings back everything.

// chained is a complete snapshot with the tapes that have it.
type chained struct {
	id     int64
	copies int // that the collection kept when it was taken
	tapes  []chainedTape
}

type chainedTape struct {
	row   int64
	lacks int64                // that the chain never got, because they had changed on the NAS
	needs []catalog.NeededFrom // also from this tape itself
}

// on returns what a snapshot has to do with a tape that has it, or nil if the tape does not.
func (c chained) on(row *gen.Tape) *chainedTape {
	i := slices.IndexFunc(c.tapes, func(t chainedTape) bool { return t.row == row.ID })
	if i < 0 {
		return nil
	}
	return &c.tapes[i]
}

// neededFrom says whether a snapshot on another tape has files on this one.
func (c chainedTape) neededFrom(row *gen.Tape) bool {
	return c.row != row.ID && slices.ContainsFunc(c.needs, func(n catalog.NeededFrom) bool { return n.Tape == row.ID && n.Files > 0 })
}

// lost is how many files of a snapshot on a tape were there and are not any more, because an earlier tape
// of its chain does not count or cannot be read everywhere. nothing means that not one is left. Without
// says to leave out a tape, or is nil. The tape with the snapshot itself has to count.
func (t *Tx) lost(on chainedTape, without *gen.Tape) (files int64, nothing bool) {
	if on.needs == nil {
		return 1, true // nothing says what it needs, and nobody may take that for a snapshot that needs no other tape
	}
	left := int64(0)
	for _, n := range on.needs {
		if from := t.row(&n.Tape); from == nil || from == without || !counted(from) {
			files += n.Files
		} else {
			files, left = files+n.Unreadable, left+n.Files-n.Unreadable
		}
	}
	return files, files > 0 && left == 0
}

// stands says whether a snapshot on a tape has everything that its chain ever got of it. A tape that lacks
// files because they had changed before they were written there still protects the rest.
func (t *Tx) stands(on chainedTape) bool {
	files, _ := t.lost(on, nil)
	return files == 0
}

// loadChains reads the snapshots of all collections, by the number of the collection, the oldest
// first. prepare calls it.
func (t *Tx) loadChains() error {
	rows, err := t.q.ListSnapshotTapes(t.ctx, 0)
	if err != nil {
		return err
	}
	needs, err := catalog.In(t.ctx, t.q).AllNeeds()
	t.facts.chains = map[int64][]chained{}
	for _, r := range rows {
		all := t.facts.chains[r.CollectionID]
		if len(all) == 0 || all[len(all)-1].id != r.SnapshotID {
			all = append(all, chained{id: r.SnapshotID, copies: int(r.Copies)})
		}
		last := &all[len(all)-1]
		from := needs[catalog.SnapshotOn{Snapshot: r.SnapshotID, Tape: r.TapeID}]
		last.tapes = append(last.tapes, chainedTape{r.TapeID, r.Lacks, from})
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
		return c.on(row) != nil
	})
}

// isNeeded says whether a complete snapshot on another tape has files on this one.
func (t *Tx) isNeeded(row *gen.Tape) bool { return len(t.needing(row)) > 0 }

// needing returns the other tapes with complete snapshots that have files on this one. They are later ones of
// its chain. One that does not exist any more needs nothing.
func (t *Tx) needing(row *gen.Tape) (rows []*gen.Tape) {
	for _, other := range t.tapes {
		if exists(other) && slices.ContainsFunc(t.facts.chains[t.volume(row.VolumeID).CollectionID], func(c chained) bool {
			on := c.on(other)
			return on != nil && on.neededFrom(row)
		}) {
			rows = append(rows, other)
		}
	}
	return rows
}

// chainOf returns the tapes of the chain of a tape, in the order in which they were written.
func (t *Tx) chainOf(row *gen.Tape) (rows []*gen.Tape) {
	for _, other := range t.tapes {
		if sameChain(other, row) {
			rows = append(rows, other)
		}
	}
	slices.SortStableFunc(rows, func(a, b *gen.Tape) int { return cmp.Compare(t.volume(a.VolumeID).Number, t.volume(b.VolumeID).Number) })
	return rows
}

func sameChain(a, b *gen.Tape) bool { return a.Chain != nil && b.Chain != nil && *a.Chain == *b.Chain }

// awaits says whether the newest snapshot of its collection still has to be written to a tape of
// copy 2 or 3, so it has to be where the drive is. It does not if somebody has cancelled that, or if an earlier
// tape of its chain keeps the chain from going on. The earlier tapes themselves never have to be there.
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
		if newest.on(other) != nil || other != row && sameChain(other, row) && (!counted(other) || other.SuspectAt != nil || t.checkFailed(other) != nil) {
			return false
		}
		if w := t.volume(other.VolumeID); w.CollectionID == v.CollectionID && w.Number > v.Number {
			return false // the chain goes on there
		}
	}
	return true
}

// holder is a tape with a snapshot, and all tapes that the snapshot needs in its chain, the holder first.
// Without one of them, what the holder has is no copy of the snapshot any more.
type holder struct {
	row   *gen.Tape
	needs []*gen.Tape
}

// protection says what protects what is on the tapes of a volume with snapshots.
type protection struct {
	// holders have the newest snapshot of the volume, each one whole in a chain of its own.
	holders []holder
	// broken means that the snapshot is on a tape that counts, but whole on none, because another tape of
	// each chain is missing.
	broken bool
	// elsewhere means that the snapshot is also on the first copy of another volume, which speaks for it.
	elsewhere bool
}

// needs says whether a tape is one of those that a holder needs besides itself. What is on it is not on the holder.
func (p protection) needs(row *gen.Tape) bool {
	return slices.ContainsFunc(p.holders, func(h holder) bool { return slices.Contains(h.needs[1:], row) })
}

// protects returns what protects a volume with snapshots. It has no holders and is not broken if no tape of the
// volume that counts has a snapshot. If only later tapes of the chain have one, as after a tape that
// has ended in the middle of a snapshot, that one decides.
func (t *Tx) protects(volume int64) protection {
	all := t.facts.chains[t.volume(&volume).CollectionID]
	for _, needed := range []bool{false, true} {
		for _, s := range slices.Backward(all) {
			p := protection{broken: true}
			mine, first := false, false
			for _, on := range s.tapes {
				row := t.row(&on.row)
				if row == nil || !t.complete(row) {
					continue
				}
				own := *row.VolumeID == volume
				if needed {
					own = own || slices.ContainsFunc(t.tapes, func(other *gen.Tape) bool {
						return other.VolumeID != nil && *other.VolumeID == volume && counted(other) && on.neededFrom(other)
					})
				}
				mine = mine || own
				if !t.stands(on) {
					continue
				}
				h := holder{row, []*gen.Tape{row}}
				for _, n := range on.needs {
					if n.Tape != row.ID && n.Files > 0 {
						h.needs = append(h.needs, t.row(&n.Tape))
					}
				}
				p.holders, p.broken = append(p.holders, h), false
				first = first || own && row.Copy == 1
				p.elsewhere = p.elsewhere || !own && row.Copy == 1
			}
			if mine {
				p.elsewhere = p.elsewhere && !first
				return p
			}
		}
	}
	return protection{}
}

// covers says whether a tape has every snapshot that another one has, with all files, and also each one on a later
// tape that needs the other one.
func (t *Tx) covers(row, other *gen.Tape) bool {
	if !t.hasSnapshot(other) {
		return false
	}
	return !slices.ContainsFunc(t.facts.chains[t.volume(other.VolumeID).CollectionID], func(s chained) bool {
		if s.on(other) == nil && !slices.ContainsFunc(s.tapes, func(on chainedTape) bool { return on.neededFrom(other) }) {
			return false
		}
		on := s.on(row)
		return on == nil || !t.whole(*on, other)
	})
}

// whole says whether a snapshot on a tape that counts has all files, also without another tape.
func (t *Tx) whole(on chainedTape, without *gen.Tape) bool {
	files, _ := t.lost(on, without)
	return on.lacks == 0 && files == 0
}

// SnapshotsElsewhere is what there is without a tape of the snapshots on it. Nothing writes an old
// snapshot again. So only the next one makes the folders safe that had their last state there.
type SnapshotsElsewhere struct {
	// On is how many complete snapshots the tape has, and Also how many of these are on one of
	// Tapes without a gap.
	On, Also int
	Tapes    []Tape // that count
	// Newest are the other tapes that count and have the last snapshot of the collection, or files of it.
	Newest []SnapshotTape
	// Begins means that no later chain has begun since that of the tape. So without the tape
	// the next snapshot is a full copy on a new one, also if the tape is not the last one of its chain.
	Begins bool
	// Chain says more about a chain on several tapes. It is nil for a chain that is only the tape itself.
	Chain *ChainWithout
}

// SnapshotTape is a tape with a snapshot, and how many files of it are missing there, or on the earlier
// tapes that it needs.
type SnapshotTape struct {
	Tape  Tape
	Lacks int64
	// Lost are those of Lacks that were there, on an earlier tape that does not count or cannot be read everywhere.
	// The others the chain never got, because they had changed before.
	Lost int64
	// Doubtful means that the tape or one that the snapshot needs is suspect.
	Doubtful bool
}

// ChainWithout is what is left of a chain on several tapes without one of them. It is the same before
// somebody marks the tape and afterwards.
type ChainWithout struct {
	// Tapes are those of the chain, the first one first, also those that do not count any more. Place is
	// that of the tape among them, from 1 on.
	Tapes []Tape
	Place int
	// NeededBy are the later tapes with snapshots that have files on the tape.
	NeededBy []Tape
	// Snapshots are all of the chain, the oldest first.
	Snapshots []SnapshotWithout
	// Lacks are the files that these lack together. One that several of them have as it was counts
	// once, or again if it was gone in between. Elsewhere are those that a tape of another chain still has, such as one of copy 2.
	Lacks, Elsewhere catalog.Amount
}

// SnapshotWithout is a snapshot of a chain without one of its tapes.
type SnapshotWithout struct {
	TakenAt time.Time
	Tape    string // that has the snapshot, and which can be the one that is missing
	Files   int64  // in the snapshot
	// Lacks are those of Files that no other tape of the chain has, and Elsewhere those of Lacks that
	// a tape of another chain has.
	Lacks, Elsewhere int64
}

// Whole says whether the chain still has every file of the snapshot.
func (s SnapshotWithout) Whole() bool { return s.Lacks == 0 }

// Gone says whether the chain has nothing of the snapshot any more.
func (s SnapshotWithout) Gone() bool { return s.Lacks > 0 && s.Lacks >= s.Files }

// Count returns how many snapshots are whole, lack some of their files, and are gone.
func (c *ChainWithout) Count() (whole, lacking, gone int) {
	for _, s := range c.Snapshots {
		switch {
		case s.Whole():
			whole++
		case s.Gone():
			gone++
		default:
			lacking++
		}
	}
	return whole, lacking, gone
}

func (t *Tx) snapshotsElsewhere(row *gen.Tape) *SnapshotsElsewhere {
	r := &SnapshotsElsewhere{Begins: !slices.ContainsFunc(t.tapes, func(other *gen.Tape) bool { return t.isLaterChain(other, row) })}
	others := slices.DeleteFunc(slices.Clone(t.tapes), func(other *gen.Tape) bool {
		return other == row || other.VolumeID == nil || !t.complete(other)
	})
	all := t.facts.chains[t.volume(row.VolumeID).CollectionID]
	whole := map[int64]bool{} // the tapes that have one of them without a gap
	for i, s := range all {
		on := s.on(row) != nil
		also := false
		for _, other := range others {
			there := s.on(other)
			if there == nil {
				continue
			}
			lost, nothing := t.lost(*there, row)
			if i == len(all)-1 && !nothing {
				r.Newest = append(r.Newest, SnapshotTape{Tape: t.view(other), Lacks: there.lacks + lost, Lost: lost, Doubtful: t.doubtful(*there)})
			}
			if on && t.whole(*there, row) {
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

// doubtful says whether a tape that a snapshot needs is suspect.
func (t *Tx) doubtful(on chainedTape) bool {
	return slices.ContainsFunc(on.needs, func(n catalog.NeededFrom) bool {
		row := t.row(&n.Tape)
		return row != nil && row.SuspectAt != nil && (n.Files > 0 || n.Tape == on.row)
	})
}

// chainWithout looks at the files, so it takes as long as catalog.Tx.Elsewhere. It returns nil for a chain of one tape.
func (t *Tx) chainWithout(row *gen.Tape) (*ChainWithout, error) {
	chain := t.chainOf(row)
	if len(chain) < 2 {
		return nil, nil
	}
	r := &ChainWithout{Place: slices.Index(chain, row) + 1}
	for _, one := range chain {
		r.Tapes = append(r.Tapes, t.view(one))
	}
	for _, one := range t.needing(row) {
		r.NeededBy = append(r.NeededBy, t.view(one))
	}
	collection, tx := t.volume(row.VolumeID).CollectionID, catalog.In(t.ctx, t.q)
	taken, err := tx.Snapshots(collection)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, s := range slices.Backward(taken) {
		i := slices.IndexFunc(chain, func(one *gen.Tape) bool {
			return slices.ContainsFunc(s.Tapes, func(on catalog.SnapshotTape) bool { return on.Tape == one.ID })
		})
		if i >= 0 {
			ids = append(ids, s.ID)
			r.Snapshots = append(r.Snapshots, SnapshotWithout{TakenAt: s.TakenAt, Tape: number(chain[i]), Files: s.Files})
		}
	}
	each, all, err := tx.LacksWithout(collection, row.ID, ids)
	if err != nil {
		return nil, err
	}
	for i, lacks := range each {
		r.Snapshots[i].Lacks, r.Snapshots[i].Elsewhere = lacks.Files.Files, lacks.Elsewhere.Files
	}
	r.Lacks, r.Elsewhere = all.Files, all.Elsewhere
	return r, nil
}

// isLaterChain says whether a tape with a snapshot is in a chain that has begun after that of another one, for
// the same copy.
func (t *Tx) isLaterChain(other, row *gen.Tape) bool {
	if other.VolumeID == nil || other.Copy != row.Copy || sameChain(other, row) || !t.hasSnapshot(other) {
		return false
	}
	v, w := t.volume(row.VolumeID), t.volume(other.VolumeID)
	return v.CollectionID == w.CollectionID && w.Number > v.Number
}

// ChainGoesOn is for a snapshot that is complete on a tape. If a tape of an earlier chain of this copy has
// failed its check, nobody has to decide anything about it any more: the new chain has begun with a full
// copy, so what is on the NAS is safe again. The tape stays suspect. An earlier tape of the same chain keeps
// its problem, because the snapshot needs it.
func (t *Tx) ChainGoesOn(number string) error {
	row, err := t.tape(number)
	if err != nil {
		return err
	}
	for _, other := range t.tapes {
		if other.VolumeID == nil || other.Copy != row.Copy || sameChain(other, row) {
			continue
		}
		v, w := t.volume(row.VolumeID), t.volume(other.VolumeID)
		if v.CollectionID == w.CollectionID && w.Number < v.Number {
			err = errors.Join(err, t.endProblem(id(other.Prefix, other.Number, other.Digits)))
		}
	}
	return err
}
