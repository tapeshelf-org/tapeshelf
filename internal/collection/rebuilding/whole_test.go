package rebuilding

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// used is how many blank tapes the jobs have written to.
func (r *rig) used() (n int) {
	for _, tp := range r.made {
		if tp.State().Content != tape.ContentBlank {
			n++
		}
	}
	return n
}

// neverWhole lets the catalog lose a file of every new tape as soon as that was read back. So the last
// look at the tape always finds that something is missing. also are tapes that were there before.
func (r *rig) neverWhole(file string, also ...string) {
	before, err := r.library.Tapes(r.t.Context())
	r.must(err)
	before = slices.DeleteFunc(before, func(t library.Tape) bool { return slices.Contains(also, t.ID) })
	r.after = func(step string) {
		if step != job.StepVerify {
			return
		}
		var gone []int64
		tapes, err := r.library.Tapes(r.t.Context())
		for _, t := range tapes {
			if t.Row == 0 || slices.ContainsFunc(before, func(old library.Tape) bool { return old.Row == t.Row }) {
				continue
			}
			on, listed := r.catalog.ToCheck(r.t.Context(), t.Row, catalog.Recorded{}, 100)
			err = errors.Join(err, listed)
			for _, one := range on {
				if one.Path == file && one.Verified {
					gone = append(gone, one.ID)
				}
			}
		}
		if err := errors.Join(err, r.catalog.Forget(r.t.Context(), gone)); err != nil {
			r.t.Error(err)
		}
	}
}

// spoil changes a file in the staging folder of a job. Only whoever reads all of it can see that.
func spoil(folder string) error {
	file := filepath.Join(folder, "2")
	content, err := os.ReadFile(file)
	if err == nil {
		content[0]++
		err = os.WriteFile(file, content, 0o600)
	}
	return err
}

// shorten takes something away from a file in the staging folder of a job.
func shorten(folder string) error { return os.Truncate(filepath.Join(folder, "2"), 10) }

// Every blank tape that a rebuild takes has a reason. A second one helps if the first one is bad, or if the
// staging folder has lost files, because these can get other names when they are collected again. It does
// not help if the new tape lacks something although everything was written.
func TestBlankTapesOfARebuild(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before func(*rig)
		staged func(folder string) error // while the job waits for a blank tape
		bad    func(*fake.Tape) error    // what is wrong with the first blank tape
		cut    int                       // the power fails after so many operations with that tape
		used   int
		state  job.State
	}{
		"nothing happens":               {used: 1, state: job.Done},
		"nobody can bring a file":       {before: func(r *rig) { r.deletes("a/2"); r.mark("T101", library.Lost) }, used: 1, state: job.Done},
		"it is never whole":             {before: func(r *rig) { r.neverWhole("a/3") }, used: 1, state: job.Failed},
		"the staging folder is spoilt":  {staged: spoil, used: 2, state: job.Done},
		"the staging folder is shorter": {staged: shorten, used: 1, state: job.Done},
		"the staging folder is gone":    {staged: os.RemoveAll, used: 1, state: job.Done},
		"the new tape is bad":           {bad: func(tp *fake.Tape) error { return tp.FailWritesAt(100_000) }, used: 2, state: job.Done},
		"a power cut":                   {cut: 9, used: 1, state: job.Done},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.mark("T001", library.Lost)
				if tt.before != nil {
					tt.before(r)
				}
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.waitsFor(id, "")
				if tt.staged != nil {
					r.must(tt.staged(r.kind.Folder(id)))
				}
				first := r.blank()
				if tt.bad != nil {
					r.must(tt.bad(first))
				}
				if tt.cut > 0 {
					held, release := r.drive.HoldAfter(tt.cut)
					r.insert(first)
					<-held
					restart := r.crash()
					go release()
					restart()
				} else {
					r.insert(first)
				}
				j := r.serve(id, nil)
				if j.State != tt.state || r.used() != tt.used {
					t.Errorf("the job has used %d blank tapes, want %d, and is %s, want %s:\n%s", r.used(), tt.used, j.State, tt.state, r.says(id))
				}
				r.wantEmpty()
				if j.State == job.Done {
					return
				}
				r.wantSays(id, "T002 does not have everything that belongs on T001: 1 file is missing, namely “a/3”. So it does not count, and nothing has changed for T001. The job takes no other blank tape")
				if old, left := r.tapeOf("T001"), r.tapeOf("T002"); old.Condition != library.Lost || old.ReplacedBy != "" || old.Missing != 0 || left.Condition != library.Retired {
					t.Errorf("T001 is %+v, and T002 is %+v", old, left)
				}
				r.after = nil
				again, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				if j := r.serve(again, nil); j.State != job.Done {
					t.Fatal(r.says(again))
				}
				r.wantOn("T003")
				r.wantReplaced("T001", "T003")
			})
		})
	}
}

