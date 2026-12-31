package preview_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen/previews"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// rig has a storage folder, a collection "photos" with the folder of that name, and a
// Service with makers that run no program. Other goroutines may use it, so its fields
// are behind mu.
type rig struct {
	*preview.Service
	*storage.Folders
	t           *testing.T
	root, data  string
	bus         *events.Bus
	store       *store.Store
	previews    *store.Previews
	catalog     *catalog.Catalog
	collections *collection.Collections
	seen        map[string]map[string]bool // what scan has recorded, by collection
	end         func()

	mu     sync.Mutex
	job    int64
	noisy  bool // the scanner reads
	broken error
	makers int
	made   []string // name, wanted
	onMake func(ctx context.Context, name string) (reason string, err error)
	killed map[string]string // the photos whose program is killed: "picture", "details" or "both"
	room   func() int64      // how much is free, or nil for more than enough
	places []storage.Place   // besides the storage folder
	faults map[string]error
	opened map[string]bool // the paths
	tapes  []library.Tape
	begins int64                // the job that begins as soon as somebody asks for the tapes
	onBusy func()               // is called when the Service asks whether a job runs
	taken  map[string]time.Time // by the name of the photo
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, root: t.TempDir(), data: t.TempDir(), bus: events.New(), store: storetest.New(t), seen: map[string]map[string]bool{}, faults: map[string]error{}, opened: map[string]bool{}}
	r.Folders = storage.New(storage.Config{Root: r.root, Log: slog.New(slog.DiscardHandler), Bus: r.bus})
	r.catalog = catalog.New(r.store)
	r.collections = collection.New(r.store, r.bus, r.Folders)
	r.open()
	r.create("photos", collection.Photos)
	return r
}

// open opens the previews and makes a Service, as a new process does.
func (r *rig) open() {
	r.t.Helper()
	p, replaced, err := store.OpenPreviews(r.t.Context(), r.data)
	must(r.t, cmp.Or(err, replaced))
	r.t.Cleanup(func() { p.Close() })
	r.previews = p
	r.Service = preview.NewService(preview.Config{
		Log: slog.New(slog.DiscardHandler), Bus: r.bus, Store: r.store, Catalog: r.catalog, Previews: p, Files: r, Workers: 2,
		Check: func(context.Context) error { return locked(r, func() error { return r.broken }) },
		NewMaker: func() preview.Maker {
			locked(r, func() int { r.makers++; return 0 })
			return fake{r}
		},
		Busy: func(_ context.Context, except int64) (int64, error) {
			if hook := locked(r, func() func() { return r.onBusy }); hook != nil {
				hook()
			}
			job := locked(r, func() int64 { return r.job })
			if job == except {
				job = 0
			}
			return job, nil
		},
		Tapes: func(context.Context) ([]library.Tape, error) {
			return locked(r, func() []library.Tape {
				r.job, r.begins = max(r.job, r.begins), 0
				return slices.Clone(r.tapes)
			}), nil
		},
		Quiet: func() bool { return locked(r, func() bool { return !r.noisy }) },
		Room: func() (int64, error) {
			if room := locked(r, func() func() int64 { return r.room }); room != nil {
				return room(), nil
			}
			return 1e12, nil
		},
	})
}

func locked[T any](r *rig, f func() T) T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return f()
}

func (r *rig) set(f func()) { locked(r, func() bool { f(); return true }) }

func (r *rig) Places(ctx context.Context) ([]storage.Place, error) {
	places, err := r.Folders.Places(ctx)
	if err != nil {
		return nil, err
	}
	places = places[:1]
	for _, p := range locked(r, func() []storage.Place { return r.places }) {
		at := places[0]
		at.ID, at.Path, at.Kind = p.ID, p.Path, p.Kind
		places = append(places, at)
	}
	return places, nil
}

func (r *rig) OpenFile(ctx context.Context, at storage.Place, file string) (*storage.OpenedFile, error) {
	if err := locked(r, func() error { r.opened[file] = true; return r.faults[file] }); err != nil {
		return nil, err
	}
	return r.Folders.OpenFile(ctx, at, file)
}

func (r *rig) Measuring() bool { return false }

// fake makes a "preview" that says what it is.
type fake struct{ r *rig }

func (f fake) Close() { f.r.set(func() { f.r.makers-- }) }

func (f fake) Make(ctx context.Context, file preview.File, w preview.Want) (preview.Result, error) {
	r := f.r
	name := filepath.Base(file.Path)
	wanted := fmt.Sprint(w.Px)
	if w.Details {
		wanted += " details"
	}
	if w.GPS {
		wanted += " gps"
	}
	hook := locked(r, func() func(context.Context, string) (string, error) {
		r.made = append(r.made, name+" "+wanted)
		return r.onMake
	})
	var result preview.Result
	if hook != nil {
		reason, err := hook(ctx, name)
		if err != nil {
			return result, err
		}
		result.Failure = reason
	}
	if w.Details {
		taken, ok := locked(r, func() map[string]time.Time { return r.taken })[name]
		if !ok {
			taken = time.Unix(1, 0)
		}
		result.Details = &catalog.PhotoDetails{Version: preview.Version, Taken: taken, TakenFrom: catalog.TakenFromFile, WithGPS: w.GPS}
		if w.GPS {
			result.Details.Position = &catalog.Position{Latitude: 1, Longitude: 2}
		}
	}
	what := locked(r, func() string { return r.killed[name] })
	if w.Px > 0 && (what == "picture" || what == "both") {
		result.Failure, result.FailureCanPass = "it was killed", true
	}
	if w.Details && (what == "details" || what == "both") {
		result.NoDetails, result.NoDetailsCanPass = "it was killed", true
	}
	if w.Px > 0 && result.Failure == "" {
		result.JPEG = fmt.Appendf(nil, "%d of %s", w.Px, name)
	}
	return result, nil
}

func (r *rig) create(name string, kind collection.Kind) {
	r.t.Helper()
	must(r.t, os.MkdirAll(filepath.Join(r.root, name), 0o755))
	_, err := r.collections.Create(r.t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: filepath.Join(r.root, name), IncludeSubfolders: true}})
	must(r.t, err)
}

