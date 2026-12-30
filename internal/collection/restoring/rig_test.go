package restoring

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const capacity = 20_000_000

// guard is the drive that the job gets. In every test, it checks that nothing changes a tape,
// and counts what is read.
type guard struct {
	*fake.Drive
	t *testing.T

	mu   sync.Mutex
	read int64
	// mountError is the answer to Mount, if it is set.
	mountError error
	// listError is that to List of every volume.
	listError error
	// spot is a place that cannot be read, by the name of a file. What is after it can.
	spot  map[string]int64
	wrong int // what the history of the drive gets, see drives.ReadWrong
}

func (g *guard) Format(context.Context, tape.FormatOptions) error {
	g.t.Error("the job formats a tape")
	return errors.New("never")
}

func (g *guard) Erase(context.Context, string) error {
	g.t.Error("the job erases a tape")
	return errors.New("never")
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode != tape.ReadOnly {
		g.t.Error("the job mounts a tape so that it can change")
	}
	g.mu.Lock()
	fails := g.mountError
	g.mu.Unlock()
	if fails != nil {
		return nil, fails
	}
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &counted{v, g}, nil
}

func (g *guard) ReadWrong() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.wrong++
}

func (g *guard) bytes() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.read
}

type counted struct {
	tape.Volume
	g *guard
}

func (v *counted) List(ctx context.Context) ([]tape.File, error) {
	v.g.mu.Lock()
	fails := v.g.listError
	v.g.mu.Unlock()
	if fails != nil {
		return nil, fails
	}
	return v.Volume.List(ctx)
}

func (v *counted) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	r, err := v.Volume.Open(ctx, name, offset, length)
	if err != nil {
		return nil, err
	}
	return &countedReader{r, v.g, name, offset}, nil
}

type countedReader struct {
	io.ReadCloser
	g    *guard
	name string
	at   int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	r.g.mu.Lock()
	bad, ok := r.g.spot[r.name]
	r.g.mu.Unlock()
	if ok && r.at <= bad {
		if p = p[:min(int64(len(p)), bad-r.at)]; len(p) == 0 {
			return 0, tape.ErrMedia
		}
	}
	n, err := r.ReadCloser.Read(p)
	r.at += int64(n)
	r.g.mu.Lock()
	defer r.g.mu.Unlock()
	r.g.read += int64(n)
	return n, err
}

// rig is the hardware, a NAS and a server with one drive.
type rig struct {
	t     *testing.T
	nas   string
	shelf *fake.Shelf
	drive *guard
	// mounts changes what is mounted on the NAS, and free what is free there, if they are set.
	mounts func([]storage.Place) []storage.Place
	free   func() int64
	// owner is the user to whom all files belong on the NAS, if it is not 0, and denied is what
	// the system refuses for new folders.
	owner  uint32
	denied map[string]int64
	// reached is called in the job; see Kind. It can change at any time.
	mu      sync.Mutex
	reached func(context.Context, string) error
	hands   int
	kind    *Kind
	makes   tape.Generation // of the tapes that are made by hand, or 0 for LTO-5
	*server
}

type server struct {
	store       *store.Store
	config      *config.Config
	bus         *events.Bus
	engine      *job.Engine
	catalog     *catalog.Catalog
	library     *library.Library
	collections *collection.Collections
	scanner     *scan.Scanner
	stop        func()
}

// with runs f in a bubble with a drive that is much faster than a real one.
func with(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, nas: t.TempDir()}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drive = &guard{Drive: drive, t: t}
		r.start(storetest.New(t))
		defer func() { r.stop() }()
		f(t, r)
	})
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// nasFolders is the storage folder with other mounts and another size.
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
	entries, err := f.Folders.ReadFolder(ctx, at, folder)
	for i := range entries {
		if f.r.owner != 0 {
			entries[i].Owner.UID = f.r.owner
		}
	}
	return entries, err
}

func (f nasFolders) Create(ctx context.Context, at storage.Place, temporary string, how storage.Creation) (*storage.NewFile, error) {
	n, err := f.Folders.Create(ctx, at, temporary, how)
	if n != nil && f.r.denied != nil {
		n.Refused, f.r.denied = f.r.denied, nil
	}
	return n, err
}

