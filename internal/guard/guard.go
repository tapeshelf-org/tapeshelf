// Package guard makes calls that may never return, such as those to the file system of
// a share whose server is gone. Nothing can interrupt such a call, so its goroutine is
// left behind. To keep that at one, the calls with the same key take turns, and while
// one hangs, the others fail without being made.
//
// There are two ways to say when a call hangs. Within gives it a time, which begins when
// somebody asks, so a page never waits longer. WhileAlive lets it take as long as it
// wants while it reports that something happens, such as for copying a large file.
package guard

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ErrNoAnswer means that the file system did not return from a call in time.
var ErrNoAnswer = errors.New("the file system does not answer")

// PartingTime is how long a call of WhileAlive may go on after its context has ended, to
// remove what it has begun.
const PartingTime = 2 * time.Second

// Guard knows which calls have not returned. Its zero value is ready to use.
type Guard struct {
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

// left returns how much longer the call may take, or be silent. It hangs if that is not
// more than 0.
func (r *run) left() time.Duration {
	return r.limit - time.Since(r.start) + time.Duration(r.heard.Load())
}

// Within calls f and returns its results, or ErrNoAnswer after the limit, which includes
// the time until it is its turn. The context of f ends when nobody waits for it any
// more. f must share nothing with the caller.
func Within[T any](ctx context.Context, g *Guard, key string, limit time.Duration, f func(context.Context) (T, error)) (T, error) {
	var nothing T
	ctx, cancel := context.WithTimeoutCause(ctx, limit, ErrNoAnswer)
	// f may still run when this returns, but its result is of no use then.
	defer cancel()

	mine := &run{limit: limit, done: make(chan struct{})}
	for other := g.begin(key, mine); other != nil; other = g.begin(key, mine) {
		if other.left() <= 0 {
			return nothing, ErrNoAnswer
		}
		select {
		case <-other.done:
		case <-ctx.Done():
			return nothing, context.Cause(ctx)
		}
	}
	results := call(g, key, mine, func() (T, error) { return f(ctx) })
	select {
	case r := <-results:
		return r.value, r.err
	case <-ctx.Done():
		return nothing, context.Cause(ctx)
	}
}

// WhileAlive calls f and returns its results, or ErrNoAnswer when f has not called alive
// for the length of the limit. The context of f ends when nobody waits for it any more.
// f must share nothing with the caller.
func WhileAlive[T any](ctx context.Context, g *Guard, key string, limit time.Duration, f func(ctx context.Context, alive func()) (T, error)) (T, error) {
	var nothing T
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mine := &run{limit: limit, done: make(chan struct{})}
	for other := g.begin(key, mine); other != nil; other = g.begin(key, mine) {
		left := other.left()
		if left <= 0 {
			return nothing, ErrNoAnswer
		}
		select {
		case <-other.done:
		case <-time.After(left):
		case <-ctx.Done():
			return nothing, ctx.Err()
		}
	}
	results := call(g, key, mine, func() (T, error) {
		return f(ctx, func() { mine.heard.Store(int64(time.Since(mine.start))) })
	})
	for {
		select {
		case r := <-results:
			return r.value, r.err
		case <-ctx.Done():
			select {
			case r := <-results:
				return r.value, r.err
			case <-time.After(min(PartingTime, limit)):
				return nothing, ctx.Err()
			}
		case <-time.After(mine.left()):
			if mine.left() <= 0 {
				return nothing, ErrNoAnswer
			}
		}
	}
}

// begin gives the turn to a call, or returns the one that has it.
func (g *Guard) begin(key string, mine *run) (other *run) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if other := g.runs[key]; other != nil {
		return other
	}
	mine.start = time.Now()
	if g.runs == nil {
		g.runs = map[string]*run{}
	}
	g.runs[key] = mine
	return nil
}

type result[T any] struct {
	value T
	err   error
}

// call runs f, which has the turn, and ends the turn when f returns.
func call[T any](g *Guard, key string, mine *run, f func() (T, error)) <-chan result[T] {
	results := make(chan result[T], 1)
	go func() {
		defer func() {
			g.mu.Lock()
			delete(g.runs, key)
			g.mu.Unlock()
			close(mine.done)
		}()
		value, err := f()
		results <- result[T]{value, err}
	}()
	return results
}

// Returned is closed when the call with a key that runs now has returned. It is nil if
// there is none.
func (g *Guard) Returned(key string) <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.runs[key]; r != nil {
		return r.done
	}
	return nil
}

// Running returns how many calls have not returned.
func (g *Guard) Running() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.runs)
}

// Reader returns a reader that has the content of r until ctx has ended.
func Reader(ctx context.Context, r io.Reader) io.Reader { return reader{ctx, r} }

type reader struct {
	ctx context.Context
	r   io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
