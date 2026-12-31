package archiving

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

const itemsOfSpoolTest = 3

// A job with a spool is interrupted at every moment: the program is killed, the drive or its
// computer loses its power, both do at once, or the server stops. What the job or the tape was doing
// is never finished then. Nothing is recorded that the tape does not have, the job goes on and
// writes everything once, and it does not read again what it had handed over.
func TestSpoolInterrupted(t *testing.T) {
	t.Parallel()
	hows := []string{"server killed", "server stops", "drive computer dies", "power cut", "connection breaks"}
	count := 0
	withSpool(t, 1000, 10_000_000, func(t *testing.T, r *rig) {
		all := r.interruptSpool(0, "")
		count = len(all)
		t.Log(all)
	})
	if count < 25 {
		t.Fatalf("the job has only %d moments", count)
	}
	step := 4
	if thorough {
		step = 1
	}
	for i, how := range hows {
		for n := 1 + i%step; n <= count; n += step {
			t.Run(fmt.Sprintf("%s at %d", how, n), func(t *testing.T) {
				t.Parallel()
				withSpool(t, 1000, 10_000_000, func(t *testing.T, r *rig) { r.interruptSpool(n, how) })
			})
		}
	}
}

// interruptSpool runs a job and interrupts it at the moment n, if that is not 0.
func (r *rig) interruptSpool(n int, how string) []string {
	t := r.t
	t.Helper()
	m := jobtest.StopAt(n)
	for i := range itemsOfSpoolTest {
		r.item(fmt.Sprintf("g/%d", i))
	}
	g := r.collect("g")
	r.scan()
	var mu sync.Mutex
	reads := map[string]int{}
	r.source = func(file string, real pipeline.Source) pipeline.Source {
		mu.Lock()
		defer mu.Unlock()
		reads[file]++
		return real
	}
	tp := r.blank()
	r.insert(tp)
	r.spool.Moments = m
	r.spool.Restart()
	r.beforeSave = func() error { m.Pass("save"); return nil }
	id := r.queue(g)
	if n == 0 {
		r.until(id, job.StepVerify)
		seen := m.Seen()
		r.beforeSave = nil
		r.finish(id)
		r.wantAll(g)
		return seen
	}
	select {
	case <-m.There:
	case <-time.After(time.Hour):
		return nil // the job was done sooner this time
	}
	seen := m.Seen()
	where := fmt.Sprintf("%s at %d, after %s", how, n, strings.Join(seen, ", "))

	// What the job has stored and handed over until now.
	given := map[string]bool{}
	if i := slices.Index(reverse(seen), "marked"); i >= 0 {
		for _, f := range r.announced(id, r.store) {
			given[f.Name] = true
		}
		if slices.Contains(seen[len(seen)-i:], "save") {
			clear(given) // there can be rows of the next mark
		}
	}

	r.strikeSpool(how, m)
	r.compare(g)
	if t.Failed() {
		t.Fatalf("the catalog is wrong after: %s", where)
	}
	asked := false
	j := r.follow(id, func(j *job.Job) bool {
		if j.State == job.Stopped && !asked && j.Problem != nil && r.problem(id).Kind == problem.PowerCut {
			asked = true
			r.answer(id, problem.Continue)
			return false
		}
		return j.State.Finished() || j.State == job.Stopped
	})
	if j.State != job.Done {
		t.Fatalf("%s: the job is %s\n%s", where, summary(j), r.lines(id))
	}
	for number, found := range r.wantAll(g) {
		if found.claimed != 2*itemsOfSpoolTest || len(found.unknown) > 0 {
			t.Errorf("%s has %+v", number, found)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(given)) {
		if strings.HasSuffix(name, "/large") && reads[name] != 1 {
			t.Errorf("%s was read %d times", name, reads[name])
		}
	}
	if t.Failed() {
		t.Fatalf("after: %s\n%s\n%s", where, r.lines(id), r.log.String())
	}
	return seen
}

func reverse(list []string) []string {
	list = slices.Clone(list)
	slices.Reverse(list)
	return list
}

// announced returns what a job has stored and not recorded.
func (r *rig) announced(id int64, st *store.Store) (all []announced) {
	r.t.Helper()
	for _, row := range must(st.Read().ListAnnouncedFiles(r.t.Context(), id)) {
		var files []announced
		r.must(json.Unmarshal([]byte(row.Files), &files))
		all = append(all, files...)
	}
	return all
}

// strikeSpool interrupts everything at a moment, and then brings it back.
func (r *rig) strikeSpool(how string, m *jobtest.Moments) {
	r.t.Helper()
	switch v := r.spool.Volume(); how {
	case "server killed":
		// The agent sees that the connection is gone.
		found := storetest.AfterCrash(r.t, r.store)
		v.Lose(m.Release)
		r.stop()
		r.look(found)
		r.start(found)
	case "server stops":
		stopped := make(chan struct{})
		go func() { defer close(stopped); r.stop() }()
		time.Sleep(time.Millisecond)
		m.Release()
		<-stopped
		r.start(r.store)
	case "drive computer dies":
		r.drive.PowerOff()
		r.spool.Restart()
		m.Release()
		r.wait(15 * time.Second)
		r.drive.PowerOn()
	case "power cut":
		r.drive.OnPowerOff(nil)
		found := storetest.AfterCrash(r.t, r.store)
		r.drive.PowerOff()
		r.spool.Restart()
		m.Release()
		r.stop()
		r.cuts++
		r.look(found)
		r.drive.PowerOn()
		r.start(found)
	case "connection breaks":
		// The server goes on without the drive, and the tape without the server.
		v.Lose(m.Release)
		r.wait(15 * time.Second)
		r.spool.Free()
	}
}

// files puts n files of 60 kB into items of their own, and returns the collection. A drive that is
// ten times as fast as a real one takes half a minute for one of them, and there is a mark after two.
func (r *rig) files(n int) string {
	r.t.Helper()
	for i := range n {
		r.put(fmt.Sprintf("g/%02d/a", i), 60_000)
	}
	slug := r.collect("g")
	r.scan()
	return slug
}

// countReads returns how often each file of the NAS was opened from now on.
func (r *rig) countReads() func() map[string]int {
	var mu sync.Mutex
	reads := map[string]int{}
	r.source = func(file string, real pipeline.Source) pipeline.Source {
		mu.Lock()
		defer mu.Unlock()
		reads[file]++
		return real
	}
	return func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(reads)
	}
}

