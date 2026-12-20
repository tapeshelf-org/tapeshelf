package loading

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// rig is a NAS with photos, a drive and a server that makes the previews, writes them to
// tapes with the real job, and loads them back.
type rig struct {
	t     *testing.T
	nas   string
	data  string
	shelf *fake.Shelf
	drive *guard
	first *fake.Tape // T001
	room  int64      // that is free, or 0 for a lot
	// taken is the year of each photo, by its path.
	taken map[string]int
	*server
}

type server struct {
	store       *store.Store
	previews    *store.Previews
	bus         *events.Bus
	engine      *job.Engine
	catalog     *catalog.Catalog
	library     *library.Library
	collections *collection.Collections
	scanner     *scan.Scanner
	service     *preview.Service
	stop        func()
}

// guard is the drive. While loading is true, nothing may change a tape, and it notes what is
// read.
type guard struct {
	*fake.Drive
	t *testing.T

	mu      sync.Mutex
	loading bool
	opened  []string
	// onRead is called before each read of a tape.
	onRead func(name string)
}

func (g *guard) set(f func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f()
}

func (g *guard) Format(ctx context.Context, o tape.FormatOptions) error {
	g.set(func() {
		if g.loading {
			g.t.Error("the job formats a tape")
		}
	})
	return g.Drive.Format(ctx, o)
}

func (g *guard) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	g.set(func() {
		if g.loading && mode != tape.ReadOnly {
			g.t.Error("the job mounts a tape so that it can change")
		}
	})
	v, err := g.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &watched{v, g}, nil
}

type watched struct {
	tape.Volume
	g *guard
}

func (v *watched) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	v.g.set(func() { v.g.opened = append(v.g.opened, strings.TrimPrefix(name, "_tapeshelf/")) })
	in, err := v.Volume.Open(ctx, name, offset, length)
	if err != nil {
		return nil, err
	}
	return &watchedReader{in, v.g, name}, nil
}

type watchedReader struct {
	io.ReadCloser
	g    *guard
	name string
}

func (r *watchedReader) Read(p []byte) (int, error) {
	var hook func(string)
	r.g.set(func() { hook = r.g.onRead })
	if hook != nil {
		hook(r.name)
	}
	return r.ReadCloser.Read(p[:min(len(p), 8000)])
}

// with runs f in a bubble in June 2026, with a drive that is much faster than a real one.
func with(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)))
		r := &rig{t: t, nas: t.TempDir(), data: t.TempDir(), taken: map[string]int{}}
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

// camera makes previews that are pictures, and different for each photo.
type camera struct{ r *rig }

func (camera) Close() {}

func (c camera) Make(_ context.Context, f preview.File, w preview.Want) (preview.Result, error) {
	path := "photos/" + filepath.Base(f.Path)
	if strings.HasPrefix(filepath.Base(f.Path), "broken") {
		return preview.Result{Failure: "this is no picture"}, nil
	}
	result := preview.Result{JPEG: thumbnail(path)}
	if w.Details {
		taken := time.Date(c.r.taken[path], 7, 1, 12, 0, 0, 0, time.UTC)
		result.Details = &catalog.PhotoDetails{Version: preview.Version, Taken: taken, TakenFrom: catalog.TakenFromFile}
	}
	return result, nil
}

// thumbnail is the preview of a photo, with its name in a comment.
func thumbnail(path string) []byte {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewGray(image.Rect(0, 0, 256, 170)), nil); err != nil {
		panic(err)
	}
	note := bytes.Repeat([]byte(path+" "), 1+3000/len(path))
	n := len(note) + 2
	return slices.Concat([]byte{0xff, 0xd8, 0xff, 0xfe, byte(n >> 8), byte(n)}, note, out.Bytes()[2:])
}

type copyOfCatalog struct{ *backup.Backups }

func (copyOfCatalog) Export(_ context.Context, w io.Writer) error {
	_, err := w.Write(make([]byte, 27_000))
	return err
}

