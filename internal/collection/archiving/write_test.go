package archiving

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

func TestDescribe(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("later/one")
		r.item("little/one")
		r.put("docs/a", 10)
		g, later, little := r.collect("g"), r.collect("later"), r.collect("little")
		kind, name := collection.Snapshot, "docs"
		docs := must(r.collections.Create(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: r.path("docs")}})).ID
		r.scan()
		change := func(slug string, set collection.Changes) {
			c := must(r.collections.Get(t.Context(), slug))
			must(r.collections.Update(t.Context(), slug, c.Version, set))
		}
		wait, much, stopped := collection.Later, int64(1e9), collection.Stopped
		change(later, collection.Changes{State: &wait})
		change(little, collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: &much}})

		for _, tt := range []struct{ params, want string }{
			{`{"collection":"g"}`, ""},
			{`{"collection":"later","force":true}`, ""},
			{`{"collection":"little","force":true}`, ""},
			{`{"collection":"little"}`, "Only 154 kB wait in little. A tape is written when 1000 MB more have piled up. Send force to write now anyway."},
			{`{"collection":"later"}`, "later waits until the other collections are done."},
			{`{"collection":"docs","force":true}`, "docs is a collection of snapshots"},
			{`{}`, "must be the id of a collection"},
			{`{"collection":"nothing"}`, "must be the id of a collection that exists"},
			{`{"collection":"g","tape":"T001"}`, "has the parameters"},
			{`{"collection":["g"]}`, "has the parameters"},
		} {
			d, err := r.kind.Describe(t.Context(), json.RawMessage(tt.params))
			if f, ok := errors.AsType[*fault.Error](err); ok && tt.want != "" && strings.Contains(f.Error(), tt.want) {
				continue
			}
			if err != nil || tt.want != "" || d.Access != job.WriteNewTape || len(d.Steps) != 5 || d.Total.Bytes != 153_700 {
				t.Errorf("%s: %+v, %v", tt.params, d, err)
			}
		}
		if _, err := r.kind.Describe(t.Context(), json.RawMessage(`{"collection":"`+docs+`"}`)); err == nil {
			t.Error("a collection of snapshots is written")
		}

		r.drives.SetRole(serial, drives.RoleReadOnly)
		if _, err := r.engine.Queue(t.Context(), Spec(g, true)); err == nil || !strings.Contains(err.Error(), "No drive can write a tape") {
			t.Errorf("without a drive: %v", err)
		}
		r.drives.SetRole(serial, drives.RoleAll)
		id := r.queue(g)
		_, err := r.engine.Queue(t.Context(), Spec(g, true))
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || f.Details["job"] != id {
			t.Errorf("a second job for the collection: %v", err)
		}
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		change(g, collection.Changes{State: &stopped})
		if _, err := r.engine.Queue(t.Context(), Spec(g, true)); err == nil || !strings.Contains(err.Error(), "g is stopped") {
			t.Errorf("a stopped collection: %v", err)
		}
	})
}

func TestSizes(t *testing.T) {
	t.Parallel()
	for bytes, want := range map[int64]string{0: "0 bytes", 999: "999 bytes", 1500: "1.5 kB", 2000: "2 kB", 96e9: "96 GB", 1.4e12: "1.4 TB", 11.84e12: "11.8 TB"} {
		if got := size(bytes); got != want {
			t.Errorf("%d bytes are %q, want %q", bytes, got, want)
		}
	}
}

// A transaction fails, each in its turn, for example because the disk with the catalog is
// full. The job stops, and goes on later without a claim that is not true.
func TestEveryTransactionFailsOnce(t *testing.T) {
	t.Parallel()
	const parts = 4
	for part := range parts {
		t.Run(fmt.Sprint("part ", part), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) { r.failTransactions(part, parts) })
		})
	}
}

