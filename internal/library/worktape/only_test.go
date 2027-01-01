package worktape_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// rig is a server with one kind of job, which only mounts T001 for writing and unmounts it again. T001 has the files
// g/a and g/b, and both are on the NAS.
type rig struct {
	*testing.T
	shelf   *fake.Shelf
	drive   *jobtest.Drive
	tape    *fake.Tape
	store   *store.Store
	bus     *events.Bus
	catalog *catalog.Catalog
	library *library.Library
	engine  *job.Engine
	// only is what the next job has in Job.Only, and adds and mounts are its Job.Adds and how often it mounts.
	only   *worktape.Only
	adds   bool
	mounts int
}

func with(t *testing.T, f func(*rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{T: t, store: storetest.New(t), bus: events.New(), only: &worktape.Only{StorageDir: "/storage"}, mounts: 1}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drive = jobtest.Watch(drive)
		cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
		r.must(err)
		current, err := settings.Open(t.Context(), cfg, r.store)
		r.must(err)
		r.catalog, r.library = catalog.New(r.store), library.New(r.store, r.bus, current)
		setuptest.Done(t, r.store, r.bus)
		_, err = r.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "g", Name: "G", Kind: "archive", LabelName: "G", Copies: 2, CreatedAt: time.Now()})
		r.must(err)
		catalogtest.Scan(t, r.catalog, catalog.Batch{Collection: 1, Found: []catalog.Found{catalogtest.Found("g/a", []byte("one")), catalogtest.Found("g/b", []byte("two"))}})
		r.tape = r.write(1)
		r.must(r.drive.Drive.(*fake.Drive).Insert(r.tape))

		list := &jobtest.Drives{}
		list.Set(r.drive)
		r.engine = job.New(job.Config{Log: slog.New(slog.DiscardHandler), Store: r.store, Bus: r.bus, Drives: list, Explain: jobtest.Explain})
		r.engine.Register("adds", &jobtest.Kind{OnStep: r.step, OnLook: func(job.Record, tape.Status) (job.Sight, error) { return job.Right, nil }})
		ctx, cancel := context.WithCancel(t.Context())
		r.must(r.engine.Start(ctx))
		defer sync.OnceFunc(func() { r.engine.Stop(); cancel() })()
		f(r)
	})
}

func (r *rig) must(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// write makes a copy of the volume with both files.
func (r *rig) write(copy int) *fake.Tape {
	r.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 10_000_000})
	r.must(err)
	h := jobtest.NewTape(r, r.shelf, tp, r.library, int64(1000+copy), library.Target{Collection: "g", Volume: 1, Copy: copy}, 0)
	var names []string
	var entries []catalog.Written
	for name, text := range map[string]string{"g/a": "one", "g/b": "two"} {
		h.Put(name, time.Time{}, []byte(text))
		names = append(names, name)
		f := catalogtest.FileAt(r, r.catalog, 1, name)
		entries = append(entries, catalog.Written{Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *catalogtest.Found(name, []byte(text)).SHA256}})
	}
	h.Place(names, entries)
	usage := h.End()
	ids, err := r.catalog.RecordWritten(r.Context(), h.Made.Row, int64(1000+copy), time.Now(), entries)
	r.must(err)
	r.must(r.catalog.Verified(r.Context(), ids, time.Now()))
	r.change(func(tx *library.Tx) error { return tx.Written(h.Made.ID, usage) })
	return tp
}

func (r *rig) change(f func(*library.Tx) error) {
	r.Helper()
	r.must(r.library.Change(r.Context(), f))
}

// gone scans a NAS without these files.
func (r *rig) gone(names ...string) {
	r.Helper()
	b := catalog.Batch{Collection: 1}
	for _, name := range names {
		b.Gone = append(b.Gone, catalogtest.FileAt(r, r.catalog, 1, name).ID)
	}
	catalogtest.Scan(r, r.catalog, b)
}

// step is the job.
func (r *rig) step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	known, err := r.library.Tape(ctx, "T001")
	if err != nil {
		return job.Outcome{}, err
	}
	own := worktape.Own{Tape: known.ID, Cartridge: known.Cartridge, Barcode: known.Barcode, UUID: known.UUID, Row: known.Row}
	err = run.Save(nil, func(ctx context.Context, q *gen.Queries) error {
		tx, err := r.library.In(ctx, q)
		if err != nil {
			return err
		}
		action, err := worktape.Answered(ctx, q, tx, run, &own)
		if action == problem.UseBlankTape {
			r.Error("this job has no blank tape")
		}
		return err
	})
	if err != nil {
		return job.Outcome{}, err
	}
	j := worktape.Job{Log: slog.New(slog.DiscardHandler), Library: r.library, Catalog: r.catalog, Run: run, Own: &own, Adds: r.adds, Only: r.only}
	for range r.mounts {
		v, out, err := j.Mount(ctx, tape.ReadWrite, func() error { return nil })
		if v == nil || err != nil {
			return out, err
		}
		if err := v.End(ctx, nil); err != nil {
			return job.Outcome{}, err
		}
		if r.mounts > 1 {
			r.gone("g/a", "g/b")
		}
	}
	return job.End(), nil
}

