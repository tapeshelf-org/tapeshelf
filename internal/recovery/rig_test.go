package recovery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// rig is a NAS with a drive and tapes, and one instance after the other that writes them with
// the real jobs and gets its catalog back from them.
type rig struct {
	*testing.T
	nas   string
	shelf *fake.Shelf
	drive *guarded
	room  int64 // that is free, or 0 for a lot
	env   []string
	// compares is true if the recovered catalog is compared with the NAS. Otherwise it is the
	// one of the tapes, to the last row.
	compares bool
	far      tape.Drive // the same drive through a connection, if it is in another computer
	*instance
}

// instance is a running tapeshelf with a data folder of its own.
type instance struct {
	data        string
	store       *store.Store
	bus         *events.Bus
	engine      *job.Engine
	library     *library.Library
	collections *collection.Collections
	scanner     *scan.Scanner
	setup       *setup.Setup
	recovery    *Recovery
	mover       *rebuilding.Mover
	again       chan struct{}
	rounds      int // how often it was started again by itself
	stop        func()
}

// guarded is the drive. While reading is true, nothing may change a tape.
type guarded struct {
	*fake.Drive
	t       *testing.T
	mu      sync.Mutex
	reading bool
	onMount func() // is called once, before the next mount
	// onCreate is called once, before the next file of the NAS is written to a tape.
	onCreate func()
	// onUnmount is called once, before the next volume is unmounted.
	onUnmount func()
}

// watched is a volume with onCreate and onUnmount.
type watched struct {
	tape.Volume
	g *guarded
}

// Unwrap lets tape.As find what is inside.
func (v *watched) Unwrap() tape.Volume { return v.Volume }

func (v *watched) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	if f := v.g.onCreate; f != nil && !ontape.Own(name) {
		v.g.onCreate = nil
		f()
	}
	return v.Volume.Create(ctx, name, modTime)
}

func (v *watched) Unmount() error {
	if f := v.g.onUnmount; f != nil {
		v.g.onUnmount = nil
		f()
	}
	return v.Volume.Unmount()
}

func (g *guarded) check(what string, harmless bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reading && !harmless {
		g.t.Errorf("the recovery %s a tape", what)
	}
}

func (g *guarded) Format(ctx context.Context, o tape.FormatOptions) error {
	g.check("formats", false)
	return g.Drive.Format(ctx, o)
}

func (g *guarded) Erase(ctx context.Context, cartridge string) error {
	g.check("erases", false)
	return g.Drive.Erase(ctx, cartridge)
}

func (g *guarded) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	g.check("mounts so that it can change", mode != tape.ReadWrite)
	if f := g.onMount; f != nil {
		g.onMount = nil
		f()
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil || g.onCreate == nil && g.onUnmount == nil {
		return v, err
	}
	return &watched{v, g}, nil
}

// with runs f in a bubble in June 2026, with an instance whose setup has ended, and a drive
// that is much faster than a real one.
func with(t *testing.T, f func(*rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)))
		r := &rig{T: t, nas: t.TempDir()}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drive = &guarded{Drive: drive, t: t}
		r.open(t.TempDir())
		setuptest.Done(t, r.store, r.bus)
		defer func() { r.close() }()
		f(r)
	})
}

func (r *rig) must(err error) {
	if err != nil {
		r.Helper()
		r.Fatal(err)
	}
}

// open starts an instance on a data folder.
func (r *rig) open(data string) {
	r.Helper()
	_, err := os.Stat(filepath.Join(data, store.FileName))
	r.instance = &instance{data: data, store: storetest.Open(r.T, data)}
	if err != nil {
		// All new stores of a test are copies of the same one, also the name of the library.
		storetest.OtherOwner(r, data)
	}
	r.start()
}

func (r *rig) config(log *slog.Logger, cfg *config.Config) Config {
	again := make(chan struct{}, 1)
	r.again = again
	return Config{
		Log: log, Bus: events.New(), Store: r.store, DataDir: r.data, Env: cfg,
		Free: func(string) (int64, error) {
			if r.room > 0 {
				return r.room, nil
			}
			return 1e12, nil
		},
		Again: func() { again <- struct{}{} },
	}
}

// seen is the drive as the instance has it.
func (r *rig) seen() tape.Drive {
	if r.far != nil {
		return r.far
	}
	return r.drive
}

