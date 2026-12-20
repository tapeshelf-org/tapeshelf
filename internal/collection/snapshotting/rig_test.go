package snapshotting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

const gb = 1_000_000_000

// rig is a server on the fake clock whose jobs are real in all but one thing: they write no tape.
// What they leave in the catalog is the same. So a year takes a moment, and what the jobs write
// is the matter of the tests of archiving.
type rig struct {
	*testing.T
	nas   string
	shelf *fake.Shelf
	drive *fake.Drive
	// how says what a job does, and ahead how far its clock is ahead.
	how   ending
	ahead time.Duration

	store       *store.Store
	bus         *events.Bus
	catalog     *catalog.Catalog
	library     *library.Library
	collections *collection.Collections
	engine      *job.Engine
	drives      *jobtest.Drives
	setup       *setup.Setup
	stop        func()
}

type ending string

const (
	takes ending = ""
	fails ending = "fails"
	waits ending = "waits" // for a tape that nobody brings
	none  ending = "none"  // is done without a snapshot
)

// taker takes the place of the kind in the steps.
type taker struct {
	job.Kind
	job.Ender
	job.Follower
	r *rig
}

func (k taker) Look(context.Context, job.Record, tape.DriveInfo, tape.Status) (job.Sight, error) {
	return job.NotYet, nil
}

func (k taker) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	if run.Step() != job.StepFinalize {
		return job.End(), nil
	}
	switch k.r.how {
	case fails:
		return job.Outcome{}, errors.New("the job fails")
	case waits:
		return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: 5}), nil
	case none:
		return job.End(), nil
	}
	var p struct{ Collection string }
	if err := run.Params(&p); err != nil {
		return job.Outcome{}, err
	}
	err := run.Save(struct{}{}, func(ctx context.Context, q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		id, err1 := tx.Freeze(p.Collection, run.ID, time.Now().Add(k.r.ahead))
		row, err2 := k.r.tape(ctx, q, p.Collection, run.ID)
		_, err3 := tx.PutSnapshotOnTape(id, row, gb, false)
		return errors.Join(err1, err2, err3, tx.SnapshotDone(id))
	})
	if err != nil {
		return job.Outcome{}, err
	}
	k.r.collections.SnapshotTaken(p.Collection)
	return job.End(), nil
}

// tape returns the row of the tape of a collection, and formats one if it has none.
func (r *rig) tape(ctx context.Context, q *gen.Queries, slug string, job int64) (int64, error) {
	volumes, err := library.Volumes(ctx, q)
	if err != nil {
		return 0, err
	}
	for _, v := range volumes {
		if v.Collection == slug && v.State == library.VolumeOpen {
			return v.Row, nil
		}
	}
	tx, err := r.library.In(ctx, q)
	if err != nil {
		return 0, err
	}
	t, err1 := tx.Reserve(job, library.Target{Collection: slug, Copy: 1})
	begun, err2 := tx.Begin(job, tape.Tape{Cartridge: "C" + t.ID, Generation: 5})
	_, err3 := tx.Formatted(job, tape.VolumeInfo{UUID: "u" + t.ID, Barcode: begun.Barcode}, tape.Usage{Capacity: plan.Capacity(5), Free: plan.Capacity(5)})
	return t.Row, errors.Join(err1, err2, err3)
}

// with starts a server whose setup has ended. The clock begins on January 1 in the year 2000.
func with(t *testing.T, f func(*rig)) {
	t.Parallel()
	inSetup(t, func(r *rig) {
		r.must(r.setup.End(r.Context()))
		f(r)
	})
}

func inSetup(t *testing.T, f func(*rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{T: t, nas: t.TempDir()}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		r.drive, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1000})
		r.must(err)
		r.drives = &jobtest.Drives{}
		r.drives.Set(r.drive)
		r.start(storetest.New(t))
		defer func() { r.stop() }()
		f(r)
	})
}

