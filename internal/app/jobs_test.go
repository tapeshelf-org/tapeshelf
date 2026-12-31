package app

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

// Every row of "Jobs and queue" in docs/api.md has a method here that does what
// the button says. The package job tests the rules behind them.
func TestJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := access.With(t.Context(), accesstest.Owner)
		log := slog.New(slog.DiscardHandler)
		st := storetest.New(t)
		shelf, err := fake.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		drives := &jobtest.Drives{}
		drives.Set(drive)
		engine := job.New(job.Config{Log: log, Store: st, Bus: events.New(), Drives: drives, Explain: Explain})
		engine.Register("test", &jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			if drive.Info().Serial != run.Drive().Info().Serial {
				t.Error("the job runs on another drive")
			}
			for range 10 {
				if run.PauseRequested() {
					return job.Pause(), nil
				}
				select {
				case <-time.After(time.Minute):
				case <-ctx.Done():
					return job.Outcome{}, ctx.Err()
				}
			}
			return job.End(), nil
		}})
		engine.Register("tape", &jobtest.Kind{OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
			return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T010"}), nil
		}})
		engine.Register("broken", &jobtest.Kind{OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
			return job.Outcome{}, tape.ErrWrongTape
		}})
		if err := engine.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer engine.Stop()
		a := New(log, st, nil, engine, Versions{})
		a.UseSetup(setuptest.Done(t, st, events.New()))

		add := func(spec job.Spec) int64 {
			t.Helper()
			j, err := a.QueueJob(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			jobtest.Settle()
			return j.ID
		}
		// want checks the job that a method returned, and the job a moment later.
		want := func(step string, j *job.Job, err error, state job.State, later job.State) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", step, err)
			}
			if j.State != state {
				t.Errorf("%s: the answer says %s, want %s", step, j.State, state)
			}
			time.Sleep(61 * time.Second)
			jobtest.Settle()
			if j, err = a.Job(ctx, j.ID); err != nil || j.State != later {
				t.Errorf("%s: a minute later the job is %v, %v, want %s", step, j, err, later)
			}
		}

		running := add(job.Spec{Kind: "test"})
		j, err := a.PauseJob(ctx, running)
		want("pause", j, err, job.Pausing, job.Paused)
		if j.AddedBy != accesstest.Owner.Name {
			t.Errorf("the job was added by %q", j.AddedBy)
		}
		if _, err := a.QueueJob(t.Context(), job.Spec{Kind: "test", AddedBy: "somebody"}); err == nil {
			t.Error("a request without a caller added a job")
		}
		// The endpoint of the drive test needs admin, so this way needs it too.
		for _, scope := range []access.Scope{access.Read, access.Queue, access.Manage} {
			caller := access.With(t.Context(), access.Caller{Name: "nas-cron", Via: access.ViaToken, Scope: scope, Token: "1"})
			if _, err := a.QueueJob(caller, selftest.Spec(simulator.Serial)); Explain(err).Code != fault.ForbiddenScope {
				t.Errorf("QueueJob of a drive test with the scope %s = %v, want forbidden_scope", scope, err)
			}
		}

		// While it is paused, the queue stands still.
		first, second := add(job.Spec{Kind: "tape"}), add(job.Spec{Kind: "test"})
		at := time.Now().Add(time.Hour)
		scheduled := add(job.Spec{Kind: "test", ScheduledAt: &at})
		if j, err = a.MoveJob(ctx, second, job.Up); err != nil || j.Position != 1 {
			t.Errorf("move: the job is at %v, %v, want 1", j, err)
		}
		if j, err = a.MoveJob(ctx, first, job.ToFront); err != nil || j.Position != 1 {
			t.Errorf("move: the job is at %v, %v, want 1", j, err)
		}
		if j, err = a.RunJobNow(ctx, scheduled); err != nil || j.State != job.Queued || j.Position != 1 {
			t.Errorf("run now: the job is %v, %v, want queued at 1", j, err)
		}
		if err := a.RemoveJob(ctx, scheduled); err != nil {
			t.Errorf("remove: %v", err)
		}
		underWay := func(step string, want int64) {
			t.Helper()
			if n, err := a.JobsUnderWay(ctx); err != nil || n != want {
				t.Errorf("%s: %d jobs are under way, %v, want %d", step, n, err, want)
			}
		}
		underWay("one is paused and two are queued", 1)
		page, err := a.Jobs(ctx, []job.State{job.Queued, job.Paused}, paging.Request{Limit: 2})
		if err != nil || len(page.Items) != 2 || page.Items[0].ID != running || page.Items[1].ID != first || page.Next == "" {
			t.Errorf("list: %+v, %v", page, err)
		}

		j, err = a.ResumeJob(ctx, running)
		resumed := job.Queued
		if err == nil && j.State == job.Running {
			resumed = job.Running // the drive is free for it, so it may have started before the answer was read
		}
		want("resume", j, err, resumed, job.Running)
		j, err = a.CancelJob(ctx, running)
		want("cancel", j, err, j.State, job.Cancelled) // the step may have ended already
		if j, err = a.SnoozeJob(ctx, first, time.Hour, nil); err != nil || j.Wait.SnoozedUntil == nil {
			t.Errorf("snooze: %v, %v", j, err)
		}
		j, err = a.SkipJob(ctx, first, nil)
		want("skip", j, err, job.Waiting, job.Waiting)
		if j, err = a.Job(ctx, second); err != nil || j.State != job.Running {
			t.Errorf("after skip, the next job is %v, %v", j, err)
		}
		underWay("one was skipped and waits for its tape, and one runs", 2)
		if _, err := a.CancelJob(ctx, second); err != nil {
			t.Fatal(err)
		}

		// Nobody asked for an automatic job, whoever the caller is.
		j, err = a.QueueJob(ctx, job.Spec{Kind: "test", Automatic: true, ScheduledAt: &at})
		if err != nil || j.AddedBy != "" || !j.Automatic {
			t.Errorf("the automatic job is %+v, %v", j, err)
		}

		// The errors of tape have their message in this package.
		broken := add(job.Spec{Kind: "broken"})
		lines, err := a.JobLog(ctx, broken)
		if err != nil || len(lines) == 0 || !strings.Contains(lines[len(lines)-1].Text, "Another tape than the expected one is in the drive.") {
			t.Errorf("log: %v, %v", lines, err)
		}
	})
}
