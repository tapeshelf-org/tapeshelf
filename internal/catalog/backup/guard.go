package backup

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// errNoAnswer means that the file system did not return from a call in time, as with
// a share whose server is gone.
var errNoAnswer = errors.New("the file system does not answer")

// partingTime is how long a call may go on after its context has ended, to remove
// what it has begun.
const partingTime = 2 * time.Second

// guard makes calls that may never return. Nothing can interrupt such a call, so its
// goroutine is left behind. To keep that at one, calls with the same key take turns,
// and while one hangs, the others fail without being made.
//
// It is like the one in the package storage, except that a call may take as long as
// it wants while it reports that something happens.
type guard struct {
	mu   sync.Mutex
	runs map[string]*run
}

// run is a call that has not returned.
type run struct {
	limit time.Duration
	start time.Time
	heard atomic.Int64 // when it reported last, in nanoseconds after start
	done  chan struct{}
}

// left returns how much longer the call may be silent.
func (r *run) left() time.Duration {
	return r.limit - time.Since(r.start) + time.Duration(r.heard.Load())
}

// guarded calls f and returns its results, or errNoAnswer when f has not called alive
// for the length of the limit. The context of f ends when nobody waits for it any
// more. f must share nothing with the caller.
func guarded[T any](ctx context.Context, g *guard, key string, limit time.Duration, f func(ctx context.Context, alive func()) (T, error)) (T, error) {
	var nothing T
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mine := &run{limit: limit, done: make(chan struct{})}
	for {
		g.mu.Lock()
		other := g.runs[key]
		if other == nil {
			mine.start = time.Now()
			if g.runs == nil {
				g.runs = map[string]*run{}
			}
			g.runs[key] = mine
			g.mu.Unlock()
			break
		}
		g.mu.Unlock()
		left := other.left()
		if left <= 0 {
			return nothing, errNoAnswer
		}
		select {
		case <-other.done:
		case <-time.After(left):
		case <-ctx.Done():
			return nothing, ctx.Err()
		}
	}

	type result struct {
		value T
		err   error
	}
	results := make(chan result, 1)
	go func() {
		defer func() {
			g.mu.Lock()
			delete(g.runs, key)
			g.mu.Unlock()
			close(mine.done)
		}()
		value, err := f(ctx, func() { mine.heard.Store(int64(time.Since(mine.start))) })
		results <- result{value, err}
	}()
	for {
		select {
		case r := <-results:
			return r.value, r.err
		case <-ctx.Done():
			select {
			case r := <-results:
				return r.value, r.err
			case <-time.After(min(partingTime, limit)):
				return nothing, ctx.Err()
			}
		case <-time.After(mine.left()):
			if mine.left() <= 0 {
				return nothing, errNoAnswer
			}
		}
	}
}
