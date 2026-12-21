// Command tapeshelf manages a home LTO tape archive.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/lab"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/server"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ltfs"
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
	if len(args) > 0 && args[0] == "exporter" {
		return exporterCommand(args[1:], out)
	}
	switch strings.Join(args, " ") {
	case "":
		return run(environ, logOutput)
	case "version":
		return printVersion(context.Background(), out)
	case "healthcheck":
		return healthcheck(environ)
	case "drive-agent":
		return driveAgent(environ, logOutput)
	default:
		return fmt.Errorf("unknown arguments %q\nusage: tapeshelf [version | healthcheck | drive-agent | exporter | lab]; without arguments, it runs the server", args)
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
	// Before anything is written to them. Demo mode touches none of them.
	folders := storage.New(storage.Config{Root: cfg.StorageDir.Value, Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value})
	if !cfg.Demo.Value {
		if err := folders.Apart(ctx); err != nil {
			return fmt.Errorf("the configuration has problems:\n%s, %s and %s must name folders apart from one another: %w; in a container, mount other folders of the computer there",
				cfg.DataDir.EnvVar, cfg.StagingDir.EnvVar, cfg.StorageDir.EnvVar, err)
		}
	}

	// Before the store, so that a second instance fails here and does not migrate
	// the catalog of the first one.
	ln, err := net.Listen("tcp", cfg.Listen.Value)
	if err != nil {
		return fmt.Errorf("%s: %w", cfg.Listen.EnvVar, err)
	}
	if cfg.Demo.Value {
		if err := server.RunDemo(ctx, log, cfg, ln); err != nil {
			return err
		}
		log.Info("stopped")
		return nil
	}
	st, err := store.Open(ctx, cfg.DataDir.Value)
	if err != nil {
		return errors.Join(err, ln.Close())
	}
	if err := backupsApart(ctx, cfg, st, folders); err != nil {
		return errors.Join(err, st.Close(), ln.Close())
	}
	previews, err := openPreviews(ctx, log, cfg.DataDir.Value)
	if err != nil {
		return errors.Join(err, st.Close(), ln.Close())
	}
	err = serveThenClose(func() error {
		// The programs do not change while the process runs, so it looks once.
		installed, err := ltfsVersion(ctx)
		if err != nil {
			log.Warn("tapes cannot be used", "reason", err)
		}
		log.Info("versions", "tapeshelf", buildVersion(), "ltfs", installed)

		// Only TAPESHELF_DEV=1 opens the directory of the simulated drive, so a
		// directory that was left behind means nothing. Real drives are used only if
		// the variable names one or says auto, and never next to a simulated one.
		var sim *simulator.Simulator
		var source drives.Source
		if cfg.Dev.Value {
			if sim, err = simulator.OpenWith(cfg.DevDriveDir.Value, tape.Generation(cfg.DevDriveGeneration.Value)); err != nil {
				return errors.Join(fmt.Errorf("%s: %w", cfg.DevDriveDir.EnvVar, err), ln.Close())
			}
			source = sim.Find
			if cfg.DriveDevice.Value != "" {
				log.Warn("the tape drive is not used in development mode", "variable", cfg.DriveDevice.EnvVar)
			}
		} else if cfg.DriveDevice.Value != "" {
			source = ltfs.Discover(cfg.DriveDevice.Value, filepath.Join(cfg.DataDir.Value, "ltfs"), log)
		} else {
			log.Warn("tapeshelf does not look for a tape drive, because the variable that says where is not set",
				"variable", cfg.DriveDevice.EnvVar, "for_every_drive", config.AnyDrive, "help", "see docs/install.md, step 7")
		}
		// The photos and the entries of summaries have the same programs, and the same limit.
		atOnce := preview.AtOnce(cfg.PreviewWorkers)
		tools := preview.Tools{Slots: make(preview.Slots, atOnce)}
		return server.Run(ctx, server.Options{
			Log: log, Config: cfg, Store: st, Listener: ln, Drives: source, Simulator: sim,
			Previews: &server.Previews{
				Store: previews, Check: tools.Check, New: tools.New,
				CheckEntries: tools.CheckEntryPictures, MakeEntry: tools.EntryPicture, EntriesAtOnce: atOnce,
			},
			Versions: app.Versions{Tapeshelf: buildVersion(), LTFS: installed}, Boot: bootID(),
		})
	}, previews, st)
	if err != nil {
		return err
	}
	log.Info("stopped")
	return nil
}

// backupsApart refuses a folder for the backups of the catalog in the data or the staging folder,
// or around one of them, whether the environment or the settings name it. Before the first
// backup, which could otherwise be written there.
func backupsApart(ctx context.Context, cfg *config.Config, st *store.Store, folders *storage.Folders) error {
	current, err := settings.Open(ctx, cfg, st)
	if err != nil {
		return err
	}
	s, err := current.Get(ctx)
	if err != nil {
		return err
	}
	dir := s.Catalog.BackupDir
	err = folders.BackupApart(ctx, dir.Value)
	if err == nil {
		return nil
	}
	fix := "in a container, mount another folder of the computer there"
	if dir.Source == config.FromUI {
		fix = "it was chosen in Settings, so set " + dir.EnvVar + " to replace it"
	}
	return fmt.Errorf("the configuration has problems:\n%s must name a folder apart from %s and %s: %w; %s",
		dir.EnvVar, cfg.DataDir.EnvVar, cfg.StagingDir.EnvVar, err, fix)
}

// bootID is new after each start of the computer, and the same in a container that was started
// again. It is "" where the system has none, as on macOS.
func bootID() string {
	id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(id))
}

// openPreviews opens the database with the previews. One that is damaged is replaced,
// because everything in it can be made again.
func openPreviews(ctx context.Context, log *slog.Logger, dir string) (*store.Previews, error) {
	previews, damaged, err := store.OpenPreviews(ctx, dir)
	if damaged != nil && err == nil {
		log.Warn("the previews were deleted, and will be made again", "reason", damaged)
	}
	return previews, err
}

// serveThenClose closes the databases when serve has returned, also after an error such as
// requests that did not finish in time. What such a request still writes is
// either committed as a whole or not at all.
func serveThenClose(serve func() error, databases ...io.Closer) error {
	err := serve()
	for _, db := range databases {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close the database: %w", closeErr))
		}
	}
	return err
}