// failTransactions lets every transaction fail whose number gives the rest part.
func (r *rig) failTransactions(part, parts int) {
	t := r.t
	const most = 30
	for n := part; n < most; n += parts {
		r.item(fmt.Sprintf("g%02d/one", n))
		r.collect(fmt.Sprintf("g%02d", n))
	}
	r.scan()
	for n := part; n < most; n += parts {
		slug := fmt.Sprintf("g%02d", n)
		r.insert(r.blank())
		saves := 0
		r.beforeSave = func() error {
			if saves++; saves == n+1 {
				return errors.New("the disk is full")
			}
			return nil
		}
		id := r.queue(slug)
		j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped })
		r.compare(slug)
		if j.State == job.Done {
			if n < 8 {
				t.Errorf("the job has only %d transactions", saves)
			}
			return
		}
		if j.State != job.Stopped || !strings.Contains(current(j).Detail, "could not store what is on the tape") {
			t.Fatalf("transaction %d: the job is %s", n, summary(j))
		}
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "done")
		r.compare(slug)
		r.described(slug)
		if w := r.waiting(slug); len(w) > 0 || len(r.numbers(slug)) != 1 {
			t.Errorf("transaction %d: %v wait, the tapes are %v", n, w, r.numbers(slug))
		}
	}
	t.Error("the job has more transactions than the test")
}

// faulty is a file that misbehaves.
type faulty struct {
	pipeline.Source
	open func() error
	read func() error
}

func (f faulty) Open() (pipeline.Content, error) {
	if f.open != nil {
		if err := f.open(); err != nil {
			return nil, err
		}
	}
	c, err := f.Source.Open()
	return faultyContent{c, f}, err
}

type faultyContent struct {
	pipeline.Content
	f faulty
}

func (c faultyContent) Read(p []byte) (int, error) {
	if c.f.read != nil {
		if err := c.f.read(); err != nil {
			return 0, err
		}
	}
	return c.Content.Read(p)
}

// A file is tried twice and not more, and the others are written.
func TestFileThatNeverWorks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		err   error
		file  string
		tries int
		says  string
	}{
		{"it changes all the time", pipeline.ErrChanged, "g/one/large", 2, "It was changed while it was read."},
		{"it changes all the time, in a pack", pipeline.ErrChanged, "g/one/a", 2, "It was changed while it was read."},
		{"the disk has a bad spot", pipeline.ErrUnreachable, "g/one/large", 2, "It could not be read."},
		{"it may not be read", os.ErrPermission, "g/one/b", 1, "tapeshelf may not read it."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/one")
				r.item("g/two")
				g := r.collect("g")
				r.scan()
				var mu sync.Mutex
				tries := 0
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					if file != tt.file {
						return real
					}
					return faulty{Source: real, open: func() error { mu.Lock(); defer mu.Unlock(); tries++; return nil }, read: func() error { return tt.err }}
				}
				r.insert(r.blank())
				id := r.queue(g)
				r.until(id, "done")
				mu.Lock()
				defer mu.Unlock()
				if w := r.waiting(g); tries != tt.tries || len(w) != 1 || w[0] != tt.file {
					t.Errorf("%d tries, and %v wait", tries, w)
				}
				if log := r.lines(id); !strings.Contains(log, "“"+tt.file+"” was not written and goes on waiting. "+tt.says) || !strings.Contains(log, "1 file could not be read") {
					t.Errorf("the log is\n%s", log)
				}
				r.compare(g)
				r.described(g)
			})
		})
	}
}