func (r *rig) change(slug string, c collection.Changes) {
	r.t.Helper()
	for _, now := range r.all() {
		if now.Slug == slug {
			_, err := r.collections.Update(r.t.Context(), slug, now.Version, c)
			must(r.t, err)
		}
	}
}

func (r *rig) photos(slug string, c collection.PhotoChanges) {
	r.t.Helper()
	r.change(slug, collection.Changes{Photos: &c})
}

func (r *rig) all() (all []catalog.Collection) {
	r.t.Helper()
	must(r.t, r.store.ReadTx(r.t.Context(), func(q *gen.Queries) (err error) {
		all, err = catalog.In(r.t.Context(), q).Collections()
		return err
	}))
	return all
}

func (r *rig) number(slug string) int64 {
	r.t.Helper()
	var id int64
	for _, c := range r.all() {
		if c.Slug == slug {
			id = c.ID
		}
	}
	return id
}

// write makes files with their text as the content, such as "photos/a.jpg=one".
func (r *rig) write(files ...string) {
	r.t.Helper()
	for _, f := range files {
		path, text, _ := strings.Cut(f, "=")
		full := filepath.Join(r.root, path)
		must(r.t, os.MkdirAll(filepath.Dir(full), 0o755))
		must(r.t, os.WriteFile(full, []byte(text), 0o644))
		must(r.t, os.Chtimes(full, catalogtest.Now, catalogtest.Now))
	}
}

// scan records what is in the folders of the collections, as the scanner does.
func (r *rig) scan() {
	r.t.Helper()
	r.record()
	r.bus.Publish(events.ScanDone{})
}

// record is scan without its event: the scanner reads the content of new files after it.
func (r *rig) record() {
	r.t.Helper()
	ctx := r.t.Context()
	number, err := r.catalog.StartScan(ctx, time.Now())
	must(r.t, err)
	for _, c := range r.all() {
		batch := catalog.Batch{Scan: number, Collection: c.ID}
		now := map[string]bool{}
		must(r.t, filepath.WalkDir(filepath.Join(r.root, c.Slug), func(full string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			content, err := os.ReadFile(full)
			must(r.t, err)
			info, err := e.Info()
			must(r.t, err)
			path, _ := filepath.Rel(r.root, full)
			hash := catalog.SHA256(sha256.Sum256(content))
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: info.Size(), ModTime: info.ModTime(), SHA256: &hash})
			now[path] = true
			return nil
		}))
		for path := range r.seen[c.Slug] {
			if !now[path] {
				batch.Gone = append(batch.Gone, r.file(c.ID, path).ID)
			}
		}
		r.seen[c.Slug] = now
		_, err := r.catalog.RecordScan(ctx, batch)
		must(r.t, err)
		sources, err := r.catalog.Sources(ctx, c.ID)
		must(r.t, err)
		must(r.t, r.catalog.FinishScan(ctx, number, time.Now(), []int64{sources[0].ID}))
	}
}

func (r *rig) file(collection int64, path string) catalog.Known {
	r.t.Helper()
	folder, err := r.catalog.FindFolder(r.t.Context(), collection, filepath.Dir(path))
	must(r.t, err)
	files, err := r.catalog.KnownFiles(r.t.Context(), folder.ID, "", 10000)
	must(r.t, err)
	for _, f := range files {
		if f.Path == filepath.Base(path) {
			return f
		}
	}
	r.t.Fatalf("there is no file %s", path)
	return catalog.Known{}
}

// run starts Run, which ends with the test or with stop.
func (r *rig) run() {
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	s := r.Service
	go func() { s.Run(ctx); close(done) }()
	r.end = sync.OnceFunc(func() { cancel(); <-done; r.previews.Close() }) // a new process can open them
	r.t.Cleanup(r.end)
	settle()
}

// pass lets fake time pass. It is for the bubbles of this file only.
func pass(d time.Duration) {
	synctest.Wait()
	time.Sleep(d)
	synctest.Wait()
}

// settle waits until everything that needs no more than a moment is done.
func settle() { pass(10 * time.Millisecond) }

// later lets time pass, for what waits for a job.
func later() { pass(10 * time.Second) }

// want compares what is stored for the files of a collection, such as "a.jpg: 256 of
// a.jpg, details".
func (r *rig) want(when, slug string, want ...string) {
	r.t.Helper()
	ctx := r.t.Context()
	id := r.number(slug)
	var got []string
	for path := range r.seen[slug] {
		f := r.file(id, path)
		contents, err := r.catalog.PhotoContents(ctx, []int64{f.Content})
		must(r.t, err)
		details, err := r.catalog.PhotoDetails(ctx, []int64{f.Content})
		must(r.t, err)
		hash := contents[f.Content].SHA256
		rows, err := r.previews.Read().ListPreviews(ctx, previews.ListPreviewsParams{CollectionID: id, Hashes: [][]byte{hash[:]}})
		must(r.t, err)
		s := "nothing"
		for _, row := range rows {
			if picture, err := r.previews.Read().GetPreviewImage(ctx, previews.GetPreviewImageParams{Sha256: hash[:], CollectionID: id}); err == nil {
				s = string(picture)
			}
			if row.Failure != nil {
				s += ", " + *row.Failure
			}
		}
		if d, ok := details[f.Content]; ok {
			s += ", details"
			if d.WithGPS {
				s += fmt.Sprint(" ", *d.Position)
			}
		}
		got = append(got, f.Path+": "+s)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Errorf("%s:\n%q, want\n%q", when, got, want)
	}
}

// wantMade compares what the makers had to do since the last call.
func (r *rig) wantMade(when string, want ...string) {
	r.t.Helper()
	got := locked(r, func() []string { made := r.made; r.made = nil; return made })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		r.t.Errorf("%s: made %q, want %q", when, got, want)
	}
}

func (r *rig) wantUsage(when string, want ...preview.Usage) {
	r.t.Helper()
	if got, err := r.Usage(r.t.Context()); err != nil || !slices.Equal(got, want) {
		r.t.Errorf("%s: the previews take %v, want %v, %v", when, got, want, err)
	}
}

func bubble(t *testing.T, f func(*rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { f(newRig(t)) })
}

