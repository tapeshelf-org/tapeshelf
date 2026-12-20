package archiving

import (
	"context"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The package worktape decides whether the tape in the drive is the right one.

// onTape is the job as the package worktape needs it.
func (w *work) onTape() *worktape.Job {
	return &worktape.Job{Log: w.Log, Library: w.Library, Catalog: w.Catalog, Run: w.run, Own: &w.c.Own}
}

// becomes is the number that the next blank tape gets, or "" if nobody knows it.
func (w *work) becomes() string {
	if w.c.Cartridge != "" { // the number is used up
		return ""
	}
	return w.c.Tape
}

// mounted is the volume of the job with what the registry knows about it.
type mounted struct {
	tape.Volume
	known *library.Tape
	// unknown is what a volume that is mounted for writing has and the catalog has not, in
	// the order of the tape.
	unknown []tape.File
}

// Unwrap lets tape.As find the spool of a drive.
func (m *mounted) Unwrap() tape.Volume { return m.Volume }

// mount opens the volume of the job. If the result is nil without an error, the outcome
// says what the job waits for. A volume that is mounted for writing has everything that
// counts in the catalog.
func (w *work) mount(ctx context.Context, mode tape.MountMode) (*mounted, job.Outcome, error) {
	v, out, err := w.onTape().Mount(ctx, mode, w.begins)
	if errors.Is(err, tape.ErrMedia) || errors.Is(err, tape.ErrNoVolume) {
		err = unopened{err}
	}
	if v == nil {
		return nil, out, err
	}
	if w.c.Doubt {
		w.c.Doubt = false
		if err := w.save(nil); err != nil {
			return nil, job.Outcome{}, errors.Join(err, v.Unmount())
		}
	}
	if err := w.forget(v.Lost); err != nil {
		return nil, job.Outcome{}, errors.Join(err, v.Unmount())
	}
	return &mounted{Volume: v.Volume, known: v.Known, unknown: v.Unknown}, out, nil
}

// forget takes files out of the catalog that were not read back.
func (w *work) forget(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Forget(ids)
	})
}