// The share goes away while the job writes, in different ways. The job stops and goes on
// later, and the files are never taken for deleted ones.
func TestShareGoesAwayDuringTheWrite(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"the folder is empty", "every file fails", "a read hangs"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				for n := range 4 {
					r.item(fmt.Sprintf("g/%d", n))
				}
				for n := range 2 * maxInRow {
					r.put(fmt.Sprintf("g/2/more%d", n), 100)
				}
				g := r.collect("g")
				r.scan()
				var mu sync.Mutex
				gone := false
				hang := make(chan struct{})
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					return faulty{Source: real, open: func() error {
						mu.Lock()
						defer mu.Unlock()
						if strings.HasPrefix(file, "g/2/") && !gone && how == "the folder is empty" {
							gone = true
							r.must(os.Rename(r.path("g"), r.path("away")))
							r.must(os.Mkdir(r.path("g"), 0o755))
						}
						return nil
					}, read: func() error {
						switch {
						case !strings.HasPrefix(file, "g/2/"):
						case how == "every file fails":
							mu.Lock()
							defer mu.Unlock()
							if !gone {
								return errors.New("input/output error")
							}
						case how == "a read hangs" && file == "g/2/large":
							<-hang
						}
						return nil
					}}
				}
				r.insert(r.blank())
				id := r.queue(g)
				j := r.until(id, "stopped")
				says := map[string]string{
					"the folder is empty": "is not there or empty. Look whether its share is mounted, then resume the job.",
					"every file fails":    "Many files one after the other could not be read",
					"a read hangs":        "A file could not be read for a long time",
				}[how]
				if detail := current(j).Detail; !strings.Contains(detail, says) {
					t.Errorf("the job says %q", detail)
				}
				want := 4
				if how == "a read hangs" {
					want = 5 // the pack of that item comes before the large file
				}
				if found := r.compare(g)["T001"]; found.claimed != want || len(found.unknown) > 0 {
					t.Errorf("the tape has %+v", found)
				}
				mu.Lock()
				gone = true
				close(hang)
				if how == "the folder is empty" {
					r.must(errors.Join(os.Remove(r.path("g")), os.Rename(r.path("away"), r.path("g"))))
				}
				mu.Unlock()
				must(r.engine.Resume(t.Context(), id))
				r.until(id, "done")
				r.compare(g)
				r.described(g)
				if w := r.waiting(g); len(w) > 0 {
					t.Errorf("%v wait", w)
				}
			})
		})
	}
}

// An item has grown since the list was made, and the job knows it only when it gets there.
func TestItemThatHasNoRoomAnyMore(t *testing.T) {
	t.Parallel()
	with(t, 200, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("g/two")
		r.item("g/three")
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, "format")
		// The list is made when the step write begins.
		r.source = func(_ string, real pipeline.Source) pipeline.Source {
			return faulty{Source: real, open: func() error { return pipeline.ErrUnreachable }}
		}
		r.until(id, "write")
		must(r.engine.Pause(t.Context(), id))
		r.follow(id, func(j *job.Job) bool { return j.State == job.Paused || j.State == job.Stopped })
		r.source = nil
		r.put("g/two/huge", 1_700_000)
		r.scan()
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "done")
		if w := r.waiting(g); len(w) != 4 || !strings.HasPrefix(w[0], "g/two/") {
			t.Errorf("%v wait", w)
		}
		if !strings.Contains(r.lines(id), "did not fit on T001 any more") {
			t.Errorf("the log is\n%s", r.lines(id))
		}
		r.compare(g)
	})
}

// A tape is much smaller than its generation says, like the simulated ones.
func TestNothingFits(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/one/huge", capacity+1)
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		if j := r.until(id, "failed"); !strings.Contains(current(j).Detail, "Nothing of what waits in g fits on T001, which has room for 2 MB.") {
			t.Errorf("the job is %s", summary(j))
		}
		r.compare(g)
		r.described(g)
	})
}

// A tape ends in the middle of an item of which a sync has put something on it already. The
// item before it stays, and that one waits as a whole.
func TestTapeEndsInAnItem(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"full", "damaged"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/1")
				for n := range 6 {
					r.put(fmt.Sprintf("g/2/%d", n), 120_000) // more than between two syncs
				}
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.must(map[string]func(int64) error{"full": tp.EndAt, "damaged": tp.FailWritesAt}[what](800_000))
				r.insert(tp)
				id := r.queue(g)
				r.until(id, "verify")
				if w := r.waiting(g); len(w) != 4+6 {
					t.Errorf("%v wait", w)
				}
				var recorded int
				for _, known := range r.tapes() {
					recorded += len(r.entries(known.Row))
				}
				if recorded != 4 {
					t.Errorf("the catalog has %d files on the tape, want those of the first item", recorded)
				}
				r.until(id, "done")
				r.compare(g)
				if w := r.waiting(g); len(w) != 6 || !strings.HasPrefix(w[0], "g/2/") {
					t.Errorf("after the job, %v wait", w)
				}
				if log := r.lines(id); !strings.Contains(log, "“g/2” and everything after it waits for the next tape") || strings.Contains(log, "is not what was written") {
					t.Errorf("the log is\n%s", log)
				}
				r.insert(r.blank())
				r.until(r.queue(g), "done")
				if w := r.waiting(g); len(w) > 0 {
					t.Errorf("after the second job, %v wait", w)
				}
				r.compare(g)
				r.wholeItems(g, nil)
			})
		})
	}
}