// The job is done with the NAS long before the tape is done with the job. A pause, a cancelled job
// and a server that stops do not wait for what is in the spool, and nobody reads that again but after
// a cancel.
func TestNobodyWaitsForTheSpool(t *testing.T) {
	t.Parallel()
	const files, file = 12, 33 * time.Second // the tape needs that for one
	for _, how := range []string{"pause", "cancel", "server stops"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			withSpool(t, 10, 5_000_000, func(t *testing.T, r *rig) {
				g, reads := r.files(files), r.countReads()
				r.insert(r.blank())
				id := r.queue(g)
				r.until(id, job.StepWrite)
				r.wait(2 * time.Minute)
				if n := len(reads()); n != files {
					t.Fatalf("after two minutes, the job has read %d files", n)
				}
				j := r.get(id)
				recorded := r.compare(g)["T001"].claimed
				if j.Spool == nil || j.Spool.Waiting < 6*60_000 || recorded == 0 || recorded > 5 {
					t.Fatalf("the spool has %+v, and the catalog %d files", j.Spool, recorded)
				}
				if done := j.Progress.Done; done.Files < int64(recorded) || done.Files > 5 || done.Bytes > 5*60_000 {
					t.Errorf("the progress is %+v, with %d files in the catalog", done, recorded)
				}
				began := time.Now()
				switch how {
				case "pause":
					must(r.engine.Pause(t.Context(), id))
					r.until(id, "paused")
				case "cancel":
					must(r.engine.Cancel(t.Context(), id))
					r.until(id, "cancelled")
				case "server stops":
					r.stop()
				}
				took := time.Since(began)
				// After a cancel and at the end of the server, not even the file in hand counts.
				if limit := map[string]time.Duration{"pause": file + 12*time.Second, "cancel": 12 * time.Second, "server stops": time.Second}[how]; took > limit {
					t.Errorf("that took %s", took)
				}
				t.Logf("%s took %s", how, took)
				if how == "server stops" {
					r.start(r.store)
				} else if r.get(id).Spool != nil {
					t.Error("the job still says what is in the spool")
				}
				if after := r.compare(g)["T001"]; after.claimed < recorded || how != "server stops" && len(after.unknown) > 0 {
					t.Errorf("the tape has %+v", after)
				}
				if rows := r.announced(id, r.store); how == "pause" && len(rows) == 0 || how == "cancel" && len(rows) > 0 {
					t.Errorf("the job has announced %d files", len(rows))
				}
				again := 1
				switch how {
				case "pause":
					must(r.engine.Resume(t.Context(), id))
				case "cancel":
					id, again = r.queue(g), 2
				}
				r.finish(id)
				if on := r.wantAll(g)["T001"]; on.claimed != files || len(on.unknown) > 0 {
					t.Errorf("the tape has %+v", on)
				}
				for name, n := range reads() {
					if n > again {
						t.Errorf("%s was read %d times", name, n)
					}
				}
			})
		})
	}
}

