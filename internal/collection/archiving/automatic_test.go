package archiving

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// itself is with, and the server adds jobs by itself.
func itself(t *testing.T, f func(*testing.T, *rig)) {
	with(t, 1000, func(t *testing.T, r *rig) {
		r.automatic = true
		r.restart()
		f(t, r)
	})
}

// restart stops the server and starts another one on the same database.
func (r *rig) restart() {
	r.t.Helper()
	r.stop()
	r.start(r.store)
}

// jobs returns every job that is there, such as "g queued".
func (r *rig) jobs() (all []string) {
	r.t.Helper()
	page, err := r.engine.List(r.t.Context(), nil, paging.Request{Limit: paging.MaxLimit})
	r.must(err)
	for _, j := range page.Items {
		if j.Automatic != (j.AddedBy == "") {
			r.t.Errorf("job %d was added by %q, with Automatic %v", j.ID, j.AddedBy, j.Automatic)
		}
		all = append(all, fmt.Sprintf("%s %s", j.Collection, j.State))
	}
	return all
}

func (r *rig) wantJobs(when string, want ...string) {
	r.t.Helper()
	if got := r.jobs(); !slices.Equal(got, want) {
		r.t.Errorf("%s: the jobs are %q, want %q", when, got, want)
	}
}

func (r *rig) tapesNow() collection.Tapes { return collection.TapesFor(r.drives.List()) }

// wantWhy compares why collections are not queued, such as "g later".
func (r *rig) wantWhy(when string, want ...string) {
	r.t.Helper()
	all, err := r.collections.NotQueued(r.t.Context(), r.tapesNow())
	r.must(err)
	var got []string
	for _, n := range all {
		one := fmt.Sprintf("%s %s", n.Collection, n.Reason)
		if n.Missing > 0 {
			one += fmt.Sprint(" ", n.Missing)
		}
		got = append(got, one)
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("%s: %q, want %q", when, got, want)
	}
}

// queueByHand is "Start now anyway".
func (r *rig) queueByHand(slug string) int64 {
	r.t.Helper()
	spec := Spec(slug, true)
	spec.AddedBy = "somebody"
	return must(r.engine.Queue(r.t.Context(), spec)).ID
}

// begin writes a first tape, after which jobs begin by themselves.
func (r *rig) begin() {
	r.t.Helper()
	r.item("first/one")
	r.collect("first")
	r.scan()
	r.insert(r.blank())
	r.until(r.queueByHand("first"), "done")
	r.insert(nil)
	r.wait(0)
}

func (r *rig) state(slug string, to collection.State) {
	r.t.Helper()
	c := must(r.collections.Get(r.t.Context(), slug))
	must(r.collections.Update(r.t.Context(), slug, c.Version, collection.Changes{State: &to}))
	r.wait(0)
}

func TestAJobBeginsByItself(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.item("g/1")
		g := r.collect("g")
		r.setThreshold(g, 2*itemSize)
		r.wantWhy("before the scan")
		r.scan()
		r.wantWhy("below the threshold", "g too_little 153700")
		r.item("g/2")
		r.scan()
		r.wantWhy("before somebody has started the first tape", "g first_tape")
		r.restart()
		r.wantJobs("a fresh installation")

		r.insert(r.blank())
		first := r.queueByHand(g)
		r.until(first, "done")
		r.wantWhy("everything is on tape")
		r.insert(nil)

		r.item("g/3")
		r.scan()
		r.wantJobs("one new item", "g done")
		r.wantWhy("one new item", "g too_little 153700")
		r.item("g/4")
		r.scan()
		r.wantJobs("two new items", "g waiting", "g done")
		r.wantWhy("with a job")
		id := first + 1
		r.wantJob(id, "g: 2 new items → Vol. 1", "T001", 2*itemSize)

		// Nothing adds another one, and the job gets what is new.
		r.item("g/5")
		r.scan()
		r.setThreshold(g, 1)
		r.restart()
		r.scan()
		r.wantJobs("one more item", "g waiting", "g done")
		r.wantJob(id, "g: 3 new items → Vol. 1", "T001", 3*itemSize)
		r.insert(r.shelf.Tapes()[0])
		r.until(id, "done")
		r.wait(0)
		r.scan()
		r.wantJobs("at the end", "g done", "g done")
		if waiting := r.waiting(g); len(waiting) > 0 {
			t.Errorf("%v wait", waiting)
		}
		r.compare(g)
	})
}

