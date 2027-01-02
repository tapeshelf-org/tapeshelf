package archiving

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const (
	serial = "HU1"
	// capacity is that of the tapes. A sync follows after a twentieth of it.
	capacity = 2_000_000
)

// guard is the drive that the job gets. In every test, it checks the promises of the
// package comment at the last moment before something changes a tape.
type guard struct {
	*fake.Drive
	r *rig

	mu sync.Mutex
	// answer changes what the drive says, if it is set.
	answer func(*tape.Status)
	// listError is the answer of every mounted volume to List, if it is set.
	listError error
	// removeError is the same for Remove.
	removeError error
	// formatError is the answer to the next Format, if it is set.
	formatError error
	// uuid is what every mounted volume says, if it is set.
	uuid string
	// mountError gives the answer to every Mount, if it is set.
	mountError func(tape.MountMode) error
	// unmountError is asked after every volume was unmounted, if it is set.
	unmountError func() error
	formats      int
	// writing means that a volume is mounted for writing.
	writing bool
	// mounted is called in every Mount for writing that has worked, if it is set.
	mounted func()
	// lost is the tape that has no end of data, or nil. Nothing may be written to it any more.
	lost *fake.Tape
	// allowed is the cartridge for which the test has typed ERASE, until it was erased.
	allowed string
}

