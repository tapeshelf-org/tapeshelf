package cleaning

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Watcher stores that a drive asks for cleaning as a problem, with the time when it began, and
// closes it when the drive does not ask any more, for example because somebody has cleaned it
// without a job. Nothing else opens or closes problems of this kind.
type Watcher struct {
	Log    *slog.Logger
	Store  *store.Store
	Bus    *events.Bus
	Drives interface{ List() []drives.Drive }
}

// retryEvery is for a database that does not take a problem, for example because the disk is
// full.
const retryEvery = time.Minute

// Run returns when ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	for ctx.Err() == nil {
		w.follow(ctx)
		// Events were lost, because this goroutine was too slow.
	}
}

func (w *Watcher) follow(ctx context.Context) {
	sub := w.Bus.Subscribe()
	defer sub.Close()
	for {
		var again <-chan time.Time
		if err := w.look(ctx); err != nil && ctx.Err() == nil {
			w.Log.ErrorContext(ctx, "cannot store whether a drive asks for cleaning", "err", err)
			again = time.After(retryEvery)
		}
		for updated := false; !updated; {
			select {
			case <-ctx.Done():
				return
			case <-again:
				updated = true
			case m, ok := <-sub.C:
				if !ok {
					return
				}
				_, updated = m.Event.(events.DriveUpdated)
			}
		}
	}
}

// look compares the problems with the drives. A drive that is gone keeps its problem, because
// nobody knows better, and one that is not accepted yet has none.
func (w *Watcher) look(ctx context.Context) error {
	for _, d := range w.Drives.List() {
		if d.State == drives.StateGone || d.State == drives.StateNew {
			continue
		}
		if err := w.compare(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

func (w *Watcher) compare(ctx context.Context, d drives.Drive) error {
	open, err := problem.OfDrive(ctx, w.Store.Read(), problem.DriveDirty, d.Serial)
	if err != nil || open == nil && !d.WantsCleaning() {
		return err
	}
	facts := problem.DirtyFacts{Expired: slices.Contains(d.Alerts, tape.AlertCleaningExpired)}
	n := problem.New{Kind: problem.DriveDirty, Drive: d.Serial, Message: "The drive " + d.Serial + " asks for cleaning. Insert a cleaning cartridge.", Facts: facts}
	if facts.Expired {
		n.Message = "The drive " + d.Serial + " still asks for cleaning, because the last cleaning cartridge was used up. Insert another one."
	}
	var event events.Event
	err = w.Store.WriteTx(ctx, func(q *gen.Queries) error {
		event = nil
		switch {
		case open == nil:
			id, err := problem.Open(ctx, q, 0, n, time.Now())
			event = events.ProblemOpened{Problem: id}
			return err
		case !d.WantsCleaning():
			event = events.ProblemResolved{Problem: open.ID}
			return problem.Resolve(ctx, q, open.ID, "", time.Now())
		case open.Message != n.Message:
			return problem.Update(ctx, q, open.ID, n)
		}
		return nil
	})
	if err == nil && event != nil {
		w.Bus.Publish(event)
	}
	return err
}
