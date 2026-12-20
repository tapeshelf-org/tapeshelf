package copying

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file decides which copies get a job without anybody asking for it, and says about the
// others what they wait for. "Copies, places, trips" in docs/product.md has the rules.

// NotQueued is a copy that a collection keeps, that does not exist, and that no job is going to
// make.
type NotQueued struct {
	Collection string // slug
	Name       string // of the collection
	// From is the tape that is copied, or could be.
	From library.Tape
	Copy int
	// Place is the id of the place where it belongs, or "".
	Place  string
	Reason WhyNot
	// Job is the one that has ended, for NotCancelled and NotFailed. It can be gone.
	Job  int64
	Plan *Plan
}

// WhyNot says why tapeshelf does not add a job by itself. The words are those of
// collection.WhyNot, as far as it has the same reasons.
type WhyNot = collection.WhyNot

const (
	// NotChecked means that the original is suspect, so it has to be checked first.
	NotChecked WhyNot = "suspect"
	// NotStaged means that the staging folder has no room for everything on the original.
	NotStaged WhyNot = "staging"
)

// WhyNots has all reasons that a copy can have.
var WhyNots = []WhyNot{
	collection.NotYet, collection.NotStopped, collection.NotCancelled, collection.NotFailed, collection.NotBegun,
	collection.NotBlank, collection.NotDrivable, collection.NotTapeSized, NotChecked, NotStaged,
}

// CanQueue says whether somebody can add the job by hand all the same. It waits for a blank tape
// then, for example.
func (n *NotQueued) CanQueue() bool {
	switch n.Reason {
	case collection.NotYet, collection.NotStopped, collection.NotCancelled, collection.NotFailed, collection.NotBegun, collection.NotBlank:
		return n.Plan.Refused() == nil && n.Plan.HasRoom
	}
	return false
}

// NotQueued returns the copies that are missing and for which there is no job, in the order in
// which their jobs have to be added.
func (k *Kind) NotQueued(ctx context.Context) (all []NotQueued, err error) {
	err = k.Store.ReadTx(ctx, func(q *gen.Queries) error {
		all, err = k.notQueued(ctx, q)
		return err
	})
	return all, err
}

func (k *Kind) notQueued(ctx context.Context, q *gen.Queries) ([]NotQueued, error) {
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	collections, err := catalog.In(ctx, q).Collections()
	if err != nil {
		return nil, err
	}
	holds, err := tx.CopyHolds()
	if err != nil {
		return nil, err
	}
	begun, err := setup.DoneIn(ctx, q)
	if err != nil {
		return nil, err
	}
	free, err := k.blank(ctx, q)
	if err != nil {
		return nil, err
	}
	volumes, err := library.Volumes(ctx, q)
	if err != nil {
		return nil, err
	}
	var all []NotQueued
	for _, c := range collections {
		if collection.Kind(c.Kind) == collection.Snapshot {
			continue // each copy is written from the NAS
		}
		for _, v := range volumes {
			if v.Collection != c.Slug || v.State != library.VolumeClosed {
				continue // an open one is copied when it is full
			}
			from := original(tx, v)
			if from == nil {
				continue // there is nothing to copy
			}
			for _, one := range v.Copies {
				if one.Number < 2 || one.Number > c.Copies || one.State == library.CopyWritten && !one.Incomplete {
					continue
				}
				p, err := k.plan(tx, c, *from, Request{Tape: from.ID, Copy: one.Number})
				if err != nil {
					return nil, err
				}
				if p.Job != 0 {
					continue
				}
				n := NotQueued{Collection: c.Slug, Name: c.Name, From: *from, Copy: one.Number, Place: p.Place, Plan: p}
				hold, held := holds[p.of()]
				switch {
				case collection.State(c.State) == collection.Stopped:
					n.Reason = collection.NotStopped
				case !begun:
					n.Reason = collection.NotBegun
				case p.Block != "":
					n.Reason = NotChecked
				case held && hold.Failed:
					n.Reason, n.Job = collection.NotFailed, hold.Job
				case held:
					n.Reason, n.Job = collection.NotCancelled, hold.Job
				case p.NoDrive:
					n.Reason = collection.NotDrivable
				case p.TooSmall:
					n.Reason = collection.NotTapeSized
				case !p.HasRoom:
					n.Reason = NotStaged
				case !p.GoesOn && free != nil && *free < 1:
					n.Reason = collection.NotBlank
				default:
					n.Reason = collection.NotYet
					if !p.GoesOn && free != nil {
						free = new(*free - 1) // the job is going to reserve it
					}
				}
				all = append(all, n)
			}
		}
	}
	return all, nil
}