func (r *rig) start(st *store.Store) {
	r.Helper()
	ctx, cancel := context.WithCancel(r.Context())
	log, bus := slog.New(slog.DiscardHandler), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.TempDir()})
	r.must(err)
	current, err := settings.Open(ctx, cfg, st)
	r.must(err)
	folders := storage.New(storage.Config{Root: r.nas, Log: log, Bus: bus})
	r.store, r.bus, r.catalog, r.library = st, bus, catalog.New(st), library.New(st, bus, current)
	r.collections, r.setup = collection.New(st, bus, folders), setup.New(st, bus)
	kind := archiving.New(archiving.Config{Log: log, Collections: r.collections, Catalog: r.catalog, Library: r.library, Drives: r.drives}).Snapshots()
	r.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: r.drives, Explain: func(err error) *fault.Error {
		return &fault.Error{Code: fault.Internal, Message: err.Error(), Cause: err}
	}})
	r.engine.Register(archiving.SnapshotName, taker{kind, kind.(job.Ender), kind.(job.Follower), r})
	r.must(r.engine.Start(ctx))
	schedule := Schedule{Log: log, Collections: r.collections, Drives: r.drives}
	automatic := archiving.Automatic{
		Log: log, Bus: bus, Collections: r.collections, Drives: r.drives, Jobs: r.engine,
		Also: []func(context.Context, *job.Engine) error{schedule.Keep},
	}
	done := make(chan struct{})
	go func() { defer close(done); automatic.Run(ctx) }()
	r.stop = func() { r.engine.Stop(); cancel(); <-done }
	r.settle()
}

func (r *rig) must(err error) {
	if err != nil {
		r.Helper()
		r.Fatal(err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// settle gives everybody the time to do what is due.
func (r *rig) settle() {
	for range 3 {
		jobtest.Settle()
	}
}

// pass lets some time pass on the fake clock, which every test here uses.
func (r *rig) pass(d time.Duration) {
	time.Sleep(d)
	r.settle()
}

// off is the time in which the server is switched off.
func (r *rig) off(until time.Time) {
	r.Helper()
	r.stop()
	time.Sleep(time.Until(until))
	r.start(r.store)
}

// to lets the time pass until shortly after at. An hour before, the server is started again,
// because a server that does nothing for a month still takes minutes of the test.
func (r *rig) to(at time.Time) {
	r.Helper()
	if early := at.Add(-time.Hour); time.Until(early) > 0 {
		r.off(early)
	}
	time.Sleep(time.Until(at) + time.Second)
	r.settle()
}

// day is a moment in the time zone of the server.
func day(year int, month time.Month, day, hour int) time.Time {
	return time.Date(year, month, day, hour, 0, 0, 0, time.Local)
}

// scan finds files of some GB in the folder of a collection, or nothing any more.
func (r *rig) scan(slug string, sizes ...int64) {
	r.Helper()
	row := r.row(slug)
	scan := must(r.catalog.StartScan(r.Context(), time.Now()))
	batch := catalog.Batch{Scan: scan, Collection: row, Belongs: collection.Owns(row)}
	for i, size := range sizes {
		batch.Found = append(batch.Found, catalog.Found{Path: fmt.Sprintf("%s/%d", slug, i), Size: size * gb, ModTime: time.Now()})
	}
	if len(sizes) == 0 {
		folder := must(r.catalog.Folder(r.Context(), row, slug))
		for _, f := range must(r.catalog.Files(r.Context(), folder.ID, paging.Request{Limit: 100})).Items {
			batch.Gone = append(batch.Gone, f.ID)
		}
	}
	must(r.catalog.RecordScan(r.Context(), batch))
	var sources []int64
	for _, f := range r.get(slug).Folders {
		sources = append(sources, f.ID)
	}
	r.must(r.catalog.FinishScan(r.Context(), scan, time.Now(), sources))
	r.bus.Publish(events.ScanDone{})
	r.settle()
}

func (r *rig) row(slug string) (id int64) {
	r.Helper()
	r.must(r.store.ReadTx(r.Context(), func(q *gen.Queries) error {
		rows, err := catalog.In(r.Context(), q).Collections()
		i := slices.IndexFunc(rows, func(c catalog.Collection) bool { return c.Slug == slug })
		id = rows[i].ID
		return err
	}))
	return id
}

func (r *rig) get(slug string) *collection.Collection {
	r.Helper()
	c, err := r.collections.Get(r.Context(), slug)
	r.must(err)
	return c
}

// create adds a collection of snapshots with a file.
func (r *rig) create(name string, months int) {
	r.Helper()
	r.must(os.MkdirAll(r.nas+"/"+name, 0o755))
	kind := collection.Snapshot
	_, err := r.collections.Create(r.Context(), collection.Changes{Name: &name, Kind: &kind, Snapshot: &collection.SnapshotChanges{EveryMonths: &months}},
		[]collection.NewFolder{{Path: r.nas + "/" + name, IncludeSubfolders: true}})
	r.must(err)
	r.scan(name, 10, 20)
}

// begin gives the library a first tape, after which jobs begin by themselves.
func (r *rig) begin() {
	r.Helper()
	name, kind := "games", collection.Archive
	must(r.collections.Create(r.Context(), collection.Changes{Name: &name, Kind: &kind}, nil))
	r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
		_, err := r.tape(r.Context(), q, name, 1_000_000)
		return err
	}))
	r.bus.Publish(events.TapeUpdated{})
	r.settle()
}

