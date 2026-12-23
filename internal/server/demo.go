package server

import (
	"context"
	"errors"
	"log/slog"
	"net"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
)

// RunDemo serves the sample data of TAPESHELF_DEMO=1 on ln until ctx ends, in place of
// Run. It closes ln. Nothing that works with a file, a drive or a message exists in
// that process, not even the catalog; only the public demo has a file with a number. Who may open it is decided as always, but only by
// the environment, and there are no tokens.
func RunDemo(ctx context.Context, log *slog.Logger, cfg *config.Config, ln net.Listener) error {
	current, err := cfg.WithUI(nil)
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	access.Announce(log, current.Access)
	log.Warn("this is demo mode: all data is made up, and the real catalog, drives and files are left alone", "variable", cfg.Demo.EnvVar)
	gate := access.NewGate(
		func(context.Context) (config.Settings, error) { return current, nil },
		func(context.Context, string) (access.Caller, error) {
			return access.Caller{}, fault.New(fault.Unauthorized, "There are no API tokens in demo mode.")
		},
		cfg.Hosts.Value,
	)
	var month *demo.Month
	if dir := cfg.DemoTrafficDir.Value; dir != "" {
		month = demo.OpenMonth(log, dir)
		defer month.Close()
	}
	log.Info("listening", "addr", ln.Addr().String())
	return web.Serve(ctx, log, ln, demo.Limited(requestid.Middleware(gate.Middleware(demo.New(log, cfg.Dev.Value))), month, cfg.DemoAddressHeader.Value))
}
