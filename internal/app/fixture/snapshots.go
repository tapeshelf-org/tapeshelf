package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// snapshotsOfDocs are those of Projects & docs on one tape.
func snapshotsOfDocs(tape string) []app.Snapshot {
	in := app.InChain{Chain: tape}
	return []app.Snapshot{
		{ID: 3, Tape: tape, InChain: in, TakenAt: at(2026, time.September, 30, 2, 0), SizeBytes: 31 * gb, Files: 22_240, Changed: 1204, New: 312, Deleted: 88},
		{ID: 2, Tape: tape, InChain: in, TakenAt: at(2026, time.June, 30, 2, 0), SizeBytes: 28 * gb, Files: 22_016, Changed: 977, New: 410, Deleted: 41},
		{ID: 1, Tape: tape, InChain: in, TakenAt: at(2026, time.March, 31, 2, 0), Full: true, SizeBytes: 322 * gb, Files: 21_647},
	}
}

// Snapshots returns the snapshots of a collection. The next one is the job that is
// scheduled, with what waits now.
func (a *App) Snapshots(_ context.Context, id string) (app.Snapshots, error) {
	h := a.home
	i := slices.IndexFunc(h.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return app.Snapshots{}, fault.New(fault.NotFound, "There is no collection %q.", id)
	}
	c := h.collections[i]
	if c.Kind != collection.Snapshot {
		return app.Snapshots{}, fault.New(fault.NotFound, "%s is not a collection of snapshots.", c.Name)
	}
	all := app.Snapshots{Taken: slices.Clone(c.snapshots)}
	for i, j := range h.jobs {
		switch {
		case j.Collection != id || j.Kind != collection.SnapshotJob:
		case j.State != job.Scheduled:
			all.Job = &h.jobs[i]
		default:
			all.Next = &app.NextSnapshot{At: *j.ScheduledAt, SizeBytes: c.waiting.bytes}
		}
	}
	if all.Next != nil && len(all.Taken) > 0 {
		all.EachBytes = all.Next.SizeBytes
		all.Room = int(h.tape(all.Taken[0].Tape).Usage.Free / all.EachBytes)
	}
	return all, nil
}

func (a *App) TakeSnapshot(context.Context, string) (*job.Job, error) { return nil, Refused() }

func (a *App) WriteSnapshotCopy(context.Context, string, int) (*job.Job, error) {
	return nil, Refused()
}