// start starts a server on st.
func (r *rig) start(st *store.Store) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	log, bus := slog.New(slog.DiscardHandler), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.data})
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: r.data, Settings: current.Get})
	r.must(err)
	pictures, replaced, err := store.OpenPreviews(ctx, r.data)
	r.must(errors.Join(err, replaced))
	folders := storage.New(storage.Config{Root: r.nas, Data: r.data, Log: log, Bus: bus})
	s := &server{store: st, previews: pictures, bus: bus, catalog: catalog.New(st), library: library.New(st, bus, current)}
	r.server = s
	s.collections = collection.New(st, bus, folders)
	setuptest.Done(r.t, st, bus)
	keep := func(ctx context.Context) (filemeta.Keep, error) {
		now, err := current.Get(ctx)
		return filemeta.KeepOf(now.Catalog), err
	}
	s.scanner = scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: s.catalog, Layout: s.collections.Layout, Arrange: s.collections.Arrange, Files: folders, Root: r.nas,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(ctx context.Context) (int64, error) { return s.busy(ctx, 0) },
		Keep:    keep,
	})
	s.service = preview.NewService(preview.Config{
		Log: log, Bus: bus, Store: st, Catalog: s.catalog, Previews: pictures, Files: folders, Workers: 1,
		Check: func(context.Context) error { return nil }, NewMaker: func() preview.Maker { return camera{r} },
		Busy: s.busy, Quiet: s.scanner.Quiet, Tapes: s.library.Tapes,
	})
	list := &jobtest.Drives{}
	list.Set(r.drive)
	s.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: list, Explain: func(err error) *fault.Error {
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return f
		}
		return &fault.Error{Code: fault.Internal, Message: "internal: " + err.Error(), Cause: err}
	}})
	s.engine.Register(archiving.Name, archiving.New(archiving.Config{
		Log: log, Collections: s.collections, Catalog: s.catalog, Library: s.library, Drives: list, Folders: folders, Blank: blanktape.New(st, s.library, list),
		Writer: &ontape.Writer{Catalog: s.catalog, Backups: copyOfCatalog{backups}, TempDir: r.data, Program: "tapeshelf test", Keep: keep, Photos: &ontape.Photos{
			Log: log, Previews: s.service, Page: func(w io.Writer, _ ontape.Page) error { _, err := io.WriteString(w, "page"); return err },
			Assets: map[string][]byte{"page-0a.css": []byte("css"), "page-0b.js": []byte("js")},
		}},
		Previews: s.service, Settings: current.Get, StorageDir: r.nas, StagingDir: filepath.Join(r.data, "staging"),
	}))
	s.engine.Register(Name, New(Config{
		Log: log, Bus: bus, Collections: s.collections, Library: s.library, Previews: s.service,
		Room: func() (int64, error) {
			if r.room > 0 {
				return r.room, nil
			}
			return 1e12, nil
		},
	}))
	var running sync.WaitGroup
	running.Go(func() { s.scanner.Run(ctx) })
	running.Go(func() { s.service.Run(ctx) })
	r.must(s.engine.Start(ctx))
	s.stop = sync.OnceFunc(func() { s.engine.Stop(); cancel(); running.Wait(); pictures.Close() })
	r.wait(time.Second)
}

func (s *server) busy(ctx context.Context, except int64) (int64, error) {
	page, err := s.engine.List(ctx, []job.State{job.Running}, paging.Request{Limit: 10})
	for _, j := range page.Items {
		if j.ID != except {
			return j.ID, err
		}
	}
	return 0, err
}

// restart ends the server and starts the next one.
func (r *rig) restart() {
	r.t.Helper()
	r.stop()
	r.start(r.store)
}

// later is some days later, after a scan. The server is off meanwhile, because it would look at
// the drive every two seconds.
func (r *rig) later(days int) {
	r.t.Helper()
	r.stop()
	time.Sleep(time.Duration(days) * 24 * time.Hour)
	r.start(r.store)
	r.scan()
}

// wait lets time pass on the fake clock, and the server do what is due.
func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// shoot puts photos of a year on the NAS and scans them, so they get their previews.
func (r *rig) shoot(year int, names ...string) {
	r.t.Helper()
	for _, name := range names {
		path := "photos/" + name
		r.taken[path] = year
		full := filepath.Join(r.nas, path)
		r.must(os.MkdirAll(filepath.Dir(full), 0o755))
		r.must(os.WriteFile(full, []byte("original of "+path), 0o600))
	}
	if all, err := r.collections.List(r.t.Context()); err == nil && len(all) == 0 {
		kind, name, zero := collection.Photos, "photos", int64(0)
		_, err := r.collections.Create(r.t.Context(), collection.Changes{
			Name: &name, Kind: &kind, Archive: &collection.ArchiveChanges{StartVolumeAt: &zero, KeepOpenAbove: &zero},
		}, []collection.NewFolder{{Path: filepath.Join(r.nas, name), IncludeSubfolders: true}})
		r.must(err)
	}
	r.scan()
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
			r.wait(10 * time.Second) // for the previews
			return
		}
	}
	r.t.Fatal("the scan does not end")
}

