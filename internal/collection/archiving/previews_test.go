package archiving

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// makers stands for the service that makes the previews.
type makers struct {
	mu      sync.Mutex
	missing int64 // in the collection
	working bool
	broken  error
	job     int64 // the one that waits
	waits   []int64
	asked   []string              // the collections
	begins  func(job, tape int64) // is called when a job begins to wait
}

// The tests of internal/preview/loading see what is recorded, with the real service.
func (m *makers) OnTape(context.Context, string, string, int64, []catalog.SHA256) error { return nil }

func (m *makers) set(missing int64, working bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.missing, m.working = missing, working
}

func (m *makers) Missing(_ context.Context, slug string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, slug)
	return m.missing, m.broken
}

func (m *makers) Hurry(job int64, _ string, tape int64) func() {
	if m.begins != nil {
		m.begins(job, tape)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.job, m.waits = job, append(m.waits, job)
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.job = 0
	}
}

func (m *makers) Left() (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.missing, m.working
}

func (m *makers) waiting() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.job
}

// album creates a collection of photos with one photo, and a job for it that has a tape.
func (r *rig) album(m *makers) (id int64) {
	r.t.Helper()
	r.previews, r.kind.Previews = m, m
	kind, name, zero := collection.Photos, "p", int64(0)
	_, err := r.collections.Create(r.t.Context(), collection.Changes{
		Name: &name, Kind: &kind, Archive: &collection.ArchiveChanges{StartVolumeAt: &zero, KeepOpenAbove: &zero},
	}, []collection.NewFolder{{Path: r.path(name), IncludeSubfolders: true}})
	r.must(err)
	r.scan()
	r.insert(r.blank())
	return r.queue("p")
}

// A job waits for previews that can still come, says so, and goes on when they are there.
func TestWaitingForPreviews(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		end  func(*rig, *makers) // after ten minutes
		took time.Duration       // at least; a few seconds more are for the tape
		log  string
	}{
		"they are there":         {func(r *rig, m *makers) { m.set(0, false) }, 10 * time.Minute, ""},
		"some cannot be made":    {func(r *rig, m *makers) { m.set(3, false) }, 10 * time.Minute, "3 photos of p have no preview yet. The job goes on without them."},
		"they take for ever":     {func(r *rig, m *makers) {}, time.Hour, "1200 photos of p have no preview yet. The job goes on without them."},
		"the server was stopped": {func(r *rig, m *makers) { found := r.cutPower(); r.start(found) }, time.Hour, "1200 photos of p have no preview yet. The job goes on without them."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.put("p/a.jpg", 100_000)
				m := &makers{missing: 1200, working: true}
				id := r.album(m)
				r.until(id, "write")
				began := time.Now()
				r.wait(10 * time.Minute)
				j := r.get(id)
				if want := "Waiting for the previews of 1200 photos, which go on the tape too. The job goes on without them in 50 minutes at the latest."; current(j).Detail != want {
					t.Errorf("the job says %q, want %q", current(j).Detail, want)
				}
				if m.waiting() != id {
					t.Errorf("job %d is in a hurry, want %d", m.waiting(), id)
				}
				test.end(r, m)
				r.finish(id)
				if took := time.Since(began); took < test.took || took > test.took+5*time.Minute {
					t.Errorf("it took %s, want %s", took, test.took)
				}
				if m.waiting() != 0 {
					t.Error("nobody has told the service that the job is done")
				}
				if log := r.lines(id); test.log == "" && strings.Contains(log, "preview") || !strings.Contains(log, test.log) {
					t.Errorf("the log is\n%s\nwant %q", log, test.log)
				}
				if left := r.waiting("p"); len(left) > 0 {
					t.Errorf("%q still wait", left)
				}
			})
		})
	}
}

// Nothing about the previews stops a job, and a collection of another kind never waits.
func TestNoWaitingForPreviews(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("p/a.jpg", 100_000)
		m := &makers{missing: 5, working: true, broken: errors.New("the database is broken")}
		id := r.album(m)
		r.finish(id)
		m.broken, m.asked = nil, nil
		r.item("g/one")
		r.collect("g")
		r.scan()
		r.finish(r.queue("g"))
		if len(m.waits) != 0 || len(m.asked) != 0 {
			t.Errorf("the jobs %d have waited, also for %q", m.waits, m.asked)
		}
	})
}

// The user can pause and cancel a job that waits.
func TestPauseWhileWaitingForPreviews(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("p/a.jpg", 100_000)
		m := &makers{missing: 5, working: true}
		id := r.album(m)
		r.until(id, "write")
		must(r.engine.Pause(t.Context(), id))
		r.until(id, "paused")
		if m.waiting() != 0 {
			t.Error("a paused job waits")
		}
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "write")
		r.wait(time.Minute)
		if j := must(r.engine.Cancel(t.Context(), id)); j.State.Finished() {
			t.Log("at once")
		}
		r.until(id, string(job.Cancelled))
	})
}

// A job that waits says which photos belong to its volume: those that it is going to write there, and
// those that the tape has already. It waits for each volume anew.
func TestThePhotosOfAVolume(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		r.put("p/0/a.jpg", 400_000)
		m := &makers{}
		r.finish(r.album(m))

		for n := range 4 {
			r.put(fmt.Sprintf("p/%d/a.jpg", n+1), 500_000)
		}
		r.scan()
		m.set(3, false)
		var waits []string
		m.begins = func(job, tape int64) {
			var ids []int64
			paths := map[int64]string{}
			for n := range 5 {
				path := fmt.Sprintf("p/%d/a.jpg", n)
				f := must(r.kind.Catalog.FilesAt(t.Context(), "p", []string{path}))[path]
				ids, paths[f.ID] = append(ids, f.ID), path
			}
			var of []string
			for id := range must(r.kind.Catalog.OfVolume(t.Context(), job, tape, ids)) {
				of = append(of, paths[id])
			}
			slices.Sort(of)
			waits = append(waits, strings.Join(of, " "))
		}
		id := r.queue("p")
		r.untilNext(id)
		r.insert(r.blank())
		r.finish(id)
		if want := []string{"p/0/a.jpg p/1/a.jpg", "p/2/a.jpg p/3/a.jpg p/4/a.jpg"}; !slices.Equal(waits, want) {
			t.Errorf("the job waited for %q, want %q", waits, want)
		}
	})
}
