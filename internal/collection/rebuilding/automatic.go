package rebuilding

import (
	"context"
	"errors"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file adds the jobs that nobody has to ask for: a tape that was rebuilt without some files
// gets them when a tape that has them is in a drive. Nothing but the database and the drives says
// so. So it does not matter whether that happens before or after a restart.

// giver is a tape in a drive that has files which another tape lacks.
type giver struct {
	tape  library.Tape // the one in the drive
	drive drives.Drive
}

// Add adds the jobs that are missing now. Whether a tape gets one is decided once more in the
// transaction that adds it, so it may be called as often as one likes.
func (k *Kind) Add(ctx context.Context, jobs *job.Engine) error {
	if !k.swept.Load() {
		if err := k.Sweep(ctx, jobs, Name); err != nil {
			return err
		}
		k.swept.Store(true)
	}
	var lacking []library.Tape
	err := k.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		lacking, err = k.canGet(ctx, q)
		return err
	})
	if err != nil {
		return err
	}
	for _, t := range lacking {
		spec := Request{Tape: t.ID, Adds: true}.Spec()
		spec.Automatic, spec.Still = true, func(ctx context.Context, q *gen.Queries) error {
			now, err := k.canGet(ctx, q)
			if err == nil && !slices.ContainsFunc(now, func(n library.Tape) bool { return n.ID == t.ID }) {
				err = fault.New(fault.Conflict, "Something about %s has changed in the meantime.", t.ID)
			}
			return err
		}
		j, err := jobs.Queue(ctx, spec)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Cause == nil {
			k.Log.InfoContext(ctx, "a tape that lacks files gets no job", "tape", t.ID, "why", f.Message)
			continue
		}
		if err != nil {
			return err
		}
		k.Log.InfoContext(ctx, "added a job for the files that a tape lacks", "job", j.ID, "tape", t.ID)
	}
	return nil
}

// canGet returns the tapes that lack files which a tape in a drive has, unless the last such job has
// ended without them.
func (k *Kind) canGet(ctx context.Context, q *gen.Queries) ([]library.Tape, error) {
	counts, err := catalog.In(ctx, q).CountMissing()
	if err != nil || len(counts) == 0 {
		return nil, err
	}
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	holds, err := tx.CopyHolds()
	if err != nil {
		return nil, err
	}
	if begun, err := setup.DoneIn(ctx, q); err != nil || !begun {
		return nil, err
	}
	collections, err := catalog.In(ctx, q).Collections()
	if err != nil {
		return nil, err
	}
	var all []library.Tape
	for _, t := range tx.Tapes() {
		if _, held := holds[copyOf(t)]; held || counts[t.Row] == 0 || t.Condition != library.OK || t.Suspect || t.PartOf != "" {
			continue
		}
		if collection.State(relay.CollectionOf(collections, t).State) == collection.Stopped {
			continue
		}
		by, err := k.givers(ctx, q, tx, t)
		if err != nil {
			return nil, err
		}
		if len(by) > 0 {
			all = append(all, t)
		}
	}
	return all, nil
}

// givers returns the tapes in drives that have something that t lacks. A suspect one is only used if
// somebody asks for it.
func (k *Kind) givers(ctx context.Context, q *gen.Queries, tx *library.Tx, t library.Tape) (found []giver, err error) {
	var in []giver
	for _, d := range k.Drives.List() {
		if d.Loaded == nil || !d.Role.Allows(drives.OpenVolumes) || d.Loaded.Cartridge.Volume.UUID == "" || !d.Generation.Writes(t.Generation) {
			continue
		}
		for _, other := range tx.Tapes() {
			if other.UUID == d.Loaded.Cartridge.Volume.UUID && other.Row != t.Row && other.Condition == library.OK && !other.Suspect && d.Generation.Reads(other.Generation) {
				in = append(in, giver{other, d})
			}
		}
	}
	if len(in) == 0 {
		return nil, nil
	}
	on, err := catalog.In(ctx, q).MissingOnTapes(t.Row)
	return slices.DeleteFunc(in, func(g giver) bool { return on[g.tape.Row] == 0 }), err
}
