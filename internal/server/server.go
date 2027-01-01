// Package server puts the application together and runs it: the wiring of every
// package, and nothing else. cmd/tapeshelf runs it with what the computer has, and
// the scenarios of test/e2e with simulated drives and the fake clock. So it starts
// no process and opens no connection. Whoever calls Run does that.
package server

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/snapshotting"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label/printing"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking/drivecheck"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/preview/loading"
	"github.com/tapeshelf-org/tapeshelf/internal/recovery"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/cleaning"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ejecting"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/marking"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/noend"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/phototape"
	summaryview "github.com/tapeshelf-org/tapeshelf/internal/web/pages/summaries"
)

// Options are what differs between the program and a test.
type Options struct {
	Log      *slog.Logger
	Config   *config.Config
	Store    *store.Store // stays open when Run returns
	Listener net.Listener // Run closes it
	Versions app.Versions
	// Drives finds the tape drives of this computer. nil means that there are none. Those of the
	// computers with drives come in addition, see remote.Hub.
	Drives drives.Source
	// Boot is archiving.Config.Boot.
	Boot string
	// Previews makes the previews of photos. nil means that there are none.
	Previews *Previews
	// DialExporter opens the connections to the exporters of summaries. nil is for real ones.
	DialExporter func(ctx context.Context, network, address string) (net.Conn, error)
	// Simulator adds the pages for developers. nil leaves them out.
	Simulator *simulator.Simulator
	// Sender gets the notifications in place of the channels in the settings. Only tests set it.
	Sender notify.Sender
	// Small is for tests, whose tapes and disks have a few megabytes. nil is for real ones.
	Small *Small
	// Power is for tests that cut the power while the process goes on for a moment: after its
	// Cut, nothing below the storage folder changes. nil is for real ones.
	Power *storage.Power
	// BeforeBackupStep lets tests cut the power during a backup. nil is for real ones.
	BeforeBackupStep func(use, step string)
}

// Small makes reading and measuring fit a small tape.
type Small struct {
	Source func(pipeline.Disk) pipeline.Source // see archiving.Config
	Tune   func(*pipeline.Options)
	Trial  int64 // see storage.Config
	// NoContainer is for tests; see storage.Config.
	NoContainer bool
}

// Previews is what the previews need besides the rest of the application.
type Previews struct {
	Store *store.Previews // stays open when Run returns
	// Check and New are those of preview.Tools, which run programs.
	Check func(context.Context) error
	New   func() preview.Maker
	// CheckEntries and MakeEntry are for the pictures of entries, also those of preview.Tools.
	// Without MakeEntry, there are none.
	CheckEntries func(context.Context) error
	MakeEntry    func(ctx context.Context, file *os.File) (jpeg []byte, failure string, err error)
	// EntriesAtOnce is how many MakeEntry may have at the same time; see describing.Pictures.
	EntriesAtOnce int
}

// Run serves until ctx ends, and returns when everything that it has started has
// stopped. Only then may the store be closed.
//
// When a catalog was recovered, everything stops and starts again once with that one, in the
// same process and with the same listener. See the package recovery.
func Run(ctx context.Context, o Options) error {
	ln := keep(o.Listener)
	// The computers with drives stay connected from one round to the next.
	agents := remote.NewHub(remote.HubOptions{Log: o.Log, Valid: token.New(o.Log, o.Store).StillValid})
	defer agents.Close()
	for {
		again, err := round(ctx, o, ln.lend(), agents)
		if !again || ctx.Err() != nil {
			return errors.Join(err, ln.Close())
		}
		if err != nil { // a request did not end, for example
			o.Log.Warn("not everything has stopped in time before the catalog is replaced", "err", err)
		}
	}
}

// breath is how long everything goes on after somebody has asked for the next round, so that
// the requests and the pages of that moment still get their answers.
const breath = 200 * time.Millisecond

// round runs everything once. again says that it has ended to begin with another catalog.
func round(ctx context.Context, o Options, ln net.Listener, agents *remote.Hub) (again bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var asked atomic.Bool
	lost := recovery.Config{
		Log: o.Log, Store: o.Store, DataDir: o.Config.DataDir.Value, Env: o.Config, Free: storage.FreeSpace,
		Again: func() { asked.Store(true); time.AfterFunc(breath, cancel) },
	}
	if lost.Failed = recovery.Settle(ctx, lost); lost.Failed != nil && ctx.Err() == nil {
		o.Log.Error("cannot put the recovered catalog in place", "err", lost.Failed)
	}
	err = serve(ctx, o, ln, lost, agents)
	return asked.Load(), err
}