func (f nasFolders) Destination(ctx context.Context, folder string) (string, storage.Place, error) {
	to, at, err := f.Folders.Destination(ctx, folder)
	if err == nil && f.r.mounts != nil {
		places, err := f.Places(ctx)
		if err != nil {
			return "", at, err
		}
		at, _ = storage.PlaceOf(places, to)
	}
	return to, at, err
}

func (f nasFolders) FreeBytes(ctx context.Context, at storage.Place) (int64, error) {
	if f.r.free != nil {
		return f.r.free(), nil
	}
	return f.Folders.FreeBytes(ctx, at)
}

// registry lists the drives with what is in them, as the real one does.
type registry struct{ *jobtest.Drives }

func (d registry) List() (list []drives.Drive) {
	for _, one := range d.Drives.List() {
		if got, err := d.Get(one.Serial); err == nil {
			one = got
		}
		list = append(list, one)
	}
	return list
}

// start starts a server on st.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	log, bus := slog.New(slog.DiscardHandler), events.New()
	data := r.t.TempDir()
	// The NAS is the storage folder, so the backups of the catalog are below it, as they are by
	// default.
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + data, "TAPESHELF_STORAGE_DIR=" + r.nas, "TAPESHELF_KEEP_OWNER=true", "TAPESHELF_KEEP_XATTRS=true"})
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	folders := storage.New(storage.Config{Root: r.nas, Data: data, Log: log, Bus: bus})
	s := &server{store: st, config: cfg, bus: bus, catalog: catalog.New(st), library: library.New(st, bus, current)}
	s.collections = collection.New(st, bus, folders)
	setuptest.Done(r.t, st, bus)
	s.scanner = scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: s.catalog, Layout: s.collections.Layout, Arrange: s.collections.Arrange, Files: nasFolders{folders, r}, Root: r.nas,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
		Keep: func(ctx context.Context) (filemeta.Keep, error) {
			now, err := current.Get(ctx)
			return filemeta.KeepOf(now.Catalog), err
		},
	})
	list := &jobtest.Drives{}
	list.Set(r.drive)
	kind := New(Config{
		Log: log, Store: st, Collections: s.collections, Catalog: s.catalog, Library: s.library, Drives: registry{list},
		Folders: nasFolders{folders, r}, Settings: current.Get, StorageDir: r.nas,
	})
	kind.tune = func(o *pipeline.Options) { o.Buffer, o.Block = 1_000_000, 10_000 }
	kind.reached = func(ctx context.Context, moment string) error {
		r.mu.Lock()
		f := r.reached
		r.mu.Unlock()
		if f != nil {
			return f(ctx, moment)
		}
		return nil
	}
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: list, Explain: func(err error) *fault.Error {
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return f
		}
		return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
	}})
	s.engine.Register(Name, kind)
	r.kind = kind
	r.server = s
	scanned := make(chan struct{})
	go func() { defer close(scanned); s.scanner.Run(ctx) }()
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel(); <-scanned })
	r.wait(time.Second)
}

func (r *rig) onReached(f func(context.Context, string) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reached = f
}

// crash ends the server as a power cut does, at this moment. The job calls it.
func (r *rig) crash() (restart func()) {
	found := storetest.AfterCrash(r.t, r.store)
	return func() {
		r.drive.PowerOff()
		r.stop()
		r.must(r.store.Close())
		r.drive.PowerOn()
		r.start(found)
	}
}