// blank returns how many blank tapes are not promised to a job, or nil if nobody has counted them.
func (k *Kind) blank(ctx context.Context, q *gen.Queries) (*int, error) {
	blank, err := library.BlankTapes(ctx, q)
	if err != nil || blank.Count == nil {
		return nil, err
	}
	// One in a drive is there, whatever somebody has counted.
	return new(max(*blank.Count, collection.TapesFor(k.Drives.List()).Blank) - blank.Promised), nil
}

// original returns the tape of a volume that is copied: the first copy that has everything, and
// one without a doubt if there is any. It is nil if none has everything.
func original(tx *library.Tx, v library.Volume) *library.Tape {
	var found *library.Tape
	for _, c := range v.Copies {
		if c.State != library.CopyWritten || c.Incomplete {
			continue
		}
		t, err := tx.Tape(c.Tape)
		if err == nil && t.Full && (found == nil || found.Suspect && !t.Suspect) {
			found = &t
		}
	}
	return found
}

// Add adds the jobs that nobody has to ask for, and which are missing now. Whether a copy gets one
// is decided once more in the transaction that adds it, so it may be called as often as one likes.
func (k *Kind) Add(ctx context.Context, jobs *job.Engine) error {
	if err := k.sweep(ctx, jobs); err != nil {
		return err
	}
	all, err := k.NotQueued(ctx)
	if err != nil {
		return err
	}
	for _, n := range all {
		if n.Reason != collection.NotYet {
			continue
		}
		spec := Request{Tape: n.From.ID, Copy: n.Copy}.Spec()
		spec.Automatic, spec.Still = true, k.still(n)
		j, err := jobs.Queue(ctx, spec)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Cause == nil {
			// Something has changed since the question. There is an event for that, too.
			k.Log.InfoContext(ctx, "a copy that is missing gets no job", "tape", n.From.ID, "copy", n.Copy, "why", f.Message)
			continue
		}
		if err != nil {
			return err
		}
		k.Log.InfoContext(ctx, "added a job for a copy that is missing", "job", j.ID, "tape", n.From.ID, "copy", n.Copy)
	}
	return nil
}

// still returns what a transaction that adds the job for n asks first: whether nothing is in the
// way yet.
func (k *Kind) still(n NotQueued) func(context.Context, *gen.Queries) error {
	return func(ctx context.Context, q *gen.Queries) error {
		all, err := k.notQueued(ctx, q)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(all, func(now NotQueued) bool {
			return now.Reason == collection.NotYet && now.From.ID == n.From.ID && now.Copy == n.Copy
		}) {
			return nil
		}
		return fault.New(fault.Conflict, "Something about copy %d of %s has changed in the meantime.", n.Copy, n.From.Name)
	}
}

// sweep deletes once what jobs have left in the staging folder that nobody knows any more. The
// engine lets every job delete its own folder. But the catalog can be a copy from before it.
func (k *Kind) sweep(ctx context.Context, jobs *job.Engine) error {
	k.mu.Lock()
	swept := k.swept
	k.swept = true
	k.mu.Unlock()
	if swept {
		return nil
	}
	for _, id := range k.leftovers() {
		j, err := jobs.Get(ctx, id)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
			err = nil
		}
		if err != nil {
			return err
		}
		if j != nil && j.Kind == Name && !j.State.Finished() {
			continue
		}
		if err := os.RemoveAll(k.folder(id)); err != nil {
			k.Log.WarnContext(ctx, "cannot delete what a job has left in the staging folder", "job", id, "err", err)
		}
	}
	return nil
}
