package app

import (
	"cmp"
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/recovery"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/cleaning"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
)

// These methods are the rows of "Jobs and queue" in docs/api.md. The methods of
// job.Engine explain each in detail.

// QueueJob creates a job of any kind. Buttons that belong to one resource, such
// as a collection, have methods of their own, which fill in the Spec and call
// this one.
//
// It fills in AddedBy with the caller, and checks whether the caller may create
// jobs of this kind. Only an Automatic job needs no caller.
//
// Before the end of the setup, only a few kinds are accepted; see startsDuringSetup.
func (a *App) QueueJob(ctx context.Context, spec job.Spec) (*job.Job, error) {
	if !startsDuringSetup[spec.Kind] {
		if err := a.setupEnded(ctx); err != nil {
			return nil, err
		}
	}
	return a.queueJob(ctx, spec)
}

// queueJob is QueueJob also for the job that ends the setup.
func (a *App) queueJob(ctx context.Context, spec job.Spec) (*job.Job, error) {
	spec.AddedBy = ""
	if !spec.Automatic {
		caller, err := access.From(ctx)
		if err != nil {
			return nil, err
		}
		if err := access.Check(ctx, scopeOf(spec.Kind)); err != nil {
			return nil, err
		}
		spec.AddedBy = caller.Name
	}
	spec.First = spec.First || spec.Kind == cleaning.Name // the same as with its own endpoint
	if spec.Kind == archiving.SnapshotName && !spec.Automatic && spec.ScheduledAt == nil {
		return a.snapshotNow(ctx, spec)
	}
	return a.jobs.Queue(ctx, spec)
}

// kindScopes has the kinds of jobs whose own endpoint needs a larger scope than
// queue. POST /jobs creates every kind, so it would be a way around that scope.
var kindScopes = map[string]access.Scope{
	selftest.Name: access.Admin, // POST /drives/{id}/test
	recovery.Name: access.Admin, // POST /recovery/read-tape
}

func scopeOf(kind string) access.Scope { return cmp.Or(kindScopes[kind], access.Queue) }

// Jobs lists the jobs with one of the states, or all of them if there are none:
// what runs, then the queue, then the history.
func (a *App) Jobs(ctx context.Context, states []job.State, page paging.Request) (paging.Page[job.Job], error) {
	return a.jobs.List(ctx, states, page)
}

// JobsUnderWay returns the number next to Jobs in the sidebar.
func (a *App) JobsUnderWay(ctx context.Context) (int64, error) { return a.jobs.UnderWay(ctx) }

// JobOrder returns the ids of all jobs that are not finished, in the order of Jobs.
func (a *App) JobOrder(ctx context.Context) ([]int64, error) { return a.jobs.Order(ctx) }

// Job returns one job.
func (a *App) Job(ctx context.Context, id int64) (*job.Job, error) { return a.jobs.Get(ctx, id) }

// JobLog returns what has happened in a job, the oldest line first.
func (a *App) JobLog(ctx context.Context, id int64) ([]job.LogLine, error) {
	return a.jobs.Log(ctx, id)
}

// PauseJob pauses a job after the current file.
func (a *App) PauseJob(ctx context.Context, id int64) (*job.Job, error) {
	return a.jobs.Pause(ctx, id)
}

// ResumeJob continues a job that is paused or has stopped.
func (a *App) ResumeJob(ctx context.Context, id int64) (*job.Job, error) {
	return a.jobs.Resume(ctx, id)
}

// CancelJob ends a job. One that runs may take a moment to end.
func (a *App) CancelJob(ctx context.Context, id int64) (*job.Job, error) {
	return a.jobs.Cancel(ctx, id)
}

// RemoveJob deletes a job that has never started.
func (a *App) RemoveJob(ctx context.Context, id int64) error { return a.jobs.Remove(ctx, id) }

// MoveJob changes the place of a job in the queue.
func (a *App) MoveJob(ctx context.Context, id int64, to job.Direction) (*job.Job, error) {
	return a.jobs.Move(ctx, id, to)
}

// RunJobNow starts a scheduled job before its time.
func (a *App) RunJobNow(ctx context.Context, id int64) (*job.Job, error) {
	return a.jobs.RunNow(ctx, id)
}

// SkipJob leaves a job waiting and lets the next one run. seen is Job.Wait.Since as the caller
// has seen it, or nil: if the job waits for something else by now, nothing changes, and the
// error is a fault.Conflict.
func (a *App) SkipJob(ctx context.Context, id int64, seen *time.Time) (*job.Job, error) {
	return a.jobs.SkipSeen(ctx, id, seen)
}

// SnoozeJob delays the reminder for what a job waits for. seen is as for SkipJob.
func (a *App) SnoozeJob(ctx context.Context, id int64, delay time.Duration, seen *time.Time) (*job.Job, error) {
	return a.jobs.SnoozeSeen(ctx, id, delay, seen)
}