// A tape ends anywhere, with items of several syncs and syncs of several items. Every file
// is hit in one of the two ways, and in the tier scale in both.
func TestTapeEndsAnywhere(t *testing.T) { endAnywhere(t, 2) }

func endAnywhere(t *testing.T, every int) {
	t.Parallel()
	for offset, what := range []string{"full", "damaged"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				// What a tape gets repeats after two items, and each file is hit once.
				const size, last = 55_000, 690_000
				first, step := 300_000+offset%every*size, every*size
				for at := first; at < last; at += step {
					for item := range 4 {
						for file := range 3 {
							r.put(fmt.Sprintf("%d/%d/%d", at, item, file), 60_000)
						}
					}
					r.collect(fmt.Sprint(at))
				}
				r.scan()
				for at := first; at < last; at += step {
					slug := fmt.Sprint(at)
					tp := r.blank()
					r.must(map[string]func(int64) error{"full": tp.EndAt, "damaged": tp.FailWritesAt}[what](int64(at)))
					r.insert(tp)
					id := r.queue(slug)
					r.until(id, "done")
					r.compare(slug)
					waiting := r.waiting(slug)
					for _, file := range waiting { // the other files of its item wait too
						if item := file[:strings.LastIndexByte(file, '/')]; !slices.Contains(waiting, item+"/0") {
							t.Errorf("%s at %d: only a part of %s is on the tape", what, at, item)
						}
					}
					if len(waiting)%3 != 0 || strings.Contains(r.lines(id), "is not what was written") {
						t.Errorf("%s at %d: %v wait, and the log is\n%s", what, at, waiting, r.lines(id))
					}
				}
			})
		})
	}
}

// Something else is mounted where the files were.
func TestAnotherShareIsMounted(t *testing.T) {
	t.Parallel()
	for says, mounts := range map[string]func([]storage.Place) []storage.Place{
		"Something else than at the last scan is mounted": func(p []storage.Place) []storage.Place { p[0].Identity = "another"; return p },
		"is not there. Mount it again":                    func([]storage.Place) []storage.Place { return nil },
	} {
		t.Run(says, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/one")
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.insert(tp)
				r.mounts = mounts
				id := r.queue(g)
				if j := r.until(id, "stopped"); !strings.Contains(current(j).Detail, says) || tp.State().Content != tape.ContentBlank {
					t.Errorf("the job is %s", summary(j))
				}
				r.mounts = nil
				must(r.engine.Resume(t.Context(), id))
				r.until(id, "done")
				r.compare(g)
			})
		})
	}
}

// A file that could not be written the first time gets its second try also after a pause.
func TestSecondTryAfterAPause(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for n := range 5 {
			r.item(fmt.Sprintf("g/%d", n))
		}
		g := r.collect("g")
		r.scan()
		var mu sync.Mutex
		failed := false
		there, once := make(chan struct{}), sync.Once{}
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			return faulty{Source: real, open: func() error {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case file == "g/0/large" && !failed:
					failed = true
					return pipeline.ErrUnreachable
				case file == "g/3/large":
					once.Do(func() { close(there) })
				}
				return nil
			}}
		}
		r.insert(r.blank())
		id := r.queue(g)
		<-there
		must(r.engine.Pause(t.Context(), id))
		r.until(id, "paused")
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "done")
		if w := r.waiting(g); !failed || len(w) > 0 {
			t.Errorf("%v wait", w)
		}
		if found := r.compare(g)["T001"]; len(found.unknown) > 0 {
			t.Errorf("the tape has %+v", found)
		}
	})
}

// An item counts as read back only as a whole. Otherwise its other half could go to another
// tape after a cancel.
func TestCancelWhileAnItemIsReadBack(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for n := range 10 {
			r.put(fmt.Sprintf("g/%d/%d", n/5, n%5), 100_000)
		}
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, "verify")
		<-r.watch.Begins(8) // the mount and some files; the second item begins with the sixth one
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		if w := r.waiting(g); len(w) != 5 || w[0] != "g/1/0" {
			t.Errorf("%v wait, want the second item", w)
		}
	})
}