// asks runs a job until it has ended or asks, and returns what the question says, or "".
func (r *rig) asks() (id int64, text string) {
	r.Helper()
	before := len(r.drive.Operations())
	j, err := r.engine.Queue(r.Context(), job.Spec{Kind: "adds"})
	r.must(err)
	j = jobtest.Follow(r, r.engine, r.bus, j.ID, time.Hour, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped })
	if j.State == job.Done {
		return j.ID, ""
	}
	if j.Problem == nil {
		r.Fatalf("the job is %s\n%s", j.State, jobtest.Lines(r, r.engine, j.ID))
	}
	p, err := problem.Get(r.Context(), r.store.Read(), *j.Problem)
	r.must(err)
	var facts problem.OnlyCopyFacts
	r.must(p.Facts(&facts))
	if p.Kind != problem.OnlyCopy || p.Tape != "T001" {
		r.Fatalf("the problem is %+v", p)
	}
	for _, operation := range r.drive.Operations()[before:] {
		if operation == "mount" {
			r.Error("the job has mounted the tape before it asked")
		}
	}
	return j.ID, fmt.Sprintf("%d files, %d unsure, unknown %v", facts.Files, facts.Unsure, facts.Unknown)
}

func (r *rig) want(when, want string) (id int64) {
	r.Helper()
	id, got := r.asks()
	if got != want {
		r.Errorf("%s: the job asks %q, want %q", when, got, want)
	}
	return id
}

func TestAsksOnceForEachTape(t *testing.T) {
	with(t, func(r *rig) {
		r.want("everything is on the NAS", "")
		r.gone("g/a", "g/b")
		r.only = nil
		r.want("the job has formatted the tape itself", "")
		r.only = &worktape.Only{StorageDir: "/storage"}
		id := r.want("another job comes to it", "2 files, 0 unsure, unknown false")
		j := jobtest.Get(r, r.engine, id)
		_, err := r.engine.Answer(r.Context(), *j.Problem, problem.Continue, nil)
		r.must(err)
		if j := jobtest.Follow(r, r.engine, r.bus, id, time.Hour, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped }); j.State != job.Done {
			r.Errorf("after the answer, the job is %s\n%s", j.State, jobtest.Lines(r, r.engine, id))
		}
		r.want("the owner has agreed", "")
	})
}

// A job that has begun to add does not stop in the middle because of what happens on the NAS since.
func TestAsksOnlyBeforeItBegins(t *testing.T) {
	with(t, func(r *rig) {
		r.mounts = 2
		r.want("the files go away while the job writes", "")
		r.mounts = 1
		r.want("the next job", "2 files, 0 unsure, unknown false")
	})
}

func TestAsksNobodyIfAnotherTapeHasTheFiles(t *testing.T) {
	with(t, func(r *rig) {
		r.write(2)
		r.gone("g/a", "g/b")
		r.want("another tape has both", "")
		r.change(func(tx *library.Tx) error { return tx.Suspect("T101") })
		r.want("it must be checked", "2 files, 2 unsure, unknown false")
		r.change(func(tx *library.Tx) error { return tx.Checked("T101") })
		r.want("it was checked", "")
		r.change(func(tx *library.Tx) error { return tx.Damage("T101") })
		r.want("it is damaged", "2 files, 0 unsure, unknown false")
	})
}

func TestAsksWhenInDoubt(t *testing.T) {
	with(t, func(r *rig) {
		scan := func(report string) {
			id, err := r.catalog.StartScan(r.Context(), time.Now())
			r.must(err)
			r.must(r.catalog.SetScanResult(r.Context(), id, report))
			r.must(r.catalog.FinishScan(r.Context(), id, time.Now(), nil))
		}
		scan(`{"result":"incomplete","problems":[{"path":"/storage/g/a"}]}`)
		r.want("the last scan could not look at a file", "1 files, 1 unsure, unknown false")
		scan(`{"result":"cancelled"}`)
		r.want("the last scan was cancelled", "2 files, 2 unsure, unknown false")
		r.change(func(tx *library.Tx) error { return errors.Join(tx.SetUnlisted("T001", true), tx.FillUnlisted("T001")) })
		r.adds = true // so the tape can be full
		r.gone()
		r.want("the catalog does not know everything on it", "0 files, 0 unsure, unknown true")
	})
}