func (g *guard) Status(ctx context.Context) (tape.Status, error) {
	status, err := g.Drive.Status(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.answer != nil && err == nil && status.Tape != nil {
		changed := *status.Tape
		status.Tape = &changed
		g.answer(&status)
	}
	return status, err
}

// closed fails the test if the registry says that nothing more is written to a volume.
func (g *guard) closed(uuid, what string) {
	// This runs for each file that is written, so it asks only for the one tape.
	tapes, err := g.r.store.Read().ListTapesByUUID(context.Background(), []*string{&uuid})
	g.r.must(err)
	for _, known := range tapes {
		if known.FullAt != nil {
			g.r.t.Errorf("the job %s on the tape %d, which is closed", what, known.Number)
		}
	}
}

func (g *guard) set(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

func (g *guard) Format(ctx context.Context, opts tape.FormatOptions) error {
	g.set(func() { g.formats++ })
	if status, err := g.Drive.Status(ctx); err == nil && status.Tape != nil {
		if status.Tape.Content != tape.ContentBlank {
			g.r.t.Errorf("the job formats a tape with the content %q", status.Tape.Content)
		}
		for _, known := range g.r.tapes() {
			if known.Cartridge == status.Tape.Cartridge && known.Condition == library.OK {
				g.r.t.Errorf("the job formats the cartridge of %s", known.ID)
			}
			if known.Barcode == opts.Barcode {
				g.r.t.Errorf("the job uses the number %s twice", known.ID)
			}
		}
	}
	var failed error
	g.set(func() { failed, g.formatError = g.formatError, nil })
	if failed != nil {
		return failed
	}
	g.spares("formats")
	return g.Drive.Format(ctx, opts)
}

func (g *guard) Erase(ctx context.Context, cartridge string) error {
	var allowed bool
	g.set(func() { allowed, g.allowed = cartridge != "" && cartridge == g.allowed, "" })
	if !allowed {
		g.r.t.Errorf("the job erases the cartridge %q", cartridge)
		return errors.New("never")
	}
	return g.Drive.Erase(ctx, cartridge)
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	g.mu.Lock()
	refuse := g.mountError
	g.mu.Unlock()
	if refuse != nil {
		if err := refuse(mode); err != nil {
			return nil, err
		}
	}
	mount := g.Drive.Mount
	if g.r.spool != nil {
		mount = g.r.spool.Mount
	}
	if mode == tape.ReadWrite {
		g.spares("mounts for writing")
	}
	v, err := mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	var tell func()
	if g.set(func() { g.writing, tell = mode == tape.ReadWrite, g.mounted }); tell != nil && mode == tape.ReadWrite {
		tell()
	}
	return &guardedVolume{v, g}, nil
}

// spares fails the test if the tape in the drive has no end of data.
func (g *guard) spares(what string) {
	var lost *fake.Tape
	if g.set(func() { lost = g.lost }); lost != nil && lost.State().Drive != "" && !lost.State().Ejected {
		g.r.t.Errorf("the job %s a tape without an end of data", what)
	}
}

type guardedVolume struct {
	tape.Volume
	g *guard
}

// Unwrap lets tape.As find the spool.
func (v *guardedVolume) Unwrap() tape.Volume { return v.Volume }

func (v *guardedVolume) Info() tape.VolumeInfo {
	info := v.Volume.Info()
	v.g.mu.Lock()
	defer v.g.mu.Unlock()
	info.UUID = cmp.Or(v.g.uuid, info.UUID)
	return info
}

func (v *guardedVolume) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	v.g.closed(v.Volume.Info().UUID, "writes "+name)
	return v.Volume.Create(ctx, name, modTime)
}

func (v *guardedVolume) Unmount() error {
	err := v.Volume.Unmount()
	v.g.set(func() { v.g.writing = false })
	var fails func() error
	if v.g.set(func() { fails = v.g.unmountError }); fails != nil {
		err = errors.Join(err, fails())
	}
	return err
}

func (v *guardedVolume) List(ctx context.Context) ([]tape.File, error) {
	files, err := v.Volume.List(ctx)
	v.g.mu.Lock()
	defer v.g.mu.Unlock()
	return files, errors.Join(err, v.g.listError)
}

func (v *guardedVolume) Remove(name string) error {
	// Nothing that counts ever leaves a tape.
	f, err := v.Stat(name)
	if err == nil && !ontape.Own(name) {
		for _, known := range v.g.r.tapes() {
			if known.UUID != v.Info().UUID {
				continue
			}
			v.g.r.must(v.g.r.catalog.Recorded(context.Background(), known.Row, func(r catalog.Recorded) error {
				if r.Verified && r.Partition != "" && worktape.PlaceOf(r) == f.Position {
					v.g.r.t.Errorf("the job removes %s, which was read back", name)
				}
				return nil
			}))
		}
	}
	var refused error
	if v.g.set(func() { refused = v.g.removeError }); refused != nil {
		return refused
	}
	return v.Volume.Remove(name)
}

// rig is the hardware, a NAS and a server with one drive.
type rig struct {
	t     *testing.T
	nas   string
	shelf *fake.Shelf
	drive *guard
	watch *jobtest.Drive
	// tune changes the pipeline of the next server.
	tune func(*pipeline.Options)
	// source, if it is set, replaces how files are read, and beforeSave is asked before
	// every commit of the job.
	source     func(file string, real pipeline.Source) pipeline.Source
	beforeSave func() error
	// capacity is what the plan takes for that of a new tape. 0 is that of LTO-5, so the job
	// learns only from the volume how small it is.
	capacity int64
	// mounts changes what is mounted on the NAS, if it is set.
	mounts func([]storage.Place) []storage.Place
	// readFolder is asked before a folder on the NAS is read, if it is set.
	readFolder func(ctx context.Context, folder string) error
	// automatic lets the next server add jobs by itself.
	automatic bool
	// previews are those of the next server, or nil.
	previews Previews
	// env are settings of the next server, such as "TAPESHELF_KEEP_MIME=false".
	env []string
	log serverLog
	// asks means that the test answers the question only_copy itself; see follow.
	asks bool
	// staging is the staging folder, if it must be there from the beginning.
	staging string
	// cuts is how often the power was gone, so how often the computer was started.
	cuts int
	// atCut is called by loseEnd while the power is off, if it is set.
	atCut func()
	// spool is around the drive, or nil.
	spool *jobtest.SpooledDrive
	// far is the drive as it is at the other end of a connection, or nil.
	far tape.Drive
	*server
}

// server is one process. A test can stop it and start another one.
type server struct {
	store       *store.Store
	config      *config.Config
	bus         *events.Bus
	engine      *job.Engine
	catalog     *catalog.Catalog
	library     *library.Library
	collections *collection.Collections
	scanner     *scan.Scanner
	drives      *jobtest.Drives
	finder      *blanktape.Finder
	kind        *Kind
	flows       *buffer.Records
	stop        func()
}

// endings are the ways in which a tape can end earlier than it says.
func endings(tp *fake.Tape) map[string]func(int64) error {
	return map[string]func(int64) error{"full": tp.EndAt, "full without warning": tp.EndWithoutWarningAt, "damaged": tp.FailWritesAt}
}

// thorough is true in the tier scale, where every test runs all its cases.
var thorough bool

// cases returns all cases in the tier scale, and else only a few. Each takes about a second with
// the race detector, and the package has a limit; see "Test budget" in AGENTS.md.
func cases[T any](all []T, few ...T) []T {
	if thorough {
		return all
	}
	return few
}

// TestMain limits how many tests run at once, and on how many processors. Each test has many
// goroutines that wake each other. More processors than these mostly look for work, which
// other packages need at the same time, and the tests here are not done any sooner.
//
// A server here has two connections that read, not one for each processor. Each connection reads
// the schema and compiles every statement anew, and a test starts several servers. With two of them,
// readers still run at the same time.
func TestMain(m *testing.M) {
	const most = 12
	flag.Parse()
	parallel := flag.Lookup("test.parallel")
	if n, err := strconv.Atoi(parallel.Value.String()); err == nil && n > most {
		if err := parallel.Value.Set(strconv.Itoa(most)); err != nil {
			panic(err)
		}
	}
	runtime.GOMAXPROCS(min(most, runtime.GOMAXPROCS(0)))
	store.Readers = 2
	os.Exit(m.Run())
}

// with runs f in a bubble with a drive that is speed times as fast as a real one.
func with(t *testing.T, speed float64, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { inBubble(t, speed, jobtest.Everywhere, f) })
}

