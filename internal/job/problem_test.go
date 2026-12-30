package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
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
			return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}).Opening(problem.New{Kind: problem.Erase, Facts: "why"}), nil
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
		if stored := r.problem(p); stored.Job != id || stored.ResolvedAt != nil || stored.Kind != problem.Erase {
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
	t.Parallel()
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
		var facts problem.GoneFacts
		if p := r.problem(*j.Problem); p.Kind != problem.DriveGone || p.Drive != "HU1" || p.Facts(&facts) != nil || facts.Times != 3 || p.Message != j.Steps[0].Detail {
			t.Errorf("the problem is %+v with %+v", p, facts)
		}
		calls, progress = 0, true
		r.must(r.Resume, id)
		time.Sleep(time.Hour)
		if r.wantState(id, job.Stopped); calls != 9 {
			t.Errorf("the job was called %d times, want 7 with progress and 2 without", calls)
		}
	})
}

// Somebody uses the drive with another program for an hour. That is no outage, so the job waits as
// long as it takes and then goes on.
func TestAnotherProgramUsesTheDrive(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		begun := time.Now()
		resumed := false
		var r *rig
		var id int64
		kind := &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			if time.Since(begun) < time.Hour {
				return job.Outcome{}, fmt.Errorf("mkltfs failed: %w", tape.ErrInUse)
			}
			resumed = true
			return job.End(), nil
		}}
		r = start(t, storetest.New(t), one(kind), drive)
		id = r.queue("test")
		time.Sleep(30 * time.Minute)
		j := r.wantState(id, job.Waiting)
		if says := j.Steps[0].Detail; j.Problem != nil || !strings.Contains(says, "Another program uses the drive") || strings.Contains(says, "gone") {
			t.Errorf("the job is %+v", j)
		}
		time.Sleep(time.Hour)
		if r.wantState(id, job.Done); !resumed {
			t.Error("the job did not go on")
		}
	})
}

// The message says whether the drive was gone or only LTFS has ended, also if it was both.
func TestLTFSEndsAgainAndAgain(t *testing.T) {
	gone, ended := tape.ErrDriveGone, fmt.Errorf("mkltfs failed: %w", tape.ErrProgramEnded)
	for _, tt := range []struct {
		name  string
		errs  []error
		ended int
		says  []string
		not   string
	}{
		{"LTFS", []error{ended, ended, ended}, 3, []string{"LTFS, the program that works with the tape, ended 3 times at the same place", "Look at the memory of the computer with the drive"}, "cable"},
		{"both", []error{gone, ended, ended}, 2, []string{"interrupted 3 times", "The drive was gone once. Look at the cable", "ended 2 times", "Look at the memory"}, "came back each time"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				calls := 0
				kind := &jobtest.Kind{OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
					calls++
					return job.Outcome{}, tt.errs[(calls-1)%3]
				}}
				r := start(t, storetest.New(t), one(kind), drive)
				id := r.queue("test")
				time.Sleep(time.Hour)
				j := r.wantState(id, job.Stopped)
				p := r.problem(*j.Problem)
				var facts problem.GoneFacts
				if err := p.Facts(&facts); err != nil || calls != 3 || p.Kind != problem.DriveGone || facts != (problem.GoneFacts{Times: 3, Ended: tt.ended}) || p.Message != j.Steps[0].Detail {
					t.Errorf("after %d calls, the problem is %+v with %+v", calls, p, facts)
				}
				for _, says := range tt.says {
					if !strings.Contains(p.Message, says) {
						t.Errorf("%q does not say %q", p.Message, says)
					}
				}
				if strings.Contains(p.Message, tt.not) {
					t.Errorf("%q says %q", p.Message, tt.not)
				}
			})
		})
	}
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

// share is a kind that can do its work only while the share is there, and tries again until
// then. The work takes an hour.
type share struct {
	mu    sync.Mutex
	there bool
	solve bool // it says in the middle of its work that the share is there
	tries []time.Time
	got   []string // the answers
}

func (s *share) set(there bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.there = there
}

func (s *share) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tries)
}

func (s *share) kind() *jobtest.Kind {
	return &jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
		s.mu.Lock()
		s.tries = append(s.tries, time.Now())
		there := s.there
		if run.Wait != nil && run.Wait.Answer != "" {
			s.got = append(s.got, run.Wait.Answer)
		}
		s.mu.Unlock()
		if err := sleep(ctx, time.Minute); err != nil { // as long as a mount that hangs
			return job.Outcome{}, err
		}
		if !there {
			return job.TryAgain(job.Retry{Every: 15 * time.Minute, For: 6 * time.Hour, Waiting: "It is gone.", GivenUp: "It stays away."}).
				Opening(problem.New{Kind: problem.Source, Facts: problem.SourceFacts{Items: int64(s.count())}}), nil
		}
		if s.solve {
			if err := run.Solved(); err != nil {
				return job.Outcome{}, err
			}
		}
		return job.End(), sleep(ctx, time.Hour)
	}}
}