// The jobs in the queue say at once what another drive will do, not only after the next scan.
func TestTheQueueFollowsTheDrive(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		var last int64
		for _, name := range []string{"g", "h"} {
			r.item(name + "/1")
			slug := r.collect(name)
			r.setThreshold(slug, 1e12)
			r.scan()
			r.insert(r.blank())
			r.until(r.queueByHand(slug), "done")
			r.insert(nil)
			r.item(name + "/2")
		}
		r.scan()
		for _, slug := range []string{"g", "h"} {
			last = r.queueByHand(slug)
		}
		r.wantJob(last, "h: 1 new item → Vol. 1", "T003", itemSize)
		r.breakDrive(7)
		r.bus.Publish(events.DriveUpdated{})
		r.wait(time.Second)
		if j := r.until(last, "queued"); j.Title != "h: 1 new item → Vol. 2" || slices.Contains(j.Tapes, "T003") {
			t.Errorf("job %d is %q to %v", last, j.Title, j.Tapes)
		}
	})
}

// Somebody who is too slow for the events misses some. Whatever has happened meanwhile counts
// all the same.
func TestAutomaticMissesEvents(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		// While it gathers the events of one moment, more come than it can take.
		unheard := func(change func()) {
			t.Helper()
			sub := r.bus.Subscribe() // as slow as that
			defer sub.Close()
			r.bus.Publish(events.JobProgress{})
			synctest.Wait()
			for range 300 {
				r.bus.Publish(events.JobProgress{})
			}
			change()
			if !sub.Dropped() {
				t.Error("no event was lost")
			}
			r.wait(time.Second)
		}

		r.begin()
		r.item("g/1")
		g := r.collect("g")
		r.setThreshold(g, 1e9)
		r.scan()
		r.wantJobs("below the threshold", "first done")
		unheard(func() { r.setThreshold(g, 1) })
		r.wantJobs("another threshold", "g waiting", "first done")
		const id = 2 // the one of begin was the first
		r.wantJob(id, "g: 1 new item → Vol. 1", "T002", itemSize)

		// The job in the queue gets what a scan has found.
		r.item("g/2")
		unheard(func() {
			must(r.scanner.Start(t.Context(), scan.Options{}))
			synctest.Wait()
		})
		r.wantJob(id, "g: 2 new items → Vol. 1", "T002", 2*itemSize)
	})
}

// tapeshelf looks again when something has happened, and never every few minutes. A change that
// nobody announces stays unseen for hours, and the first event after it is enough.
func TestNeverAsksEveryFewMinutes(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		g := r.collect("g")
		r.setThreshold(g, 1e9)
		r.scan()
		r.wantJobs("below the threshold", "first done")
		// The same change as setThreshold, with an event that nobody hears.
		nobody := events.New()
		silent := collection.New(r.store, nobody, storage.New(storage.Config{Root: r.nas, Data: t.TempDir(), Log: slog.New(slog.DiscardHandler), Bus: nobody}))
		c := must(silent.Get(t.Context(), g))
		must(silent.Update(t.Context(), g, c.Version, collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: new(int64(1))}}))
		r.wantWhy("after the change", "g soon")
		r.wait(6 * time.Hour)
		r.wantJobs("hours later", "first done")
		r.bus.Publish(events.QueueChanged{})
		r.wait(0)
		r.wantJobs("after an event", "g waiting", "first done")
	})
}