// What an earlier call has left goes to the tape before anything new does, and a pause does not wait
// for that either.
func TestPauseBeforeAnythingNew(t *testing.T) {
	t.Parallel()
	withSpool(t, 10, 5_000_000, func(t *testing.T, r *rig) {
		g, reads := r.files(12), r.countReads()
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(90 * time.Second)
		for range 2 {
			must(r.engine.Pause(t.Context(), id))
			began := time.Now()
			r.until(id, "paused")
			if took := time.Since(began); took > 48*time.Second {
				t.Errorf("the pause took %s", took)
			}
			must(r.engine.Resume(t.Context(), id))
			r.wait(24 * time.Second)
			if j := r.get(id); !strings.Contains(current(j).Detail, "gets what still waits for it on the disk of the drive") || j.Spool == nil {
				t.Errorf("the job says %q with %+v", current(j).Detail, j.Spool)
			}
		}
		r.finish(id)
		if on := r.wantAll(g)["T001"]; on.claimed != 12 || len(on.unknown) > 0 {
			t.Errorf("the tape has %+v", on)
		}
		for name, n := range reads() {
			if n != 1 {
				t.Errorf("%s was read %d times", name, n)
			}
		}
	})
}

// The spool is full, and the job cannot hand over the next file before the tape has the ones in front
// of it. A pause does not wait for that, but only for the file that the tape gets now.
func TestPauseWithAFullSpool(t *testing.T) {
	t.Parallel()
	withSpool(t, 1, 200_000, func(t *testing.T, r *rig) {
		const files = 6
		for i := range files {
			r.put(fmt.Sprintf("g/%d/a", i), 60_000) // the tape needs five and a half minutes for one
		}
		g := r.collect("g")
		r.scan()
		reads := r.countReads()
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(time.Minute)
		must(r.engine.Pause(t.Context(), id))
		began := time.Now()
		r.until(id, "paused")
		if took := time.Since(began); took > 7*time.Minute { // with an index
			t.Errorf("the pause took %s", took)
		}
		r.compare(g)
		must(r.engine.Resume(t.Context(), id))
		r.finish(id)
		if on := r.wantAll(g)["T001"]; on.claimed != files || len(on.unknown) > 0 {
			t.Errorf("the tape has %+v", on)
		}
		// There was a mark after the second one. Those behind the third one were only in memory.
		if n := reads(); n["g/0/a"] != 1 || n["g/1/a"] != 1 || n["g/2/a"] != 1 {
			t.Errorf("the files in the spool were read again: %v", n)
		}
	})
}