func TestOnlyPhotosGetPreviews(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.create("games", collection.Archive)
		r.create("docs", collection.Snapshot)
		r.write("photos/a.jpg=1", "photos/b.NEF=2", "photos/2024/c.mp4=3", "photos/notes.txt=4", "games/cover.jpg=5", "docs/scan.jpg=6")
		r.scan()
		r.run()
		r.want("photos", "photos", "a.jpg: 256 of a.jpg, details", "b.NEF: 256 of b.NEF, details", "c.mp4: 256 of c.mp4, details", "notes.txt: nothing")
		r.want("games", "games", "cover.jpg: nothing")
		r.want("docs", "docs", "scan.jpg: nothing")
		if s := r.Status(); s.State != preview.Idle || s.Files != 3 || s.Done != 3 {
			t.Errorf("the status is %+v", s)
		}
		r.wantUsage("three previews", preview.Usage{Collection: "photos", Bytes: int64(len("256 of a.jpg") * 3)})
		r.wantMade("at first", "a.jpg 256 details", "b.NEF 256 details", "c.mp4 256 details")
		r.scan()
		settle()
		r.wantMade("nothing changed")
		if n := locked(r, func() int { return r.makers }); n != 0 {
			t.Errorf("%d makers are left", n)
		}
	})
}

// date changes when files were modified, such as "photos/a.jpg=2026-09-03 14:00".
func (r *rig) date(files ...string) {
	r.t.Helper()
	for _, f := range files {
		path, text, _ := strings.Cut(f, "=")
		at, err := time.ParseInLocation("2006-01-02 15:04", text, time.Local)
		must(r.t, err)
		must(r.t, os.Chtimes(filepath.Join(r.root, path), at, at))
	}
}

// wantOrder compares which photos the makers got since the last call, one after the other.
func (r *rig) wantOrder(when string, want ...string) {
	r.t.Helper()
	got := locked(r, func() []string { made := r.made; r.made = nil; return made })
	for i := range got {
		got[i], _, _ = strings.Cut(got[i], " ")
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("%s: made %q, want %q", when, got, want)
	}
}

// The newest day comes first, whatever the folders are called and whenever the files were found,
// and the photos of a day come folder by folder, the outer ones first, and by name. Demo mode shows the same order.
func TestTheOrderOfThePreviews(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.Workers = 1
		r.write("photos/a new camera/1.jpg=1", "photos/a new camera/2.jpg=2", "photos/a new camera/3.jpg=3")
		r.date("photos/a new camera/1.jpg=2026-09-03 09:00", "photos/a new camera/2.jpg=2026-09-03 23:30", "photos/a new camera/3.jpg=2026-09-04 00:10")
		r.scan()
		r.write("photos/2010/02/old.jpg=4", "photos/2026/09/film.mp4=5", "photos/before-1970.jpg=6", "photos/2010/02/twice.jpg=7", "photos/twice.jpg=7")
		r.date("photos/2010/02/old.jpg=2010-02-01 12:00", "photos/2026/09/film.mp4=2026-09-03 12:00", "photos/before-1970.jpg=1965-05-05 12:00",
			"photos/2010/02/twice.jpg=2010-02-02 12:00", "photos/twice.jpg=2020-01-01 12:00")
		r.scan()
		r.run()
		r.wantOrder("at first", "3.jpg", "1.jpg", "2.jpg", "film.mp4", "twice.jpg", "old.jpg", "before-1970.jpg")
		if s := r.Status(); s.Files != 7 || s.Done != 7 {
			t.Errorf("the status is %+v", s)
		}
	})
}

// Nobody knows when a photo was taken before its preview is made. Until then the time of the file
// counts, and afterwards the real one. The work goes on after a restart with what is left.
func TestTheOrderWithRealDates(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.Workers = 1
		day := func(year int) time.Time { return time.Date(year, 1, 1, 12, 0, 0, 0, time.UTC) }
		r.taken = map[string]time.Time{"copied.jpg": day(2003), "b.jpg": day(2020), "c.jpg": day(2019), "wrong-clock.jpg": day(2027)}
		r.write("photos/copied.jpg=1", "photos/b.jpg=2", "photos/c.jpg=3", "photos/wrong-clock.jpg=4")
		r.date("photos/copied.jpg=2026-12-01 12:00", "photos/b.jpg=2020-01-01 12:00", "photos/c.jpg=2019-01-01 12:00", "photos/wrong-clock.jpg=2018-01-01 12:00")
		r.scan()
		r.onMake = slowly
		r.run()
		pass(9 * time.Second)
		r.end()
		r.wantOrder("before the restart", "copied.jpg", "b.jpg", "c.jpg")
		r.open()
		r.Workers = 1
		r.set(func() { r.onMake = nil })
		r.run()
		r.wantOrder("after the restart", "c.jpg", "wrong-clock.jpg")

		px := 96
		r.photos("photos", collection.PhotoChanges{PreviewPx: &px})
		settle()
		r.wantOrder("another size", "wrong-clock.jpg", "b.jpg", "c.jpg", "copied.jpg")
	})
}

// The content counts, not the path.
func TestNothingIsMadeTwice(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.create("family", collection.Photos)
		r.write("photos/a.jpg=1", "photos/copy of a.jpg=1", "photos/b.jpg=2")
		r.scan()
		r.run()
		if s := r.Status(); s.Files != 3 && s.Files != 2 || s.Done != s.Files {
			t.Errorf("the status is %+v", s)
		}
		locked(r, func() int { r.made = nil; return 0 })
		must(t, os.Rename(filepath.Join(r.root, "photos/b.jpg"), filepath.Join(r.root, "photos/moved.jpg")))
		r.write("family/b.jpg=2")
		r.scan()
		settle()
		// Only its details are read for the other collection, which may know less.
		r.wantMade("after a move", "b.jpg 0 details")
		r.want("the same picture", "family", "b.jpg: 256 of b.jpg, details")
		r.want("moved", "photos", "a.jpg: 256 of a.jpg, details", "copy of a.jpg: 256 of a.jpg, details", "moved.jpg: 256 of b.jpg, details")

		r.write("photos/a.jpg=another")
		r.scan()
		settle()
		r.wantMade("after a change", "a.jpg 256 details")
	})
}

