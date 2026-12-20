package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// idle returns an engine that is not started.
func idle(t *testing.T) *Engine {
	return New(Config{Log: slog.New(slog.DiscardHandler), Store: storetest.New(t), Bus: events.New()})
}

// addIn puts a job into a state, without asking the state machine. It has two
// steps, and the first one has begun if the state implies it.
func addIn(t *testing.T, e *Engine, state State, holdsDrive bool) int64 {
	t.Helper()
	var id int64
	err := e.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
		now := time.Now().Unix()
		later := now + 3600
		id, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "test", Title: "Test", Tapes: "[]", Params: "{}", State: string(state), CreatedAt: now, ScheduledAt: &later})
		if err != nil {
			return err
		}
		j := gen.Job{ID: id, State: string(state), Rank: id}
		started := state != Scheduled && state != Queued
		stepState := StepPending
		if started {
			j.StartedAt, j.Drive, stepState = &now, fmt.Sprintf("HU%d", id), StepRunning
		}
		if holdsDrive || state == Running || state == Pausing {
			j.HoldsDrive = 1
		}
		if state == Waiting {
			setWait(&j, &Wait{Reason: ReasonTape, Tape: "T008"})
		}
		if state.Finished() {
			j.FinishedAt = &now
		}
		for n, s := range []StepState{stepState, StepPending} {
			if err := q.AddJobStep(t.Context(), gen.AddJobStepParams{Job: id, N: int64(n) + 1, Name: StepWrite, State: string(s)}); err != nil {
				return err
			}
		}
		c := &change{ctx: t.Context(), q: q, now: time.Now()}
		return c.save(&j)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestEveryPairOfStates(t *testing.T) {
	// Written out again on purpose, so that a change of the state machine shows up
	// in two places.
	legal := map[string]bool{}
	for from, next := range map[State]string{
		Scheduled: "queued cancelled",
		Queued:    "running cancelled",
		Running:   "pausing waiting stopped done cancelled failed",
		Pausing:   "running paused stopped done cancelled failed",
		Waiting:   "running queued paused cancelled",
		Paused:    "queued cancelled",
		Stopped:   "queued cancelled",
	} {
		for to := range strings.FieldsSeq(next) {
			legal[string(from)+" "+to] = true
		}
	}

	if len(States()) != len(transitions) {
		t.Errorf("there are %d states, but the table has %d", len(States()), len(transitions))
	}
	e := idle(t)
	for _, from := range States() {
		for _, to := range States() {
			id := addIn(t, e, from, false)
			err := e.change(t.Context(), func(c *change) error {
				j, err := c.find(id)
				if err != nil {
					return err
				}
				return c.to(j, to)
			})
			want := from
			if legal[string(from)+" "+string(to)] {
				want = to
			}
			if (err == nil) != (want == to && from != to) {
				t.Errorf("%s to %s: error = %v", from, to, err)
			}
			got, err := e.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != want || got.State.Finished() != (got.FinishedAt != nil) || (got.Wait != nil) != (want == Waiting && from == Waiting) {
				t.Errorf("after %s to %s, the job is %s with finished_at %v and wait %v, want %s", from, to, got.State, got.FinishedAt, got.Wait, want)
			}
			if got.HoldsDrive && (got.State == Stopped || got.State.Finished()) {
				t.Errorf("after %s to %s, the job still holds its drive", from, to)
			}
			// Make room for the next job on the same drive, whatever the state is.
			forget(t, e, id)
		}
	}
}

func forget(t *testing.T, e *Engine, id int64) {
	t.Helper()
	if err := e.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.DeleteJob(t.Context(), id) }); err != nil {
		t.Fatal(err)
	}
}

