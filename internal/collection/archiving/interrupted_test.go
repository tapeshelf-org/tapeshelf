package archiving

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nas "github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// cutAtSync is cutPower for the moment when the nth index of a job is on the tape and the job
// does not know it yet.
func (r *rig) cutAtSync(n int, slug string) (id int64, found *store.Store) {
	r.t.Helper()
	off := make(chan struct{})
	r.drive.OnPowerOff(func() { found = storetest.AfterCrash(r.t, r.store); close(off) })
	r.drive.PowerOffAtSync(n, fake.AfterIndex)
	id = r.queue(slug)
	select {
	case <-off:
	case <-time.After(time.Hour):
		r.t.Fatalf("the job has written fewer indexes: %s", summary(r.get(id)))
	}
	r.stop()
	r.cuts++
	r.drive.OnPowerOff(nil)
	r.look(found)
	r.drive.PowerOn()
	if r.spool != nil {
		r.spool.Restart()
	}
	return id, found
}

// The tape is ahead of the catalog, because the last sync was never recorded. What the job had
// announced counts. Without that, a file is written again if it is the same one on the NAS,
// and the old one leaves the tape. A file that the NAS does not have any more stays.
func TestTapeIsAheadOfTheCatalog(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		announced bool
		change    func(r *rig)
		says      string
		kept      bool
		unknown   []string
		old       bool // the job was interrupted before an update of tapeshelf
	}{
		{"announced", true, func(*rig) {}, "2 new files had reached T001 before the interruption.", true, nil, false},
		{"announced by an older version", true, func(*rig) {}, "2 new files had reached T001 before the interruption.", true, nil, true},
		{"announced, and changed", true, func(r *rig) { r.put("g/two/large", 160_000) }, "2 new files had reached T001", true, nil, false},
		{"not announced", false, func(*rig) {}, "T001 had 2 new files that nobody has recorded", false, nil, false},
		{"not announced, and changed", false, func(r *rig) { r.write("g/two/large", []byte("new")) }, "T001 had 1 new file that nobody has recorded", false, []string{"g/two/large"}, false},
		{"not announced, and changed in the pack", false, func(r *rig) { r.put("g/two/a", 800) }, "T001 had 1 new file that nobody has recorded", false, []string{"g/two/pack-0003.tar"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/one")
				r.item("g/two")
				r.item("g/three")
				g := r.collect("g")
				r.scan()
				own := r.blank()
				r.insert(own)
				// The first index is that of the description, and each item has another one.
				id, found := r.cutAtSync(4, g)
				before := r.compare(g)["T001"].unknown
				if len(before) != 2 {
					t.Fatalf("the catalog does not know %v", before)
				}
				if !tt.announced {
					r.forgetAnnounced(id, found)
				}
				if tt.old {
					r.announcedByOldVersion(id, found)
				}
				tt.change(r)
				files := must(own.Files())
				r.start(found)
				r.finish(id)
				if log := r.lines(id); !strings.Contains(log, tt.says) {
					t.Errorf("the log does not say %q:\n%s", tt.says, log)
				}
				r.scan()
				if len(r.waiting(g)) > 0 {
					r.finish(r.queue(g))
				}
				after := r.wantAll(g)["T001"]
				if !slices.Equal(after.unknown, tt.unknown) {
					t.Errorf("the catalog does not know %v, want %v", after.unknown, tt.unknown)
				}
				for _, f := range must(own.Files()) {
					i := slices.IndexFunc(files, func(old tape.File) bool { return old.Path == f.Path })
					if i >= 0 && slices.Contains(before, f.Path) && !slices.Contains(tt.unknown, f.Path) && (files[i].Position == f.Position) != tt.kept {
						t.Errorf("%s was at %v and is at %v", f.Path, files[i].Position, f.Position)
					}
				}
			})
		})
	}
}

// forgetAnnounced removes from the database what the job was going to record.
func (r *rig) forgetAnnounced(id int64, found *store.Store) {
	r.t.Helper()
	r.must(found.WriteTx(r.t.Context(), func(q *gen.Queries) error {
		rows, err := q.ListAnnouncedFiles(r.t.Context(), id)
		if len(rows) == 0 {
			r.t.Error("the job has announced nothing")
		}
		return errors.Join(err, q.DeleteAnnouncedFilesOfJob(r.t.Context(), id))
	}))
}