// Whatever happens at the same time, a collection has one job.
func TestNeverTwoJobs(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		r.item("g/2")
		g := r.collect("g")
		r.setThreshold(g, 1e9)
		r.scan()
		var all sync.WaitGroup
		added := make(chan error, 10)
		for range cap(added) {
			all.Go(func() {
				_, err := r.engine.Queue(t.Context(), Spec(g, true))
				added <- err
			})
		}
		// Each of these makes the server look.
		r.setThreshold(g, 1)
		all.Wait()
		r.wait(0)
		var passed int64
		for range cap(added) {
			err := <-added
			if f, ok := errors.AsType[*fault.Error](err); err != nil && (!ok || f.Details["job"] == nil) {
				t.Errorf("Queue = %v", err)
			}
			if err == nil {
				passed++
			}
		}
		if page := must(r.engine.List(t.Context(), []job.State{job.Queued, job.Waiting}, paging.Request{Limit: 10})); len(page.Items) != 1 || passed > 1 {
			t.Errorf("there are %d jobs, and %d requests got one", len(page.Items), passed)
		}
	})
}

// A question can be older than its answer.
func TestWhatHasChangedSinceTheQuestion(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		g := r.collect("g")
		r.scan()
		must(0, r.library.SetBlankTapes(t.Context(), 1))
		for _, tt := range []struct {
			name   string
			change func()
		}{
			{"for later", func() { r.state(g, collection.Later) }},
			{"another threshold", func() { r.setThreshold(g, 2) }},
			{"no blank tape", func() { r.must(r.library.SetBlankTapes(t.Context(), 0)) }},
			{"a scan", func() { must(r.catalog.StartScan(t.Context(), time.Now())) }},
			{"a job was cancelled", func() {
				id := r.queueByHand(g)
				r.until(id, "waiting")
				must(r.engine.Cancel(t.Context(), id))
			}},
		} {
			all := must(r.collections.NotQueued(t.Context(), r.tapesNow()))
			if len(all) != 1 || all[0].Reason != collection.NotYet {
				t.Fatalf("%s: %+v", tt.name, all)
			}
			spec := Spec(g, false)
			spec.Automatic, spec.Still = true, r.collections.StillDue(all[0], r.tapesNow())
			tt.change()
			_, err := r.engine.Queue(t.Context(), spec)
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict {
				t.Errorf("%s: %v", tt.name, err)
			}
			r.state(g, collection.Later)
			r.state(g, collection.Active)
			r.must(r.library.SetBlankTapes(t.Context(), 1))
			r.scan()
		}
	})
}

func TestAJobDoesNotComeBack(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, why string
		end       func(*rig, int64)
	}{
		{"cancelled while it waits", "cancelled", func(r *rig, id int64) {
			r.until(id, "waiting")
			must(r.engine.Cancel(r.t.Context(), id))
		}},
		{"cancelled while it writes", "cancelled", func(r *rig, id int64) {
			r.insert(r.blank())
			r.until(id, "write")
			must(r.engine.Cancel(r.t.Context(), id))
			r.until(id, "cancelled")
		}},
		{"failed", "failed", func(r *rig, id int64) {
			r.drive.set(func() { r.drive.formatError = errors.New("nobody has thought of this") })
			r.insert(r.blank())
			r.until(id, "failed")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			itself(t, func(t *testing.T, r *rig) {
				r.begin()
				r.item("g/1")
				r.item("g/2")
				g := r.collect("g")
				r.setThreshold(g, 2*itemSize)
				r.scan()
				count := len(r.jobs())
				want := func(when string, jobs int, why ...string) {
					t.Helper()
					r.wait(0)
					count += jobs
					if got := r.jobs(); len(got) != count {
						t.Errorf("%s: the jobs are %q", when, got)
					}
					r.wantWhy(when, why...)
				}
				want("at the beginning", 0)
				tt.end(r, 2)
				why := fmt.Sprintf("g %s %d", tt.why, 2*itemSize)
				want("at once", 0, why)
				r.restart()
				r.scan()
				want("after a restart and a scan", 0, why)
				r.item("g/3")
				r.scan()
				want("one more item", 0, fmt.Sprintf("g %s %d", tt.why, itemSize))
				found := storetest.AfterCrash(t, r.store)

				// As much again as begins a volume is something new.
				r.item("g/4")
				r.scan()
				r.wantBack("two more items", count+1)

				// So is a change of what goes on tape, or of the settings.
				for what, change := range map[string]func(){
					"a choice":     func() { r.choose(g, collection.ItemsLater, "g/3") },
					"the settings": func() { r.setThreshold(g, itemSize) },
					"the state":    func() { r.state(g, collection.Later); r.state(g, collection.Active) },
				} {
					r.stop()
					r.insert(nil)
					again := storetest.AfterCrash(t, found)
					r.start(again)
					change()
					r.wait(0)
					r.wantBack(what, count+1)
				}
			})
		})
	}
}