// start is what server.Run does in a round, without the parts that have nothing to do here.
func (r *rig) start() {
	r.Helper()
	ctx, cancel := context.WithCancel(r.Context())
	log := slog.New(slog.DiscardHandler)
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(r.Output(), nil))
	}
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=" + r.data}, r.env...))
	r.must(err)
	c := r.config(log, cfg)
	c.Failed = Settle(ctx, c)
	s, st, bus := r.instance, r.store, c.Bus
	s.bus = bus
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: r.data, Settings: current.Get})
	r.must(err)
	files := catalog.New(st)
	folders := storage.New(storage.Config{Root: r.nas, Data: r.data, Log: log, Bus: bus})
	s.library, s.collections, s.setup = library.New(st, bus, current), collection.New(st, bus, folders), setup.New(st, bus)
	keep := func(context.Context) (filemeta.Keep, error) { return filemeta.Keep{}, nil }
	s.scanner = scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: files, Layout: s.collections.Layout, Arrange: s.collections.Arrange, Files: folders, Root: r.nas,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
		Keep:    keep,
	})
	list := &jobtest.Drives{}
	list.Set(r.seen())
	c.Drives = func() []drives.Drive {
		d, err := list.Get(r.drive.Info().Serial)
		if err != nil {
			return nil
		}
		return []drives.Drive{d}
	}
	if r.compares {
		c.Compare = func(ctx context.Context) error {
			_, err := s.scanner.Start(ctx, scan.Options{})
			return err
		}
	}
	c.Finished = func(one job.Record, volume string) (string, bool) { return s.engine.Finished(one, volume) }
	s.recovery = New(c, s.setup)
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: list, Explain: jobtest.Explain})
	blank, staging := blanktape.New(st, s.library, list), filepath.Join(r.data, "staging")
	writer := &ontape.Writer{Catalog: files, Backups: backups, TempDir: r.data, Program: "tapeshelf test", Keep: keep}
	write := archiving.New(archiving.Config{
		Log: log, Collections: s.collections, Catalog: files, Library: s.library, Drives: list, Folders: folders, Blank: blank,
		Writer: writer, Settings: current.Get, StorageDir: r.nas, StagingDir: staging,
	})
	s.engine.Register(archiving.Name, write)
	s.engine.Register(archiving.SnapshotName, write.Snapshots())
	rebuilds := rebuilding.Config{StorageDir: r.nas, Folders: folders, Config: relay.Config{
		Log: log, Store: st, Catalog: files, Library: s.library, Drives: list, Blank: blank, Writer: writer, Settings: current.Get, StagingDir: staging,
		Checking: checking.New(checking.Config{Log: log, Store: st, Bus: bus, Catalog: files, Library: s.library, Drives: list, Settings: current.Get}),
		Free:     func(string) (int64, error) { return 1e12, nil },
	}}
	s.mover = rebuilding.NewMover(rebuilds)
	s.engine.Register(rebuilding.MoveName, s.mover)
	s.engine.Register(rebuilding.Name, rebuilding.New(rebuilds))
	s.engine.Register(copying.Name, copying.New(rebuilds.Config))
	s.engine.Register(Name, &Kind{s.recovery, s.library})
	var running sync.WaitGroup
	running.Go(func() { s.scanner.Run(ctx) })
	running.Go(func() { s.recovery.Run(ctx) })
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel(); running.Wait() })
	r.wait(time.Second)
}

func (r *rig) close() {
	r.stop()
	r.must(r.store.Close())
}

// lose goes on with an empty data folder.
func (r *rig) lose() {
	r.Helper()
	r.close()
	r.insert(nil)
	r.drive.mu.Lock()
	r.drive.reading = true
	r.drive.mu.Unlock()
	r.open(r.TempDir())
}

// wait lets time pass on the fake clock, and starts the instance again if it asks for it.
func (r *rig) wait(d time.Duration) {
	r.Helper()
	time.Sleep(d)
	jobtest.Settle()
	select {
	case <-r.again:
		r.rounds++
		r.stop()
		r.start()
	default:
	}
}

// put writes files on the NAS and scans it. The first folder of a path is its collection.
func (r *rig) put(files map[string]string) {
	r.Helper()
	known, err := r.collections.List(r.Context())
	r.must(err)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		full := filepath.Join(r.nas, path)
		r.must(os.MkdirAll(filepath.Dir(full), 0o755))
		r.must(os.WriteFile(full, []byte(files[path]), 0o600))
		r.must(os.Chtimes(full, time.Now(), time.Now()))
		name, _, _ := strings.Cut(path, "/")
		if slices.ContainsFunc(known, func(c collection.Collection) bool { return c.Name == name }) {
			continue
		}
		kind, zero, copies := collection.Archive, int64(0), 1
		c, err := r.collections.Create(r.Context(), collection.Changes{
			Name: &name, Kind: &kind, Copies: &copies, Archive: &collection.ArchiveChanges{StartVolumeAt: &zero, KeepOpenAbove: &zero},
		}, []collection.NewFolder{{Path: filepath.Join(r.nas, name), IncludeSubfolders: true}})
		r.must(err)
		known = append(known, *c)
	}
	_, err = r.scanner.Start(r.Context(), scan.Options{})
	r.must(err)
	for range 100 {
		r.wait(time.Second)
		s, err := r.scanner.Status(r.Context())
		r.must(err)
		if s.State == scan.Idle {
			return
		}
	}
	r.Fatal("the scan does not end")
}