// restart ends the server as a user does, and starts the next one.
func (r *rig) restart() {
	r.t.Helper()
	r.stop()
	r.start(r.store)
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

func (r *rig) path(name string) string { return filepath.Join(r.nas, filepath.FromSlash(name)) }

// noise is a content that follows from a name.
func noise(name string, size int) []byte {
	content := make([]byte, size)
	rand.NewChaCha8(sha256.Sum256([]byte(name))).Read(content)
	return content
}

// day is when the files of the tests were changed.
var day = time.Date(2019, 5, 4, 3, 2, 1, 123456789, time.UTC)

func (r *rig) put(name string, size int) { r.t.Helper(); r.write(name, noise(name, size), day) }

func (r *rig) write(name string, content []byte, at time.Time) {
	r.t.Helper()
	r.must(os.MkdirAll(filepath.Dir(r.path(name)), 0o755))
	r.must(os.WriteFile(r.path(name), content, 0o640))
	r.must(os.Chmod(r.path(name), 0o640))
	r.must(os.Chtimes(r.path(name), at, at))
}

// collect creates a collection of a folder with the same name.
func (r *rig) collect(name string) string { r.t.Helper(); return r.collectAs(name, collection.Archive) }

func (r *rig) collectAs(name string, kind collection.Kind) string {
	r.t.Helper()
	c, err := r.collections.Create(r.t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: r.path(name), IncludeSubfolders: true}})
	r.must(err)
	return c.ID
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

// known returns a file as the catalog has it.
func (r *rig) known(name string) (f gen.File) {
	r.t.Helper()
	dir, base := filepath.Split(name)
	for _, c := range []int64{1, 2} {
		folder, err := r.catalog.FindFolder(r.t.Context(), c, strings.TrimSuffix(dir, "/"))
		if err != nil || folder.ID == 0 {
			continue
		}
		if f, err = r.store.Read().FindFile(r.t.Context(), gen.FindFileParams{DirID: folder.ID, Name: base}); err == nil {
			return f
		}
	}
	r.t.Fatalf("the catalog does not have %s", name)
	return f
}

// hand writes tapes in place of a job.
type hand struct {
	r       *rig
	volume  tape.Volume
	entries []catalog.Written
	names   []string
	// unverified means that nobody reads the tape back.
	unverified bool
}

// tape makes a tape of a volume with what f puts on it, and takes it out of the drive.
func (r *rig) tape(slug string, volume, copy int, f func(*hand)) (*fake.Tape, string) {
	r.t.Helper()
	return r.tapeAfter(0, slug, volume, copy, f)
}

// tapeAfter is tape for one that goes on with a chain of snapshots. first is the first tape of that chain.
func (r *rig) tapeAfter(first int64, slug string, volume, copy int, f func(*hand)) (*fake.Tape, string) {
	r.t.Helper()
	r.hands++
	job, ctx := int64(1000+r.hands), r.t.Context()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: cmp.Or(r.makes, 5), Capacity: capacity})
	r.must(err)
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", r.hands), Generation: cmp.Or(r.makes, 5), Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(ctx)))
	status, err := drive.Status(ctx)
	r.must(err)
	var made library.Tape
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		if _, err = t.Reserve(job, library.Target{Collection: slug, Volume: volume, Copy: copy}); err == nil {
			made, err = t.Begin(job, *status.Tape)
		}
		return err
	}))
	r.must(drive.Format(ctx, tape.FormatOptions{Name: made.Name, Barcode: made.Barcode}))
	v, err := drive.Mount(ctx, tape.ReadWrite)
	r.must(err)
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		made, err = t.FormattedAfter(job, v.Info(), tape.Usage{Capacity: capacity, Free: capacity}, first)
		return err
	}))
	r.must(errors.Join(v.Unmount(), drive.Eject(), drive.TakeOut()))
	r.fill(tp, made, job, f)
	return tp, made.ID
}

// fill puts more on a tape that has been made.
func (r *rig) fill(tp *fake.Tape, made library.Tape, job int64, f func(*hand)) {
	r.t.Helper()
	ctx := r.t.Context()
	r.hands++
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", r.hands), Generation: cmp.Or(r.makes, 5), Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(ctx)))
	v, err := drive.Mount(ctx, tape.ReadWrite)
	r.must(err)
	h := &hand{r: r, volume: v}
	f(h)
	r.must(v.Sync())
	for i, name := range h.names {
		at, err := v.Stat(name)
		r.must(err)
		h.entries[i].Partition, h.entries[i].Block = at.Position.Partition, at.Position.Block
	}
	r.must(errors.Join(v.Unmount(), drive.Eject(), drive.TakeOut()))
	ids, err := r.catalog.RecordWritten(ctx, made.Row, job, time.Now(), h.entries)
	r.must(err)
	if !h.unverified {
		r.must(r.catalog.Verified(ctx, ids, time.Now()))
	}
}