func TestSettingsChange(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1", "photos/gone.jpg=2")
		r.scan()
		r.run()
		r.made = nil
		r.photos("photos", collection.PhotoChanges{SaveGPS: new(true)})
		settle()
		r.wantMade("with GPS", "a.jpg 0 details gps", "gone.jpg 0 details gps")
		r.want("with GPS", "photos", "a.jpg: 256 of a.jpg, details {1 2}", "gone.jpg: 256 of gone.jpg, details {1 2}")

		r.photos("photos", collection.PhotoChanges{SaveGPS: new(false)})
		// At once, not when somebody gets round to it.
		r.want("without GPS", "photos", "a.jpg: 256 of a.jpg, details", "gone.jpg: 256 of gone.jpg, details")
		settle()
		r.wantMade("without GPS")

		// What is gone from the NAS keeps its old preview.
		must(t, os.Remove(filepath.Join(r.root, "photos/gone.jpg")))
		r.photos("photos", collection.PhotoChanges{PreviewPx: new(400)})
		settle()
		r.wantMade("larger", "a.jpg 400")
		r.want("larger", "photos", "a.jpg: 400 of a.jpg, details", "gone.jpg: 256 of gone.jpg, details")
		r.change("photos", collection.Changes{Name: new("Other name")})
		settle()
		r.wantMade("another name")

		// No previews of other kinds.
		r.change("photos", collection.Changes{Kind: new(collection.Archive)})
		settle()
		r.want("an archive", "photos", "a.jpg: nothing", "gone.jpg: nothing")
		r.wantUsage("an archive")
	})
}

func TestAFailureIsNotedOnce(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.onMake = func(_ context.Context, name string) (string, error) {
			if strings.HasPrefix(name, "bad") {
				return "it crashed", nil
			}
			return "", nil
		}
		r.write("photos/a.jpg=1", "photos/bad.jpg=2")
		r.scan()
		r.run()
		r.want("at first", "photos", "a.jpg: 256 of a.jpg, details", "bad.jpg: nothing, it crashed, details")
		r.made = nil
		r.scan()
		settle()
		r.wantMade("the next scan")
		if s := r.Status(); s.Done != 2 {
			t.Errorf("the status is %+v", s)
		}
		r.write("photos/bad.jpg=repaired")
		r.scan()
		settle()
		r.wantMade("another content", "bad.jpg 256 details")

		// A picture from before is better than none.
		r.set(func() { r.onMake = func(context.Context, string) (string, error) { return "no memory", nil } })
		r.photos("photos", collection.PhotoChanges{PreviewPx: new(96)})
		settle()
		r.want("a smaller one fails", "photos", "a.jpg: 256 of a.jpg, no memory, details", "bad.jpg: nothing, no memory, details")
	})
}

// A program is killed too when the computer has no memory left, so a photo is to blame only after
// the third time.
func TestAProgramThatIsKilled(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.killed = map[string]string{"p.jpg": "picture", "d.jpg": "details", "b.jpg": "both", "once.jpg": "both"}
		r.write("photos/a.jpg=1", "photos/p.jpg=2", "photos/d.jpg=3", "photos/b.jpg=4", "photos/once.jpg=5")
		again := func(when string, done int64, made ...string) {
			t.Helper()
			r.wantMade(when, made...)
			if s := r.Status(); s.State != preview.Idle || s.Files != 5 || s.Done != done {
				t.Errorf("%s: the status is %+v", when, s)
			}
			r.made = nil
			r.scan()
			settle()
		}
		r.scan()
		r.run()
		// What is good is kept at once.
		r.want("the first time", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: nothing", "d.jpg: 256 of d.jpg", "once.jpg: nothing", "p.jpg: nothing, details")
		again("the first time", 1, "a.jpg 256 details", "b.jpg 256 details", "d.jpg 256 details", "once.jpg 256 details", "p.jpg 256 details")
		r.set(func() { delete(r.killed, "once.jpg") })
		again("the second time", 1, "b.jpg 256 details", "d.jpg 0 details", "once.jpg 256 details", "p.jpg 256")
		again("the third time", 5, "b.jpg 256 details", "d.jpg 0 details", "once.jpg 256 details", "p.jpg 256")
		r.want("the third time", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: nothing, it was killed, details", "d.jpg: 256 of d.jpg, details",
			"once.jpg: 256 of once.jpg, details", "p.jpg: nothing, it was killed, details")
		again("after that", 5)
	})
}

// The catalog is on the same disk, and matters more.
func TestTheDiskOfTheCatalogStaysFree(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		var list []string
		for i := range 250 {
			list = append(list, fmt.Sprintf("photos/%03d.jpg=%d", i, i))
		}
		r.write(list...)
		r.scan()
		size, err := r.store.Size(r.t.Context())
		must(t, err)
		made := func() int { return locked(r, func() int { return len(r.made) }) }
		// There is room until the first pictures are stored.
		r.room = func() int64 {
			if made() == 0 {
				return size + 3e9
			}
			return 1e9
		}
		r.run()
		s := r.Status()
		if s.State != preview.Idle || s.NoRoom == nil || s.NoRoom.Free != 1e9 || s.NoRoom.Floor < size+store.Spare {
			t.Errorf("the status is %+v, %+v", s, s.NoRoom)
		}
		// What was at work is kept too.
		stored := func() (n int) {
			t.Helper()
			for i := range 250 {
				sum := sha256.Sum256(fmt.Append(nil, i))
				picture, _, err := r.Picture(r.t.Context(), r.number("photos"), sum)
				must(t, err)
				if picture != nil {
					n++
				}
			}
			return n
		}
		first := made()
		if n := stored(); first < 100 || first > 110 || n != first {
			t.Errorf("%d previews were made and %d are stored, want about 100", first, n)
		}
		// Nothing is made while there is no room.
		time.Sleep(3 * time.Hour)
		r.scan()
		settle()
		if n := made(); n != first {
			t.Errorf("%d more were made without room", n-first)
		}
		r.set(func() { r.room = nil })
		time.Sleep(time.Hour)
		settle()
		if s := r.Status(); s.State != preview.Idle || s.NoRoom != nil || s.Done != 250 || stored() != 250 {
			t.Errorf("with room: %+v", s)
		}
	})
}