// The tape begins as soon as it can run, or when the spool has everything. That is a setting.
func TestWhenTheTapeBegins(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"in_time", "complete"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			withSpool(t, 100, 5_000_000, func(t *testing.T, r *rig) {
				r.env = []string{"TAPESHELF_SPOOL_START=" + start}
				r.tune = func(o *pipeline.Options) { o.Buffer, o.Block = 100_000, 10_000 }
				r.stop()
				r.spool.Speed = 18_500
				r.spool.Restart()
				r.start(r.store)
				g := r.files(12)
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					return faulty{Source: real, open: func() error { time.Sleep(10 * time.Second); return nil }}
				}
				r.insert(r.blank())
				id := r.queue(g)
				r.until(id, job.StepWrite)
				var last *job.Buffer // of the time before the tape has started
				for range 115 {
					r.wait(time.Second)
					j := r.get(id)
					if j.Buffer == nil || j.Buffer.Runs || !j.Quiet.IsZero() {
						continue
					}
					last = j.Buffer
					if last.Starts == 0 {
						continue
					}
					if start == "complete" && last.Starts != j.Progress.Total.Bytes {
						t.Fatalf("the tape waits for everything, and the job says %+v", last)
					}
				}
				if last == nil || last.Starts == 0 || last.Arrived != last.Waiting || last.Rate < 3000 || last.Rate > 6000 {
					t.Errorf("before the tape has started, the job says %+v", last) // a file of 60,000 bytes takes about 13 seconds
				}
				j := r.get(id)
				if start == "in_time" {
					// It has started where the job has said that it would, give or take two files.
					if b := j.Buffer; b == nil || !b.Runs || last.Starts-last.Waiting > 2*60_000 {
						t.Errorf("the tape runs, and the job says %+v after %+v", b, last)
					}
				}
				if begun := j.Spool != nil && (j.Spool.Safe > 0 || j.Spool.Writing); j.Spool == nil || begun != (start == "in_time") {
					t.Errorf("after all files but one, the spool is %+v", j.Spool)
				}
				r.finish(id)
				r.wantAll(g)
			})
		})
	}
}

// A job does not announce more than its limit. It waits for the tape then.
func TestMostAnnounced(t *testing.T) {
	t.Parallel()
	withSpool(t, 1000, 5_000_000, func(t *testing.T, r *rig) {
		r.kind.mostAnnounced = 10
		for i := range 8 {
			r.item(fmt.Sprintf("g/%d", i)) // a pack with three files and a large one
		}
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		most := 0
		r.beforeSave = func() error {
			n := 0
			for _, f := range r.announced(1, r.store) {
				n += f.files()
			}
			most = max(most, n)
			return nil
		}
		id := r.queue(g)
		r.finish(id)
		r.beforeSave = nil
		r.wantAll(g)
		if most < 5 || most > 15 {
			t.Errorf("%d files were announced at once", most)
		}
	})
}

// The tape ends earlier than it had said, or breaks, when the job is far ahead. What it has counts,
// the rest goes on the next one, and nothing is on both.
func TestSpoolAndABadTape(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"full", "full without warning", "damaged"} {
		// The first description needs about 210 KB, and it grows with the schema of the catalog.
		for _, at := range cases([]int64{220_000, 290_000, 410_000, 520_000, 640_000}, 290_000, 520_000) {
			t.Run(fmt.Sprint(how, " at ", at), func(t *testing.T) {
				t.Parallel()
				withSpool(t, 1000, 5_000_000, func(t *testing.T, r *rig) {
					for i := range 6 {
						r.item(fmt.Sprintf("g/%d", i))
					}
					g := r.collect("g")
					r.scan()
					tp := r.blank()
					r.must(endings(tp)[how](at))
					r.insert(tp)
					id := r.queue(g)
					r.finish(id)
					claimed := 0
					for _, on := range r.compare(g) {
						claimed += on.claimed
						// Only a tape that still takes changes lets go of the beginning of an item.
						if len(on.unknown) > 0 && how == "full" {
							t.Errorf("a tape has %+v", on)
						}
					}
					r.wholeItems(g, nil)
					if w := r.waiting(g); len(w) > 0 {
						t.Errorf("%v wait", w)
					}
					if claimed != 12 {
						t.Errorf("the catalog has %d files\n%s", claimed, r.lines(id))
					}
					if rows := r.announced(id, r.store); len(rows) > 0 {
						t.Errorf("after the job, %d files are announced", len(rows))
					}
				})
			})
		}
	}
}

// spoolSizes are one for less than a file, one for a few marks, and one for more than a tape.
var spoolSizes = []int64{60_000, 400_000, 5_000_000}

func TestRandomCoursesWithASpool(t *testing.T) { randomCourses(t, 1, 4, spoolSizes...) }