// A tape ends before anybody expects it, and the job is cancelled afterwards. The catalog
// still believes that there is room, so the next job goes to the same tape. It reads back
// what is there, and closes the tape. Nothing is written a second time.
func TestCancelOnATapeThatHasEnded(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"verify", "finalize"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				for n := range 8 {
					r.item(fmt.Sprintf("g/%d", n))
				}
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.must(tp.EndAt(800_000))
				r.insert(tp)
				id := r.queue(g)
				r.until(id, step)
				must(r.engine.Cancel(t.Context(), id))
				r.until(id, "cancelled")

				id = r.queue(g)
				if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T001]" {
					t.Errorf("the next job has %v: %s", j.Tapes, summary(j))
				}
				left := r.waiting(g)
				if len(left) == 0 || len(left)%4 != 0 || slices.Contains(left, "g/0") {
					t.Errorf("%v wait", left)
				}
				r.insert(r.blank())
				id = r.queue(g)
				if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T002]" || len(r.waiting(g)) > 0 {
					t.Errorf("the last job has %v: %s, and %v wait", j.Tapes, summary(j), r.waiting(g))
				}
				r.compare(g)
				r.wholeItems(g, nil)
			})
		})
	}
}

// What the user sees of the progress never goes back, and ends at the total.
func TestProgress(t *testing.T) {
	t.Parallel()
	with(t, 20, func(t *testing.T, r *rig) {
		for n := range 4 {
			r.item(fmt.Sprintf("g/%d", n))
		}
		r.put("g/4/copy", 0) // another empty file, which is not written
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		for _, step := range []string{"write", "verify"} {
			r.until(id, step)
			last, total, seen := int64(0), int64(0), map[string]bool{}
			for {
				r.wait(time.Second)
				j := r.get(id)
				if current(j).Name != step {
					break
				}
				p := j.Progress
				if p == nil {
					continue
				}
				if total == 0 {
					total = p.Total.Bytes
				}
				if p.Done.Bytes < last || p.Done.Bytes > p.Total.Bytes || p.Total.Bytes != total || p.Done.Files > p.Total.Files {
					t.Fatalf("%s: %+v after %d of %d", step, p, last, total)
				}
				last = p.Done.Bytes
				seen[current(j).Detail] = true
			}
			if last < total*8/10 || total < 600_000 {
				t.Errorf("%s: the last progress was %d of %d", step, last, total)
			}
			if step == "write" && (!seen["Writing item 1 of 5"] || !seen["Writing item 4 of 5"]) {
				t.Errorf("the details were %v", seen)
			}
			if rate := r.get(id).Steps[slices.Index([]string{"plan", "format", "write", "verify"}, step)].Rate; rate < 2000 || rate > 6000 { // a tape takes three hours, divided by the speed
				t.Errorf("%s: the rate is %d", step, rate)
			}
		}
		r.until(id, "done")
	})
}

// itemOfPath is the folder right below that of the collection.
func itemOfPath(file string) string {
	parts := strings.SplitN(file, "/", 3)
	return path.Join(parts[:min(len(parts), 2)]...)
}

// Random trees go to random tapes, which end early or are damaged, while files change and
// the job is paused, cancelled and interrupted. Whatever happens, the catalog claims
// nothing wrong, no item is on two tapes, and in the end everything is archived.
func TestRandomCourses(t *testing.T) { randomCourses(t, 0, 2) }

func randomCourses(t *testing.T, from, to uint64) {
	t.Parallel()
	for seed := from; seed < to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) { r.course(rand.New(rand.NewPCG(seed, 6))) })
		})
	}
}

