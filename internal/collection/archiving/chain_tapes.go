package archiving

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about a chain of snapshots that goes on on another tape. The plan decides when it does; see
// collection.PlannedSnapshot. These are the questions that the job has to ask again while it works,
// because the settings and the earlier tapes can change at any time.

// chainNow says what can become of the chain to which the job writes.
func (w *work) chainNow(ctx context.Context) (collection.ChainNow, error) {
	now, err := w.Collections.ChainNow(ctx, w.p.Collection, w.p.chain(), w.tapesHere(nil))
	if err != nil {
		return now, storeError{err}
	}
	return now, nil
}

// chainGoesOn says whether a tape that ends now keeps what it has got for the snapshot, because the
// next one goes on with the chain.
func (w *work) chainGoesOn(ctx context.Context) (bool, error) {
	now, err := w.chainNow(ctx)
	return now.GoesOn, err
}

// chainBefore reads which tapes come before that of the job in its chain, once for each step.
func (w *work) chainBefore(ctx context.Context) error {
	if !w.p.snapshot || w.before != nil {
		return nil
	}
	chain, err := w.Catalog.ChainOf(ctx, w.c.Row)
	if err != nil {
		return storeError{err}
	}
	w.before = []int64{}
	for _, row := range chain.Tapes {
		if row != w.c.Row {
			w.before = append(w.before, row)
		}
	}
	return nil
}

// beginsChain notes that the tape of the job is the first one of a chain.
func (w *work) beginsChain() {
	w.c.Chain, w.c.Snapshot.Began, w.c.Snapshot.Read.Files, w.c.Snapshot.Read.Bytes = 0, true, 0, 0
	w.before = nil
}

// writtenFor is how much the job has written for the snapshot to all tapes of the chain.
func (w *work) writtenFor() int64 { return w.c.Snapshot.Read.Bytes + w.c.Read.Bytes }

// stillGoesOn looks whether the chain that goes on on the new tape of the job has ended since the
// format, because an earlier tape was lost or somebody has chosen fewer tapes. Nothing is on the new tape
// yet, so it begins a chain then.
func (w *work) stillGoesOn(ctx context.Context) error {
	if !w.c.New || w.c.Chain == 0 {
		return nil
	}
	now, err := w.chainNow(ctx)
	if err != nil || now.Whole {
		return err
	}
	w.beginsChain()
	if err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).BeginChain(w.c.Row)
	}); err != nil {
		return err
	}
	return w.log("The chain before %s has ended, so the tape begins a new one with a full copy.", w.c.Tape)
}

// hasNothing says whether there is not a single file that the first snapshot of a chain could have. If
// only nothing is left to write, a job that was cancelled has put everything on the tape already.
func (w *work) hasNothing(ctx context.Context, p *collection.Planned) (bool, error) {
	s := p.Snapshot
	if s == nil || !s.First || s.Files > 0 {
		return false, nil
	}
	var all []catalog.SnapshotItem
	err := w.save(func(ctx context.Context, q *gen.Queries) (_ func(), err error) {
		all, err = catalog.In(ctx, q).SnapshotItems(s.ID, 0, 0)
		return nil, err
	})
	return len(all) == 0, err
}

// nothingNew says whether a new tape would only be there for a snapshot that is like the one before. If
// something was deleted or moved, the snapshot is not like that, although no file has to be written. For copy
// 2 and 3 it is never needless, because otherwise they would never have the newest snapshot.
func (w *work) nothingNew(ctx context.Context, p *collection.Planned, v *plan.Volume) (bool, error) {
	s := p.Snapshot
	if s == nil || !v.New || s.Chain == 0 || s.First || s.Files > 0 || w.p.Copy > 1 || len(w.c.Before) > 0 {
		return false, nil
	}
	differs, err := w.Catalog.SnapshotDiffers(ctx, s.ID)
	if err != nil {
		return false, storeError{err}
	}
	return !differs, nil
}

// logChain says why a new tape begins, if the chain could take several.
func (w *work) logChain(p *collection.Planned, v *plan.Volume) error {
	s := p.Snapshot
	if s == nil || !v.New || s.May < 2 {
		return nil
	}
	if v.Number == 1 {
		return nil
	}
	last := tapeOf(p, v.Number-1, w.p.chain())
	switch {
	case s.Chain != 0:
		return w.log("%s has no room for the snapshot any more, so the chain goes on on a new tape with the changes (%d of %d).", last, s.Place, s.May)
	case s.Complete:
		return w.log("%s has no room for the snapshot any more. The chain has its %d tapes, so a full copy begins on a new tape.", last, s.May)
	}
	return w.log("The chain of %s does not go on, so a full copy begins on a new tape.", last)
}

// leftBehind says whether a tape of copy 1 is no longer the last one of its chain, so that no snapshot goes there.
func (w *work) leftBehind(ctx context.Context, row int64) (bool, error) {
	chain, err := w.Catalog.ChainOf(ctx, row)
	if err != nil {
		return false, storeError{err}
	}
	return len(chain.Tapes) > 0 && chain.Tapes[len(chain.Tapes)-1] != row, nil
}