// What the user can do in which state. "-" means that it is refused.
func TestEveryActionInEveryState(t *testing.T) {
	ctx := context.Background()
	actions := []struct {
		name string
		do   func(*Engine, int64) error
		// want has the next state for each of States().
		want string
	}{
		{"pause", func(e *Engine, id int64) error { _, err := e.Pause(ctx, id); return err },
			"- - pausing - paused - - - - -"},
		{"resume", func(e *Engine, id int64) error { _, err := e.Resume(ctx, id); return err },
			"- - - running - queued queued - - -"},
		// A running job is cancelled when its step has returned.
		{"cancel", func(e *Engine, id int64) error { _, err := e.Cancel(ctx, id); return err },
			"cancelled cancelled running pausing cancelled cancelled cancelled - - -"},
		{"remove", func(e *Engine, id int64) error { return e.Remove(ctx, id) },
			"gone gone - - - - - - - -"},
		{"move", func(e *Engine, id int64) error { _, err := e.Move(ctx, id, ToFront); return err },
			"- queued - - - - - - - -"},
		{"run now", func(e *Engine, id int64) error { _, err := e.RunNow(ctx, id); return err },
			"queued - - - - - - - - -"},
		// The jobs hold a drive here. Without one, skipping is refused, see below.
		{"skip", func(e *Engine, id int64) error { _, err := e.Skip(ctx, id); return err },
			"- queued - - waiting paused - - - -"},
		{"snooze", func(e *Engine, id int64) error { _, err := e.Snooze(ctx, id, time.Hour); return err },
			"- - - - waiting - - - - -"},
	}
	e := idle(t)
	for _, a := range actions {
		for i, want := range strings.Fields(a.want) {
			from := States()[i]
			holds := a.name == "skip" && slices.Contains([]State{Queued, Waiting, Paused}, from)
			id := addIn(t, e, from, holds)
			before, err := e.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			err = a.do(e, id)
			after, getErr := e.Get(ctx, id)
			switch {
			case want == "-":
				f, ok := errors.AsType[*fault.Error](err)
				if !ok || f.Code != fault.Conflict || getErr != nil || !reflect.DeepEqual(before, after) {
					t.Errorf("%s a %s job = %v, want a conflict and an unchanged job, got %+v", a.name, from, err, after)
				}
			case want == "gone":
				if f, ok := errors.AsType[*fault.Error](getErr); err != nil || !ok || f.Code != fault.NotFound {
					t.Errorf("%s a %s job = %v; reading it then = %v, want not found", a.name, from, err, getErr)
				}
				continue
			default:
				if err != nil || getErr != nil || string(after.State) != want || after.HoldsDrive && holds {
					t.Errorf("%s a %s job = %v, then it is %+v, want %s", a.name, from, err, after, want)
				}
				if a.name == "cancel" && after.Cancelling != (from == Running || from == Pausing) {
					t.Errorf("cancel a %s job: cancelling = %t", from, after.Cancelling)
				}
			}
			forget(t, e, id)
		}
	}
}