// serve runs everything with the catalog that is there.
func serve(ctx context.Context, o Options, ln net.Listener, lost recovery.Config, agents *remote.Hub) error {
	log, cfg, st := o.Log, o.Config, o.Store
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
	// Everything in the process that changes something publishes it here.
	bus := events.New()
	// Before the jobs, because it deletes old copies of the catalog, and a job can
	// make one.
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get,
		Power: o.Power, BeforeStep: o.BeforeBackupStep})
	if err != nil {
		return fail(err)
	}
	defer runUntilReturn(ctx, backups.Run)()
	registry, err := drives.Open(ctx, log, st, bus, drives.Join(agents.Beside(o.Drives), agents.Drives))
	if err != nil {
		return fail(err)
	}
	tapes := library.New(st, bus, current)
	registry.Recognize(tapes.Numbers)
	tapes.WatchDrives(registry.Volumes)
	steps := setup.New(st, bus)
	ejector := ejecting.New(ejecting.Config{Log: log, Store: st, Bus: bus, Drives: registry, Settings: current.Get, Ready: steps.Done})
	registry.AnnounceEjects(ejector.Leaving)
	defer runUntilReturn(ctx, registry.Run)()
	marker := marking.New(marking.Config{Log: log, Store: st, Bus: bus, Library: tapes, Drives: registry, Catalog: catalog.New(st), StorageDir: cfg.StorageDir.Value, Ready: steps.Done})
	dirty := cleaning.Watcher{Log: log, Store: st, Bus: bus, Drives: registry}
	defer runUntilReturn(ctx, dirty.Run)()
	noEnds := noend.Watcher{Log: log, Bus: bus, Library: tapes, Drives: registry}
	defer runUntilReturn(ctx, noEnds.Run)()
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	blank := blanktape.New(st, tapes, registry)
	jobs.Register(selftest.Name, selftest.New(registry, blank, o.Boot))
	jobs.Register(cleaning.Name, cleaning.New(registry))
	files := catalog.New(st)
	small := cmp.Or(o.Small, &Small{})
	folders := storage.New(storage.Config{
		Root: cfg.StorageDir.Value, Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value, Log: log, Bus: bus, Trial: small.Trial, Power: o.Power, NoContainer: small.NoContainer,
	})
	collections := collection.New(st, bus, folders)
	keep := func(ctx context.Context) (filemeta.Keep, error) {
		s, err := current.Get(ctx)
		return filemeta.KeepOf(s.Catalog), err
	}
	// The jobs need the previews, and the previews ask for the jobs, which begin later.
	a := app.New(log, st, registry, jobs, o.Versions)
	a.UseDriveAgents(agents)
	agents.Tell(func() { bus.Publish(events.DriveUpdated{}) })
	var scanner *scan.Scanner
	var pictures *preview.Service
	var previews archiving.Previews
	var onTapes checking.Previews
	var entryPictures *describing.Pictures
	photos := &ontape.Photos{Log: log, Page: phototape.Write, Assets: phototape.Assets()}
	if o.Previews != nil {
		pictures = preview.NewService(preview.Config{
			Log: log, Bus: bus, Store: st, Catalog: files, Previews: o.Previews.Store, Files: folders, Check: o.Previews.Check, NewMaker: o.Previews.New,
			Workers: cfg.PreviewWorkers.Value,
			Busy:    func(ctx context.Context, except int64) (int64, error) { return a.OtherJobWithFiles(ctx, except) },
			Quiet:   func() bool { return scanner.Quiet() },
			Tapes:   tapes.Tapes,
			Room:    o.Previews.Store.Room,
		})
		photos.Previews, previews, onTapes = pictures, pictures, pictures
		jobs.Register(loading.Name, loading.New(loading.Config{Log: log, Bus: bus, Collections: collections, Library: tapes, Previews: pictures, Room: o.Previews.Store.Room}))
	}
	if o.Previews != nil && o.Previews.MakeEntry != nil {
		entryPictures = &describing.Pictures{Store: &preview.Entries{Store: o.Previews.Store}, Check: o.Previews.CheckEntries, Make: o.Previews.MakeEntry,
			AtOnce: o.Previews.EntriesAtOnce, Busy: func(ctx context.Context) (bool, error) {
				job, err := a.JobWithFiles(ctx)
				return job != 0, err
			}}
	}
	summaries := describing.New(describing.Config{
		Log: log, Collections: collections, Catalog: files, Bus: bus, Folder: filepath.Join(cfg.DataDir.Value, "summaries"),
		Dial: o.DialExporter, Free: storage.FreeSpace, Size: st.Size, Pictures: entryPictures, Tapes: tapes.Tapes, DefaultView: summaryview.DefaultView(),
	})
	defer runUntilReturn(ctx, summaries.Run)()
	writer := &ontape.Writer{Catalog: files, Backups: backups, TempDir: cfg.DataDir.Value, Program: "tapeshelf " + o.Versions.Tapeshelf, Keep: keep, Photos: photos,
		Summaries: &ontape.Summaries{Log: log, Of: summaries.OnTape}}
	// The jobs need the scanner too, which runs after them.
	flows := buffer.New(log, st, bus, func(ctx context.Context) string {
		own, _ := folders.OwnStaging(ctx)
		return own.Disk
	})
	scanner = scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: files, Layout: collections.Layout, Arrange: collections.Arrange, LeaveOut: collections.LeaveOut, Files: folders, Root: cfg.StorageDir.Value,
		Nightly: scanTime(current), Busy: func(ctx context.Context) (int64, error) { return a.JobWithFiles(ctx) }, Keep: keep,
	})
	writes := archiving.New(archiving.Config{
		Log: log, Collections: collections, Catalog: files, Library: tapes, Drives: registry, Blank: blank, Folders: folders, Summaries: summaries, Settings: current.Get,
		Writer:     writer,
		Previews:   previews,
		Scanner:    scanner,
		Flows:      flows,
		StorageDir: cfg.StorageDir.Value, StagingDir: cfg.StagingDir.Value, Boot: o.Boot,
		Source: small.Source, Tune: small.Tune,
	})
	jobs.Register(archiving.Name, writes)
	jobs.Register(archiving.SnapshotName, writes.Snapshots())
	jobs.Register(archiving.SnapshotCopyName, writes.SnapshotCopies())
	restores := restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: files, Library: tapes, Drives: registry, Folders: folders, Settings: current.Get,
		StorageDir: cfg.StorageDir.Value,
	})
	jobs.Register(restoring.Name, restores)
	checks := checking.New(checking.Config{
		Log: log, Store: st, Bus: bus, Catalog: files, Library: tapes, Drives: registry, Settings: current.Get, Previews: onTapes,
	})
	jobs.Register(checking.Name, checks)
	driveChecks := drivecheck.New(drivecheck.Config{Log: log, Store: st, Bus: bus, Catalog: files, Library: tapes, Checking: checks, Drives: registry})
	jobs.Register(drivecheck.Name, driveChecks)
	a.UseDriveChecks(driveChecks)
	relayed := relay.Config{
		Log: log, Store: st, Catalog: files, Library: tapes, Drives: registry, Checking: checks, Blank: blank, Writer: writer, Previews: previews, Settings: current.Get, Flows: flows,
		StagingDir: cfg.StagingDir.Value, Free: storage.FreeSpace, Boot: o.Boot,
	}
	copies := copying.New(relayed)
	jobs.Register(copying.Name, copies)
	rebuilds := rebuilding.New(rebuilding.Config{Config: relayed, StorageDir: cfg.StorageDir.Value, Folders: folders})
	jobs.Register(rebuilding.Name, rebuilds)
	moving := rebuilding.Config{Config: relayed, StorageDir: cfg.StorageDir.Value, Folders: folders}
	if pictures != nil {
		moving.PreviewsOn = pictures.OnlyThere
	}
	moves := rebuilding.NewMover(moving)
	jobs.Register(rebuilding.MoveName, moves)
	lost.Bus, lost.Drives, lost.Finished = bus, registry.List, jobs.Finished
	lost.Compare = func(ctx context.Context) error {
		_, err := scanner.Start(ctx, scan.Options{})
		return err
	}
	recovered := recovery.New(lost, steps)
	jobs.Register(recovery.Name, &recovery.Kind{Recovery: recovered, Library: tapes})
	if err := jobs.Start(ctx); err != nil {
		return fail(err)
	}
	// The jobs and the HTTP server stop at the same time, when ctx ends.
	defer jobs.Stop()

	log.Info("listening", "addr", ln.Addr().String())
	defer runUntilReturn(ctx, func(ctx context.Context) {
		if err := files.IndexFiles(ctx); err != nil && ctx.Err() == nil {
			log.Error("cannot make the index for the search", "err", err)
		}
		if err := files.IndexSummaries(ctx); err != nil && ctx.Err() == nil {
			log.Error("cannot make the index for the search in the summaries", "err", err)
		}
		// The environment can have switched them off while the server was stopped.
		if atStart.Catalog.KeepXattrs.Value {
			return
		}
		if err := files.ForgetAttributes(ctx); err != nil && ctx.Err() == nil {
			log.Error("cannot delete the extended attributes, which are switched off", "err", err)
		}
	})()
	a.UseCatalog(files, backups)
	a.UseSettings(current)
	a.UseEvents(bus)
	a.UseStorage(folders, current.Get)
	a.UseFlows(flows)
	a.UseCollections(collections)
	a.UseSummaries(summaries)
	defer runUntilReturn(ctx, func(ctx context.Context) { collections.Run(ctx, log) })()
	a.UseLibrary(tapes)
	a.UseEjector(ejector)
	switcher := switchoff.New(switchoff.Config{Log: log, Store: st, Bus: bus, Drives: registry, Computers: agents, Settings: current.Get, Ready: steps.Done,
		Scan: func(ctx context.Context) (bool, *time.Time, error) {
			s, err := scanner.Status(ctx)
			return s.State != scan.Idle, s.NextAt, err
		}})
	a.UseSwitcher(switcher)
	a.UseDriveDevice(cfg.DriveDevice.Value)
	if o.Simulator != nil {
		a.UseDriveDevice(config.AnyDrive) // the simulated one is found in any case
	}
	a.UseBlankTapes(blank)
	a.UseCopies(copies)
	a.UseRestores(restores)
	a.UseRebuilds(rebuilds)
	a.UseMoves(moves)
	a.UseLabels(printing.New(st, bus, tapes, current))
	a.UseSetup(steps)
	a.UseRecovery(recovered)
	defer runUntilReturn(ctx, recovered.Run)()
	defer runUntilReturn(ctx, func(ctx context.Context) { a.WatchSetup(ctx, log) })()
	a.UseScanner(scanner)
	schedule := snapshotting.Schedule{Log: log, Collections: collections, Drives: registry}
	automatic := archiving.Automatic{Log: log, Bus: bus, Collections: collections, Drives: registry, Jobs: jobs, Also: []func(context.Context, *job.Engine) error{writes.AddSnapshotCopies, copies.Add, rebuilds.Add, moves.Tidy, schedule.Keep}}
	defer runUntilReturn(ctx, automatic.Run)()
	// After the jobs have started, which can end a job of the last process.
	defer runUntilReturn(ctx, ejector.Run)()
	defer runUntilReturn(ctx, switcher.Run)()
	defer runUntilReturn(ctx, marker.Run)()
	checked := make(chan struct{})
	defer runUntilReturn(ctx, func(ctx context.Context) {
		<-checked // a scan would make the mounts look slower than they are
		scanner.Run(ctx)
	})()
	if pictures != nil {
		a.UsePreviews(pictures)
		defer runUntilReturn(ctx, pictures.Run)()
	}
	defer runUntilReturn(ctx, func(ctx context.Context) {
		// In the background, because a share that does not answer takes a moment.
		if err := a.FirstStorageCheck(ctx); err != nil && ctx.Err() == nil {
			log.Error("cannot look at the storage folder", "err", err)
		}
		if err := a.FirstBufferCheck(ctx); err != nil && ctx.Err() == nil {
			log.Error("cannot look at the staging folder", "err", err)
		}
		close(checked)
		folders.Run(ctx)
	})()
	// A message that is under way does not delay the stop.
	notifier := notify.New(ctx, log, current.Get, cfg.Secrets)
	a.UseNotifier(notifier)
	teller := notices.Watcher{Log: log, Store: st, Bus: bus, Sender: notifier, Settings: current.Get, Ready: steps.Done, Events: a.Notices()}
	if o.Sender != nil {
		teller.Sender = o.Sender
	}
	defer runUntilReturn(ctx, teller.Run)()
	gate := access.NewGate(current.Get, a.CallerWithToken, cfg.Hosts.Value)
	return web.Serve(ctx, log, ln, Handler(gate, web.Routes(log, a, bus, o.Simulator), api.New(log, a, bus)))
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

// Handler combines the user interface and the API into one handler, behind gate.
func Handler(gate *access.Gate, ui *web.Mux, api *api.API) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", ui)
	mux.Handle("/api/", api)
	mux.Handle("/healthz", api)
	return web.EndSilentBodies(requestid.Middleware(gate.Middleware(mux)))
}
