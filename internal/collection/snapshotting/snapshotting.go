// Package snapshotting keeps the job for the next snapshot of each collection in the queue. The
// job is scheduled for the day, so everybody sees it months before, and can run it early or take
// it out.
//
// When the next snapshot is, collection.SnapshotTimes decides from the catalog alone: from the
// last snapshot, or from the last turn that has passed without one. So this package remembers
// nothing that matters. It compares what is in the queue with what should be there, as often as
// somebody asks, and changes the difference. Whether the job is added, gets another time or
// leaves, is decided once more in the transaction that does it. So there is always one job for a
// collection, also after a restart or when several things change at once.
//
// A job whose time has come belongs to the engine: it joins the queue, at the start of the server
// if that was switched off at the time, and nothing here touches it any more. The next one
// follows when it has ended, whatever came of it.
package snapshotting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Schedule puts the next snapshots into the queue. Only one goroutine may use it.
type Schedule struct {
	Log         *slog.Logger
	Collections *collection.Collections
	Drives      archiving.Drives

	// known is on what the description of each job depends, by its number, as it was when the job
	// was described last.
	known map[int64]string
	// refused is why each collection got no job the last time, so that the log says it once.
	refused map[string]string
}

// Keep looks at all collections once. Call it when something has changed that Collection or a job
// says. What it changes publishes such events again, and then nothing is left to change.
func (s *Schedule) Keep(ctx context.Context, jobs *job.Engine) error {
	now := time.Now()
	times, err := s.Collections.SnapshotTimes(ctx, now)
	if err != nil {
		return err
	}
	// There are a few for each collection, so a page has them all.
	page, err := jobs.List(ctx, []job.State{job.Queued, job.Scheduled}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return err
	}
	var all []job.Job
	for _, j := range page.Items {
		if j.Kind == archiving.SnapshotName && j.StartedAt == nil {
			all = append(all, j)
		}
	}
	drives := drivesKey(s.Drives.List())
	known := map[int64]string{}
	for _, t := range times {
		i := slices.IndexFunc(all, func(j job.Job) bool { return j.Collection == t.Collection })
		var one *job.Job
		if i >= 0 {
			one = &all[i]
		}
		if err := s.keep(ctx, jobs, t, one, now); err != nil {
			return err
		}
		if one == nil {
			continue
		}
		key := t.Plan + drives
		if t.Plan == "" {
			key = s.known[one.ID] // a scan runs, and has its own event at the end
		}
		if key != s.known[one.ID] || one.State == job.Queued && len(one.Tapes) == 0 {
			// The second case is a job that has just joined the queue: now it gets its tape number.
			if _, err := jobs.Follow(ctx, one.ID); unexpected(err) {
				return err
			}
		}
		known[one.ID] = key
	}
	for _, j := range all {
		if j.State == job.Scheduled && !slices.ContainsFunc(times, func(t collection.SnapshotTime) bool { return t.Collection == j.Collection }) {
			// The collection was deleted, or has another kind now.
			if err := jobs.Reschedule(ctx, j.ID, nil, s.Collections.StillNext(collection.SnapshotTime{Collection: j.Collection}, now)); unexpected(err) {
				return err
			}
		}
	}
	s.known = known
	return nil
}

// keep compares the job of a collection, or nil, with the time of its next snapshot.
func (s *Schedule) keep(ctx context.Context, jobs *job.Engine, t collection.SnapshotTime, one *job.Job, now time.Time) error {
	still := s.Collections.StillNext(t, now)
	var err error
	switch {
	case one != nil && (one.State != job.Scheduled || t.Next.Equal(*one.ScheduledAt)):
		return nil
	case one != nil && t.Next.IsZero():
		err = jobs.Reschedule(ctx, one.ID, nil, still)
	case one != nil:
		err = jobs.Reschedule(ctx, one.ID, &t.Next, still)
	case t.Next.IsZero():
		return nil
	default:
		spec := archiving.SnapshotSpec(t.Collection)
		spec.Automatic, spec.ScheduledAt, spec.Still = true, &t.Next, still
		_, err = jobs.Queue(ctx, spec)
	}
	if unexpected(err) {
		return err
	}
	why := ""
	if err != nil {
		// Something has changed since the question, and there is an event for that, too. Or no drive
		// can write a tape now.
		why = err.Error()
	}
	if why != s.refused[t.Collection] {
		if s.refused == nil {
			s.refused = map[string]string{}
		}
		s.refused[t.Collection] = why
		if why != "" {
			s.Log.InfoContext(ctx, "the next snapshot cannot be scheduled now", "collection", t.Collection, "why", why)
		}
	}
	if err == nil {
		s.Log.InfoContext(ctx, "scheduled the next snapshot", "collection", t.Collection, "at", t.Next)
		s.Collections.SnapshotScheduled(t.Collection)
	}
	return nil
}

// unexpected says whether an error is more than a refusal.
func unexpected(err error) bool {
	f, ok := errors.AsType[*fault.Error](err)
	return err != nil && (!ok || f.Cause != nil)
}

// drivesKey stands for what the drives can write.
func drivesKey(all []drives.Drive) string {
	var key strings.Builder
	for _, d := range all {
		fmt.Fprint(&key, " ", d.Serial, d.Generation, d.Role, d.State == drives.StateGone)
	}
	return key.String()
}
