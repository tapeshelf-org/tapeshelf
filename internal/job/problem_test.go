package job_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// asks is a kind that asks a question until it gets an answer, and goes on with it for five
// minutes. answers has what it got, in the order.
func asks(answers *[]string) *jobtest.Kind {
	return &jobtest.Kind{OnLook: func(r job.Record, _ tape.Status) (job.Sight, error) {
		if r.Wait.Answer != "" {
			return job.Right, nil
		}
		return job.NotYet, nil
	}, OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
		if run.Wait == nil || run.Wait.Answer == "" {
			run.Detail("May I?")
			return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}).Opening(problem.New{Kind: "test", Facts: "why"}), nil
		}
		*answers = append(*answers, run.Wait.Answer)
		return job.End(), sleep(ctx, 5*time.Minute)
	}}
}

func yes(*gen.Queries, *problem.Problem, string) error { return nil }

func (r *rig) problem(id int64) *problem.Problem {
	r.t.Helper()
	p, err := problem.Get(r.t.Context(), r.store.Read(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

func wantOver(t *testing.T, err error) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || !strings.Contains(f.Message, "is over") {
		t.Errorf("the answer is %v, want that the problem is over", err)
	}
}

func TestAnAnswerCountsOnce(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var got []string
		r := start(t, storetest.New(t), one(asks(&got)), drive)
		changes := r.bus.Subscribe()
		defer changes.Close()
		id := r.queue("test")
		j := r.wantState(id, job.Waiting)
		if j.Problem == nil || j.Wait.Problem != *j.Problem || j.Steps[0].Detail != "May I?" {
			t.Fatalf("the job is %+v with %+v", j, j.Wait)
		}
		p := *j.Problem
		if stored := r.problem(p); stored.Job != id || stored.ResolvedAt != nil || stored.Kind != "test" {
			t.Errorf("the problem is %+v", stored)
		}

		// The kind can refuse it, and then nothing has changed.
		no := errors.New("no")
		if _, err := r.Answer(t.Context(), p, "go", func(_ *gen.Queries, seen *problem.Problem, serial string) error {
			if seen.ID != p || serial != "HU1" {
				t.Errorf("check gets %+v and %s", seen, serial)
			}
			return no
		}); !errors.Is(err, no) {
			t.Errorf("a refused answer returns %v", err)
		}
		if r.wantState(id, job.Waiting); r.problem(p).ResolvedAt != nil {
			t.Error("a refused answer has closed the problem")
		}

		if _, err := r.Snooze(t.Context(), id, time.Hour); err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 5)
		var all sync.WaitGroup
		for i := range errs {
			all.Go(func() { _, errs[i] = r.Answer(t.Context(), p, fmt.Sprint("go ", i), yes) })
		}
		all.Wait()
		winner := ""
		for i, err := range errs {
			if err == nil {
				winner += fmt.Sprint("go ", i)
				continue
			}
			wantOver(t, err)
		}
		time.Sleep(6 * time.Second) // a job that has just begun to wait rests
		j = r.wantState(id, job.Running)
		if len(got) != 1 || got[0] != winner || j.Problem != nil || j.Steps[0].Detail != "" {
			t.Errorf("the kind got %q and %q was accepted; the job is %+v", got, winner, j)
		}
		if stored := r.problem(p); stored.ResolvedAt == nil || stored.Action != winner {
			t.Errorf("the problem is %+v", stored)
		}
		_, err := r.Answer(t.Context(), p, "go", yes)
		wantOver(t, err)
		time.Sleep(10 * time.Minute)
		r.wantState(id, job.Done)
		if len(got) != 1 {
			t.Errorf("the kind got %q", got)
		}
		seen := map[events.Event]int{}
		for len(changes.C) > 0 {
			seen[(<-changes.C).Event]++
		}
		if seen[events.ProblemOpened{Problem: p}] != 1 || seen[events.ProblemResolved{Problem: p}] != 1 {
			t.Errorf("the events are %v", seen)
		}
	})
}

