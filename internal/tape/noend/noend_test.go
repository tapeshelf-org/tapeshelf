package noend_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/noend"
)

const (
	serial = "HU1"
	file   = "games/a"
)

// rig is a drive and a server with a library. T001 is in it, and has a file that was read back.
type rig struct {
	*testing.T
	shelf    *fake.Shelf
	drive    *fake.Drive
	ours     *fake.Tape // T001
	store    *store.Store
	bus      *events.Bus
	library  *library.Library
	registry *drives.Registry
	stop     func()
}

func with(t *testing.T, silent bool, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{T: t, store: storetest.New(t)}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		r.drive, err = r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5, Speed: 100, EndUnknown: silent})
		r.must(err)
		r.start()
		defer func() { r.stop() }()
		_, err = catalog.New(r.store).AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 1, CreatedAt: catalogtest.Now})
		r.must(err)
		catalogtest.Scan(t, catalog.New(r.store), catalog.Batch{Collection: 1, Found: []catalog.Found{catalogtest.Found(file, []byte("a"))}})
		r.ours = r.write(r.library)
		f(t, r)
	})
}

// start starts the parts of a server that the watcher needs.
func (r *rig) start() {
	r.Helper()
	log := slog.New(slog.DiscardHandler)
	r.bus = events.New()
	r.library = r.libraryOf(r.store, r.bus)
	var err error
	r.registry, err = drives.Open(r.Context(), log, r.store, r.bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.drive}, nil })
	r.must(err)
	r.registry.Recognize(r.library.Numbers)
	watcher := noend.Watcher{Log: log, Bus: r.bus, Library: r.library, Drives: r.registry}
	ctx, cancel := context.WithCancel(r.Context())
	var running sync.WaitGroup
	running.Go(func() { r.registry.Run(ctx) })
	running.Go(func() { watcher.Run(ctx) })
	r.stop = func() {
		cancel()
		running.Wait()
	}
	r.wait(enough)
}

func (r *rig) libraryOf(st *store.Store, bus *events.Bus) *library.Library {
	r.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.TempDir()})
	r.must(err)
	current, err := settings.Open(r.Context(), cfg, st)
	r.must(err)
	return library.New(st, bus, current)
}

func (r *rig) must(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// enough is how long everything takes that has begun, on the fake clock.
const enough = 10 * time.Minute

func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// write makes a tape of a library with one file, which was read back.
func (r *rig) write(l *library.Library) *fake.Tape {
	r.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 1_000_000})
	r.must(err)
	h := jobtest.NewTape(r, r.shelf, tp, l, 1, library.Target{Collection: "games", Volume: 1, Copy: 1}, 0)
	h.Put(file, catalogtest.Now, []byte("a"))
	usage := h.End()
	if l != r.library {
		return tp
	}
	files := catalog.New(r.store)
	found := catalogtest.Found(file, []byte("a"))
	ids, err := files.RecordWritten(r.Context(), h.Made.Row, 1, time.Now(), []catalog.Written{{Size: 1, Content: &catalog.WrittenContent{File: 1, Size: 1, ModTime: found.ModTime, SHA256: *found.SHA256}}})
	r.must(err)
	r.must(files.Verified(r.Context(), ids, time.Now()))
	r.must(l.Change(r.Context(), func(t *library.Tx) error { return t.Written(h.Made.ID, usage) }))
	return tp
}

// insert puts a tape into the drive.
func (r *rig) insert(tp *fake.Tape) {
	r.Helper()
	r.must(r.drive.Insert(tp))
	r.wait(enough)
}

func (r *rig) takeOut() {
	r.Helper()
	r.must(errors.Join(r.drive.Eject(), r.drive.TakeOut()))
}

func (r *rig) tape() library.Tape {
	r.Helper()
	t, err := r.library.Tape(r.Context(), "T001")
	r.must(err)
	return t
}

// wantCounts wants nothing to have happened to T001.
func (r *rig) wantCounts(when string) {
	r.Helper()
	if one := r.tape(); one.Condition != library.OK || one.NoEndAt != nil {
		r.Errorf("%s: the tape is %+v", when, one)
	}
}

func TestATapeOfTheLibrary(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		r.insert(r.ours)
		r.wantCounts("with its end")

		r.takeOut()
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.wantCounts("before anybody has looked")
		r.insert(r.ours)
		found := r.tape()
		if found.Condition != library.Damaged || found.NoEndAt == nil {
			t.Fatalf("the tape is %+v", found)
		}

		// It is recorded once, also if the tape comes back and after a restart.
		changes := r.bus.Subscribe()
		defer changes.Close()
		r.takeOut()
		r.insert(r.ours)
		for len(changes.C) > 0 {
			if e, ok := (<-changes.C).Event.(events.TapeUpdated); ok {
				t.Errorf("the tape has changed again: %+v", e)
			}
		}
		r.stop()
		r.start()
		if again := r.tape(); !reflect.DeepEqual(again, found) {
			t.Errorf("after a restart, the tape is %+v, want %+v", again, found)
		}
	})
}