// The first tape of a job is right, and nothing of what the second one gets can be read. No
// other job uses up the next blank tape for that.
func TestNothingOnTheSecondTape(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			if file != "g/2/a" {
				return real
			}
			return faulty{Source: real, open: func() error { return errors.New("input/output error") }}
		}
		r.begin()
		r.known()
		r.put("g/1/a", 1_200_000)
		r.put("g/2/a", 1_200_000)
		g := r.collect("g")
		r.setThreshold(g, 500_000)
		r.scan()
		if j := r.finish(2); fmt.Sprint(j.Tapes) != "[T002 T003]" {
			t.Errorf("the job has used %v", j.Tapes)
		}
		r.wait(0)
		r.wantJobs("at the end", "g done", "first done")
		r.wantWhy("at the end", "g nothing_written 500000")
		if w := r.waiting(g); fmt.Sprint(w) != "[g/2/a]" {
			t.Errorf("%v wait", w)
		}
		r.compare(g)
	})
}

// wantBack fails the test unless a job of g came back.
func (r *rig) wantBack(when string, jobs int) {
	r.t.Helper()
	if got := r.jobs(); len(got) != jobs {
		r.t.Errorf("%s: the jobs are %q, want %d", when, got, jobs)
	}
}

// A job that was removed before it began is one that somebody did not want.
func TestARemovedJobDoesNotComeBack(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("ahead/1")
		r.item("g/1")
		r.collect("ahead")
		r.scan()
		g := r.collect("g")
		r.scan()
		r.wantJobs("after the scans", "ahead waiting", "g queued", "first done")
		r.must(r.engine.Remove(t.Context(), 3))
		r.scan()
		r.wantJobs("g was removed", "ahead waiting", "first done")
		r.wantWhy("g was removed", "g cancelled 1")
		r.queueByHand(g)
		r.wantJobs("somebody wants it all the same", "ahead waiting", "g queued", "first done")
	})
}

func TestLaterAndStoppedCollections(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		for _, name := range []string{"a/1", "b/1", "c/1", "c/2"} {
			r.item(name)
		}
		a, b, c := r.collect("a"), r.collect("b"), r.collect("c")
		r.state(a, collection.Later)
		r.state(b, collection.Stopped)
		r.scan() // c gets its job
		r.wantJobs("after the scan", "c waiting", "first done")
		r.wantWhy("after the scan", "a later", "b stopped")
		r.state(a, collection.Active)
		r.wantJobs("a is taken back", "c waiting", "a queued", "first done")
		r.state(b, collection.Active)
		r.wantJobs("b is taken back", "c waiting", "a queued", "b queued", "first done")
		r.choose(c, collection.ItemsLater, "c")
		r.wait(0)
		r.wantWhy("everything of c is for later", "c later")

		// Somebody starts a collection that was kept for later. From then on it is like any other.
		r.must(r.engine.Remove(t.Context(), 4))
		r.state(b, collection.Later)
		if _, err := r.engine.Queue(t.Context(), Spec(b, false)); err == nil {
			t.Error("a collection for later is written without force")
		}
		r.queueByHand(b)
		if got := must(r.collections.Get(t.Context(), b)); got.State != collection.Active {
			t.Errorf("the collection is %s after its start", got.State)
		}
	})
}

