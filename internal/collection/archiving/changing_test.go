package archiving

import (
	"maps"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// says compares everything that can say what the newest snapshot of a copy has: the list of the tape, the
// commands of its README, its tape.json and the catalog. All have to agree, and what the snapshot lacks of the
// folders as they were has to be counted.
func (r *rig) says(copy int, were map[string]string, lacks ...string) {
	r.t.Helper()
	all := r.snapshots()
	last := all[len(all)-1]
	dirs, tapes := map[string]string{}, map[int64]*fake.Tape{}
	for _, known := range r.tapes() {
		if i := slices.IndexFunc(r.shelf.Tapes(), func(t *fake.Tape) bool { return t.State().Volume.UUID == known.UUID }); i >= 0 {
			tapes[known.Row] = r.shelf.Tapes()[i]
			dirs[known.ID] = tapes[known.Row].FilesDir()
		}
	}
	want := maps.Clone(were)
	for _, name := range lacks {
		delete(want, name)
	}
	for _, known := range r.tapes() {
		tp := tapes[known.Row]
		if known.Copy != copy || tp == nil || known.Row != last.Tapes[copy-1].Tape {
			continue
		}
		folder := must(ontape.Open(r.t.Context(), shelved{tp}))
		n := len(folder.Snapshots)
		if got := folder.Snapshots[n-1]; got.Files != int64(len(want)) || got.LeftOut != int64(len(lacks)) {
			r.t.Errorf("%s says that its snapshot has %d files and lacks %d, want %d and %d", known.ID, got.Files, got.LeftOut, len(want), len(lacks))
		}
		if got := r.rebuild(tp)[n-1]; !maps.Equal(got, want) {
			r.t.Errorf("the list of %s has %v, want %v", known.ID, sizes(got), sizes(want))
		}
		if got, _, said := ontapetest.Snapshot(r.t, dirs, known.ID, n); said != "" || !maps.Equal(got, want) {
			r.t.Errorf("with the README of %s there are %v, want %v. The commands say %q", known.ID, sizes(got), sizes(want), said)
		}
		if got, _ := r.asOf(last, copy); !maps.Equal(got, want) {
			r.t.Errorf("the catalog finds %v on copy %d, want %v", sizes(got), copy, sizes(want))
		}
		if got := last.LeftOut + last.Tapes[copy-1].Lacks; got != int64(len(lacks)) {
			r.t.Errorf("the catalog counts %d files that copy %d lacks, want %d", got, copy, len(lacks))
		}
		return
	}
	r.t.Errorf("no tape has the snapshot in copy %d", copy)
}

// Whenever a file changes, a snapshot has it as it was, or says that it lacks it. docs/b/same has a duplicate, docs/a/same, that
// stays. So the tape gets its old content too, also if a scan has seen the new one before, and it must
// say so. The scan is what makes the difference: it forgets a content that no tape has.
func TestFilesThatChange(t *testing.T) {
	t.Parallel()
	const alone, twin = "docs/b/alone", "docs/b/same"
	for when, do := range map[string]func(r *rig, change func()){
		"between the plan and the writing": func(r *rig, change func()) {
			r.insert(r.blank())
			were, id := r.onNAS(), r.queueSnapshot()
			r.until(id, job.StepWrite)
			r.wait(10 * time.Second)
			r.start(r.cutPower())
			r.until(id, "stopped")
			change()
			r.answer(id, problem.Continue)
			r.finish(id)
			r.says(1, were, alone)
		},
		"while it is written": func(r *rig, change func()) {
			r.insert(r.blank())
			were := r.onNAS()
			r.source = func(file string, real pipeline.Source) pipeline.Source {
				if file == alone {
					r.source = nil
					change()
				}
				return real
			}
			r.finish(r.queueSnapshot())
			r.says(1, were, alone)
		},
		"between two copies": func(r *rig, change func()) {
			r.keeps(2)
			r.insert(r.blank())
			were := r.takes()
			change()
			r.copies(r.blank())
			r.says(1, were)
			r.says(2, were, alone)
		},
		"while the job waits for the second tape": func(r *rig, change func()) {
			tp := r.blank()
			r.insert(tp)
			r.must(tp.EndAt(600_000))
			id := r.queueSnapshot()
			r.untilNext(id)
			change() // so the snapshot is the state of now
			were := r.onNAS()
			r.insertFor(id, r.blank())
			r.finish(id)
			r.says(1, were)
		},
	} {
		t.Run(when, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				for _, name := range []string{"docs/1", "docs/2", "docs/3", "docs/4"} {
					r.put(name, 200_000)
				}
				r.wait(time.Hour) // the older ones are written first
				r.put("docs/a/same", 70_000)
				r.write(twin, must(os.ReadFile(r.path("docs/a/same"))))
				r.put(alone, 80_000)
				r.chained(3)
				r.scan()
				r.wait(time.Minute) // the scanner reads what is new
				do(r, func() {
					r.wait(time.Second)
					r.replace(alone, 81_000, false)
					r.replace(twin, 71_000, false)
					r.scan()
				})
			})
		})
	}
}