func (r *rig) course(random *rand.Rand) {
	t := r.t
	for n := range 4 + random.IntN(8) {
		for f := range 1 + random.IntN(5) {
			sizes := []int{0, 10, 600, 5000, 30_000, 90_000, 200_000}
			r.put(fmt.Sprintf("g/%02d/%s%d", n, []string{"", "deep/", "a:b/"}[random.IntN(3)], f), sizes[random.IntN(len(sizes))])
		}
	}
	g := r.collect("g")
	r.scan()
	changed := map[string]bool{} // items whose files are different now
	var id int64
	var story []string
	for round := 0; len(r.waiting(g)) > 0; round++ {
		if round == 14 {
			t.Fatalf("after %v, these still wait: %v", story, r.waiting(g))
		}
		tell := func(format string, args ...any) { story = append(story, fmt.Sprintf(format, args...)) }
		if id == 0 {
			r.must(r.drive.Drive.Eject()) // nobody presses the button while a job begins
			j, err := r.engine.Queue(t.Context(), Spec(g, true))
			r.must(err)
			id = j.ID
		}
		j := r.get(id)
		// The tape that the job wants, or a new one that may be bad.
		in := (*fake.Tape)(nil)
		for _, tp := range r.shelf.Tapes() {
			if number := tp.State().Volume.Barcode; number != "" && slices.Contains(j.Tapes, strings.Replace(number[:6], "T00", "T", 1)) {
				in = tp
			}
		}
		if in == nil {
			in = r.blank()
			switch at := int64(300_000 + random.IntN(1_500_000)); random.IntN(4) {
			case 0:
				r.must(in.EndAt(at))
				tell("a tape that ends at %d", at)
			case 1:
				r.must(in.FailWritesAt(at))
				tell("a tape that is damaged at %d", at)
			}
		}
		if in.State().Drive == "" || in.State().Ejected {
			r.insert(in)
		}
		if round < 6 && random.IntN(3) == 0 {
			item := fmt.Sprintf("g/%02d", random.IntN(4))
			changed[item] = true
			r.put(item+"/new"+fmt.Sprint(round), 40_000+random.IntN(40_000))
			tell("%s has a new file", item)
		}
		interrupted := make(chan struct{})
		moment := r.watch.Begins(1 + random.IntN(60))
		go func() {
			defer close(interrupted)
			select {
			case <-moment:
			case <-time.After(30 * time.Minute):
			}
		}()
		if j.State == job.Paused || j.State == job.Stopped {
			must(r.engine.Resume(t.Context(), id))
		}
		<-interrupted
		switch j = r.get(id); {
		case j.State.Finished():
		case random.IntN(3) == 0:
			tell("pause in %s", current(j).Name)
			_, _ = r.engine.Pause(t.Context(), id) // it can have ended meanwhile
		case random.IntN(2) == 0:
			tell("cancel in %s", current(j).Name)
			_, _ = r.engine.Cancel(t.Context(), id)
		case random.IntN(2) == 0:
			tell("restart in %s", current(j).Name)
			r.stop()
			r.start(r.store)
		default:
			tell("power cut in %s", current(j).Name)
			r.start(r.cutPower())
		}
		j = r.follow(id, func(j *job.Job) bool {
			return j.State.Finished() || j.State == job.Paused || j.State == job.Stopped || j.State == job.Waiting
		})
		tell("%s", summary(j))
		if j.State.Finished() {
			// What is on these tapes can be read, so the job must not look for anything else.
			if lines := r.lines(id); j.State == job.Failed || strings.Contains(lines, "is not what was written") {
				t.Fatalf("%v\n%s\n%s", story, lines, &r.log)
			}
			id = 0
			r.scan()
		}
		r.compare(g)
		r.wholeItems(g, changed)
		if t.Failed() {
			t.Fatalf("after %v", story)
		}
	}
	t.Log(strings.Join(story, "\n"))
}

// wholeItems fails the test if files of an item that count as archived are on two tapes.
func (r *rig) wholeItems(slug string, except map[string]bool) {
	r.t.Helper()
	on := map[string]int64{}
	for _, known := range r.tapes() {
		if known.Collection != slug {
			continue
		}
		for _, e := range r.entries(known.Row) {
			item := itemOfPath(e.File.Path)
			if e.Location.VerifiedAt == nil || except[item] || e.File.Size == 0 {
				continue
			}
			if before := on[item]; before != 0 && before != known.Row {
				r.t.Errorf("%s is on two tapes", item)
			}
			on[item] = known.Row
		}
	}
}