// What an older version has made is made again, but stays until then.
func TestAnotherVersion(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1", "photos/b.jpg=2", "photos/c.jpg=3")
		r.scan()
		r.run()
		r.end()
		id, ctx := r.number("photos"), r.t.Context()
		r.open()
		hash := func(text string) []byte { h := sha256.Sum256([]byte(text)); return h[:] }
		must(t, r.previews.WriteTx(ctx, func(q *previews.Queries) error {
			image, err := q.AddPreviewImage(ctx, []byte("old"))
			must(t, err)
			must(t, q.SetPreview(ctx, previews.SetPreviewParams{Sha256: hash("1"), CollectionID: id, Px: 256, Version: preview.Version - 1, ImageID: &image, Bytes: 3}))
			return q.SetPreviewFailure(ctx, previews.SetPreviewFailureParams{Sha256: hash("2"), CollectionID: id, Px: 256, Version: preview.Version - 1, Failure: new("old")})
		}))
		must(t, r.store.WriteTx(ctx, func(q *gen.Queries) error {
			return catalog.In(ctx, q).SetPhotoDetails(id, r.file(id, "photos/c.jpg").Content, catalog.PhotoDetails{Version: preview.Version - 1, Taken: time.Unix(1, 0)})
		}))
		r.want("before", "photos", "a.jpg: old, details", "b.jpg: 256 of b.jpg, old, details", "c.jpg: 256 of c.jpg, details")
		r.made = nil
		r.run()
		r.wantMade("another version", "a.jpg 256", "b.jpg 256", "c.jpg 0 details")
		r.want("after", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: 256 of b.jpg, details", "c.jpg: 256 of c.jpg, details")
	})
}

// What can pass is not noted: the next scan tries again.
func TestTroubleThatPasses(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/share/1.jpg=1", "photos/share/2.jpg=2", "photos/share/3.jpg=3", "photos/cloud/4.jpg=4", "photos/5.jpg=5", "photos/6.jpg=6")
		r.places = []storage.Place{{ID: -1, Path: "photos/cloud", Kind: storage.Cloud}, {ID: -2, Path: "photos/share", Kind: storage.Network}}
		r.onMake = func(_ context.Context, name string) (string, error) {
			switch name {
			case "6.jpg":
				r.write("photos/6.jpg=x")
				must(t, os.Chtimes(filepath.Join(r.root, "photos/6.jpg"), time.Now(), time.Now()))
			case "1.jpg", "2.jpg", "3.jpg":
				// The share goes away in the middle, and the program sees a broken file.
				r.set(func() {
					for _, n := range []string{"1", "2", "3"} {
						r.faults["photos/share/"+n+".jpg"] = unix.EHOSTDOWN
					}
				})
				return "it is broken", nil
			}
			return "", nil
		}
		r.scan()
		r.run()
		nothing := []string{"1.jpg: nothing", "2.jpg: nothing", "3.jpg: nothing", "4.jpg: nothing", "5.jpg: 256 of 5.jpg, details", "6.jpg: nothing"}
		r.want("the share is gone", "photos", nothing...)
		// Each worker can wait for the share once.
		if r.opened["photos/share/1.jpg"] && r.opened["photos/share/2.jpg"] && r.opened["photos/share/3.jpg"] {
			t.Error("the share was asked again")
		}
		if s := r.Status(); s.State != preview.Idle || s.Done != 1 || s.Files != 5 {
			t.Errorf("the status is %+v", s)
		}
		r.set(func() { clear(r.faults); r.onMake, r.made = nil, nil })
		r.scan()
		settle()
		r.wantMade("the share is back", "1.jpg 256 details", "2.jpg 256 details", "3.jpg 256 details", "6.jpg 256 details")
	})
}

// A job gets the disk at once, and the rest is made after it.
func TestAJobComesFirst(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		hold := true
		r.onMake = func(ctx context.Context, name string) (string, error) {
			if name == "b.jpg" && locked(r, func() bool { return hold }) {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "", nil
		}
		r.write("photos/a.jpg=1", "photos/b.jpg=2", "photos/c.jpg=3")
		sub := r.bus.Subscribe()
		defer sub.Close()
		r.scan()
		r.set(func() { r.noisy = true })
		r.run()
		later()
		if len(r.made) != 0 {
			t.Error("it did not wait for the scanner")
		}
		r.set(func() { r.noisy = false })
		later()
		if s := r.Status(); s.State != preview.Making || s.Files != 3 || s.Done != 2 || s.WaitsForJob != 0 {
			t.Errorf("at work: %+v", s)
		}
		r.set(func() { r.job, hold = 57, false })
		later()
		if s := r.Status(); s.State != preview.Making || s.Done != 2 || s.WaitsForJob != 57 {
			t.Errorf("during a job: %+v", s)
		}
		if n := locked(r, func() int { return r.makers }); n != 0 {
			t.Errorf("%d makers run during a job", n)
		}
		r.want("during a job", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: nothing", "c.jpg: 256 of c.jpg, details")
		time.Sleep(time.Hour)
		r.made = nil
		r.set(func() { r.job = 0 })
		later()
		r.wantMade("after the job", "b.jpg 256 details")
		if s := r.Status(); s.State != preview.Idle || s.Done != 3 || s.WaitsForJob != 0 {
			t.Errorf("at the end: %+v", s)
		}
		n := 0
		for len(sub.C) > 0 {
			if (<-sub.C).Event == (events.PreviewsProgress{}) {
				n++
			}
		}
		if n < 4 || n > 12 {
			t.Errorf("%d events for an hour with hardly any progress", n)
		}
	})
}

