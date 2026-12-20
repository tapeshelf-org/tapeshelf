package setup_test

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

func TestSetup(t *testing.T) {
	t.Parallel()
	st, bus := storetest.New(t), events.New()
	s, sub := setup.New(st, bus), bus.Subscribe()
	defer sub.Close()
	check := func(when string, err error, want setup.State, published int) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		// The state is in the store, so a restart does not change it.
		if got, err := setup.New(st, bus).State(t.Context()); err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", when, got, err, want)
		}
		if got := len(sub.C); got != published {
			t.Errorf("%s: %d events, want %d", when, got, published)
		}
		for range len(sub.C) {
			if m := <-sub.C; m.Event != (events.SetupUpdated{}) {
				t.Errorf("%s: the event %v", when, m.Event)
			}
		}
	}
	ctx := t.Context()
	check("at first", nil, setup.State{}, 0)
	check("a message got through", s.SetTested(ctx, notify.Email), setup.State{Tested: notify.Email}, 1)
	check("another one", s.SetTested(ctx, notify.Email), setup.State{Tested: notify.Email}, 0)
	check("another channel", s.SetTested(ctx, notify.Ntfy), setup.State{Tested: notify.Ntfy}, 1)
	check("closed", s.HideChecklist(ctx), setup.State{ChecklistHidden: true, Tested: notify.Ntfy}, 1)
	check("closed again", s.HideChecklist(ctx), setup.State{ChecklistHidden: true, Tested: notify.Ntfy}, 0)
	if done, err := s.Done(ctx); done || err != nil {
		t.Errorf("before the end: %t, %v", done, err)
	}
	check("ended", s.End(ctx), setup.State{Done: true, ChecklistHidden: true, Tested: notify.Ntfy}, 1)
	check("ended again", s.End(ctx), setup.State{Done: true, ChecklistHidden: true, Tested: notify.Ntfy}, 0)
	for name, one := range map[string]*setup.Setup{"the same": s, "another": setup.New(st, bus)} {
		if done, err := one.Done(ctx); !done || err != nil {
			t.Errorf("%s after the end: %t, %v", name, done, err)
		}
	}
}

// The setup ends in a transaction of somebody else, or not at all.
func TestEndIsRolledBack(t *testing.T) {
	t.Parallel()
	st, bus := storetest.New(t), events.New()
	s, sub := setup.New(st, bus), bus.Subscribe()
	defer sub.Close()
	broken := errors.New("no job")
	err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
		if _, err := s.EndIn(t.Context(), q); err != nil {
			return err
		}
		if done, err := setup.DoneIn(t.Context(), q); !done || err != nil {
			t.Errorf("in the transaction: %t, %v", done, err)
		}
		return broken
	})
	if done, doneErr := s.Done(t.Context()); !errors.Is(err, broken) || done || doneErr != nil || len(sub.C) > 0 {
		t.Errorf("%v, and then %t, %v with %d events", err, done, doneErr, len(sub.C))
	}
}

// A job that is not allowed to begin does not end the setup, and one that is allowed does.
func TestEndWithAJob(t *testing.T) {
	t.Parallel()
	st, bus := storetest.New(t), events.New()
	s, sub := setup.New(st, bus), bus.Subscribe()
	defer sub.Close()
	refusal := errors.New("no blank tape")
	for _, want := range []error{refusal, nil} {
		still, committed := s.EndWith(func(context.Context, *gen.Queries) error { return want })
		err := st.WriteTx(t.Context(), func(q *gen.Queries) error {
			err := still(t.Context(), q)
			if done, failed := setup.DoneIn(t.Context(), q); done != (want == nil) || failed != nil {
				t.Errorf("with %v, in the transaction: %t, %v", want, done, failed)
			}
			return err
		})
		if !errors.Is(err, want) || len(sub.C) > 0 {
			t.Errorf("%v, want %v, with %d events", err, want, len(sub.C))
		}
		if err == nil {
			committed()
		}
		if done, err := s.Done(t.Context()); done != (want == nil) || err != nil {
			t.Errorf("with %v, then: %t, %v", want, done, err)
		}
	}
	if len(sub.C) != 1 {
		t.Errorf("there are %d events for the end", len(sub.C))
	}
}

func TestStepOf(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		facts setup.Facts
		want  setup.Step
	}{
		{setup.Facts{}, setup.StepDrive},
		{setup.Facts{DriveTested: true}, setup.StepStorage},
		{setup.Facts{LeftOut: true}, setup.StepData},
		{setup.Facts{DriveTested: true, LeftOut: true}, setup.StepData},
		{setup.Facts{Collections: true}, setup.StepPlan},
		{setup.Facts{DriveTested: true, LeftOut: true, Collections: true}, setup.StepPlan},
		{setup.Facts{Collections: true, Planned: true}, setup.StepFirstTape},
		// Somebody has counted tapes and then removed the only collection.
		{setup.Facts{DriveTested: true, Planned: true}, setup.StepStorage},
	} {
		if got := setup.StepOf(tt.facts); got != tt.want {
			t.Errorf("%+v leads to %s, want %s", tt.facts, got, tt.want)
		}
	}
}

// Whatever changes the state, there is one event for it, and none for anything else.
func TestWatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		bus := events.New()
		s := setup.New(nil, bus)
		ctx, stop := context.WithCancel(t.Context())
		var state atomic.Int64
		var looked atomic.Int64
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			s.Watch(ctx, slog.New(slog.DiscardHandler), func(context.Context) (any, error) {
				looked.Add(1)
				if state.Load() < 0 {
					return nil, errors.New("the database is busy")
				}
				return state.Load(), nil
			})
		}()
		synctest.Wait()
		sub := bus.Subscribe()
		defer func() { sub.Close() }()
		want := func(when string, to int64, e events.Event, updates int) {
			t.Helper()
			state.Store(to)
			bus.Publish(e)
			time.Sleep(time.Second) // it gathers what comes in the same moment
			synctest.Wait()
			got := 0
			for range len(sub.C) {
				if m := <-sub.C; m.Event == (events.SetupUpdated{}) {
					got++
				}
			}
			if got != updates {
				t.Errorf("%s: %d updates, want %d", when, got, updates)
			}
		}
		want("nothing has changed", 0, events.BlankTapesChanged{}, 0)
		want("something has changed", 1, events.BlankTapesChanged{}, 1)
		want("the same again", 1, events.CollectionUpdated{Collection: "c"}, 0)
		want("somebody else says it", 2, events.SetupUpdated{}, 1)
		want("after that", 2, events.QueueChanged{}, 0)
		want("an error", -1, events.QueueChanged{}, 0)
		want("after the error", 3, events.QueueChanged{}, 1)
		before := looked.Load()
		want("progress", 4, events.ScanProgress{}, 0)
		if looked.Load() != before {
			t.Error("it looks at every progress")
		}
		for range 10 {
			bus.Publish(events.JobUpdated{Job: 1})
		}
		want("many events at once", 5, events.QueueChanged{}, 1)
		if n := looked.Load() - before; n != 2 { // also after its own event
			t.Errorf("it looked %d times after one change", n)
		}
		// It is too slow for so many, and must not forget that something has changed.
		for range 2000 {
			bus.Publish(events.JobProgress{Job: 1})
		}
		sub.Close() // and so was this one
		sub = bus.Subscribe()
		want("after lost events", 6, events.QueueChanged{}, 1)
		stop()
		<-ended
	})
}