// withSpool is with for a drive that has a spool with room for size bytes, if that is not 0.
func withSpool(t *testing.T, speed float64, size int64, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { inBubble(t, speed, size, f) })
}

// inBubble is the body of both. The rules of tools/testbudget see a bubble only in a function that
// calls synctest.Test itself.
func inBubble(t *testing.T, speed float64, size int64, f func(*testing.T, *rig)) {
	inBubbleWith(t, fake.DriveOptions{Speed: speed}, size, f)
}

// inBubbleWith is inBubble for a drive of a certain kind.
func inBubbleWith(t *testing.T, opts fake.DriveOptions, size int64, f func(*testing.T, *rig)) {
	opts.Serial, opts.Generation = serial, 5
	r := &rig{t: t, nas: t.TempDir()}
	var err error
	r.shelf, err = fake.Open(t.TempDir())
	r.must(err)
	drive, err := r.shelf.AddDrive(opts)
	r.must(err)
	r.drive = &guard{Drive: drive, r: r}
	r.watch = jobtest.Watch(r.drive)
	if size > 0 {
		r.spool = jobtest.WithSpool(t, drive, size, slog.New(slog.NewTextHandler(&r.log, nil)))
	}
	r.tune = func(o *pipeline.Options) { o.Buffer, o.Block = 4_000_000, 10_000 }
	r.start(storetest.New(t))
	defer func() {
		r.stop()
		if r.spool != nil {
			r.spool.Free()
		}
	}()
	f(t, r)
}

// known lets the job know from the beginning how small the tapes are.
func (r *rig) known() { r.capacity, r.kind.capacity = capacity, capacity }

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// serverLog collects what the servers log.
type serverLog struct {
	mu   sync.Mutex
	text strings.Builder
}

func (l *serverLog) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *serverLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// nasFolders is the storage folder with other mounts.
type nasFolders struct {
	*storage.Folders
	r *rig
}

