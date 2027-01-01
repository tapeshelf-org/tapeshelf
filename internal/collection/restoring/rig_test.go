package restoring

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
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
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote/remotetest"
)

const capacity = 20_000_000

// rig is the hardware, a NAS and a server with one drive.
type rig struct {
	t     *testing.T
	nas   string
	shelf *fake.Shelf
	drive *jobtest.ReadOnly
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
	away    bool            // the drive is in another computer, from the next start on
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
		r.drive = &jobtest.ReadOnly{Drive: drive, T: t}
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
	if r.away {
		far, _ := remotetest.Away(r.t, r.drive)
		list.Set(far)
	}
	kind := New(Config{
		Log: log, Store: st, Collections: s.collections, Catalog: s.catalog, Library: s.library, Drives: jobtest.Seeing{Drives: list},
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
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: list, Explain: jobtest.Explain})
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

// drives puts another drive in place of the one there, here or in another computer. A silent one cannot say that
// the end of the data is missing.
func (r *rig) drives(away, silent bool) {
	r.t.Helper()
	r.stop()
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: 1000, EndUnknown: silent})
	r.must(err)
	r.drive, r.away = &jobtest.ReadOnly{Drive: drive, T: r.t}, away
	r.start(r.store)
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

func (r *rig) path(name string) string { return filepath.Join(r.nas, filepath.FromSlash(name)) }

// noise is a content that follows from a name.
var noise = jobtest.Noise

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
	*jobtest.Hand
	r       *rig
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
	job := int64(1000 + r.hands)
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: cmp.Or(r.makes, 5), Capacity: capacity})
	r.must(err)
	h := jobtest.NewTape(r.t, r.shelf, tp, r.library, job, library.Target{Collection: slug, Volume: volume, Copy: copy}, first)
	r.puts(h, h.Made, job, f)
	return tp, h.Made.ID
}

// fill puts more on a tape that has been made.
func (r *rig) fill(tp *fake.Tape, made library.Tape, job int64, f func(*hand)) {
	r.t.Helper()
	r.puts(jobtest.Mount(r.t, r.shelf, tp, tape.ReadWrite), made, job, f)
}

func (r *rig) puts(on *jobtest.Hand, made library.Tape, job int64, f func(*hand)) {
	r.t.Helper()
	h := &hand{Hand: on, r: r}
	f(h)
	h.Place(h.names, h.entries)
	h.End()
	ids, err := r.catalog.RecordWritten(r.t.Context(), made.Row, job, time.Now(), h.entries)
	r.must(err)
	if !h.unverified {
		r.must(r.catalog.Verified(r.t.Context(), ids, time.Now()))
	}
}

func (h *hand) put(name string, content []byte) {
	h.r.t.Helper()
	h.Put(name, time.Time{}, content)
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
	content, on := jobtest.Pack(h.r.t, all)
	var members []catalog.PackMember
	for _, one := range on {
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

func (r *rig) get(id int64) *job.Job { r.t.Helper(); return jobtest.Get(r.t, r.engine, id) }

// until waits for a state.
func (r *rig) until(id int64, state job.State) *job.Job {
	r.t.Helper()
	return jobtest.UntilState(r.t, r.engine, id, state)
}

// asks waits until the job asks for a tape.
func (r *rig) asks(id int64, number string) *job.Job {
	r.t.Helper()
	j := jobtest.Until(r.t, r.engine, id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Tape == number })
	if now := j.PresentTapes(); !slices.Equal(now, []string{number}) {
		r.t.Errorf("the job asks for %s and names %v, tape %d of %v", number, now, j.TapeIndex, j.Tapes)
	}
	return j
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
	r.t.Fatalf("the job does not look at the tape: %s", jobtest.Says(r.t, r.engine, id))
	return nil
}

func (r *rig) lines(id int64) string { r.t.Helper(); return jobtest.Lines(r.t, r.engine, id) }

func (r *rig) says(id int64, parts ...string) {
	r.t.Helper()
	jobtest.WantSays(r.t, r.engine, id, parts...)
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
	return jobtest.Untouched(r.t, tapes...)
}
