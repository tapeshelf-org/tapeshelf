package archiving

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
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

// names compares which files the log of a job says to be missing, and why. Each has one line.
func (r *rig) names(id int64, want map[string]string) {
	r.t.Helper()
	got := map[string]string{}
	for line := range strings.Lines(r.lines(id)) {
		name, says, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "“"), "” ")
		if !ok || !strings.HasPrefix(says, "is not in the snapshot") && !strings.HasPrefix(says, "of the snapshot is not on") {
			continue
		}
		if got[name] != "" {
			r.t.Errorf("the log names %s twice", name)
		}
		got[name] = says
	}
	if !maps.Equal(got, want) {
		r.t.Errorf("the log names %v, want %v", got, want)
	}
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
			r.names(id, map[string]string{alone: "is not in the snapshot. It was changed before the job came to it."})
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
			id := r.queueSnapshot()
			r.finish(id)
			r.says(1, were, alone)
			r.names(id, map[string]string{alone: "is not in the snapshot. It was changed while it was read."})
		},
		"between two copies": func(r *rig, change func()) {
			r.keeps(2)
			r.insert(r.blank())
			were := r.takes()
			change()
			id := r.copies(r.blank())
			r.says(1, were)
			r.says(2, were, alone)
			r.names(id, map[string]string{alone: "of the snapshot is not on T101. It was changed before the job came to it."})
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

// Some files are gone when the job gets to them, and a scan has found before that others were deleted, moved or
// changed. All of them share the lines that the log has room for, and also those that a scan has found later.
func TestLogNamesWhatAScanHasFound(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"few", "many", "power cut", "no room", "no room and in vain again"} {
		t.Run(what, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				r.put("docs/first", 400_000)
				r.docs(collection.SnapshotChanges{})
				tp := r.blank()
				r.insert(tp)
				if strings.HasPrefix(what, "no room") {
					r.takes() // otherwise the tape is new, and another one would not help
				}
				r.wait(time.Hour)
				for _, name := range []string{"changed", "deleted", "moved", "same", "tried"} {
					r.put("docs/"+name, 1000)
				}
				r.write("docs/twin", must(os.ReadFile(r.path("docs/same"))))
				want := map[string]string{
					"docs/changed": "is not in the snapshot. It was changed before the job came to it.",
					"docs/deleted": "is not in the snapshot. It is not there any more.",
					"docs/moved":   "is not in the snapshot. It was moved before the job came to it.",
					"docs/tried":   "is not in the snapshot. It is not there any more.",
				}
				more := 0
				if what == "many" {
					more = maxTold
				}
				for i := range more {
					r.put(fmt.Sprintf("docs/more/%02d", i), 100)
				}
				r.scan()
				r.wait(time.Minute)
				id := r.queueSnapshot()
				r.until(id, job.StepWrite)
				must(r.engine.Pause(t.Context(), id))
				r.until(id, "paused")
				r.replace("docs/changed", 900, false)
				r.must(os.Remove(r.path("docs/deleted")))
				r.must(os.Remove(r.path("docs/same"))) // the twin gives its content
				r.must(os.Rename(r.path("docs/moved"), r.path("docs/there")))
				for i := range more {
					r.must(os.Remove(r.path(fmt.Sprintf("docs/more/%02d", i))))
				}
				r.scan()
				how := "gone"
				if what == "no room and in vain again" {
					how = "forbidden"
				}
				r.spoil(map[string]string{"docs/tried": how})
				must(r.engine.Resume(t.Context(), id))
				r.until(id, job.StepVerify)
				must(r.engine.Pause(t.Context(), id))
				r.until(id, "paused")
				r.scan() // now it knows the last one too
				switch what {
				case "power cut": // while the tape gets its description with the snapshot
					var found *store.Store
					off := make(chan struct{})
					r.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store); close(off) })
					r.drive.PowerOffAtSync(1, fake.BeforeIndex)
					must(r.engine.Resume(t.Context(), id))
					<-off
					r.stop()
					r.cuts++
					r.drive.OnPowerOff(nil)
					r.look(found)
					r.drive.PowerOn()
					r.start(found)
					r.until(id, "stopped")
					r.answer(id, problem.Continue)
				case "no room", "no room and in vain again": // for the description, so the job takes another tape and a newer state of the folders
					r.must(tp.EndAt(1))
					must(r.engine.Resume(t.Context(), id))
				default:
					must(r.engine.Resume(t.Context(), id))
				}
				r.finish(id)
				if strings.HasPrefix(what, "no room") {
					// The first tape did not get docs/tried. The log says so only if the second one does not either.
					var want map[string]string
					if how == "forbidden" {
						want = map[string]string{"docs/tried": "is not in the snapshot. " + spoils[how].says + "."}
					}
					if s := r.snapshots()[1]; s.LeftOut != int64(len(want)) || s.Volume != 2 {
						t.Errorf("the snapshot is %+v", s)
					}
					r.names(id, want)
					return
				}
				if s := r.snapshots()[0]; s.LeftOut != int64(len(want)+more) {
					t.Errorf("the snapshot lacks %d files, want %d", s.LeftOut, len(want)+more)
				}
				if what != "many" {
					r.names(id, want)
					return
				}
				log := r.lines(id)
				if n := strings.Count(log, "is not in the snapshot"); n != maxTold || strings.Count(log, "There are more such files.") != 1 || strings.Count(log, "“docs/tried”") != 1 {
					t.Errorf("the log has %d such lines:\n%s", n, log)
				}
			})
		})
	}
}