func (r *rig) blank() *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20_000_000})
	r.must(err)
	return tp
}

func (r *rig) insert(tp *fake.Tape) {
	r.t.Helper()
	r.must(errors.Join(r.drive.Drive.Eject(), r.drive.Drive.TakeOut()))
	if tp != nil {
		r.must(r.drive.Insert(tp))
	}
}

// archive writes what waits to T001.
func (r *rig) archive() {
	r.t.Helper()
	if r.first == nil {
		r.first = r.blank()
		r.insert(r.first)
	}
	r.drive.set(func() { r.drive.loading = false })
	j, err := r.engine.Queue(r.t.Context(), archiving.Spec("photos", false))
	r.must(err)
	r.until(j.ID, job.Done)
	r.drive.set(func() { r.drive.loading, r.drive.opened = true, nil })
}

// three writes three zip files to T001: photos of 2019, of 2026 and of 2018.
func (r *rig) three() {
	r.t.Helper()
	r.shoot(2019, "a1.jpg", "a2.jpg", "a3.jpg")
	r.archive()
	r.shoot(2026, "b1.jpg", "b2.jpg")
	r.archive()
	r.shoot(2018, "c1.jpg", "c2.jpg")
	r.archive()
}

func (r *rig) queue() int64 {
	r.t.Helper()
	spec, err := Spec("photos", "T001")
	r.must(err)
	j, err := r.engine.Queue(r.t.Context(), spec)
	r.must(err)
	return j.ID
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
	r.t.Fatalf("the job does not become %s: %s", state, r.told(id))
	return nil
}

// told is everything that the user can read about a job.
func (r *rig) told(id int64) string {
	r.t.Helper()
	j := r.get(id)
	text := string(j.State)
	for _, s := range j.Steps {
		text += "\n" + s.Detail
	}
	log, err := r.engine.Log(r.t.Context(), id)
	r.must(err)
	for _, l := range log {
		text += "\n" + l.Text
	}
	return text
}

func (r *rig) says(id int64, parts ...string) {
	r.t.Helper()
	for _, part := range parts {
		if told := r.told(id); !strings.Contains(told, part) {
			r.t.Errorf("the job does not say %q:\n%s", part, told)
		}
	}
}

// keep changes which previews stay, and waits until the others are gone.
func (r *rig) keep(setting string) {
	r.t.Helper()
	c, err := r.collections.Get(r.t.Context(), "photos")
	r.must(err)
	_, err = r.collections.Update(r.t.Context(), "photos", c.Version, collection.Changes{Photos: &collection.PhotoChanges{KeepLocal: &setting}})
	r.must(err)
	r.wait(time.Minute)
}

// here returns the photos with a preview here, and checks that it is the right one.
func (r *rig) here() (names []string) {
	r.t.Helper()
	row, err := r.service.Row(r.t.Context(), "photos")
	r.must(err)
	for path := range r.taken {
		picture, _, err := r.service.Picture(r.t.Context(), row, sha256.Sum256([]byte("original of "+path)))
		r.must(err)
		if picture == nil {
			continue
		}
		names = append(names, strings.TrimPrefix(path, "photos/"))
		if !bytes.Equal(picture, thumbnail(path)) {
			r.t.Errorf("the preview of %s is another one", path)
		}
	}
	slices.Sort(names)
	return names
}

func (r *rig) want(when string, names ...string) {
	r.t.Helper()
	if here := r.here(); !slices.Equal(here, names) {
		r.t.Errorf("%s, the previews here are %q, want %q", when, here, names)
	}
}

// tree is what is on the first tape.
func (r *rig) tree() string {
	r.t.Helper()
	files, err := r.first.Files()
	r.must(err)
	var all strings.Builder
	for _, f := range files {
		content, err := r.first.ReadFile(f.Path)
		if err != nil {
			content = []byte(err.Error())
		}
		fmt.Fprintf(&all, "%s %v %d %x\n", f.Path, f.Position, f.Size, sha256.Sum256(content))
	}
	return all.String()
}

// zips are the files with previews that were opened since the last call of archive.
func (r *rig) zips() (names []string) {
	r.drive.set(func() {
		for _, name := range r.drive.opened {
			if strings.HasSuffix(name, ".zip") {
				names = append(names, name)
			}
		}
		r.drive.opened = nil
	})
	return names
}
