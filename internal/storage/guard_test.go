package storage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestGuarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g guard
		comeBack := make(chan struct{})
		var calls atomic.Int32
		hang := func(context.Context) (string, error) { calls.Add(1); <-comeBack; return "late", nil }
		answer := func(context.Context) (string, error) { return "here", nil }
		start := time.Now()
		want := func(what, value string, err error, wantValue string, wantErr error, after time.Duration) {
			t.Helper()
			if value != wantValue || !errors.Is(err, wantErr) || time.Since(start) != after {
				t.Errorf("%s: %q, %v after %v, want %q, %v after %v", what, value, err, time.Since(start), wantValue, wantErr, after)
			}
		}

		value, err := guarded(t.Context(), &g, "a", time.Second, answer)
		want("a call that returns", value, err, "here", nil, 0)
		value, err = guarded(t.Context(), &g, "dead", time.Second, hang)
		want("a call that hangs", value, err, "", errNoAnswer, time.Second)
		for range 100 {
			value, err = guarded(t.Context(), &g, "dead", time.Second, hang)
			want("again", value, err, "", errNoAnswer, time.Second)
		}
		value, err = guarded(t.Context(), &g, "a", time.Second, answer)
		want("another key", value, err, "here", nil, time.Second)
		if n := calls.Load(); n != 1 {
			t.Errorf("the call that hangs was made %d times, want once", n)
		}

		close(comeBack)
		synctest.Wait()
		value, err = guarded(t.Context(), &g, "dead", time.Second, answer)
		want("after it came back", value, err, "here", nil, time.Second)
		synctest.Wait()
		g.mu.Lock()
		defer g.mu.Unlock()
		if len(g.runs) != 0 {
			t.Errorf("%d calls are remembered", len(g.runs))
		}
	})
}

func TestGuardedCallsTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g guard
		var running, most int
		var mu sync.Mutex
		slow := func(context.Context) (int, error) {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			return 1, nil
		}
		var all sync.WaitGroup
		var done, late int
		for range 10 {
			all.Go(func() {
				_, err := guarded(t.Context(), &g, "a", time.Second, slow)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					done++
				} else if errors.Is(err, errNoAnswer) {
					late++
				}
			})
		}
		all.Wait()
		time.Sleep(time.Second) // the fourth call is still running
		if most != 1 || done != 3 || late != 7 {
			t.Errorf("%d at the same time, %d in time, %d too late; want 1, 3 and 7", most, done, late)
		}
	})
}

func TestGuardedEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g guard
		ctx, cancel := context.WithCancel(t.Context())
		comeBack := make(chan struct{})
		defer close(comeBack)
		inside := make(chan context.Context, 1)
		time.AfterFunc(time.Second, cancel)
		_, err := guarded(ctx, &g, "a", time.Hour, func(ctx context.Context) (int, error) { inside <- ctx; <-comeBack; return 0, nil })
		if ended := (<-inside).Err(); !errors.Is(err, context.Canceled) || ended == nil {
			t.Errorf("guarded = %v, the context inside has the error %v", err, ended)
		}
		// The call still runs, so nobody else can have a turn yet. They wait no longer
		// than their own limit.
		start := time.Now()
		if _, err := guarded(t.Context(), &g, "a", time.Second, func(context.Context) (int, error) { return 0, nil }); !errors.Is(err, errNoAnswer) || time.Since(start) != time.Second {
			t.Errorf("the next one: %v after %v", err, time.Since(start))
		}
	})
}