// announcedByOldVersion brings the database into the state that an older version leaves, which had
// the announced files in the checkpoint, without their times.
func (r *rig) announcedByOldVersion(id int64, found *store.Store) {
	r.t.Helper()
	r.must(found.WriteTx(r.t.Context(), func(q *gen.Queries) error {
		rows, err := q.ListAnnouncedFiles(r.t.Context(), id)
		if err != nil || len(rows) != 1 {
			return fmt.Errorf("%d rows: %w", len(rows), err)
		}
		var files []map[string]any
		r.must(json.Unmarshal([]byte(rows[0].Files), &files))
		for _, f := range files {
			delete(f, "ModTime")
		}
		row, err := q.GetJob(r.t.Context(), id)
		if err != nil {
			return err
		}
		var c map[string]any
		r.must(json.Unmarshal([]byte(*row.Checkpoint), &c))
		c["Announced"] = files
		text := string(must(json.Marshal(c)))
		return errors.Join(
			q.SetJobCheckpoint(r.t.Context(), gen.SetJobCheckpointParams{Checkpoint: &text, ID: id}),
			q.DeleteAnnouncedFilesOfJob(r.t.Context(), id),
		)
	}))
}

// The job asks only if the tape was mounted when the power failed. A computer that was shut
// down properly, or that fails in a pause, leaves a tape that needs no repair.
func TestAsksOnlyIfTheTapeWasMounted(t *testing.T) {
	t.Parallel()
	with(t, 100, func(t *testing.T, r *rig) {
		for _, name := range []string{"one", "two", "three"} {
			r.item("g/" + name)
		}
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.until(id, "write")
		must(r.engine.Pause(t.Context(), id))
		r.until(id, "paused")
		r.start(r.cutPower())
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "write")

		r.stop() // as the system does when it shuts down
		r.cuts++
		r.start(r.store)
		if j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped }); j.State != job.Done {
			t.Errorf("the job is %s\n%s", summary(j), r.lines(id))
		}
		r.wantAll(g)
	})
}

// The summary has the files that were left out before the job has planned again for its tape.
func TestLeftOutBeforeAnotherPlan(t *testing.T) {
	t.Parallel()
	c := checkpoint{Volume: 2, Left: 3}
	c = c.planAgain()
	if c.Volume = 2; c.left() != 3 {
		t.Errorf("after the second plan, %d files are left out", c.left())
	}
	c.Left = 1
	c = c.planAgain()
	if c.Volume = 2; c.left() != 4 {
		t.Errorf("after the third plan, %d files are left out", c.left())
	}
	if c.Volume = 3; c.left() != 0 {
		t.Errorf("%d files are left out of the next volume", c.left())
	}
}

// After two outages at once, a second server finds the job stopped, and the same question.
func TestQuestionSurvivesARestart(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		r.item("g/two")
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id, found := r.cutAtSync(3, g)
		r.start(found)
		r.until(id, "stopped")
		first := r.problem(id)
		r.start(r.cutPower())
		r.wait(time.Minute)
		if p := r.problem(id); p.ID != first.ID || p.Kind != problem.PowerCut {
			t.Errorf("the problem is %+v, and was %+v", p, first)
		}
		r.finish(id)
		r.wantAll(g)
	})
}

// The share hangs when the job looks whether files that nobody has recorded are still on the NAS. The job can be
// cancelled then. If the share does not answer in time, the files stay on the tape, and the job goes on.
func TestShareHangsAfterAnInterruption(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"cancel", "no answer"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.item("g/one")
				r.item("g/two")
				r.item("g/three")
				g := r.collect("g")
				r.scan()
				r.insert(r.blank())
				id, found := r.cutAtSync(4, g)
				r.forgetAnnounced(id, found)
				before := r.compare(g)["T001"].unknown
				if len(before) != 2 {
					t.Fatalf("the catalog does not know %v", before)
				}
				asked := make(chan struct{})
				var once sync.Once
				r.readFolder = func(ctx context.Context, folder string) error {
					if folder != "g/two" {
						return nil
					}
					once.Do(func() { close(asked) })
					if how == "cancel" {
						<-ctx.Done()
						return ctx.Err()
					}
					return nas.ErrNoAnswer
				}
				r.start(found)
				r.until(id, "stopped")
				r.answer(id, problem.Continue)
				select {
				case <-asked:
				case <-time.After(time.Hour):
					t.Fatalf("the job has not asked the NAS with a limit: %s", summary(r.get(id)))
				}
				if how == "cancel" {
					must(r.engine.Cancel(t.Context(), id))
					r.until(id, "cancelled")
					return
				}
				r.finish(id)
				if after := r.compare(g)["T001"].unknown; !slices.Equal(after, before) {
					t.Errorf("the catalog does not know %v, want %v", after, before)
				}
				r.nothingLeft(g)
			})
		})
	}
}
