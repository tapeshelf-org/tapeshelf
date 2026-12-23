package library

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// Merged is what goes on one new tape when a collection moves: whole volumes, one after the other.
type Merged struct {
	Name        string // such as "PS5 Vol. 1–3"
	First, Last int    // volumes
	Tapes       []Tape // one for each of them
	Bytes       int64  // of them, and of what only older copies beside them have
}

// Sources returns the tapes from which a collection moves to a generation, in the order of the volumes.
// Each volume comes from a tape that counts and is older than the generation: the one that has the most
// volumes, or else the first copy, or another one if that one does not count or lacks something. No tape
// has a volume that another one has too; Beside has the others.
func Sources(all []Tape, collection string, to tape.Generation) []Tape {
	sources := map[int]Tape{}
	for _, t := range all {
		if t.Collection != collection || t.Condition != OK || t.Generation >= to || t.Usage.Used() == 0 {
			continue
		}
		if isPart(all, t) {
			continue
		}
		if best, ok := sources[t.Volume]; !ok || better(t, best) {
			sources[t.Volume] = t
		}
	}
	list := slices.SortedFunc(maps.Values(sources), func(a, b Tape) int { return cmp.Compare(a.Volume, b.Volume) })
	return slices.DeleteFunc(slices.Clone(list), func(t Tape) bool {
		return slices.ContainsFunc(list, func(by Tape) bool { return by.ID != t.ID && by.spans(t) })
	})
}

// isPart says whether the tape counts of which another one is a part. Then that one is the source of a move.
// Only if it is lost, its parts are what is left.
func isPart(all []Tape, t Tape) bool {
	return t.PartOf != "" && slices.ContainsFunc(all, func(whole Tape) bool { return whole.ID == t.PartOf && whole.Condition == OK })
}

// Beside returns the other tapes that count and have the same volumes as a tape, or some of them. The
// catalog can know files on them that it does not know on that tape: after a recovery, or if somebody has
// kept a replaced tape. So a move looks at all of them, whatever they are copies of.
func Beside(all []Tape, t Tape) (others []Tape) {
	for _, one := range all {
		if one.ID != t.ID && one.Collection == t.Collection && one.Condition == OK && one.UUID != "" && (t.spans(one) || one.spans(t)) {
			others = append(others, one)
		}
	}
	return others
}

// OnOlder returns how much comes along with a tape when its collection moves, because only older copies have
// it. It is for a plan: the job looks at every tape Beside it.
func (t *Tx) OnOlder(of Tape) (catalog.Amount, error) {
	return catalog.In(t.ctx, t.q).OnOlder(of.Row, olderBeside(t.Tapes(), of))
}

func olderBeside(all []Tape, of Tape) (rows []int64) {
	for _, one := range Beside(all, of) {
		if one.PartOf != "" {
			rows = append(rows, one.Row)
		}
	}
	return rows
}

// OnOlder returns how many bytes only older copies have beside each tape from which a collection can move, by
// its number; see Sources. A tape beside which there is nothing like that is missing. It is for a page, so it
// keeps the answers; see alone.go. While a job writes, they can be some seconds old.
func (l *Library) OnOlder(ctx context.Context) (map[string]int64, error) {
	return query(ctx, l, func(t *Tx) (map[string]int64, error) {
		found := map[string]int64{}
		all := t.Tapes()
		for _, one := range all {
			if one.Condition != OK || isPart(all, one) {
				continue
			}
			beside, err := t.compared(t.row(&one.Row), olderBeside(all, one))
			if err != nil {
				return nil, err
			}
			for _, b := range beside {
				if !b.Listed { // else it is known to be missing
					found[one.ID] += b.Bytes
				}
			}
		}
		return found, nil
	})
}

// first is the first volume on a tape.
func (t Tape) first() int { return cmp.Or(t.FirstVolume, t.Volume) }

// spans says whether a tape has all volumes of another one.
func (t Tape) spans(other Tape) bool { return t.first() <= other.first() && other.Volume <= t.Volume }

// Merge divides the Sources of a collection among new tapes that have so much room. older is how many
// bytes come along with a source, by its number, that only tapes Beside it have. A volume is never
// divided. The volumes on a new tape follow each other without a gap, because its name says so: what is
// lost stays a volume of its own. One that is larger than a tape is alone, and whoever writes it has to
// find that out.
func Merge(sources []Tape, label string, room int64, older map[string]int64) (made []Merged) {
	for _, t := range sources {
		i, first, bytes := len(made)-1, t.first(), t.Usage.Used()+older[t.ID]
		if i < 0 || made[i].Last+1 != first || made[i].Bytes+bytes > room {
			made = append(made, Merged{First: first})
			i++
		}
		m := &made[i]
		m.Last, m.Tapes, m.Bytes = t.Volume, append(m.Tapes, t), m.Bytes+bytes
		m.Name = MergedName(label, m.First, m.Last)
	}
	return made
}

// better says whether to copy from a tape instead of from another one with the same last volume. One with
// more volumes comes first, and then one with everything on it.
func better(t, than Tape) bool {
	missing := func(t Tape) int { return min(int(t.Missing), 1) }
	return cmp.Or(cmp.Compare(t.first(), than.first()), cmp.Compare(missing(t), missing(than)), cmp.Compare(t.Copy, than.Copy)) < 0
}

// Covered returns the old tapes of the volumes on a tape on Standby: the first copies, whose place it
// will take, and the further ones.
func (t *Tx) Covered(id string) (firsts, further []Tape, err error) {
	row, err := t.tape(id)
	if err != nil {
		return nil, nil, err
	}
	one, two := t.covered(row)
	for _, old := range one {
		firsts = append(firsts, t.view(old))
	}
	for _, old := range two {
		further = append(further, t.view(old))
	}
	return firsts, further, nil
}

// TakePlace lets a tape on Standby count in the place of the old ones. With keep, those of them that
// the collection still needs as copies go on counting; see settle. The caller makes sure that
// everything on it was read back. The tape stays open unless it is full.
func (t *Tx) TakePlace(id string, keep bool) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if Condition(row.Condition) != Standby {
		return fault.New(fault.Conflict, "%s is %s, so it cannot take the place of other tapes.", id, row.Condition)
	}
	if err := t.prepare(); err != nil {
		return err
	}
	firsts, further := t.covered(row)
	complete := map[int64]bool{} // as long as the old tapes are the ones that count
	for _, one := range slices.Concat(firsts, further) {
		complete[one.ID] = t.complete(one)
	}
	return t.inPlace(row, func() error { return t.settle(row, firsts, further, complete, keep) })
}

// inPlace lets a tape on Standby count. settle decides meanwhile what becomes of the old tapes; it
// sees the tape as one that counts, and the database still sees it on Standby.
func (t *Tx) inPlace(row *gen.Tape, settle func() error) error {
	// The files are on both for a moment, so none of them begins to wait.
	if err := catalog.In(t.ctx, t.q).SetReadable(row.ID, true); err != nil {
		return err
	}
	row.Condition, row.MovedBy, row.Replaces = string(OK), nil, nil
	if err := settle(); err != nil {
		return err
	}
	// The last volume has only one tape for each copy, so the new one comes after that.
	row.InPlaceAt = new(t.now.Unix())
	if err := t.q.SetTapeInPlace(t.ctx, gen.SetTapeInPlaceParams{InPlaceAt: row.InPlaceAt, ID: row.ID}); err != nil {
		return err
	}
	row.Version++
	return t.save(row)
}
