// Package web serves the user interface over HTTP. "User interface" in AGENTS.md
// explains how to add to it.
package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
)

// This covers every .templ file in internal/web and below.
//
//go:generate env CGO_ENABLED=0 go -C ../../tools/templ tool templ generate -path ../../internal/web

// shutdownGrace is how long running requests get to finish after a stop
// signal. It is shorter than the 10 seconds Docker waits before it kills a
// container.
const shutdownGrace = 5 * time.Second

// Serve answers requests on ln until ctx is cancelled. It then stops accepting
// connections, waits for running requests to finish and returns nil. It always
// closes ln.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	return serve(ctx, ln, h, shutdownGrace)
}

func serve(ctx context.Context, ln net.Listener, h http.Handler, grace time.Duration) error {
	// There is no write timeout because SSE responses stay open.
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		// Event streams never finish, so they end as soon as ctx does.
		BaseContext: func(net.Listener) context.Context { return eventstream.WithStop(context.Background(), ctx) },
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()

	select {
	case err := <-failed:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}

	// ctx is already cancelled, so the deadline needs a context of its own.
	graceCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := srv.Shutdown(graceCtx); err != nil {
		return fmt.Errorf("shut down HTTP server: %w", errors.Join(err, srv.Close()))
	}
	return nil
}