func TestBlankTapesAndTheOrder(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.must(r.library.SetBlankTapes(t.Context(), 0))
		for _, name := range []string{"a/1", "b/1", "c/1", "first/two"} {
			r.item(name)
		}
		a, b, c := r.collect("a"), r.collect("b"), r.collect("c")
		plan := must(r.collections.FirstArchive(t.Context(), r.tapesNow()))
		r.must(r.collections.ChangeFirstArchive(t.Context(), plan.Version, []string{c, a, b}, nil))
		r.scan()
		// The volume that is open needs no new tape.
		r.wantJobs("no blank tape", "first waiting", "first done")
		r.wantWhy("no blank tape", "c blank_tape", "a blank_tape", "b blank_tape")
		r.must(r.library.SetBlankTapes(t.Context(), 2))
		r.wait(0)
		r.wantJobs("two blank tapes", "first waiting", "c queued", "a queued", "first done")
		r.wantWhy("two blank tapes", "b blank_tape")
		// The one in the drive is there, although nobody has counted it.
		r.must(r.library.SetBlankTapes(t.Context(), 0))
		r.must(r.engine.Remove(t.Context(), 3))
		r.must(r.engine.Remove(t.Context(), 4))
		r.wantWhy("a and c were removed", "c cancelled 1", "a cancelled 1", "b blank_tape")
		tapes := r.tapesNow()
		tapes.Blank = 1
		if all := must(r.collections.NotQueued(t.Context(), tapes)); all[0].Collection != b || all[0].Reason != collection.NotYet {
			t.Errorf("with a blank tape in the drive: %+v", all)
		}
	})
}

// Nobody has counted the blank tapes. That is not the same as none.
func TestUnknownBlankTapes(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		r.collect("g")
		r.scan()
		r.wantJobs("after the scan", "g waiting", "first done")
	})
}

// Before a scan has come to its end, a file that has moved looks like a new one.
func TestNothingBeginsDuringAScan(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		g := r.collect("g")
		r.setThreshold(g, 1e9)
		r.scan()
		for _, result := range []string{"", `{"result":"cancelled"}`, `{"result":"failed"}`} {
			id := must(r.catalog.StartScan(t.Context(), time.Now()))
			if result != "" {
				r.must(r.catalog.SetScanResult(t.Context(), id, result))
				r.must(r.catalog.FinishScan(t.Context(), id, time.Now(), nil))
			}
			r.setThreshold(g, 1)
			r.wait(0)
			r.wantWhy("a scan "+result, "g scan")
			r.wantJobs("a scan "+result, "first done")
			r.setThreshold(g, 1e9)
		}
		// A scan that could not read some folders has come to its end all the same.
		id := must(r.catalog.StartScan(t.Context(), time.Now()))
		r.must(r.catalog.SetScanResult(t.Context(), id, `{"result":"`+string(scan.Incomplete)+`"}`))
		r.must(r.catalog.FinishScan(t.Context(), id, time.Now(), nil))
		r.setThreshold(g, 1)
		r.wait(0)
		r.wantJobs("after a scan that could not read some folders", "g waiting", "first done")
	})
}

func TestNoDriveForIt(t *testing.T) {
	t.Parallel()
	itself(t, func(t *testing.T, r *rig) {
		r.begin()
		r.item("g/1")
		r.collect("g")
		r.drives.SetRole(serial, drives.RoleReadOnly)
		r.scan()
		r.wantWhy("no drive", "g no_drive")
		r.wantJobs("no drive", "first done")
	})
}