func TestRefusedActions(t *testing.T) {
	e := idle(t)
	ctx := t.Context()
	running := addIn(t, e, Running, true)
	if _, err := e.Cancel(ctx, running); err != nil {
		t.Fatal(err)
	}
	skipped := addIn(t, e, Waiting, false)
	started := addIn(t, e, Stopped, false)
	if _, err := e.Resume(ctx, started); err != nil {
		t.Fatal(err)
	}
	waiting := addIn(t, e, Waiting, true)
	queued := addIn(t, e, Queued, false)

	for name, tt := range map[string]struct {
		do   func() error
		code fault.Code
		text string
	}{
		"cancel twice":          {func() error { _, err := e.Cancel(ctx, running); return err }, fault.Conflict, fmt.Sprintf("Job %d is being cancelled already.", running)},
		"pause while cancelled": {func() error { _, err := e.Pause(ctx, running); return err }, fault.Conflict, "being cancelled"},
		"skip twice":            {func() error { _, err := e.Skip(ctx, skipped); return err }, fault.Conflict, "does not keep other jobs"},
		"remove a started job":  {func() error { return e.Remove(ctx, started) }, fault.Conflict, "Cancel it instead."},
		"wrong direction":       {func() error { _, err := e.Move(ctx, queued, "left"); return err }, fault.BadRequest, "to must be front, up or down."},
		"snooze for nothing":    {func() error { _, err := e.Snooze(ctx, waiting, 0); return err }, fault.BadRequest, "seconds must be between 1 and 604800."},
		"snooze for a month":    {func() error { _, err := e.Snooze(ctx, waiting, 30*24*time.Hour); return err }, fault.BadRequest, "seconds must"},
		"skip something that is over": {func() error { _, err := e.SkipSeen(ctx, waiting, new(time.Unix(5, 0))); return err }, fault.Conflict,
			fmt.Sprintf("Job %d does not wait for the same thing any more, so nothing was changed. Look at what it does now.", waiting)},
		"snooze something that is over": {func() error { _, err := e.SnoozeSeen(ctx, waiting, time.Hour, new(time.Unix(5, 0))); return err }, fault.Conflict, "does not wait for the same thing"},
		"skip what no job waits for":    {func() error { _, err := e.SkipSeen(ctx, queued, new(time.Unix(5, 0))); return err }, fault.Conflict, "does not wait for the same thing"},
		"unknown job":                   {func() error { _, err := e.Pause(ctx, 999); return err }, fault.NotFound, "There is no job 999."},
		"log of an unknown job":         {func() error { _, err := e.Log(ctx, 999); return err }, fault.NotFound, "There is no job 999."},
		"unknown kind":                  {func() error { _, err := e.Queue(ctx, Spec{Kind: "bake"}); return err }, fault.BadRequest, "kind must be"},
	} {
		f, ok := errors.AsType[*fault.Error](tt.do())
		if !ok || f.Code != tt.code || !strings.Contains(f.Message, tt.text) {
			t.Errorf("%s: %+v, want %s with %q", name, f, tt.code, tt.text)
		}
	}
}

func TestAfterACall(t *testing.T) {
	tests := []struct {
		now        State
		cancelling bool
		how        ending
		last       bool
		state      State
		step       StepState
	}{
		{Running, false, ended, false, Running, StepDone},
		{Running, false, goesOn, false, Running, StepRunning},
		{Running, false, waits, true, Waiting, StepRunning},
		{Running, false, stopped, true, Stopped, StepRunning},
		{Running, false, failed, true, Failed, StepFailed},
		// The user has taken back the pause: call the step again.
		{Running, false, paused, true, Running, StepRunning},

		{Pausing, false, ended, false, Paused, StepDone},
		{Pausing, false, goesOn, false, Paused, StepRunning},
		{Pausing, false, waits, true, Paused, StepRunning},
		{Pausing, false, paused, true, Paused, StepRunning},
		{Pausing, false, stopped, true, Stopped, StepRunning},
		{Pausing, false, failed, true, Failed, StepFailed},
	}
	// Nothing comes after the last step, whatever the user wanted.
	for _, now := range []State{Running, Pausing} {
		for _, cancelling := range []bool{false, true} {
			if state, step := after(now, cancelling, ended, true); state != Done || step != StepDone {
				t.Errorf("the last step ends while %s, cancelling %t: %s, %s", now, cancelling, state, step)
			}
		}
		// Otherwise a cancelled job is cancelled.
		for _, how := range []ending{ended, goesOn, waits, paused, stopped, failed} {
			want := StepCancelled
			if how == ended {
				want = StepDone
			}
			if state, step := after(now, true, how, false); state != Cancelled || step != want {
				t.Errorf("after(%s, cancelled, %d) = %s, %s", now, how, state, step)
			}
		}
	}
	for _, tt := range tests {
		state, step := after(tt.now, tt.cancelling, tt.how, tt.last)
		if state != tt.state || step != tt.step {
			t.Errorf("after(%s, %d, last %t) = %s, %s, want %s, %s", tt.now, tt.how, tt.last, state, step, tt.state, tt.step)
		}
		if state != tt.now && !tt.now.canBecome(state) {
			t.Errorf("after(%s, %d) = %s, which the table does not allow", tt.now, tt.how, state)
		}
	}
}