// Overview says how far the previews of each collection are that waits to be written.
func TestEachCollectionHasItsOwnProgress(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		hold := true
		r.onMake = func(ctx context.Context, name string) (string, error) {
			if name == "b.jpg" && locked(r, func() bool { return hold }) {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "", nil
		}
		r.create("family", collection.Photos)
		r.create("games", collection.Archive)
		r.write("photos/a.jpg=1", "photos/copy of a.jpg=1", "photos/b.jpg=2", "photos/c.jpg=3", "family/d.jpg=4", "family/e.mp4=5", "games/cover.jpg=6")
		r.scan()
		r.run()
		later()
		s := r.Status()
		if got, want := s.Of("photos"), (preview.CollectionStatus{Collection: "photos", Files: 3, Done: 2}); got != want {
			t.Errorf("photos at work: %+v, want %+v", got, want)
		}
		if got, want := s.Of("family"), (preview.CollectionStatus{Collection: "family", Files: 2, Done: 2}); got != want {
			t.Errorf("family at work: %+v, want %+v", got, want)
		}
		if got := s.Of("games"); got != (preview.CollectionStatus{}) {
			t.Errorf("an archive has %+v", got)
		}
		if s.State != preview.Making || s.Files != 5 || s.Done != 4 {
			t.Errorf("all at work: %+v", s)
		}
		r.set(func() { r.job, hold = 57, false })
		later()
		r.set(func() { r.job = 0 })
		later()
		// Each collection counts what Status counts, so the numbers add up.
		end := r.Status()
		end.Collections[0].Done = -1 // a caller cannot change the numbers of the service
		end = r.Status()
		photos, family := end.Of("photos"), end.Of("family")
		if photos.Done != photos.Files || photos.Files < 3 || family != (preview.CollectionStatus{Collection: "family", Files: 2, Done: 2}) {
			t.Errorf("at the end: photos %+v, family %+v", photos, family)
		}
		if end.Files != photos.Files+family.Files || end.Done != photos.Done+family.Done {
			t.Errorf("at the end: all %d of %d, collections %+v", end.Done, end.Files, end.Collections)
		}
	})
}

// The scanner reads the last new file while somebody makes the list of what is missing, and no
// event follows.
func TestAFileThatIsReadMeanwhile(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1")
		r.scan()
		r.noisy = true
		r.onBusy = func() {
			if r.Status().Files != 1 || !locked(r, func() bool { return r.noisy }) {
				return // there is no list yet, or this has happened
			}
			r.write("photos/b.jpg=2")
			r.record()
			r.set(func() { r.noisy = false })
		}
		r.run()
		later()
		r.wantMade("after the scan", "a.jpg 256 details", "b.jpg 256 details")
	})
}

func TestProgressIsPublishedOnceASecond(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		for i := range 300 {
			r.write(fmt.Sprintf("photos/%03d.jpg=%d", i, i))
		}
		r.onMake = func(context.Context, string) (string, error) { time.Sleep(50 * time.Millisecond); return "", nil }
		r.scan()
		sub := r.bus.Subscribe()
		defer sub.Close()
		began := time.Now()
		r.run()
		for r.Status().State == preview.Making {
			time.Sleep(time.Second)
		}
		n := 0
		for len(sub.C) > 0 {
			if (<-sub.C).Event == (events.PreviewsProgress{}) {
				n++
			}
		}
		if seconds := int(time.Since(began).Seconds()); n < 5 || n > seconds+3 {
			t.Errorf("%d events in %d s", n, seconds)
		}
		if s := r.Status(); s.Done != 300 {
			t.Errorf("the status is %+v", s)
		}
	})
}

// A restart goes on where it stopped.
func TestARestart(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		for i := range 20 {
			r.write(fmt.Sprintf("photos/%02d.jpg=%d", i, i))
		}
		r.onMake = func(ctx context.Context, name string) (string, error) {
			if name >= "10" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "", nil
		}
		r.scan()
		r.run()
		r.end()
		r.onMake, r.made = nil, nil
		r.open()
		r.run()
		var want []string
		for i := range 10 {
			want = append(want, fmt.Sprintf("%d.jpg 256 details", i+10))
		}
		r.wantMade("after a restart", want...)
	})
}

// Everything comes back by itself when somebody deletes the file.
func TestThePreviewsAreDeleted(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1", "photos/b.jpg=2")
		r.scan()
		r.run()
		r.end()
		r.made = nil
		for _, name := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(filepath.Join(r.data, store.PreviewsFileName+name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
		r.open()
		r.run()
		r.wantMade("without the file", "a.jpg 256", "b.jpg 256")
		r.want("without the file", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: 256 of b.jpg, details")
	})
}

func TestTheProgramsDoNotWork(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1")
		r.broken = errors.New("vipsthumbnail does not work")
		r.scan()
		r.run()
		r.want("broken programs", "photos", "a.jpg: nothing")
		if s := r.Status(); s.State != preview.Idle || s.Done != 0 {
			t.Errorf("the status is %+v", s)
		}
		r.set(func() { r.broken = nil })
		time.Sleep(time.Hour)
		settle()
		r.want("an hour later", "photos", "a.jpg: 256 of a.jpg, details")
	})
}

// The position must not get in when somebody switches it off while the photo is read.
func TestGPSIsSwitchedOffMeanwhile(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1")
		r.photos("photos", collection.PhotoChanges{SaveGPS: new(true)})
		r.scan()
		changed := false
		r.onMake = func(context.Context, string) (string, error) {
			if !changed {
				changed = true
				r.photos("photos", collection.PhotoChanges{SaveGPS: new(false)})
			}
			return "", nil
		}
		r.run()
		r.want("switched off", "photos", "a.jpg: 256 of a.jpg, details")
	})
}

// A content that the catalog forgets loses its preview.
func TestWhatNobodyHasAnyMore(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.write("photos/a.jpg=1")
		r.scan()
		r.run()
		must(t, r.collections.Delete(r.t.Context(), "photos"))
		settle()
		if rows, err := r.previews.Read().ListPreviewUsage(r.t.Context()); err != nil || len(rows) != 0 {
			t.Errorf("a deleted collection has %v, %v", rows, err)
		}
	})
}

// Every worker has a maker of its own, and no more run at once than allowed.
func TestWorkers(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		for i := range 20 {
			r.write(fmt.Sprintf("photos/%02d.jpg=%d", i, i))
		}
		most := 0
		r.onMake = func(context.Context, string) (string, error) {
			r.set(func() { most = max(most, r.makers) })
			time.Sleep(time.Second)
			return "", nil
		}
		r.scan()
		began := time.Now()
		r.run()
		for r.Status().State == preview.Making {
			time.Sleep(100 * time.Millisecond)
		}
		if took := time.Since(began).Round(time.Second); most != 2 || took != 10*time.Second {
			t.Errorf("%d makers took %s", most, took)
		}
	})
}