func (f nasFolders) Places(ctx context.Context) ([]storage.Place, error) {
	places, err := f.Folders.Places(ctx)
	if f.r.mounts != nil {
		places = f.r.mounts(slices.Clone(places))
	}
	return places, err
}

func (f nasFolders) ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error) {
	if f.r.readFolder != nil {
		if err := f.r.readFolder(ctx, folder); err != nil {
			return nil, err
		}
	}
	return f.Folders.ReadFolder(ctx, at, folder)
}

// catalogCopy stands for the copy of the catalog on a tape, which would take a fifth of the time
// of all tests here. It has about the size of a real one. The tests of ontape and those in
// test/e2e look at the real one.
type catalogCopy struct{ *backup.Backups }

func (catalogCopy) Export(_ context.Context, w io.Writer) error {
	_, err := w.Write(make([]byte, 27_000))
	return err
}

// start starts a server on st.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	log, bus := slog.New(slog.NewTextHandler(&r.log, nil)), events.New()
	data := r.t.TempDir()
	cfg, err := config.Load(append([]string{"TAPESHELF_DATA_DIR=" + data}, r.env...))
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: data, Settings: current.Get})
	r.must(err)
	folders := storage.New(storage.Config{Root: r.nas, Data: data, Log: log, Bus: bus})
	s := &server{store: st, config: cfg, bus: bus, catalog: catalog.New(st), library: library.New(st, bus, current), drives: &jobtest.Drives{}}
	s.collections = collection.New(st, bus, folders)
	setuptest.Done(r.t, st, bus)
	keep := func(ctx context.Context) (filemeta.Keep, error) {
		now, err := current.Get(ctx)
		return filemeta.KeepOf(now.Catalog), err
	}
	s.scanner = scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: s.catalog, Layout: s.collections.Layout, Arrange: s.collections.Arrange, Files: folders, Root: r.nas,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
		Keep:    keep,
	})
	if r.spool != nil {
		r.spool.Free()
	}
	s.drives.Set(r.watch)
	if r.far != nil {
		s.drives.Set(r.far)
	}
	writer := &ontape.Writer{Catalog: s.catalog, Backups: backups, TempDir: data, Program: "tapeshelf test", Keep: keep}
	if !thorough {
		writer.Backups = catalogCopy{backups}
	}
	s.finder = blanktape.New(st, s.library, s.drives)
	s.flows = buffer.New(log, st, bus, func(context.Context) string { return "device sdb" })
	s.kind = New(Config{
		Log: log, Collections: s.collections, Catalog: s.catalog, Library: s.library, Drives: s.drives, Folders: nasFolders{folders, r},
		Blank:    s.finder,
		Writer:   writer,
		Previews: r.previews,
		Scanner:  s.scanner,
		Flows:    s.flows,
		Settings: current.Get, StorageDir: r.nas, StagingDir: cmp.Or(r.staging, filepath.Join(data, "staging")), Boot: fmt.Sprint("boot ", r.cuts),
	})
	s.kind.tune, s.kind.capacity = r.tune, r.capacity
	disk := s.kind.source
	s.kind.source = func(d pipeline.Disk) pipeline.Source {
		if r.source != nil {
			file, err := filepath.Rel(r.nas, d.Path)
			r.must(err)
			return r.source(filepath.ToSlash(file), disk(d))
		}
		return disk(d)
	}
	s.kind.beforeSave = func() error {
		if r.beforeSave != nil {
			return r.beforeSave()
		}
		return nil
	}
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: s.drives, Explain: jobtest.Explain})
	s.engine.Register(Name, s.kind)
	s.engine.Register(SnapshotName, s.kind.Snapshots())
	s.engine.Register(SnapshotCopyName, s.kind.SnapshotCopies())
	s.stop = cancel
	r.server = s
	scanned := make(chan struct{})
	go func() { defer close(scanned); s.scanner.Run(ctx) }()
	r.must(s.engine.Start(ctx))
	added := make(chan struct{})
	go func() {
		defer close(added)
		if r.automatic {
			a := Automatic{Log: log, Bus: bus, Collections: s.collections, Drives: s.drives, Jobs: s.engine, Also: []func(context.Context, *job.Engine) error{s.kind.AddSnapshotCopies}}
			a.Run(ctx)
		}
	}()
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel(); <-scanned; <-added })
	r.wait(time.Second)
}