func (h *hand) put(name string, content []byte) {
	h.r.t.Helper()
	w, err := h.volume.Create(h.r.t.Context(), name, time.Time{})
	h.r.must(err)
	_, err = w.Write(content)
	h.r.must(errors.Join(err, w.Close()))
	h.names = append(h.names, name)
}

func (h *hand) content(name string) (catalog.WrittenContent, []byte) {
	h.r.t.Helper()
	f, content := h.r.known(name), h.r.content(name)
	info, err := os.Stat(h.r.path(name))
	h.r.must(err)
	return catalog.WrittenContent{File: f.ID, Size: int64(len(content)), ModTime: info.ModTime(), SHA256: sha256.Sum256(content)}, content
}

func (h *hand) files(names ...string) {
	h.r.t.Helper()
	for _, name := range names {
		meta, content := h.content(name)
		h.put(name, content)
		h.entries = append(h.entries, catalog.Written{Size: meta.Size, Content: &meta})
	}
}

func (h *hand) part(name string, from, to int64) {
	h.r.t.Helper()
	meta, content := h.content(name)
	h.put(fmt.Sprintf("%s.part-%d", name, from), content[from:to])
	h.entries = append(h.entries, catalog.Written{Size: to - from, PartOffset: from, PartSHA256: new(catalog.SHA256(sha256.Sum256(content[from:to]))), Content: &meta})
}

func (h *hand) pack(name string, paths ...string) {
	h.r.t.Helper()
	var all []pack.Member
	for _, p := range paths {
		meta, _ := h.content(p)
		all = append(all, pack.Member{Name: p, Size: meta.Size, Source: pipeline.Disk{Path: h.r.path(p)}})
	}
	p, err := pack.New(all)
	h.r.must(err)
	source, err := p.Open()
	h.r.must(err)
	content, err := io.ReadAll(source)
	h.r.must(errors.Join(err, source.Check(), source.Close()))
	var members []catalog.PackMember
	for _, one := range p.Results(pipeline.Result{}) {
		h.r.must(one.Err)
		meta, _ := h.content(one.Name)
		members = append(members, catalog.PackMember{WrittenContent: meta, Offset: one.Offset})
	}
	h.put(name, content)
	item := int64(0)
	if i := h.r.known(paths[0]).ItemID; i != nil {
		item = *i
	}
	h.entries = append(h.entries, catalog.Written{Size: int64(len(content)), Pack: &catalog.WrittenPack{Item: item, Members: members}})
}

func (r *rig) content(name string) []byte {
	r.t.Helper()
	content, err := os.ReadFile(r.path(name))
	r.must(err)
	return content
}

// insert puts a tape into the drive, in place of one that is there. nil leaves it empty.
func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(errors.Join(r.drive.Drive.Eject(), r.drive.Drive.TakeOut()))
	if tp != nil {
		r.must(r.drive.Insert(tp))
	}
}

type object = map[string]any

func (r *rig) spec(params object) job.Spec {
	r.t.Helper()
	raw, err := json.Marshal(params)
	r.must(err)
	return job.Spec{Kind: Name, Params: raw}
}

func (r *rig) queue(params object) int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), r.spec(params))
	r.must(err)
	return j.ID
}

// selected are the files of these names, in their current versions.
func (r *rig) selected(names ...string) (list []object) {
	r.t.Helper()
	for _, name := range names {
		list = append(list, object{"id": r.known(name).ID})
	}
	return list
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	return j
}

