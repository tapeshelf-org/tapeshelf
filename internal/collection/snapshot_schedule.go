package collection

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file says when the next snapshot of a collection has to be taken. "The schedule of the
// snapshots" in docs/product.md has the rules. The package snapshotting keeps the job for it in
// the queue. The first snapshot has no date; see NotQueued.

// snapshotTime is early enough that everything is ready in the morning, and before the scan of
// every night, because a snapshot scans by itself.
var snapshotTime = schedule.Daily{Hour: 2}

// SnapshotTime is when a collection gets its next snapshot.
type SnapshotTime struct {
	Collection string
	// Next is zero if no snapshot may be scheduled now; see state.nextSnapshot.
	Next time.Time
	// Plan stands for everything in the catalog on which the size of the snapshot and its tape
	// depend. It is "" while a scan changes that all the time.
	Plan string
}

// SnapshotTimes returns all collections of snapshots.
func (c *Collections) SnapshotTimes(ctx context.Context, now time.Time) (all []SnapshotTime, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		all = nil
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		last, err := s.tx.LastScan()
		if err != nil {
			return err
		}
		for _, row := range s.rows {
			if Kind(row.Kind) != Snapshot {
				continue
			}
			one := SnapshotTime{Collection: row.Slug}
			if one.Next, err = s.nextSnapshot(row, now); err != nil {
				return err
			}
			if last == nil || last.FinishedAt != nil {
				one.Plan = s.snapshotKey(row)
			}
			all = append(all, one)
		}
		return nil
	})
	return all, err
}

// StillNext returns what a transaction that schedules a snapshot asks first: whether Next is
// still the same. Between SnapshotTimes and this, somebody may have stopped the collection or
// changed its settings. A collection that is gone has no next one.
func (c *Collections) StillNext(t SnapshotTime, now time.Time) func(context.Context, *gen.Queries) error {
	return func(ctx context.Context, q *gen.Queries) error {
		next := time.Time{}
		s, row, err := c.one(ctx, q, t.Collection)
		if err == nil {
			next, err = s.nextSnapshot(row, now)
		}
		if err != nil && !notFound(err) {
			return err
		}
		if !next.Equal(t.Next) {
			return fault.New(fault.Conflict, "The collection %s has changed in the meantime.", t.Collection)
		}
		return nil
	}
}

// SnapshotScheduled tells everybody that Collection.NextSnapshot may have changed.
func (c *Collections) SnapshotScheduled(id string) { c.publish(id) }

// SnapshotEnded is for the transaction in which a job ends that was to take a snapshot, or in
// which it leaves the queue. scheduled is the time for which it was scheduled, if it has not come
// yet, or else nil.
//
// If the turn of the collection has passed without a snapshot, the next one is counted from now
// on. So a job that was cancelled or has failed does not begin again at once, and the schedule
// goes on all the same.
func (c *Collections) SnapshotEnded(ctx context.Context, q *gen.Queries, id string, scheduled *time.Time) error {
	s, row, err := c.one(ctx, q, id)
	if notFound(err) {
		return nil
	}
	if err != nil || !takesSnapshots(row) {
		return err // that is why the job has left the queue, and not because the user wanted it
	}
	now := time.Now()
	if scheduled == nil {
		due, known, err := s.snapshotDue(row, now)
		if err != nil || known && due.After(now) {
			return err // it was an additional one, or there is a snapshot
		}
		scheduled = &now
	}
	return s.tx.SkipSnapshot(row.ID, *scheduled)
}

// SkippedSnapshot returns the last turn of a collection if that has passed without a snapshot, or
// if somebody has taken its job out of the queue. Then it can be still to come. It is zero if
// there was a complete snapshot since.
func (c *Collections) SkippedSnapshot(ctx context.Context, id string) (at time.Time, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		at = time.Time{}
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		at, err = s.tx.SkippedSnapshot(row.ID)
		return err
	})
	return at, err
}

// snapshots is what the schedules of all collections depend on, in one transaction.
type snapshots struct {
	turns map[int64]time.Time
	begun bool
}

// snapshotting reads it once.
func (s *state) snapshotting(now time.Time) (_ *snapshots, err error) {
	if s.snapshots != nil {
		return s.snapshots, nil
	}
	all := &snapshots{}
	if all.turns, err = s.tx.SnapshotTurns(now); err != nil {
		return nil, err
	}
	if all.begun, err = s.begun(); err != nil {
		return nil, err
	}
	s.snapshots = all
	return all, nil
}

// begun says whether jobs may start by themselves: the setup has ended, and the library has a
// tape. A catalog that was recovered from tapes has some before the setup ends.
func (s *state) begun() (bool, error) {
	done, err := setup.DoneIn(s.ctx, s.q)
	return done && slices.ContainsFunc(s.volumes, written), err
}

// takesSnapshots says whether a collection can have a schedule. Without files there is nothing to
// take.
func takesSnapshots(row catalog.Collection) bool {
	return Kind(row.Kind) == Snapshot && State(row.State) == Active && row.Statistics.Files > 0
}

// snapshotDue returns when the next snapshot is due, which can be in the past. known is false if
// the collection has had no turn yet.
func (s *state) snapshotDue(row catalog.Collection, now time.Time) (due time.Time, known bool, err error) {
	all, err := s.snapshotting(now)
	if err != nil {
		return due, false, err
	}
	last, known := all.turns[row.ID]
	if !known {
		return due, false, nil
	}
	every, err := snapshotEvery(row)
	return every.After(last.In(now.Location())), true, err
}

func snapshotEvery(row catalog.Collection) (schedule.Monthly, error) {
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return schedule.Monthly{}, err
	}
	return schedule.Monthly{Every: settings.Snapshot.EveryMonths, At: snapshotTime}, nil
}

// nextSnapshot returns when the next snapshot of a collection begins by itself. It is zero
//
//   - if the collection is stopped, kept for later, or has no files,
//   - before the user has begun with the first tape, and before its own first snapshot,
//   - while a job writes the collection or is going to at once.
//
// One that is late comes in the next night, so that a change of the settings in the afternoon
// does not ask for a tape in the afternoon.
func (s *state) nextSnapshot(row catalog.Collection, now time.Time) (time.Time, error) {
	if !takesSnapshots(row) {
		return time.Time{}, nil
	}
	all, err := s.snapshotting(now)
	if err != nil {
		return time.Time{}, err
	}
	last, known := all.turns[row.ID]
	if !known || !all.begun {
		return time.Time{}, nil
	}
	jobs, err := job.OfCollection(s.ctx, s.q, row.Slug)
	if err != nil {
		return time.Time{}, err
	}
	for _, j := range jobs {
		switch {
		case j.Kind != SnapshotJob:
		case j.Scheduled == nil:
			return time.Time{}, nil
		case !j.Scheduled.After(now):
			return *j.Scheduled, nil // it joins the queue at this moment
		}
	}
	every, err := snapshotEvery(row)
	return every.Next(last, now), err
}

// snapshotKey is SnapshotTime.Plan.
func (s *state) snapshotKey(row catalog.Collection) string {
	var key strings.Builder
	fmt.Fprint(&key, row.Version, row.Name, row.Statistics)
	for _, v := range s.volumes {
		if v.Collection == row.Slug && v.State != library.VolumePlanned {
			fmt.Fprint(&key, " ", v.Number, v.State, v.Leaving, v.Usage, v.Copies[0].Tape, v.Copies[0].State)
		}
	}
	return key.String()
}