// Only the label says which tape it is. It gets its number and is never foreign, and it does not count any more.
func TestATapeKnownByItsLabel(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		r.takeOut()
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.must(r.ours.LoseIndex())
		r.insert(r.ours)
		in := r.registry.List()[0].Loaded
		if in == nil || in.Tape != "T001" || in.Foreign || in.LTFS || in.Blank || in.Cartridge.Volume.UUID != "" {
			t.Errorf("the drive has %+v", in)
		}
		if got := r.registry.Volumes(); len(got) > 0 {
			t.Errorf("the volumes %q can be mounted", got)
		}
		if one := r.tape(); one.Condition != library.Damaged || one.NoEndAt == nil {
			t.Errorf("the tape is %+v", one)
		}
	})
}

// The power was gone while tapeshelf did not run, or it ended before it could record it.
func TestAfterAStart(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		r.stop()
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.must(r.drive.Insert(r.ours))
		r.wantCounts("while nobody looks")
		r.start()
		if one := r.tape(); one.Condition != library.Damaged || one.NoEndAt == nil {
			t.Errorf("after the start, the tape is %+v", one)
		}
	})
}

// A job finds out by itself what its tape is. The watcher waits until the drive is free.
func TestNotWhileAJobHasTheDrive(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.must(r.registry.Use(t.Context(), serial, 7, func(d tape.Drive) error {
			if err := errors.Join(r.drive.Insert(r.ours), d.Load(t.Context())); err != nil {
				return err
			}
			if s, err := d.Status(t.Context()); err != nil || s.Tape == nil || s.Tape.End != tape.EndMissing {
				t.Errorf("the job sees %+v, %v", s.Tape, err)
			}
			r.bus.Publish(events.DriveUpdated{Drive: serial})
			r.wait(enough)
			r.wantCounts("while a job has the drive")
			return nil
		}))
		r.wait(enough)
		if one := r.tape(); one.Condition != library.Damaged || one.NoEndAt == nil {
			t.Errorf("after the job, the tape is %+v", one)
		}
	})
}

// A tape of nobody and a tape of another library are not the business of this one.
func TestOtherTapes(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		other := storetest.New(t)
		_, err := catalog.New(other).AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 1, CreatedAt: catalogtest.Now})
		r.must(err)
		theirs := r.write(r.libraryOf(other, events.New())) // which is T001 too
		jobtest.LoseEnd(t, r.shelf, theirs)
		r.insert(theirs)
		if d := r.registry.List()[0]; d.Loaded == nil || d.Loaded.Cartridge.End != tape.EndMissing {
			t.Errorf("the drive has %+v", d.Loaded)
		}
		r.wantCounts("with the tape of another library")
	})
}

func TestADriveThatDoesNotSayIt(t *testing.T) {
	with(t, true, func(t *testing.T, r *rig) {
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.insert(r.ours)
		r.wantCounts("in a drive that does not say it")
	})
}

// The problem of the tape has the numbers of now, and it ends by itself.
func TestTheProblemFollowsTheScans(t *testing.T) {
	with(t, false, func(t *testing.T, r *rig) {
		only := func() (files int64, open bool) {
			t.Helper()
			p, err := problem.OfTape(t.Context(), r.store.Read(), problem.TapeNoEnd, "T001")
			r.must(err)
			if p == nil {
				return 0, false
			}
			var f problem.NoEndFacts
			r.must(p.Facts(&f))
			if !f.Counted {
				t.Error("nobody has counted")
			}
			return f.OnlyFiles, true
		}
		scan := func(b catalog.Batch) {
			t.Helper()
			b.Collection = 1
			catalogtest.Scan(t, catalog.New(r.store), b)
			r.bus.Publish(events.ScanDone{})
			r.wait(enough)
		}
		scan(catalog.Batch{Gone: []int64{1}})
		jobtest.LoseEnd(t, r.shelf, r.ours)
		r.insert(r.ours)
		if n, open := only(); n != 1 || !open {
			t.Errorf("%d files are only on the tape, and the problem is open: %t", n, open)
		}
		scan(catalog.Batch{Found: []catalog.Found{catalogtest.Found(file, []byte("a"))}})
		if _, open := only(); open {
			t.Error("the problem is open although the NAS has the file again")
		}
	})
}