// look lets the methods of the rig read the database that the next server will find.
func (r *rig) look(found *store.Store) {
	r.t.Helper()
	r.must(r.store.Close())
	current, err := settings.Open(r.t.Context(), r.config, found)
	r.must(err)
	r.store, r.catalog, r.library = found, catalog.New(found), library.New(found, r.bus, current)
}

// cutPower turns off the drive and the server, and returns what the next one will find.
func (r *rig) cutPower() (found *store.Store) {
	r.t.Helper()
	r.drive.OnPowerOff(func() { found = storetest.AfterCrash(r.t, r.store) })
	r.drive.PowerOff()
	r.stop()
	r.cuts++
	r.drive.OnPowerOff(nil)
	r.look(found)
	r.drive.PowerOn()
	if r.spool != nil {
		r.spool.Restart()
	}
	return found
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

func (r *rig) path(name string) string { return filepath.Join(r.nas, filepath.FromSlash(name)) }

// replace gives a file on the NAS another content of a size. Nobody can see that from outside
// if keep is true.
func (r *rig) replace(name string, size int, keep bool) {
	r.t.Helper()
	before, err := os.Stat(r.path(name))
	r.must(err)
	content := make([]byte, size)
	rand.NewChaCha8(sha256.Sum256(fmt.Append(nil, name, time.Now()))).Read(content)
	r.write(name, content)
	if keep {
		r.must(os.Chtimes(r.path(name), before.ModTime(), before.ModTime()))
	}
}

// put writes a file of a size to the NAS, with a content that follows from its name.
func (r *rig) put(name string, size int) {
	r.t.Helper()
	content := make([]byte, size)
	rand.NewChaCha8(sha256.Sum256([]byte(name))).Read(content)
	r.write(name, content)
}

func (r *rig) write(name string, content []byte) {
	r.t.Helper()
	r.must(os.MkdirAll(filepath.Dir(r.path(name)), 0o755))
	r.must(os.WriteFile(r.path(name), content, 0o600))
	r.must(os.Chtimes(r.path(name), time.Now(), time.Now()))
}

// item puts an item with one large and some small files into a folder.
func (r *rig) item(name string) {
	r.t.Helper()
	r.put(name+"/large", 150_000)
	r.put(name+"/a", 700)
	r.put(name+"/b", 3000)
	r.put(name+"/empty", 0)
}

// collect creates a collection of a folder with the same name.
func (r *rig) collect(name string) string {
	r.t.Helper()
	kind := collection.Archive
	zero, below := int64(0), int64(50_000)
	c, err := r.collections.Create(r.t.Context(), collection.Changes{
		Name: &name, Kind: &kind, Archive: &collection.ArchiveChanges{StartVolumeAt: &zero, KeepOpenAbove: &zero, PackBelow: &below},
	}, []collection.NewFolder{{Path: r.path(name), IncludeSubfolders: true}})
	r.must(err)
	return c.ID
}

func (r *rig) setThreshold(slug string, bytes int64) {
	r.t.Helper()
	c := must(r.collections.Get(r.t.Context(), slug))
	must(r.collections.Update(r.t.Context(), slug, c.Version, collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: &bytes}}))
}

func (r *rig) scan() {
	r.t.Helper()
	_, err := r.scanner.Start(r.t.Context(), scan.Options{})
	r.must(err)
	for range 100 {
		r.wait(time.Second)
		s, err := r.scanner.Status(r.t.Context())
		r.must(err)
		if s.State == scan.Idle {
			return
		}
	}
	r.t.Fatal("the scan does not end")
}

func (r *rig) blank() *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.must(err)
	return tp
}