// tries waits until a job that waits tries again.
func (r *rig) tries(id int64) *job.Job {
	r.t.Helper()
	for range 20 * 6 {
		if j := r.get(id); j.State == job.Running {
			return j
		}
		if err := sleep(r.t.Context(), 10*time.Second); err != nil {
			r.t.Fatal(err)
		}
		jobtest.Settle()
	}
	r.t.Fatal("the job does not try again")
	return nil
}

// seen counts the events about problems.
func seen(sub *events.Subscription) (opened, resolved int) {
	for len(sub.C) > 0 {
		switch (<-sub.C).Event.(type) {
		case events.ProblemOpened:
			opened++
		case events.ProblemResolved:
			resolved++
		}
	}
	return opened, resolved
}

// The share comes back after an hour, and the server is restarted again and again meanwhile,
// also while the job is trying. There is one problem, and it goes away by itself.
func TestTryAgainUntilItWorks(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		s := &share{}
		st := storetest.New(t)
		r := start(t, st, one(s.kind()), drive)
		id := r.queue("test")
		time.Sleep(2 * time.Minute)
		j := r.wantState(id, job.Waiting)
		if j.Wait.Reason != job.ReasonSource || j.Wait.RetryAt == nil || j.Problem == nil || j.Steps[0].Detail != "It is gone." {
			t.Fatalf("the job is %+v with %+v", j, j.Wait)
		}
		p := *j.Problem
		if one := r.problem(p); one.Message != "It is gone." || one.Kind != problem.Source {
			t.Errorf("the problem is %+v", one)
		}
		for n := range 4 {
			if n%2 == 0 {
				if j := r.tries(id); j.Problem == nil {
					t.Errorf("before restart %d, the job has no problem", n)
				}
			}
			began := time.Now()
			r.Stop()
			if took := time.Since(began); took > time.Second {
				t.Errorf("the server needs %s to stop", took)
			}
			r = start(t, st, one(s.kind()), drive)
			time.Sleep(2 * time.Minute)
			j = r.wantState(id, job.Waiting)
			if j.Problem == nil || *j.Problem != p {
				t.Fatalf("after restart %d, the job has the problem %v, want %d", n, j.Problem, p)
			}
		}
		changes := r.bus.Subscribe()
		defer changes.Close()
		for range 3 {
			time.Sleep(16 * time.Minute)
		}
		if opened, resolved := seen(changes); opened+resolved > 0 || *r.wantState(id, job.Waiting).Problem != p {
			t.Errorf("three more tries have opened %d problems and resolved %d", opened, resolved)
		}
		var facts problem.SourceFacts
		if err := r.problem(p).Facts(&facts); err != nil || facts.Items != int64(s.count()) {
			t.Errorf("the facts are %+v after %d tries, %v", facts, s.count(), err)
		}
		s.set(true)
		time.Sleep(90 * time.Minute)
		jobtest.Settle()
		r.wantState(id, job.Done)
		if one := r.problem(p); one.ResolvedAt == nil || one.Action != "" {
			t.Errorf("the problem is %+v", one)
		}
		if opened, resolved := seen(changes); opened != 0 || resolved != 1 {
			t.Errorf("in the end, %d problems were opened and %d resolved", opened, resolved)
		}
	})
}

// After six hours the job stops and leaves its drive, but the problem stays. The answer begins
// anew.
func TestTryAgainGivesUp(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		s := &share{}
		r := start(t, storetest.New(t), one(s.kind()), drive)
		id := r.queue("test")
		time.Sleep(2 * time.Minute)
		p := *r.wantState(id, job.Waiting).Problem
		time.Sleep(6*time.Hour - 10*time.Minute)
		jobtest.Settle()
		if j := r.get(id); j.State != job.Waiting && j.State != job.Running {
			t.Errorf("after less than six hours, the job is %s", j.State)
		}
		time.Sleep(30 * time.Minute)
		j := r.wantState(id, job.Stopped)
		if j.Problem == nil || *j.Problem != p || j.HoldsDrive || j.Steps[0].Detail != "It stays away." || j.Wait != nil {
			t.Errorf("the job is %+v with the problem %v", j, j.Problem)
		}
		if one := r.problem(p); one.ResolvedAt != nil || one.Message != "It stays away." {
			t.Errorf("the problem is %+v", one)
		}
		tries := s.count()
		if tries < 22 || tries > 25 {
			t.Errorf("it has tried %d times", tries)
		}
		time.Sleep(time.Hour)
		if s.count() != tries {
			t.Error("the stopped job tries again")
		}

		if _, err := r.Answer(t.Context(), p, problem.Retry, yes); err != nil {
			t.Fatal(err)
		}
		if one := r.problem(p); one.ResolvedAt == nil || one.Action != problem.Retry {
			t.Errorf("the answered problem is %+v", one)
		}
		time.Sleep(10 * time.Minute)
		j = r.wantState(id, job.Waiting)
		if j.Problem == nil || *j.Problem == p || s.count() != tries+1 || len(s.got) != 1 || s.got[0] != problem.Retry {
			t.Errorf("after the answer, the job has the problem %v, %d tries and the answers %q", j.Problem, s.count(), s.got)
		}
		time.Sleep(5 * time.Hour)
		r.wantState(id, job.Waiting) // six hours from then
	})
}