func (r *rig) blank() *fake.Tape {
	r.Helper()
	t, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20e6})
	r.must(err)
	return t
}

func (r *rig) insert(t *fake.Tape) {
	r.Helper()
	r.drive.AwaitStart()
	r.must(errors.Join(r.drive.Drive.Eject(), r.drive.Drive.TakeOut()))
	if t != nil {
		r.must(r.drive.Insert(t))
	}
	r.wait(time.Second)
}

// archive writes what waits of a collection to a tape, on another day.
func (r *rig) archive(collection string, t *fake.Tape) {
	r.Helper()
	r.wait(24 * time.Hour)
	r.insert(t)
	j, err := r.engine.Queue(r.Context(), archiving.Spec(collection, false))
	r.must(err)
	r.until(j.ID, job.Done)
}

// read reads the catalog from a tape with the job, and returns what the job says.
func (r *rig) read(t *fake.Tape) string {
	r.Helper()
	r.insert(t)
	j, err := r.engine.Queue(r.Context(), Spec())
	r.must(err)
	return r.until(j.ID, job.Done)
}

// until waits for a state of a job and returns everything that the user can read about it.
func (r *rig) until(id int64, state job.State) string {
	r.Helper()
	for range 20_000 {
		j, err := r.engine.Get(r.Context(), id)
		r.must(err)
		told := string(j.State)
		for _, s := range j.Steps {
			told += fmt.Sprintf("\n%s, with a warning: %t", s.Detail, s.Warning)
		}
		log, err := r.engine.Log(r.Context(), id)
		r.must(err)
		for _, l := range log {
			told += "\n" + l.Text
		}
		if j.State == state {
			r.wait(time.Second) // and now the instance can start again
			return told
		}
		if j.State == job.Stopped && j.Problem != nil {
			p, err := problem.Get(r.Context(), r.store.Read(), *j.Problem)
			r.must(err)
			if p.Kind == problem.OnlyCopy { // about older versions and old snapshots, which the NAS does not have
				_, err = r.engine.Answer(r.Context(), p.ID, problem.Continue, nil)
				r.must(err)
				continue
			}
		}
		if j.State.Finished() || j.State == job.Stopped {
			r.Fatalf("job %d does not become %s: %s", id, state, told)
		}
		time.Sleep(50 * time.Millisecond)
		jobtest.Settle()
	}
	r.Fatalf("job %d does not become %s", id, state)
	return ""
}

func (r *rig) says(told, part string) {
	r.Helper()
	if !strings.Contains(told, part) {
		r.Errorf("the job does not say %q:\n%s", part, told)
	}
}

// has checks what the page shows: whether the recovery goes on, and for each tape what the
// catalog has of it.
func (r *rig) has(needed bool, want string) State {
	r.Helper()
	s, err := r.recovery.State(r.Context())
	r.must(err)
	var got []string
	for _, t := range s.Tapes {
		got = append(got, t.ID+" "+string(t.Has))
	}
	if s.Needed != needed || strings.Join(got, ", ") != want || s.Problem != "" {
		r.Errorf("the recovery goes on: %t, with %q and the problem %q, want %t with %q", s.Needed, strings.Join(got, ", "), s.Problem, needed, want)
	}
	return s
}

// dump returns the rows of every table, as text.
func (r *rig) dump() map[string][]string { r.Helper(); return storetest.Dump(r, r.data) }

// rows returns what a query finds in the catalog.
func (r *rig) rows(query string) []string { r.Helper(); return storetest.Query(r, r.data, query) }

// trees is what is on the tapes.
func (r *rig) trees(tapes ...*fake.Tape) string {
	r.Helper()
	var all strings.Builder
	for _, t := range tapes {
		files, err := t.Files()
		r.must(err)
		for _, f := range files {
			content, err := t.ReadFile(f.Path)
			if err != nil {
				content = []byte(err.Error())
			}
			fmt.Fprintf(&all, "%s %s %v %d %x\n", t.ID(), f.Path, f.Position, f.Size, sha256.Sum256(content))
		}
	}
	return all.String()
}