// insert puts a tape into the drive, in place of one that is there. nil leaves it empty.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	if r.spool != nil {
		r.spool.Free()
	}
	r.drive.AwaitStart()
	r.must(r.drive.Drive.Eject())
	if tp != nil {
		r.must(r.drive.Insert(tp))
	}
}

func (r *rig) queue(slug string) int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), Spec(slug, false))
	r.must(err)
	return j.ID
}

func (r *rig) get(id int64) *job.Job { r.t.Helper(); return jobtest.Get(r.t, r.engine, id) }

// follow calls done with the job now and after every change of its state or step, until
// done returns true or two hours are over. It returns the last job.
//
// The owner agrees that a job adds to a tape with files that exist nowhere else, unless the test looks at that question
// itself. Here, such files are older versions, old snapshots, and what a test has changed or deleted on the NAS.
func (r *rig) follow(id int64, done func(*job.Job) bool) *job.Job {
	r.t.Helper()
	return jobtest.Follow(r.t, r.engine, r.bus, id, 2*time.Hour, func(j *job.Job) bool {
		if r.asks || j.State != job.Stopped || j.Problem == nil || r.problem(id).Kind != problem.OnlyCopy {
			return done(j)
		}
		r.answer(id, problem.Continue)
		return false
	})
}

// agrees says before the job begins what follow answers, for a test that waits for the drive and not for the job.
func (r *rig) agrees(number string) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.AgreeToAdd(number) }))
}

// until waits for a state, or for the step that is called by that name to run.
func (r *rig) until(id int64, what string) *job.Job {
	r.t.Helper()
	there := func(j *job.Job) bool {
		return string(j.State) == what || j.State == job.Running && current(j).Name == what
	}
	j := r.follow(id, func(j *job.Job) bool { return there(j) || j.State.Finished() || j.State == job.Stopped })
	if !there(j) {
		r.t.Fatalf("the job does not reach %q: %s\n%s", what, summary(j), r.lines(id))
	}
	return j
}

// untilNext waits for the moment when the job is done or asks for the next blank tape. If it
// has stopped because of a tape, the answer is to take another one, and after a power cut it
// is to go on.
func (r *rig) untilNext(id int64) *job.Job {
	r.t.Helper()
	next := func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped || asksForBlank(j) }
	j := r.follow(id, next)
	if j.State == job.Stopped && j.Problem != nil && r.problem(id).Kind == problem.PowerCut {
		r.answer(id, problem.Continue)
		j = r.follow(id, next)
	}
	if j.State == job.Stopped && j.Problem != nil {
		if kind := r.problem(id).Kind; kind == problem.WriteError || kind == problem.VerifyFailed {
			r.answer(id, problem.UseBlankTape)
			j = r.follow(id, next)
		}
	}
	if j.State != job.Done && !asksForBlank(j) {
		r.t.Fatalf("the job is %s\n%s", summary(j), r.lines(id))
	}
	return j
}

// problem returns the open problem of a job.
func (r *rig) problem(id int64) *problem.Problem {
	r.t.Helper()
	j := r.get(id)
	if j.Problem == nil {
		r.t.Fatalf("the job has no problem: %s\n%s", summary(j), r.lines(id))
	}
	p, err := problem.Get(r.t.Context(), r.store.Read(), *j.Problem)
	r.must(err)
	if p.Job != id || p.ResolvedAt != nil || p.Message == "" {
		r.t.Errorf("the problem of job %d is %+v", id, p)
	}
	return p
}

// answer is what App.ResolveProblem does.
func (r *rig) answer(id int64, action string) {
	r.t.Helper()
	p := r.problem(id)
	r.must(p.Check(action))
	must(r.engine.Answer(r.t.Context(), p.ID, action, nil))
}

// asksForBlank says whether a blank tape is an answer. It also is if the format was interrupted:
// then the job asks for ERASE or another tape.
func asksForBlank(j *job.Job) bool {
	return j.State == job.Waiting && (j.Wait.Reason == job.ReasonBlankTape || j.Wait.Reason == job.ReasonDecision)
}

