package app

import (
	"context"
	"errors"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// Snapshots is what the page Snapshots shows about a collection of the kind snapshot.
type Snapshots struct {
	Taken []Snapshot // the newest first
	// Next is nil if nothing is scheduled; see collection.Collection.NextSnapshot.
	Next *NextSnapshot
	// EachBytes is about how large the next ones are, or 0 if nobody can know yet. Room is
	// how many more of these fit on the newest tape.
	EachBytes int64
	Room      int
}

// Snapshot is the folders of a collection at one time. The snapshots on one tape are a
// chain: the first one is a full copy, and the later ones have what changed since the one
// before.
type Snapshot struct {
	ID        int64
	Tape      string
	TakenAt   time.Time
	Full      bool
	SizeBytes int64 // written for it
	Files     int64 // in the folders at that time, without LeftOut
	// What is different from the snapshot before, also in a full copy that begins a new chain.
	// The first snapshot of a collection has everything new.
	Changed, New, Deleted int64
	// LeftOut are files that changed or could not be read while the snapshot was written. It
	// does not have them.
	LeftOut int64
}

// NextSnapshot is the one that is scheduled, with the size that it would have now.
type NextSnapshot struct {
	At        time.Time
	SizeBytes int64
}

// Snapshots returns the snapshots of a collection that are whole. One that a job is writing
// appears when it was read back.
func (a *App) Snapshots(ctx context.Context, id string) (Snapshots, error) {
	c, err := a.collections.Get(ctx, id)
	if err != nil {
		return Snapshots{}, err
	}
	if c.Kind != collection.Snapshot {
		return Snapshots{}, fault.New(fault.NotFound, "%s is not a collection of snapshots.", c.Name)
	}
	taken, err := a.collections.Snapshots(ctx, id)
	if err != nil {
		return Snapshots{}, err
	}
	tapes := map[int]string{}
	for _, v := range c.Volumes {
		tapes[v.Number] = v.Copies[0].Tape
	}
	var all Snapshots
	for _, s := range taken {
		all.Taken = append(all.Taken, Snapshot{
			ID: s.ID, Tape: tapes[s.Volume], TakenAt: s.TakenAt, Full: s.Full, SizeBytes: s.Bytes, Files: s.Files,
			Changed: s.Changed, New: s.New, Deleted: s.Deleted, LeftOut: s.LeftOut,
		})
	}
	each := eachSnapshot(*c, taken)
	if all.EachBytes = each.Bytes; each.Bytes > 0 {
		if all.Room, err = a.collections.RoomForSnapshots(ctx, id, each); err != nil {
			return Snapshots{}, err
		}
	}
	if c.NextSnapshot.IsZero() {
		return all, nil
	}
	tapesNow := collection.TapesFor(a.drives.List())
	tapesNow.Snapshot = &collection.SnapshotWork{}
	planned, err := a.collections.Plan(ctx, id, tapesNow, false)
	if err != nil {
		return Snapshots{}, err
	}
	all.Next = &NextSnapshot{At: c.NextSnapshot}
	if planned.Snapshot != nil { // somebody may have stopped the collection in the meantime
		all.Next.SizeBytes = planned.Snapshot.Bytes
	}
	return all, nil
}

// TakeSnapshot is "Snapshot now". If the next snapshot of the collection is scheduled, its job
// begins now, before the rest of the queue. Either way, the schedule is counted from this
// snapshot on.
func (a *App) TakeSnapshot(ctx context.Context, id string) (*job.Job, error) {
	if _, err := a.collections.Get(ctx, id); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, archiving.SnapshotSpec(id))
}

// snapshotNow adds a job that takes a snapshot for somebody. A collection has one job at a time,
// so the one that is scheduled for another day takes its place.
func (a *App) snapshotNow(ctx context.Context, spec job.Spec) (*job.Job, error) {
	j, err := a.jobs.Queue(ctx, spec)
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || f.Code != fault.Conflict {
		return j, err
	}
	id, _ := f.Details["job"].(int64)
	if other, failed := a.jobs.Get(ctx, id); failed != nil || other.State != job.Scheduled {
		return nil, err
	}
	return a.jobs.RunNow(ctx, id)
}

// eachSnapshot estimates the next snapshots: as large as everything if each one is a full copy,
// and otherwise like those with changes on the newest tape.
func eachSnapshot(c collection.Collection, taken []catalog.Snapshot) (each catalog.Amount) {
	if c.Settings.Snapshot.Mode == collection.SnapshotFull {
		return catalog.Amount{Files: c.Statistics.Files, Bytes: c.Statistics.Bytes}
	}
	n := int64(0)
	for _, s := range taken {
		if s.Volume == taken[0].Volume && !s.Full {
			each.Files, each.Bytes, n = each.Files+s.New+s.Changed, each.Bytes+s.Bytes, n+1
		}
	}
	if n == 0 {
		return catalog.Amount{}
	}
	return catalog.Amount{Files: each.Files / n, Bytes: each.Bytes / n}
}
