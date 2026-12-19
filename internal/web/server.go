// Package web serves the user interface over HTTP.
package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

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
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}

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