// What nobody could bring is not what the message names, also if the job had to do without it.
func TestNamesOnlyWhatNobodyExpects(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.deletes("a/2")
		r.mark("T001", library.Lost)
		r.mark("T101", library.Lost)
		r.neverWhole("a/3")
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		if j := r.serve(id, nil); j.State != job.Failed {
			t.Fatal(r.says(id))
		}
		r.wantSays(id, "“a/2” is nowhere any more.", "1 file is missing, namely “a/3”.")
	})
}

// The job that adds later what a tape lacks fails in the same way. The tape counts all the time.
func TestALaterFileIsNotWhole(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.deletes("a/2") // T101 has it, and is away
		r.mark("T001", library.Lost)
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		if j := r.serve(id, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		r.insert(r.tape("T101"))
		r.wait(time.Second)
		r.allow("T002")
		r.neverWhole("a/2", "T002")
		later := r.adds("Add what T002 lacks")
		if j := r.serve(later, nil); j.State != job.Failed || r.used() != 1 {
			t.Errorf("the job has used %d blank tapes: %s", r.used(), r.says(later))
		}
		r.wantSays(later, "T002 does not have everything that the job has found for it: 1 file is missing.")
		r.wantEmpty()
		if tp := r.tapeOf("T002"); tp.Condition != library.OK || !tp.Full || tp.Missing != 1 {
			t.Errorf("T002 is %+v", tp)
		}
		r.after = nil
		later, err = r.queue(Request{Tape: "T002", Adds: true, WaitForCopy: true})
		r.must(err)
		if j := r.serve(later, nil); j.State != job.Done || r.tapeOf("T002").Missing != 0 {
			t.Errorf("the next job has not brought the file: %s", r.says(later))
		}
	})
}

// The same for a move, with one drive and with two.
func TestBlankTapesOfAMove(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before func(*moving)
		bad    func(*fake.Tape) error
		cut    int
		used   int
		state  job.State
	}{
		"nothing happens": {used: 1, state: job.Done},
		"nobody can bring a file": {before: func(m *moving) {
			m.must(errors.Join(m.tape("T001").MakeUnreadable("a/2", 0), os.Remove(filepath.Join(m.nas, "a/2"))))
		}, used: 1, state: job.Done},
		"it is never whole":   {before: func(m *moving) { m.neverWhole("a/2") }, used: 1, state: job.Failed},
		"the new tape is bad": {bad: func(tp *fake.Tape) error { return tp.FailWritesAt(100_000) }, used: 2, state: job.Done},
		"a power cut":         {cut: 17, used: 1, state: job.Done},
	} {
		for _, two := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, two drives %v", name, two), func(t *testing.T) {
				withMoves(t, two, func(t *testing.T, m *moving) {
					m.three()
					m.free.Store(1e15)
					if tt.before != nil {
						tt.before(m)
					}
					id := m.start()
					if tt.bad != nil {
						m.serve(id, func(*job.Job) bool { return len(m.made) > 0 })
						m.must(tt.bad(m.made[0]))
					}
					if tt.cut > 0 {
						held, release := m.drive.HoldAfter(tt.cut)
						m.serve(id, until(held))
						restart := m.crash()
						go release()
						restart()
					}
					j := m.serve(id, nil)
					if j.State != tt.state || m.used() != tt.used {
						t.Errorf("the job has used %d blank tapes, want %d, and is %s, want %s:\n%s", m.used(), tt.used, j.State, tt.state, m.says(id))
					}
					m.wantEmpty()
				})
			})
		}
	}
}

// A move loses its staging folder while it waits for a tape. Nothing of the old tape is on the new one yet,
// so the job reads the old tape again and needs no other blank tape.
func TestAMoveLosesItsFolder(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(string) error{"a file is shorter": shorten, "everything is gone": os.RemoveAll} {
		for round, wait := range []string{"", "T004"} {
			t.Run(fmt.Sprintf("%s, in round %d", name, round), func(t *testing.T) {
				withMoves(t, false, func(t *testing.T, m *moving) {
					m.three()
					id := m.start()
					m.serve(id, func(j *job.Job) bool {
						blank := j.State == job.Waiting && j.Wait.Reason == job.ReasonBlankTape
						return wait == "" && blank || wait != "" && j.State == job.Waiting && j.Wait.Tape == wait
					})
					m.must(lose(m.mover.Folder(id)))
					m.done(id)
					m.wantMoved("T004", threeOld)
					if m.used() != 1 {
						t.Errorf("the job has used %d blank tapes:\n%s", m.used(), m.says(id))
					}
					m.wantOld()
					m.wantEmpty()
				})
			})
		}
	}
}
