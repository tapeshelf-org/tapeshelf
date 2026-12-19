package storage

import (
	"context"
	"errors"
	"sync"
	"time"
)

// errNoAnswer means that the operating system did not return from a call in time,
// as with a share whose server is gone.
var errNoAnswer = errors.New("the file system does not answer")

// guard makes calls that may never return. Nothing can interrupt such a call, so
// its goroutine is left behind. To keep that at one, the calls with the same key
// take turns, and while one hangs, the others fail without being made.
type guard struct {
	mu   sync.Mutex
	runs map[string]*run
}

// run is a call that has not returned.
type run struct {
	overdue time.Time // when it counts as hanging
	done    chan struct{}
}

// guarded calls f and returns its results, or errNoAnswer after the limit. The
// context of f ends when nobody waits for it any more. f must share nothing with
// the caller.
func guarded[T any](ctx context.Context, g *guard, key string, limit time.Duration, f func(context.Context) (T, error)) (T, error) {
	var nothing T
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errNoAnswer)
	// f may still run when this returns, but its result is of no use then.
	defer cancel()

	mine := &run{done: make(chan struct{})}
	for {
		g.mu.Lock()
		other := g.runs[key]
		if other == nil {
			mine.overdue = time.Now().Add(limit)
			if g.runs == nil {
				g.runs = map[string]*run{}
			}
			g.runs[key] = mine
			g.mu.Unlock()
			break
		}
		g.mu.Unlock()
		if !time.Now().Before(other.overdue) {
			return nothing, errNoAnswer
		}
		select {
		case <-other.done:
		case <-ctx.Done():
			return nothing, context.Cause(ctx)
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
		value, err := f(ctx)
		results <- result{value, err}
	}()
	select {
	case r := <-results:
		return r.value, r.err
	case <-ctx.Done():
		return nothing, context.Cause(ctx)
	}
}

// returned is closed when the call with a key that runs now has returned. It is nil
// if there is none.
func (g *guard) returned(key string) <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.runs[key]; r != nil {
		return r.done
	}
	return nil
}