// Whoever keeps a picture sees by its tag that there is another one.
func TestPictures(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		hash := func(text string) catalog.SHA256 { return sha256.Sum256([]byte(text)) }
		picture := func(text, want string, place preview.Place, failed bool) string {
			t.Helper()
			content, known, err := r.Picture(r.t.Context(), r.number("photos"), hash(text))
			if err != nil || string(content) != want || cmp.Or(known.Place, preview.None) != place || known.Failed != failed || (known.Tag != "") != (place == preview.Local) {
				t.Errorf("%s has the picture %q, %+v, %v", text, content, known, err)
			}
			all, err := r.Known(r.t.Context(), r.number("photos"), []catalog.SHA256{hash("nothing"), hash(text)})
			if err != nil || !reflect.DeepEqual(all[hash(text)], known) {
				t.Errorf("%s is %+v in a list, and %+v by itself, %v", text, all, known, err)
			}
			return known.Tag
		}
		r.onMake = func(_ context.Context, name string) (string, error) {
			if name == "bad.jpg" {
				return "it crashed", nil
			}
			return "", nil
		}
		r.write("photos/a.jpg=1", "photos/bad.jpg=2")
		r.scan()
		picture("1", "", preview.None, false)
		r.run()
		first := picture("1", "256 of a.jpg", preview.Local, false)
		picture("2", "", preview.None, true)
		r.create("family", collection.Photos)
		if _, known, err := r.Picture(r.t.Context(), r.number("family"), hash("1")); err != nil || known.Place != "" || known.Failed {
			t.Errorf("another collection has the picture: %+v, %v", known, err)
		}

		pass(time.Second)
		r.photos("photos", collection.PhotoChanges{PreviewPx: new(400)})
		settle()
		second := picture("1", "400 of a.jpg", preview.Local, false)
		if first == second {
			t.Errorf("another picture has the same tag %s", first)
		}
		r.set(func() { r.onMake = func(context.Context, string) (string, error) { return "no memory", nil } })
		pass(time.Second)
		r.photos("photos", collection.PhotoChanges{PreviewPx: new(96)})
		settle()
		picture("1", "400 of a.jpg", preview.Local, false)
	})
}

// A job that waits for the previews of its collection gets them although it runs, before
// those of all others, and also while the scanner waits for the job.
func TestAJobWaitsForPreviews(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.create("family", collection.Photos)
		r.write("photos/a.jpg=1", "photos/b.jpg=2", "family/c.jpg=3", "family/broken.jpg=4")
		r.scan()
		r.set(func() { r.job, r.noisy = 57, true })
		// A program ends when the work is interrupted, as those of preview.Tools do. One that
		// went on would deliver its picture, which would be kept or not depending on whether
		// the check of the file came before the end of its context.
		r.onMake = slowly
		r.faults["family/broken.jpg"] = os.ErrPermission
		r.run()
		later()
		r.wantMade("during the job")
		if n, err := r.Service.Missing(r.t.Context(), "family"); n != 2 || err != nil {
			t.Errorf("%d are missing, %v", n, err)
		}

		end := r.Hurry(57, "family", 0)
		if _, working := r.Left(); !working {
			t.Error("nobody works for the job")
		}
		for range 30 {
			if _, working := r.Left(); !working {
				break
			}
			pass(time.Second)
		}
		if left, working := r.Left(); left != 0 || working {
			t.Errorf("%d are left, working = %t", left, working)
		}
		r.want("for the job", "family", "broken.jpg: nothing", "c.jpg: 256 of c.jpg, details")
		if n, err := r.Service.Missing(r.t.Context(), "family"); n != 1 || err != nil {
			t.Errorf("%d are missing, %v", n, err)
		}
		end()
		later()
		later()
		r.want("the job writes", "photos", "a.jpg: nothing", "b.jpg: nothing")
		if n := locked(r, func() int { return r.makers }); n != 0 {
			t.Errorf("%d makers run while the job writes", n)
		}

		r.set(func() { r.job, r.noisy = 0, false })
		later()
		later()
		r.want("after the job", "photos", "a.jpg: 256 of a.jpg, details", "b.jpg: 256 of b.jpg, details")

		// Nothing is left to do, so nobody waits long.
		end = r.Hurry(58, "photos", 0)
		settle()
		if _, working := r.Left(); working {
			t.Error("there is nothing to wait for")
		}
		end()

		// The programs are gone.
		r.write("family/d.jpg=5")
		r.scan()
		r.set(func() { r.broken = errors.New("no vips") })
		later()
		end = r.Hurry(59, "family", 0)
		later()
		if _, working := r.Left(); working {
			t.Error("nothing comes without the programs")
		}
		end()
	})
}

// willWrite gives a job the photos that it writes to its next volume, and adds the job for 0.
func (r *rig) willWrite(job int64, paths ...string) int64 {
	r.t.Helper()
	ctx := r.t.Context()
	photos := r.number("photos")
	must(r.t, r.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		if job == 0 {
			job, err = q.AddJob(ctx, gen.AddJobParams{Kind: "write", Title: "Write", Tapes: "[]", Params: "{}", State: "running", Access: "new"})
		}
		return errors.Join(err, q.DeleteJobItems(ctx, job))
	}))
	for n, path := range paths {
		f := catalogtest.File(r.t, r.store, r.file(photos, path).ID)
		must(r.t, r.store.WriteTx(ctx, func(q *gen.Queries) error {
			return q.AddJobItem(ctx, gen.AddJobItemParams{Job: job, N: int64(n) + 1, Item: f.Item})
		}))
	}
	return job
}

// onTape puts photos of the collection "photos" on a tape, and returns its number.
func (r *rig) onTape(paths ...string) int64 {
	r.t.Helper()
	ctx := r.t.Context()
	photos := r.number("photos")
	tape := catalogtest.Tape(r.t, r.store, photos)
	var written []catalog.Written
	for i, path := range paths {
		f := catalogtest.File(r.t, r.store, r.file(photos, path).ID)
		written = append(written, catalog.Written{
			Partition: "b", Block: int64(i), Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256},
		})
	}
	ids, err := r.catalog.RecordWritten(ctx, tape, 1, catalogtest.Now, written)
	must(r.t, err)
	must(r.t, r.catalog.Verified(ctx, ids, catalogtest.Now))
	return tape
}