// A question is open exactly as long as its job waits for the answer.
func TestAQuestionEndsWithTheWait(t *testing.T) {
	for name, tt := range map[string]struct {
		do   func(r *rig, id int64) error
		then job.State
	}{
		"pause":  {func(r *rig, id int64) error { _, err := r.Pause(r.t.Context(), id); return err }, job.Paused},
		"cancel": {func(r *rig, id int64) error { _, err := r.Cancel(r.t.Context(), id); return err }, job.Cancelled},
		"skip":   {func(r *rig, id int64) error { _, err := r.Skip(r.t.Context(), id); return err }, job.Waiting},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				var got []string
				r := start(t, storetest.New(t), one(asks(&got)), drive)
				id := r.queue("test")
				p := *r.wantState(id, job.Waiting).Problem
				if err := tt.do(r, id); err != nil {
					t.Fatal(err)
				}
				// Not later, when the engine has looked: in the same transaction.
				if r.problem(p).ResolvedAt == nil {
					t.Error("the problem is still open")
				}
				_, err := r.Answer(t.Context(), p, "go", yes)
				wantOver(t, err)
				j := r.wantState(id, tt.then)
				if j.Problem != nil || len(got) > 0 || j.Steps[0].Detail == "May I?" {
					t.Errorf("the job is %+v, and the kind got %q", j, got)
				}
				if name == "skip" && (j.Wait.Reason != job.ReasonBlankTape || j.Wait.Problem != 0 || j.HoldsDrive) {
					t.Errorf("the skipped job waits for %+v", j.Wait)
				}
				if name != "pause" {
					return
				}
				r.must(r.Resume, id) // asks again
				if again := r.wantState(id, job.Waiting).Problem; again == nil || *again == p {
					t.Errorf("after the pause, the job has the problem %v", again)
				}
			})
		})
	}
}

// Skip takes back an answer that the job has not seen yet.
func TestSkipAfterTheAnswer(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var got []string
		r := start(t, storetest.New(t), one(asks(&got)), drive)
		id := r.queue("test")
		p := *r.wantState(id, job.Waiting).Problem
		if _, err := r.Answer(t.Context(), p, "go", yes); err != nil {
			t.Fatal(err)
		}
		_, skipped := r.Skip(t.Context(), id)
		time.Sleep(time.Minute)
		jobtest.Settle()
		switch {
		case skipped == nil && len(got) > 0:
			t.Error("the skipped job has got the answer")
		case skipped != nil && len(got) != 1:
			t.Errorf("skipping is refused with %v, but the job got %q", skipped, got)
		}
	})
}

// An answer is for the call after it. A process that dies in this call, or before it, has to
// ask again.
func TestAnAnswerDoesNotSurviveARestart(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var got []string
		st := storetest.New(t)
		r := start(t, st, one(asks(&got)), drive)
		id := r.queue("test")
		p := *r.wantState(id, job.Waiting).Problem
		if _, err := r.Answer(t.Context(), p, "go", yes); err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second)
		r.wantState(id, job.Running)
		r.Stop()
		r = start(t, st, one(asks(&got)), drive)
		again := r.wantState(id, job.Waiting).Problem
		if again == nil || *again == p || len(got) != 1 {
			t.Errorf("after the restart, the job has the problem %v, and the kind got %q", again, got)
		}
	})
}

// If LTFS dies at the same place again and again, the job does not try for ever.
func TestTheDriveIsGoneAgainAndAgain(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		calls, progress := 0, false
		kind := &jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			calls++
			if progress && calls < 8 {
				run.Progress(job.Amount{Bytes: int64(calls)}, job.Amount{Bytes: 100})
			}
			return job.Outcome{}, tape.ErrDriveGone
		}}
		r := start(t, storetest.New(t), one(kind), drive)
		id := r.queue("test")
		time.Sleep(time.Hour)
		j := r.wantState(id, job.Stopped)
		if calls != 3 || !strings.Contains(j.Steps[0].Detail, "The drive was gone 3 times at the same place of the job") || j.HoldsDrive {
			t.Errorf("after %d calls, the job is %+v", calls, j)
		}
		calls, progress = 0, true
		r.must(r.Resume, id)
		time.Sleep(time.Hour)
		if r.wantState(id, job.Stopped); calls != 9 {
			t.Errorf("the job was called %d times, want 7 with progress and 2 without", calls)
		}
	})
}

func TestAJobThatGoesFirst(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			return job.End(), sleep(ctx, time.Hour)
		}}), drive)
		running := r.queue("test")
		r.wantState(running, job.Running)
		second := r.queue("test")
		j, err := r.Queue(t.Context(), job.Spec{Kind: "test", First: true})
		if err != nil {
			t.Fatal(err)
		}
		if j.Position != 1 || r.get(second).Position != 2 {
			t.Errorf("the positions are %d and %d", j.Position, r.get(second).Position)
		}
	})
}