// "Try now" does not wait for the next quarter of an hour. Nobody can answer while the job
// tries, and not twice.
func TestAnswerAJobThatTriesAgain(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		s := &share{solve: true}
		r := start(t, storetest.New(t), one(s.kind()), drive)
		id := r.queue("test")
		time.Sleep(2 * time.Minute)
		p := *r.wantState(id, job.Waiting).Problem
		r.tries(id)
		if _, err := r.Answer(t.Context(), p, problem.FinishWithout, yes); err == nil || !strings.Contains(err.Error(), "tries again at this moment") {
			t.Errorf("an answer during a try returns %v", err)
		}
		time.Sleep(2 * time.Minute)
		r.wantState(id, job.Waiting)
		s.set(true)
		if _, err := r.Answer(t.Context(), p, problem.Retry, yes); err != nil {
			t.Fatal(err)
		}
		_, err := r.Answer(t.Context(), p, problem.FinishWithout, yes)
		wantOver(t, err)
		time.Sleep(10 * time.Second)
		if j := r.wantState(id, job.Running); j.Problem != nil || len(s.got) != 1 || s.got[0] != problem.Retry {
			t.Errorf("the job has the problem %v, and the kind got %q", j.Problem, s.got)
		}
		time.Sleep(2 * time.Hour)
		r.wantState(id, job.Done)
	})
}

// The share is back, and the job works for an hour. That the share was gone is over at once,
// and not when the step ends.
func TestSolvedInTheMiddle(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		s := &share{solve: true}
		r := start(t, storetest.New(t), one(s.kind()), drive)
		id := r.queue("test")
		time.Sleep(2 * time.Minute)
		p := *r.wantState(id, job.Waiting).Problem
		s.set(true)
		time.Sleep(20 * time.Minute)
		if j := r.wantState(id, job.Running); j.Problem != nil || r.problem(p).ResolvedAt == nil {
			t.Errorf("the job has the problem %v", j.Problem)
		}
	})
}

// A job that was skipped lets the others work, and needs a drive only for a moment when it
// tries again.
func TestSkippedWhileItTriesAgain(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		s := &share{}
		r := start(t, storetest.New(t), map[string]job.Kind{"test": s.kind(), "other": &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			return job.End(), sleep(ctx, 10*time.Minute)
		}}}, drive)
		id := r.queue("test")
		time.Sleep(2 * time.Minute)
		p := *r.wantState(id, job.Waiting).Problem
		var others []int64
		for range 6 {
			others = append(others, r.queue("other"))
		}
		r.must(r.Skip, id)
		if one := r.problem(p); one.ResolvedAt != nil {
			t.Error("to skip the job has closed its problem")
		}
		time.Sleep(90 * time.Minute)
		jobtest.Settle()
		for _, other := range others {
			r.wantState(other, job.Done)
		}
		j := r.get(id)
		if j.HoldsDrive && j.State != job.Running || s.count() < 4 || j.Problem == nil || *j.Problem != p {
			t.Errorf("after %d tries, the skipped job is %+v", s.count(), j)
		}
		time.Sleep(2 * time.Minute)
		s.set(true)
		if _, err := r.Answer(t.Context(), p, problem.Retry, yes); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Hour)
		r.wantState(id, job.Done)
	})
}

// stops is a kind that stops with a problem until it gets an answer or is resumed.
func stops(got *[]string) *jobtest.Kind {
	asked := map[int64]bool{}
	return &jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
		if !asked[run.ID] {
			asked[run.ID] = true
			return job.Stop("The power was gone.", 0).Opening(problem.New{Kind: problem.PowerCut, Facts: problem.PowerCutFacts{}}), nil
		}
		if run.Wait != nil && run.Wait.Answer != "" {
			*got = append(*got, run.Wait.Answer)
		}
		return job.End(), nil
	}}
}

