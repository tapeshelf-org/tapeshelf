package job_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// What a step asks for goes with its reason: nobody has to insert a tape for a job that is over,
// paused or at work again.
func TestAStepStopsAsking(t *testing.T) {
	type step = func(context.Context, *job.Run) (job.Outcome, error)
	const ask, works = "Insert a blank LTO-5 tape.", "Writing item 2 of 5"
	wait := func(_ context.Context, run *job.Run) (job.Outcome, error) {
		run.Detail(ask)
		return job.WaitFor(job.Wait{Reason: job.ReasonTape}), nil
	}
	// With its tape, the step does something else.
	then := func(next step) step {
		return func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			if status, err := run.Drive().Status(ctx); err != nil || status.Tape == nil {
				return wait(ctx, run)
			}
			return next(ctx, run)
		}
	}
	work := func(left string) step {
		return func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			run.Detail(works)
			<-ctx.Done()
			if left != "" {
				run.Detail(left)
			}
			return job.Outcome{}, ctx.Err()
		}
	}
	silent := func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
		<-ctx.Done()
		return job.Outcome{}, ctx.Err()
	}
	stop := func(context.Context, *job.Run) (job.Outcome, error) { return job.Stop("Insert another tape.", 0), nil }

	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		for name, tt := range map[string]struct {
			step step
			// What the step says before act.
			state job.State
			says  string
			act   string
			// And what it says after it.
			end  job.State
			want string
		}{
			"cancelled while it waits":         {wait, job.Waiting, ask, "cancel", job.Cancelled, ""},
			"paused while it waits":            {wait, job.Waiting, ask, "pause", job.Paused, ""},
			"cancelled after it has stopped":   {stop, job.Stopped, "Insert another tape.", "cancel", job.Cancelled, ""},
			"cancelled while it works":         {work(""), job.Running, works, "cancel", job.Cancelled, ""},
			"cancelled, and something is left": {work("T001 keeps 2 files."), job.Running, works, "cancel", job.Cancelled, "T001 keeps 2 files."},
			"cancelled before it asks": {func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				<-ctx.Done()
				return wait(ctx, run)
			}, job.Running, "", "cancel", job.Cancelled, ""},
			"paused before it asks": {func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				for !run.PauseRequested() {
					time.Sleep(time.Second)
				}
				return wait(ctx, run)
			}, job.Running, "", "pause", job.Paused, ""},
			"failed with its tape": {then(func(context.Context, *job.Run) (job.Outcome, error) {
				return job.Outcome{}, fault.New(fault.Conflict, "The tape is damaged.")
			}), job.Waiting, ask, "insert", job.Failed, "The tape is damaged."},
			"goes on with its tape":       {then(silent), job.Waiting, ask, "insert", job.Running, ""},
			"a restart without the drive": {work(""), job.Running, works, "restart", job.Waiting, ""},
		} {
			kind := &jobtest.Kind{OnStep: tt.step, OnLook: func(_ job.Record, status tape.Status) (job.Sight, error) {
				if status.Tape == nil {
					return job.NotYet, nil
				}
				return job.Right, nil
			}}
			r := start(t, storetest.New(t), one(kind), drive)
			id := r.queue("test")
			time.Sleep(30 * time.Second)
			jobtest.Settle()
			if j := r.get(id); j.State != tt.state || j.Steps[0].Detail != tt.says {
				t.Errorf("%s: at first, the job is %s and says %q", name, j.State, j.Steps[0].Detail)
			}
			switch tt.act {
			case "cancel":
				r.must(r.Cancel, id)
			case "pause":
				r.must(r.Pause, id)
			case "insert":
				insertBlank(t, shelf, drive, strings.ReplaceAll(name, " ", "-"))
			case "restart":
				old := r
				r = r.crash(one(kind)) // no drive is connected
				old.Stop()
			}
			time.Sleep(time.Minute)
			jobtest.Settle()
			if j := r.get(id); j.State != tt.end || j.Steps[0].Detail != tt.want {
				t.Errorf("%s: after that, the job is %s and says %q, want %s and %q", name, j.State, j.Steps[0].Detail, tt.end, tt.want)
			}
			r.Stop()
			if tt.act == "insert" {
				if err := drive.Eject(); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
}