// What the dry run says is what the job does, and it changes nothing.
func TestDryRun(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/1")
		r.item("g/2")
		g := r.collect("g")
		r.setThreshold(g, 1e9)
		r.scan()
		changes := r.bus.Subscribe()
		defer changes.Close()
		if _, err := r.engine.DryRun(t.Context(), Spec(g, false)); err == nil || !strings.Contains(err.Error(), "Only 307 kB wait in g.") {
			t.Errorf("too little: %v", err)
		}
		d := must(r.engine.DryRun(t.Context(), Spec(g, true)))
		if len(changes.C) > 0 || len(r.jobs()) > 0 || len(r.tapes()) > 0 {
			t.Error("a dry run has changed something")
		}
		plan := d.Details.(*Details)
		id := r.queueByHand(g)
		j := r.get(id)
		if j.Title != d.Title || j.Progress.Total != d.Total {
			t.Errorf("the job is %q with %+v, and the dry run said %q with %+v", j.Title, j.Progress.Total, d.Title, d.Total)
		}
		_, real := r.engine.Queue(t.Context(), Spec(g, true))
		if _, err := r.engine.DryRun(t.Context(), Spec(g, true)); err == nil || err.Error() != real.Error() {
			t.Errorf("with a job: %v, want %v", err, real)
		}
		r.insert(r.blank())
		r.until(id, "done")
		volumes := must(r.collections.Get(context.WithoutCancel(t.Context()), g)).Volumes
		files := r.compare(g)["T001"].claimed
		if len(volumes) != 1 || volumes[0].Number != plan.Volume.Number || !plan.Volume.New || plan.Volume.Bytes != 2*itemSize || len(plan.Volume.Items) != 2 || files == 0 {
			t.Errorf("the volumes are %+v, and the dry run said %+v", volumes, plan.Volume)
		}
	})
}

// Applying Start now clears the last job's hold and wakes Automatic, which queues a new write.
func TestStartNowAfterAnEndedJob(t *testing.T) {
	t.Parallel()
	for _, state := range []job.State{job.Cancelled, job.Failed} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			itself(t, func(t *testing.T, r *rig) {
				r.begin()
				r.item("g/1")
				g := r.collect("g")
				r.setThreshold(g, itemSize)
				r.scan()
				page := must(r.engine.List(t.Context(), []job.State{job.Queued, job.Waiting}, paging.Request{Limit: paging.MaxLimit}))
				if len(page.Items) != 1 {
					t.Fatalf("before ending the job: %+v", page.Items)
				}
				previous := page.Items[0].ID
				r.until(previous, "waiting")
				if state == job.Cancelled {
					must(r.engine.Cancel(t.Context(), previous))
				} else {
					r.drive.set(func() { r.drive.formatError = errors.New("format failed") })
					r.insert(r.blank())
				}
				r.until(previous, string(state))
				r.insert(nil)
				r.wait(0)
				r.wantJobs("the ended job stays ended", "g "+string(state), "first done")
				r.wantWhy("the last job prevents a new one", "g "+string(state)+fmt.Sprint(" ", itemSize))

				facts := must(r.collections.GenerationFacts(t.Context(), r.drives.List()))
				choices := r.collections.Choosing(r.library, r.drives.List, collection.GenerationChoices{
					Generation: 5, Version: facts.Version, StartNow: map[string]bool{g: true},
				})
				r.must(choices.Alone(t.Context()))
				if !choices.Publish() {
					t.Fatal("Start now did not publish the choices")
				}
				r.wait(0)
				page = must(r.engine.List(t.Context(), []job.State{job.Queued, job.Waiting}, paging.Request{Limit: paging.MaxLimit}))
				if len(page.Items) != 1 {
					t.Fatalf("Start now queued %d jobs, want one", len(page.Items))
				}
				next := page.Items[0]
				if next.ID <= previous || next.Kind != Name || next.Collection != g || !next.Automatic {
					t.Errorf("Start now queued %+v after job %d", next, previous)
				}
				if ended := r.get(previous); ended.State != state {
					t.Errorf("Start now changed the old job to %s", ended.State)
				}
			})
		})
	}
}