// until waits for a state.
func (r *rig) until(id int64, state job.State) *job.Job {
	r.t.Helper()
	for range 20_000 {
		j := r.get(id)
		if j.State == state {
			return j
		}
		if j.State.Finished() || j.State == job.Stopped {
			break
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not become %s: %s\n%s", state, r.summary(id), r.lines(id))
	return nil
}

// asks waits until the job asks for a tape.
func (r *rig) asks(id int64, number string) *job.Job {
	r.t.Helper()
	for range 20_000 {
		j := r.get(id)
		if j.State == job.Waiting && j.Wait.Tape == number {
			if now := j.PresentTapes(); !slices.Equal(now, []string{number}) {
				r.t.Errorf("the job asks for %s and names %v, tape %d of %v", number, now, j.TapeIndex, j.Tapes)
			}
			return j
		}
		if j.State.Finished() || j.State == job.Stopped {
			break
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not ask for %s: %s\n%s", number, r.summary(id), r.lines(id))
	return nil
}

// give inserts a tape for a job that waits, until it asks for the next one.
func (r *rig) give(id int64, tp *fake.Tape, next string) *job.Job {
	r.t.Helper()
	since := r.get(id).Wait.Since
	r.insert(tp)
	for range 1000 {
		if j := r.get(id); j.Wait == nil || !j.Wait.Since.Equal(since) {
			return r.asks(id, next)
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not look at the tape: %s", r.summary(id))
	return nil
}

func (r *rig) summary(id int64) string {
	j := r.get(id)
	text := string(j.State)
	for _, s := range j.Steps {
		text += fmt.Sprintf(" %s:%s %q", s.Name, s.State, s.Detail)
	}
	return fmt.Sprintf("%s, waits for %+v", text, j.Wait)
}

func (r *rig) lines(id int64) string {
	r.t.Helper()
	log, err := r.engine.Log(r.t.Context(), id)
	r.must(err)
	var lines []string
	for _, l := range log {
		lines = append(lines, l.Text)
	}
	return strings.Join(lines, "\n")
}

func (r *rig) says(id int64, parts ...string) {
	r.t.Helper()
	log := r.lines(id) + "\n" + r.summary(id)
	for _, part := range parts {
		if !strings.Contains(log, part) {
			r.t.Errorf("the job does not say %q:\n%s", part, log)
		}
	}
}

// tree is everything on the NAS: the content of the files, and what links and folders are.
func (r *rig) tree() map[string]string {
	r.t.Helper()
	all := map[string]string{}
	r.must(filepath.WalkDir(r.nas, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(r.nas, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(p)
			all[name] = "link to " + to
			return err
		}
		content, err := os.ReadFile(p)
		all[name] = fmt.Sprintf("%x %v %v", sha256.Sum256(content), info.ModTime().UTC(), info.Mode())
		return err
	}))
	return all
}

// wantNew fails the test unless exactly these files are new since before, and nothing else
// has changed. want has the new name and that of the file that it must be the same as.
func (r *rig) wantNew(before map[string]string, want map[string]string) {
	r.t.Helper()
	now := r.tree()
	for name, what := range before {
		if now[name] != what {
			r.t.Errorf("%s has changed from %q to %q", name, what, now[name])
		}
	}
	for name := range now {
		if _, ok := before[name]; !ok && want[name] == "" {
			r.t.Errorf("there is a file that nobody has asked for: %s", name)
		}
	}
	for name, same := range want {
		if now[name] != before[same] {
			r.t.Errorf("%s is %q, and %s was %q", name, now[name], same, before[same])
		}
	}
	for _, table := range []string{"restore_files", "restore_reads"} {
		if n := storetest.Rows(r.t, r.store, table); n != 0 {
			r.t.Errorf("%s still has %d rows", table, n)
		}
	}
}

// below maps files to where they come back.
func below(to string, names ...string) map[string]string {
	all := map[string]string{}
	for _, name := range names {
		all[to+"/"+name] = name
	}
	return all
}

// untouched remembers what is on some tapes. check fails the test if that has changed.
func (r *rig) untouched(tapes ...*fake.Tape) (check func()) {
	r.t.Helper()
	print := func(tp *fake.Tape) string {
		state := tp.State()
		text := fmt.Sprintf("%+v", state.Volume)
		files, err := tp.Files()
		r.must(err)
		for _, f := range files {
			text += fmt.Sprintf("\n%+v", f)
		}
		return text
	}
	var before []string
	for _, tp := range tapes {
		before = append(before, print(tp))
	}
	return func() {
		r.t.Helper()
		for i, tp := range tapes {
			if now := print(tp); now != before[i] {
				r.t.Errorf("a tape has changed from\n%s\nto\n%s", before[i], now)
			}
		}
	}
}
