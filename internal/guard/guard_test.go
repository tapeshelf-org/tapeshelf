package guard

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWithin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Guard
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

		value, err := Within(t.Context(), &g, "a", time.Second, answer)
		want("a call that returns", value, err, "here", nil, 0)
		value, err = Within(t.Context(), &g, "dead", time.Second, hang)
		want("a call that hangs", value, err, "", ErrNoAnswer, time.Second)
		for range 100 {
			value, err = Within(t.Context(), &g, "dead", time.Second, hang)
			want("again", value, err, "", ErrNoAnswer, time.Second)
		}
		value, err = Within(t.Context(), &g, "a", time.Second, answer)
		want("another key", value, err, "here", nil, time.Second)
		if n := calls.Load(); n != 1 {
			t.Errorf("the call that hangs was made %d times, want once", n)
		}

		close(comeBack)
		synctest.Wait()
		value, err = Within(t.Context(), &g, "dead", time.Second, answer)
		want("after it came back", value, err, "here", nil, time.Second)
		synctest.Wait()
		if n := g.Running(); n != 0 {
			t.Errorf("%d calls are remembered", n)
		}
	})
}

func TestCallsTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Guard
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
				_, err := Within(t.Context(), &g, "a", time.Second, slow)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					done++
				} else if errors.Is(err, ErrNoAnswer) {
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

func TestWithinEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Guard
		ctx, cancel := context.WithCancel(t.Context())
		comeBack := make(chan struct{})
		defer close(comeBack)
		inside := make(chan context.Context, 1)
		time.AfterFunc(time.Second, cancel)
		_, err := Within(ctx, &g, "a", time.Hour, func(ctx context.Context) (int, error) { inside <- ctx; <-comeBack; return 0, nil })
		if ended := (<-inside).Err(); !errors.Is(err, context.Canceled) || ended == nil {
			t.Errorf("Within = %v, the context inside has the error %v", err, ended)
		}
		// The call still runs, so nobody else can have a turn yet. They wait no longer
		// than their own limit.
		start := time.Now()
		if _, err := Within(t.Context(), &g, "a", time.Second, func(context.Context) (int, error) { return 0, nil }); !errors.Is(err, ErrNoAnswer) || time.Since(start) != time.Second {
			t.Errorf("the next one: %v after %v", err, time.Since(start))
		}
	})
}

// A call may take as long as it wants while it reports something. Then it is silent.
func TestWhileAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Guard
		start := time.Now()
		comeBack := make(chan struct{})
		defer close(comeBack)
		busy := func(hang bool) func(context.Context, func()) (int, error) {
			return func(_ context.Context, alive func()) (int, error) {
				for range 10 {
					time.Sleep(900 * time.Millisecond)
					alive()
				}
				if hang {
					<-comeBack
				}
				return 1, nil
			}
		}
		if n, err := WhileAlive(t.Context(), &g, "a", time.Second, busy(false)); n != 1 || err != nil || time.Since(start) != 9*time.Second {
			t.Errorf("a long call: %d, %v after %v", n, err, time.Since(start))
		}
		// Somebody else waits for the turn, and gives up at the same moment.
		var second error
		var all sync.WaitGroup
		start = time.Now()
		all.Go(func() {
			time.Sleep(time.Millisecond)
			_, second = WhileAlive(t.Context(), &g, "a", time.Second, busy(false))
		})
		if _, err := WhileAlive(t.Context(), &g, "a", time.Second, busy(true)); !errors.Is(err, ErrNoAnswer) || time.Since(start) != 10*time.Second {
			t.Errorf("a call that becomes silent: %v after %v", err, time.Since(start))
		}
		all.Wait()
		if !errors.Is(second, ErrNoAnswer) || time.Since(start) != 10*time.Second || g.Running() != 1 {
			t.Errorf("the next one: %v after %v, and %d calls run", second, time.Since(start), g.Running())
		}
	})
}

// A call whose context has ended may still remove what it has begun, but not for ever.
func TestWhileAliveHasTimeToEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			tidying, after time.Duration
			err            error
		}{{PartingTime / 2, PartingTime / 2, nil}, {2 * PartingTime, PartingTime, context.Canceled}} {
			var g Guard
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(time.Second, cancel)
			start := time.Now()
			_, err := WhileAlive(ctx, &g, "a", time.Hour, func(ctx context.Context, _ func()) (int, error) {
				<-ctx.Done()
				time.Sleep(c.tidying)
				return 0, nil
			})
			if took := time.Since(start) - time.Second; !errors.Is(err, c.err) || took != c.after {
				t.Errorf("a call that needs %v more: %v after %v, want %v after %v", c.tidying, err, took, c.err, c.after)
			}
			time.Sleep(2 * PartingTime) // it returns before the test ends
		}
	})
}
