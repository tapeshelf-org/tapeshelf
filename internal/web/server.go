// Package web serves the user interface over HTTP. "User interface" in AGENTS.md
// explains how to add to it.
package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
)

// This covers every .templ file in internal/web and below.
//
//go:generate env CGO_ENABLED=0 go -C ../../tools/templ tool templ generate -path ../../internal/web

// How long a stop waits for others. Together, the times are shorter than the 10 seconds Docker
// waits before it kills a container.
var stopLimits = limits{spare: 250 * time.Millisecond, requests: 5 * time.Second, cutOff: 2 * time.Second}

// idleTime is how long a connection may stay open without a request. Reverse proxies keep theirs for up to
// two minutes, and one that uses a connection at the moment when it is closed here gets an error.
const idleTime = 3 * time.Minute

type limits struct {
	spare    time.Duration // for a connection whose first request is not there yet
	requests time.Duration // for the requests that run
	cutOff   time.Duration // for the code behind requests that were cut off after that
}

// Serve answers requests on ln until ctx is cancelled. It then stops accepting
// connections, waits for running requests to finish and returns nil. It always
// closes ln.
//
// A client cannot turn a stop into a failure: a connection without a request is closed, and
// a request that takes too long is cut off, with a warning. It is an error only if the code
// behind such a request does not return either, because then something still works.
func Serve(ctx context.Context, log *slog.Logger, ln net.Listener, h http.Handler) error {
	return serve(ctx, log, ln, h, stopLimits)
}

func serve(ctx context.Context, log *slog.Logger, ln net.Listener, h http.Handler, limit limits) error {
	// ctx is already cancelled when the requests get their time, so they have a context of their own.
	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRequests()
	conns := connections{state: map[net.Conn]http.ConnState{}, changed: make(chan struct{}, 1)}
	// There is no write timeout because SSE responses stay open, and no read timeout because an upload
	// may be slow. EndSilentBodies has the limit for one that does not come.
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idleTime,
		// Event streams never finish, so they end as soon as ctx does.
		BaseContext: func(net.Listener) context.Context { return eventstream.WithStop(requests, ctx) },
		ConnState:   conns.note,
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()

	select {
	case err := <-failed:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}

	// Browsers open connections in advance. Shutdown counts one as busy until it is more than 5
	// seconds old, and would wait for a request that never comes.
	defer time.AfterFunc(limit.spare, func() {
		<-failed // no other connection comes after that
		conns.closeNew()
	}).Stop()
	grace, cancel := context.WithTimeout(requests, limit.requests)
	defer cancel()
	err := srv.Shutdown(grace)
	if errors.Is(err, context.DeadlineExceeded) {
		slow := conns.count()
		err = srv.Close()
		cancelRequests()
		if !conns.wait(limit.cutOff) {
			return fmt.Errorf("shut down HTTP server: %d requests still run after they were cut off: %w", conns.count(), errors.Join(context.DeadlineExceeded, err))
		}
		if slow > 0 { // the last one can have ended just now
			log.Warn("requests took too long and were cut off, because tapeshelf stops", "requests", slow, "after", limit.requests)
		}
	}
	if err != nil {
		return fmt.Errorf("shut down HTTP server: %w", err)
	}
	return nil
}

// connections are those of a server, with the state that it reports for each.
type connections struct {
	mu      sync.Mutex
	state   map[net.Conn]http.ConnState
	changed chan struct{} // gets a value when one has ended
}

// note is for http.Server.ConnState. A connection is closed only when its handler has returned.
func (c *connections) note(conn net.Conn, state http.ConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state != http.StateClosed && state != http.StateHijacked {
		c.state[conn] = state
		return
	}
	delete(c.state, conn)
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// closeNew closes the connections that have not sent a whole request yet.
func (c *connections) closeNew() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for conn, state := range c.state {
		if state == http.StateNew {
			_ = conn.Close() // nobody waits for an answer
		}
	}
}

func (c *connections) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.state)
}

// wait returns true as soon as all connections have ended, and false after limit.
func (c *connections) wait(limit time.Duration) bool {
	late := time.After(limit)
	for c.count() > 0 {
		select {
		case <-c.changed:
		case <-late:
			return false
		}
	}
	return true
}