// slowly lets every preview take four seconds, unless the work is interrupted.
func slowly(ctx context.Context, _ string) (string, error) {
	select {
	case <-time.After(4 * time.Second):
		return "", nil
	case <-ctx.Done():
		return "", context.Cause(ctx)
	}
}

// While a job waits, the photos of its volume come first, and of these the newest: those that it
// writes, and those that the tape has already. So the tape gets as many as there is time for. Then
// comes the rest of the collection. The next volume of the same job has photos of its own.
func TestTheVolumeOfAJobComesFirst(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.Workers = 1
		r.create("family", collection.Photos)
		r.write("photos/2005/there.jpg=1", "photos/2010/a.jpg=2", "photos/2010/b.jpg=3", "photos/2015/c.jpg=4", "photos/2016/d.jpg=5",
			"photos/2026/e.jpg=6", "photos/2026/same-as-a.jpg=2", "family/f.jpg=7")
		r.date("photos/2005/there.jpg=2005-01-01 12:00", "photos/2010/a.jpg=2010-01-01 12:00", "photos/2010/b.jpg=2010-01-02 12:00", "photos/2015/c.jpg=2015-01-01 12:00",
			"photos/2016/d.jpg=2016-01-01 12:00", "photos/2026/e.jpg=2026-01-01 12:00", "photos/2026/same-as-a.jpg=2026-01-02 12:00")
		r.scan()
		tape := r.onTape("photos/2005/there.jpg")
		job := r.willWrite(0, "photos/2010/a.jpg", "photos/2010/b.jpg")
		r.onMake = slowly
		r.run()
		pass(time.Second)
		r.wantOrder("before the job", "same-as-a.jpg")

		r.set(func() { r.job = job })
		later()
		r.wantOrder("the job runs")
		end := r.Hurry(job, "photos", tape)
		pass(13 * time.Second)
		r.wantOrder("for the first volume", "b.jpg", "a.jpg", "there.jpg", "e.jpg")
		if left, working := r.Left(); left == 0 || !working {
			t.Errorf("%d are left, working = %t", left, working)
		}
		end() // its time is over
		later()
		r.wantOrder("the job writes")

		r.willWrite(job, "photos/2015/c.jpg")
		end = r.Hurry(job, "photos", 0)
		pass(9 * time.Second)
		r.wantOrder("for the second volume", "c.jpg", "e.jpg", "d.jpg")

		// The job is cancelled while it waits.
		r.set(func() { r.job = 0 })
		end()
		later()
		later()
		r.wantOrder("after the job", "d.jpg", "f.jpg")
		if s := r.Status(); s.State != preview.Idle || s.Files != 8 || s.Done != 8 {
			t.Errorf("at the end: %+v", s)
		}
	})
}

// What is planned for a job that waits does not outlast it.
func TestTheOrderAfterAJobWasCancelled(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.Workers = 1
		r.write("photos/a.jpg=1", "photos/b.jpg=2", "photos/c.jpg=3")
		r.date("photos/a.jpg=2010-01-01 12:00", "photos/b.jpg=2011-01-01 12:00", "photos/c.jpg=2026-01-01 12:00")
		r.scan()
		job := r.willWrite(0, "photos/a.jpg", "photos/b.jpg")
		r.onMake = slowly
		r.set(func() { r.job = job })
		r.run()
		end := r.Hurry(job, "photos", 0)
		pass(time.Second)
		r.set(func() { r.job = 0 })
		end()
		later()
		later()
		r.wantOrder("the newest first again", "b.jpg", "c.jpg", "b.jpg", "a.jpg")
	})
}

// A tape gets what is here, and learns why something is not.
func TestPreviewsForATape(t *testing.T) {
	t.Parallel()
	bubble(t, func(r *rig) {
		r.onMake = func(_ context.Context, name string) (string, error) {
			if name == "bad.jpg" {
				return "it crashed", nil
			}
			return "", nil
		}
		r.write("photos/a.jpg=1", "photos/bad.jpg=2")
		r.scan()
		r.run()
		p, err := r.Of(r.t.Context(), "photos")
		must(t, err)
		a, bad, unknown := catalog.SHA256(sha256.Sum256([]byte("1"))), catalog.SHA256(sha256.Sum256([]byte("2"))), catalog.SHA256{}
		known, err := p.Known(r.t.Context(), []catalog.SHA256{a, bad, unknown})
		must(t, err)
		if want := map[catalog.SHA256]ontape.Preview{a: {Bytes: int64(len("256 of a.jpg"))}, bad: {Missing: ontape.Unreadable}}; !maps.Equal(known, want) {
			t.Errorf("known = %v, want %v", known, want)
		}
		if picture, err := p.JPEG(r.t.Context(), a); string(picture) != "256 of a.jpg" || err != nil {
			t.Errorf("the picture is %q, %v", picture, err)
		}
		if picture, err := p.JPEG(r.t.Context(), bad); picture != nil || err != nil {
			t.Errorf("the picture is %q, %v", picture, err)
		}
		if _, err := r.Of(r.t.Context(), "games"); err == nil {
			t.Error("a collection that is not there has previews")
		}
	})
}

// picture returns a JPEG whose sides have some pixels, with a comment of so many bytes.
func picture(t *testing.T, px, comment int) []byte {
	t.Helper()
	var out bytes.Buffer
	must(t, jpeg.Encode(&out, image.NewGray(image.Rect(0, 0, px, px/2)), nil))
	content := out.Bytes()[2:]
	for comment > 0 { // each has its length in two bytes
		n := min(comment, 60_000)
		content = slices.Concat([]byte{0xff, 0xfe, byte((n + 2) >> 8), byte(n + 2)}, make([]byte, n), content)
		comment -= n
	}
	return append([]byte{0xff, 0xd8}, content...)
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	must(t, err)
	return info.Size()
}

func (r *rig) remove(path string) { r.t.Helper(); must(r.t, os.Remove(filepath.Join(r.root, path))) }
