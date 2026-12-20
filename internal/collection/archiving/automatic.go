package archiving

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Automatic adds the write jobs that nobody has to ask for, and the jobs for the first snapshots.
// Collections.ToQueue has the rules. This only finds the right moment, and whether a collection gets a job is decided
// once more in the transaction that adds it. So it may look as often as it likes.
type Automatic struct {
	Log         *slog.Logger
	Bus         *events.Bus
	Collections *collection.Collections
	Drives      Drives
	Jobs        *job.Engine
	// Also add the jobs of other kinds, which depend on the same events. They come after the
	// write jobs, so these get the blank tapes first.
	Also []func(context.Context, *job.Engine) error

	// writes is the generation of the tapes of which the queue knows.
	writes tape.Generation
}

// retryAfter is when it looks again after an error of the database.
const retryAfter = time.Minute

// Run looks now, and whenever something has changed on which the rules depend. It returns
// soon after ctx has ended.
func (a *Automatic) Run(ctx context.Context) {
	sub := a.Bus.Subscribe()
	defer func() { sub.Close() }()
	// What the last process has missed may have been a scan.
	for look, scanned := true, true; ; {
		var retry <-chan time.Time
		if look {
			if err := a.look(ctx, scanned); err != nil {
				if ctx.Err() != nil {
					return
				}
				a.Log.ErrorContext(ctx, "cannot find out what has to be written", "err", err)
				retry = time.After(retryAfter)
			} else {
				scanned = false
			}
			look = false
		}
		select {
		case <-ctx.Done():
			return
		case <-retry:
			look = true
		case m, open := <-sub.C:
			if open {
				open = sub.Rest(m, func(e events.Event) {
					switch e.(type) {
					case events.ScanDone:
						look, scanned = true, true
					case events.CollectionUpdated, events.JobUpdated, events.QueueChanged, events.TapeUpdated, events.BlankTapesChanged, events.DriveUpdated, events.SetupUpdated:
						look = true
					}
				})
			}
			if !open { // it was too slow
				sub = a.Bus.Subscribe()
				look, scanned = true, true
			}
			// An error before an event that does not matter must not be forgotten.
			look = look || retry != nil
		}
	}
}

// look adds the jobs that are missing now. After a scan, the jobs in the queue get what it
// has found. After a change of the drive, they learn how much goes on a tape now.
func (a *Automatic) look(ctx context.Context, scanned bool) error {
	tapes := collection.TapesFor(a.Drives.List())
	if scanned || tapes.New != a.writes {
		if err := a.follow(ctx); err != nil {
			return err
		}
		a.writes = tapes.New
	}
	all, err := a.Collections.ToQueue(ctx, tapes)
	if err != nil {
		return err
	}
	for _, n := range all {
		spec := Spec(n.Collection, false)
		if n.Snapshot {
			spec = SnapshotSpec(n.Collection)
		}
		spec.Automatic, spec.Still = true, a.Collections.StillDue(n, tapes)
		j, err := a.Jobs.Queue(ctx, spec)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Cause == nil {
			// Something has changed since the question. There is an event for that, too.
			a.Log.InfoContext(ctx, "a collection that has to be written gets no job", "collection", n.Collection, "why", f.Message)
			continue
		}
		if err != nil {
			return err
		}
		a.Log.InfoContext(ctx, "added a job, because it is time to write", "job", j.ID, "collection", n.Collection, "bytes", n.Waiting)
	}
	var errs []error
	for _, also := range a.Also {
		errs = append(errs, also(ctx, a.Jobs))
	}
	return errors.Join(errs...)
}

// follow brings the jobs up to date that have not begun.
func (a *Automatic) follow(ctx context.Context) error {
	// There is one for each collection, so a page has them all.
	page, err := a.Jobs.List(ctx, []job.State{job.Queued, job.Waiting}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return err
	}
	for _, j := range page.Items {
		// A snapshot is planned when it begins, after a scan of its own.
		if j.Kind != Name || j.ItemsFixed {
			continue
		}
		// A job of a collection that was stopped since stays as it is, until it begins.
		if c, err := a.Collections.Get(ctx, j.Collection); err != nil || c.State != collection.Active {
			continue
		}
		_, err := a.Jobs.Follow(ctx, j.ID)
		if _, ok := errors.AsType[*fault.Error](err); err != nil && !ok {
			return err
		}
	}
	return nil
}