func TestAnswerAStoppedJob(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var got []string
		r := start(t, storetest.New(t), one(stops(&got)), drive)
		stopped := func() (id, p int64) {
			t.Helper()
			id = r.queue("test")
			j := r.wantState(id, job.Stopped)
			if j.Problem == nil || j.HoldsDrive {
				t.Fatalf("the job is %+v", j)
			}
			return id, *j.Problem
		}
		id, p := stopped()
		errs := make([]error, 4)
		var all sync.WaitGroup
		for i := range errs {
			all.Go(func() { _, errs[i] = r.Answer(t.Context(), p, problem.Continue, yes) })
		}
		all.Wait()
		accepted := 0
		for _, err := range errs {
			if err == nil {
				accepted++
			} else {
				wantOver(t, err)
			}
		}
		time.Sleep(10 * time.Second)
		r.wantState(id, job.Done)
		if accepted != 1 || len(got) != 1 || got[0] != problem.Continue {
			t.Errorf("%d answers were accepted, and the kind got %q", accepted, got)
		}

		// Later takes the problem away, and the job stays as it is.
		id, p = stopped()
		if _, err := r.Answer(t.Context(), p, problem.Later, yes); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if j := r.wantState(id, job.Stopped); j.Problem != nil || j.Steps[0].Detail != "The power was gone." || r.problem(p).Action != problem.Later {
			t.Errorf("after later, the job is %+v", j)
		}
		_, err := r.Answer(t.Context(), p, problem.Continue, yes)
		wantOver(t, err)
		r.must(r.Resume, id)
		time.Sleep(10 * time.Second)
		if r.wantState(id, job.Done); len(got) != 1 {
			t.Errorf("a job that was resumed gets an answer: %q", got)
		}

		// Whatever else somebody does with the job, the question is over.
		for name, do := range map[string]func(context.Context, int64) (*job.Job, error){"resume": r.Resume, "cancel": r.Cancel} {
			id, p = stopped()
			r.must(do, id)
			if r.problem(p).ResolvedAt == nil {
				t.Errorf("after %s, the problem is open", name)
			}
			_, err := r.Answer(t.Context(), p, problem.Continue, yes)
			wantOver(t, err)
			time.Sleep(10 * time.Second)
		}
		if len(got) != 1 {
			t.Errorf("the kind got %q", got)
		}
	})
}

// An answer that nobody has read yet is not lost when the server stops, and it ends with the
// job.
func TestTheAnswerWaitsInTheQueue(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var got []string
		st := storetest.New(t)
		kind := stops(&got)
		r := start(t, st, one(kind), drive)
		id := r.queue("test")
		p := *r.wantState(id, job.Stopped).Problem
		drive.PowerOff()
		time.Sleep(time.Minute)
		if _, err := r.Answer(t.Context(), p, problem.Continue, yes); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if j := r.wantState(id, job.Queued); j.Wait != nil {
			t.Errorf("the queued job waits for %+v", j.Wait)
		}
		r.Stop()
		r = start(t, st, one(kind), drive)
		drive.PowerOn()
		time.Sleep(time.Minute)
		if r.wantState(id, job.Done); len(got) != 1 || got[0] != problem.Continue {
			t.Errorf("the kind got %q", got)
		}
	})
}

// "Clean the drive first" and then the answer: the cleaning stays first, also if another job
// has the drive at that moment.
func TestTheCleaningStaysFirst(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"answer", "resume"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				var got []string
				var order []string
				works := func(name, step string) *jobtest.Kind {
					return &jobtest.Kind{
						OnDescribe: func(json.RawMessage) (job.Description, error) {
							return job.Description{Title: name, Access: job.ReadTape, Steps: []string{step}}, nil
						},
						OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
							order = append(order, name)
							return job.End(), sleep(ctx, 5*time.Minute)
						},
					}
				}
				r := start(t, storetest.New(t), map[string]job.Kind{"test": stops(&got), "busy": works("busy", job.StepWrite), "clean": works("clean", job.StepClean)}, drive)
				id := r.queue("test")
				p := *r.wantState(id, job.Stopped).Problem
				r.wantState(r.queue("busy"), job.Running) // before the others are there
				other := r.queue("busy")
				if _, err := r.Queue(t.Context(), job.Spec{Kind: "clean", First: true}); err != nil {
					t.Fatal(err)
				}
				jobtest.Settle()
				if how == "answer" {
					if _, err := r.Answer(t.Context(), p, problem.Continue, nil); err != nil {
						t.Fatal(err)
					}
				} else {
					r.must(r.Resume, id)
				}
				time.Sleep(6 * time.Minute)
				r.wantState(id, job.Queued) // behind the cleaning
				time.Sleep(5 * time.Minute)
				if r.wantState(id, job.Done); strings.Join(order, " ") != "busy clean busy" {
					t.Errorf("the order is %v, with the job before the last one", order)
				}
				r.wantState(other, job.Running)
			})
		})
	}
}