// finish gives the job a blank tape whenever it asks for one, until it is done.
func (r *rig) finish(id int64) *job.Job {
	r.t.Helper()
	for range 20 {
		j := r.untilNext(id)
		if j.State == job.Done {
			return j
		}
		r.insert(r.blank())
		r.follow(id, func(j *job.Job) bool { return !asksForBlank(j) })
	}
	r.t.Fatalf("the job takes one tape after the other\n%s", r.lines(id))
	return nil
}

func current(j *job.Job) job.Step {
	for _, s := range j.Steps {
		if s.State != job.StepDone {
			return s
		}
	}
	return j.Steps[len(j.Steps)-1]
}

func summary(j *job.Job) string {
	text := string(j.State)
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s", s.Name, s.State)
	}
	return text + ": " + current(j).Detail
}

func (r *rig) lines(id int64) string { r.t.Helper(); return jobtest.Lines(r.t, r.engine, id) }

func (r *rig) tapes() []library.Tape {
	r.t.Helper()
	all, err := r.library.Tapes(context.Background())
	r.must(err)
	return all
}

// waiting returns the files of a collection that no tape has for certain.
func (r *rig) waiting(slug string) (paths []string) {
	r.t.Helper()
	var all []catalog.Collection
	r.must(r.store.ReadTx(r.t.Context(), func(q *gen.Queries) (err error) {
		all, err = catalog.In(r.t.Context(), q).Collections()
		return err
	}))
	for _, c := range all {
		if c.Slug != slug {
			continue
		}
		root, err := r.catalog.Folder(r.t.Context(), c.ID, "")
		r.must(err)
		for _, f := range catalogtest.All(r.t, 1000, func(p paging.Request) (paging.Page[catalog.File], error) {
			return r.catalog.WaitingFiles(r.t.Context(), root.ID, p)
		}) {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

func (r *rig) entries(row int64) []catalog.TapeEntry {
	r.t.Helper()
	return catalogtest.TapeEntries(r.t, r.store, row)
}

// onTape is what the comparison of a tape has found.
type onTape struct {
	claimed int // files on the tape that the catalog has there
	pieces  int // of them, those of files that are larger than a tape
	unknown []string
}

// compare fails the test for everything that the catalog claims about the tapes of a
// collection and that is not so, and for everything that counts twice. It returns what it has
// found on each of them.
func (r *rig) compare(slug string) map[string]onTape {
	r.t.Helper()
	found := map[string]onTape{}
	parts := map[catalog.SHA256][]byte{} // what counts as read back of each content
	for _, known := range r.tapes() {
		if known.Collection != slug {
			continue
		}
		i := slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == known.UUID })
		if i < 0 {
			r.t.Errorf("no tape has the volume of %s", known.ID)
			continue
		}
		tp := r.shelf.Tapes()[i]
		files, err := tp.Files()
		r.must(err)
		claimed := map[string]bool{}
		pieces := 0
		for _, e := range r.entries(known.Row) {
			l := e.Location
			at := slices.IndexFunc(files, func(f tape.File) bool {
				if l.Partition == "" {
					return f.Size == 0 && ontape.Original(f.Path) == e.File.Path
				}
				return f.Position == tape.Position{Partition: l.Partition, Block: l.Block}
			})
			if at < 0 {
				r.t.Errorf("%s does not have %q, which the catalog has there with verified %v", known.ID, e.File.Path, l.VerifiedAt)
				continue
			}
			content, err := tp.ReadFile(files[at].Path)
			if err == nil && l.Offset+l.Size > int64(len(content)) {
				err = errors.New("it is too short")
			}
			v := slices.IndexFunc(e.File.Versions, func(v catalog.Version) bool { return v.N == e.N })
			if err == nil && v < 0 {
				err = errors.New("it has a version that nobody knows")
			}
			if err == nil {
				got := content[l.Offset : l.Offset+l.Size]
				switch want := e.File.Versions[v].SHA256; {
				case l.Size < e.File.Versions[v].Size:
					pieces++
					want = l.PartSHA256
					fallthrough
				default:
					if sha256.Sum256(got) != *want {
						err = errors.New("it has another content")
					}
				}
				if whole := e.File.Versions[v]; l.Readable && l.Size > 0 {
					so := parts[*whole.SHA256]
					if int64(len(so)) != l.PartOffset {
						r.t.Errorf("%s has %d bytes of %s from %d on, and there are %d before", known.ID, l.Size, e.File.Path, l.PartOffset, len(so))
					}
					so = append(slices.Clip(so), got...)
					parts[*whole.SHA256] = so
					if int64(len(so)) == whole.Size && sha256.Sum256(so) != *whole.SHA256 {
						r.t.Errorf("the parts of %s are not the file", e.File.Path)
					}
				}
			}
			if err != nil && l.VerifiedAt != nil {
				r.t.Errorf("%s: %s, which counts as archived: %v", known.ID, e.File.Path, err)
			}
			claimed[files[at].Path] = true
		}
		f := onTape{claimed: len(claimed), pieces: pieces}
		for _, file := range files {
			if !claimed[file.Path] && !ontape.Own(file.Path) {
				f.unknown = append(f.unknown, file.Path)
			}
		}
		found[known.ID] = f
	}
	return found
}

// described fails the test unless the tapes of a collection describe themselves with
// exactly the files that they have. Those in old had no room for a new description, so they
// keep the one from before: it has only files that are there, and the tape is full. One without an end of data
// has what was there at its last unmount.
func (r *rig) described(slug string, old ...string) {
	r.t.Helper()
	for _, known := range r.tapes() {
		i := slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == known.UUID })
		if known.Collection != slug || i < 0 || known.NoEndAt != nil {
			continue
		}
		v := shelved{r.shelf.Tapes()[i]}
		folder, err := ontape.Open(r.t.Context(), v)
		if err == nil {
			err = folder.Check(r.t.Context())
			// Also of an old one, because the job for that has recorded it.
			if known.OwnBytes == nil || *known.OwnBytes != folder.OwnBytes() {
				r.t.Errorf("the catalog does not have the %d bytes of the description of %s", folder.OwnBytes(), known.ID)
			}
		}
		if err != nil {
			r.t.Errorf("%s: %v", known.ID, err)
			continue
		}
		names := map[string]bool{}
		r.must(folder.Manifest(r.t.Context(), func(l ontape.Line) error { names[l.Name] = true; return nil }))
		files, err := v.Files()
		r.must(err)
		kept := slices.Contains(old, known.ID)
		if kept && !known.Full {
			r.t.Errorf("%s keeps its old description, and is not full", known.ID)
		}
		for _, f := range files {
			if !ontape.Own(f.Path) && !names[f.Path] && !kept {
				r.t.Errorf("the manifest of %s does not have %q", known.ID, f.Path)
			}
			delete(names, f.Path)
		}
		if len(names) > 0 {
			r.t.Errorf("the manifest of %s has %v, which are not on the tape", known.ID, names)
		}
	}
}

// shelved lets ontape read a tape without a drive.
type shelved struct{ *fake.Tape }

func (t shelved) Stat(name string) (tape.File, error) {
	files, err := t.Files()
	if i := slices.IndexFunc(files, func(f tape.File) bool { return f.Path == name }); i >= 0 {
		return files[i], nil
	}
	return tape.File{}, errors.Join(err, fs.ErrNotExist)
}

func (t shelved) Open(_ context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	content, err := t.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if length == tape.ToEnd {
		length = int64(len(content)) - offset
	}
	return io.NopCloser(bytes.NewReader(content[offset : offset+length])), nil
}

// print returns a checksum of everything that is on a tape and in its chip.
func (r *rig) print(tp *fake.Tape) string { r.t.Helper(); return jobtest.Checksum(r.t, tp) }
