package catalog

import (
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file counts what snapshots lose when a tape of their chain does not count any more, or when a
// check could not read files there. SnapshotNeeds has the numbers from the time when a snapshot was
// put on its tape, and these never change. So everything is as it was as soon as a lost tape is found.

// NeededFrom is what a snapshot on a tape reads from one tape of its chain, which can be that tape
// itself. It is a SnapshotNeed with what a check has found since.
type NeededFrom struct {
	Tape  int64 // its number in the catalog
	Files int64
	// Unreadable are those of Files that the last check of the tape could not read, and that no newer tape of the
	// chain has. It is always 0 for the tape that has the snapshot.
	Unreadable int64
}

// SnapshotOn is a snapshot on one of the tapes that have it, by their numbers in the catalog.
type SnapshotOn struct{ Snapshot, Tape int64 }

// AllNeeds returns from which tapes the files of all complete snapshots are read. It is quick, because it
// looks at no file.
func (t Tx) AllNeeds() (map[SnapshotOn][]NeededFrom, error) {
	rows, err := t.q.ListNeedsOfAll(t.ctx)
	all := make(map[SnapshotOn][]NeededFrom, len(rows))
	for _, r := range rows {
		on := SnapshotOn{r.SnapshotID, r.TapeID}
		all[on] = append(all[on], NeededFrom{r.Needs, r.Files, r.Unreadable})
	}
	return all, err
}

// CountUnreadable corrects NeededFrom.Unreadable of all snapshots on other tapes that need a tape, after a
// check of it has stored something with Checked.
func (t Tx) CountUnreadable(tape int64) error {
	needing, err := t.q.ListNeedingTape(t.ctx, tape)
	if err != nil || len(needing) == 0 {
		return err // every chain of one tape ends here
	}
	rows, err := t.q.SumUnreadableInSnapshots(t.ctx, tape)
	if err != nil {
		return err
	}
	for _, n := range needing {
		p := gen.SetUnreadableNeedsParams{Snapshot: n.SnapshotID, Tape: n.TapeID, Needs: tape}
		for _, r := range rows {
			if (run{r.FirstIn, r.GoneIn}).has(n.SnapshotID) {
				p.Unreadable += r.Files
			}
		}
		if err := t.q.SetUnreadableNeeds(t.ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// run is a row of snapshots in a line that all have the same content of a file: from the snapshot first
// on, and up to the one before gone, or to the newest one if that is 0.
type run struct{ first, gone int64 }

func (r run) has(snapshot int64) bool {
	return r.first <= snapshot && (r.gone == 0 || snapshot < r.gone)
}

// ChainLacks are files that no tape of a chain has. Elsewhere are those of them that a tape outside of the
// chain has, as a copy that counts.
type ChainLacks struct{ Files, Elsewhere Amount }

func (m *ChainLacks) add(n Amount, elsewhere bool) {
	m.Files.Add(n)
	if elsewhere {
		m.Elsewhere.Add(n)
	}
}

// LacksWithout returns what each of some snapshots of a chain would lack if one tape of it did not count,
// and what all of them lack together, where a file that several of them have as it was counts once.
// Tapes of the chain that do not count anyway have nothing. The snapshots come with the oldest first.
//
// It looks at everything that the snapshots of the collection have ever added, so it takes as long as
// Elsewhere.
func (t Tx) LacksWithout(collection, tape int64, snapshots []int64) (each []ChainLacks, all ChainLacks, err error) {
	each = make([]ChainLacks, len(snapshots))
	if len(snapshots) == 0 {
		return each, all, nil
	}
	chain, err := t.q.ListChainOfTape(t.ctx, tape)
	if err != nil || len(chain) == 0 {
		return each, all, err
	}
	rows, err := t.q.SumMissingInChain(t.ctx, gen.SumMissingInChainParams{
		Collection: collection, Chain: &chain[0].Chain, Without: tape, Last: snapshots[len(snapshots)-1],
	})
	if err != nil {
		return nil, all, err
	}
	for _, r := range rows {
		n, counted := Amount{Files: r.Files, Bytes: r.Bytes}, false
		for i, s := range snapshots {
			if (run{r.FirstIn, r.GoneIn}).has(s) {
				each[i].add(n, r.Elsewhere != 0)
				counted = true
			}
		}
		if counted {
			all.add(n, r.Elsewhere != 0)
		}
	}
	return each, all, nil
}
