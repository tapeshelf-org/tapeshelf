// Command tapeshelf manages a home LTO tape archive.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
)

func main() {
	if err := run(os.Getenv, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "tapeshelf:", err)
		os.Exit(1)
	}
}

// run wires the application together and serves until SIGINT or SIGTERM.
func run(getenv func(string) string, logOutput io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, a second one kills the process immediately.
	context.AfterFunc(ctx, stop)

	log := slog.New(slog.NewTextHandler(logOutput, nil))
	cfg := config.FromEnv(getenv)

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("%s=%q: %w", config.ListenVar, cfg.Listen, err)
	}
	log.Info("listening", "addr", ln.Addr().String())

	if err := web.Serve(ctx, ln, web.Routes()); err != nil {
		return err
	}
	log.Info("stopped")
	return nil
}
