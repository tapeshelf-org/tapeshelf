// Command tapeshelf manages a home LTO tape archive.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/lab"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
)

func main() {
	if err := command(os.Args[1:], os.Environ(), os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "tapeshelf:", err)
		os.Exit(1)
	}
}

// command runs the server or the subcommand that args name.
func command(args, environ []string, out, logOutput io.Writer) error {
	if len(args) > 0 && args[0] == "lab" {
		return lab.Run(args[1:], environ, buildVersion(), out)
	}
	switch strings.Join(args, " ") {
	case "":
		return run(environ, logOutput)
	case "version":
		return printVersion(context.Background(), out)
	case "healthcheck":
		return healthcheck(environ)
	default:
		return fmt.Errorf("unknown arguments %q\nusage: tapeshelf [version | healthcheck | lab]; without arguments, it runs the server", args)
	}
}

// run wires the application together and serves until SIGINT or SIGTERM. environ
// has the form that os.Environ returns.
func run(environ []string, logOutput io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, a second one kills the process immediately.
	context.AfterFunc(ctx, stop)

	log := slog.New(slog.NewTextHandler(logOutput, nil))
	cfg, err := config.Load(environ)
	if err != nil {
		return err
	}

	// Before the store, so that a second instance fails here and does not migrate
	// the catalog of the first one.
	ln, err := net.Listen("tcp", cfg.Listen.Value)
	if err != nil {
		return fmt.Errorf("%s: %w", cfg.Listen.EnvVar, err)
	}
	st, err := store.Open(ctx, cfg.DataDir.Value)
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	err = serveThenClose(func() error {
		// Start-up fails before ln has an owner.
		fail := func(err error) error { return errors.Join(err, ln.Close()) }
		current, err := settings.Open(ctx, cfg, st)
		if err != nil {
			return fail(err)
		}
		atStart, err := current.Get(ctx)
		if err != nil {
			return fail(err)
		}
		access.Announce(log, atStart.Access)
		// The programs do not change while the process runs, so it looks once.
		installed, err := ltfsVersion(ctx)
		if err != nil {
			log.Warn("tapes cannot be used", "reason", err)
		}
		log.Info("versions", "tapeshelf", buildVersion(), "ltfs", installed)

		// Real drives are not looked for yet. Only TAPESHELF_DEV=1 opens the
		// directory of the simulated one, so a directory that was left behind means
		// nothing.
		var sim *simulator.Simulator
		var source drives.Source
		if cfg.Dev.Value {
			if sim, err = simulator.Open(cfg.DevDriveDir.Value); err != nil {
				return fail(fmt.Errorf("%s: %w", cfg.DevDriveDir.EnvVar, err))
			}
			source = sim.Find
		}
		// Everything in the process that changes something publishes it here.
		bus := events.New()
		// Before the jobs, because it deletes old copies of the catalog, and a job can
		// make one.
		backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get})
		if err != nil {
			return fail(err)
		}
		defer runUntilReturn(ctx, backups.Run)()
		registry, err := drives.Open(ctx, log, st, bus, source)
		if err != nil {
			return fail(err)
		}
		tapes := library.New(st, bus, current)
		registry.Recognize(tapes.Numbers)
		defer runUntilReturn(ctx, registry.Run)()
		jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
		jobs.Register(selftest.Name, selftest.New(registry))
		if err := jobs.Start(ctx); err != nil {
			return fail(err)
		}
		// The jobs and the HTTP server stop at the same time, when ctx ends.
		defer jobs.Stop()

		log.Info("listening", "addr", ln.Addr().String())
		a := app.New(log, st, registry, jobs, app.Versions{Tapeshelf: buildVersion(), LTFS: installed})
		a.UseCatalog(catalog.New(st), backups)
		a.UseSettings(current)
		folders := storage.New(storage.Config{
			Root: cfg.StorageDir.Value, Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value, Log: log, Bus: bus,
		})
		a.UseStorage(folders, current.Get)
		collections := collection.New(st, bus, folders)
		a.UseCollections(collections)
		a.UseLibrary(tapes)
		a.UseLabels(printing.New(st, tapes, current))
		scanner := scan.New(scan.Config{
			Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Files: folders, Root: cfg.StorageDir.Value,
			Nightly: scanTime(current), Busy: a.JobWithFiles,
		})
		a.UseScanner(scanner)
		checked := make(chan struct{})
		defer runUntilReturn(ctx, func(ctx context.Context) {
			<-checked // a scan would make the mounts look slower than they are
			scanner.Run(ctx)
		})()
		defer runUntilReturn(ctx, func(ctx context.Context) {
			// In the background, because a share that does not answer takes a moment.
			if err := a.FirstStorageCheck(ctx); err != nil && ctx.Err() == nil {
				log.Error("cannot look at the storage folder", "err", err)
			}
			close(checked)
			folders.Run(ctx)
		})()
		// A message that is under way does not delay the stop.
		a.UseNotifier(notify.New(ctx, log, current.Get, cfg.Secrets))
		gate := access.NewGate(current.Get, a.CallerWithToken, cfg.Hosts.Value)
		return web.Serve(ctx, ln, handler(gate, web.Routes(log, a, bus, sim), api.New(log, a, bus)))
	}, st)
	if err != nil {
		return err
	}
	log.Info("stopped")
	return nil
}

// scanTime returns when the storage folder is scanned every day.
func scanTime(current *settings.Service) func(context.Context) (*schedule.Daily, error) {
	return func(ctx context.Context) (*schedule.Daily, error) {
		s, err := current.Get(ctx)
		if err != nil || s.Scan.At.Value == config.Off {
			return nil, err
		}
		at, err := time.Parse("15:04", s.Scan.At.Value) // its check has accepted it
		return &schedule.Daily{Hour: at.Hour(), Minute: at.Minute()}, err
	}
}

// runUntilReturn starts run in the background. The returned function stops it and
// waits for its end.
func runUntilReturn(ctx context.Context, run func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

// handler combines the user interface and the API into one handler, behind gate.
func handler(gate *access.Gate, ui *web.Mux, api *api.API) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", ui)
	mux.Handle("/api/", api)
	mux.Handle("/healthz", api)
	return requestid.Middleware(gate.Middleware(mux))
}

// serveThenClose closes st when serve has returned, also after an error such as
// requests that did not finish in time. What such a request still writes is
// either committed as a whole or not at all.
func serveThenClose(serve func() error, st io.Closer) error {
	err := serve()
	if closeErr := st.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close the catalog: %w", closeErr))
	}
	return err
}