func (r *rig) update(slug string, set collection.Changes) {
	r.Helper()
	_, err := r.collections.Update(r.Context(), slug, r.get(slug).Version, set)
	r.must(err)
	r.settle()
}

func (r *rig) every(slug string, months int) {
	r.Helper()
	r.update(slug, collection.Changes{Snapshot: &collection.SnapshotChanges{EveryMonths: &months}})
}

func (r *rig) state(slug string, to collection.State) {
	r.Helper()
	r.update(slug, collection.Changes{State: &to})
}

// taken returns how many snapshots there are.
func (r *rig) taken(slug string) int {
	r.Helper()
	all, err := r.collections.Snapshots(r.Context(), slug)
	r.must(err)
	return len(all)
}

func (r *rig) unfinished() []job.Job {
	r.Helper()
	page, err := r.engine.List(r.Context(), []job.State{job.Scheduled, job.Queued, job.Running, job.Waiting, job.Paused, job.Stopped}, paging.Request{Limit: 100})
	r.must(err)
	return page.Items
}

// want compares the number of snapshots and the jobs that are there, such as "scheduled docs Jan
// 31 02:00". The collection says the same about the next one.
func (r *rig) want(when string, snapshots int, jobs ...string) {
	r.Helper()
	var got []string
	next := map[string]time.Time{}
	for _, j := range r.unfinished() {
		one := string(j.State) + " " + j.Collection
		if j.State == job.Scheduled {
			one += j.ScheduledAt.Format(" Jan 2 15:04")
			next[j.Collection] = *j.ScheduledAt
		}
		got = append(got, one)
	}
	if n := r.taken("docs"); n != snapshots || !slices.Equal(got, jobs) {
		r.Errorf("%s (%s): %d snapshots and the jobs %q, want %d and %q", when, time.Now().Format("2006-01-02 15:04"), n, got, snapshots, jobs)
	}
	if c := r.get("docs"); !c.NextSnapshot.Equal(next["docs"]) {
		r.Errorf("%s: the collection says %v about its next one, and the queue %v", when, c.NextSnapshot, next["docs"])
	}
}

// only returns the only unfinished job.
func (r *rig) only() job.Job {
	r.Helper()
	all := r.unfinished()
	if len(all) != 1 {
		r.Fatalf("there are %d jobs", len(all))
	}
	return all[0]
}
