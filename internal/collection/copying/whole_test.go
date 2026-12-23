package copying

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// used is how many blank tapes the jobs have written to.
func (r *rig) used() (n int) {
	for _, tp := range r.copies {
		if tp.State().Content != tape.ContentBlank {
			n++
		}
	}
	return n
}

// notWhole lets the catalog lose a file of the copy as soon as that was read back, so many times. So the
// last look at the tape finds that something is missing.
func (r *rig) notWhole(copy, file string, times int) {
	r.after = func(step string) {
		if step != job.StepVerify || times == 0 {
			return
		}
		times--
		made, err := r.library.Tape(r.t.Context(), copy)
		if err != nil {
			r.t.Error(err)
			return
		}
		on, err := r.catalog.ToCheck(r.t.Context(), made.Row, catalog.Recorded{}, 100)
		for _, one := range on {
			if one.Path == file && one.Verified {
				err = errors.Join(err, r.catalog.Forget(r.t.Context(), []int64{one.ID}))
			}
		}
		if err != nil {
			r.t.Error(err)
		}
	}
}

// Every blank tape that a copy takes has a reason, with one drive and with two. Only a bad tape is
// replaced by another one: whatever else is missing goes on the tape that was begun.
func TestBlankTapesOfACopy(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		before func(*rig)
		spoils bool                   // the staging folder loses a file while the job waits for a blank tape
		bad    func(*fake.Tape) error // what is wrong with the first blank tape
		cut    int                    // the power fails after so many operations with that tape
		used   int                    // with one drive
		two    int                    // with two drives, or 0 for the same
		state  job.State
	}{
		"nothing happens":              {used: 1, state: job.Done},
		"a file cannot be read":        {before: func(r *rig) { r.must(r.originals[0].MakeUnreadable("a/2", 0)) }, two: 1, state: job.Failed},
		"it is never whole":            {before: func(r *rig) { r.notWhole("T101", "a/2", 99) }, used: 1, state: job.Failed},
		"it is not whole once":         {before: func(r *rig) { r.notWhole("T101", "a/2", 1) }, used: 1, state: job.Done},
		"the staging folder is spoilt": {spoils: true, used: 1, state: job.Done},
		"the new tape is bad":          {bad: func(tp *fake.Tape) error { return tp.FailWritesAt(100_000) }, used: 2, state: job.Done},
		"a power cut":                  {cut: 9, used: 1, state: job.Done},
	} {
		for _, two := range []bool{false, true} {
			if two && tt.spoils {
				continue // nothing is in the folder
			}
			t.Run(fmt.Sprintf("%s, two drives %v", name, two), func(t *testing.T) {
				run := withTwo
				if !two {
					run = func(t *testing.T, f func(*testing.T, *rig)) { t.Helper(); with(t, f) }
				}
				run(t, func(t *testing.T, r *rig) {
					tp, number := r.original()
					if tt.before != nil {
						tt.before(r)
					}
					id, err := r.queue(Request{Tape: number, Copy: 2})
					r.must(err)
					first := r.blank()
					if tt.bad != nil {
						r.must(tt.bad(first))
					}
					bring := func(held <-chan struct{}) *job.Job {
						if two {
							return r.both(id, tp, held)
						}
						return r.serve(id, tp, held)
					}
					if tt.spoils {
						r.insert(tp)
						r.waitsFor(id, "")
						r.must(os.Truncate(filepath.Join(r.kind.Folder(id), "2"), 10))
					}
					if !two && tt.state == job.Done {
						if !tt.spoils {
							r.insert(tp)
							r.waitsFor(id, "")
						}
						if tt.cut > 0 {
							held, release := r.drive.HoldAfter(tt.cut)
							r.insert(first)
							bring(held)
							restart := r.crash()
							go release()
							restart()
						} else {
							r.insert(first)
						}
					} else if tt.cut > 0 {
						held, release := r.drive.HoldAfter(tt.cut)
						bring(held)
						restart := r.crash()
						go release()
						restart()
					}
					j, want := bring(nil), tt.used
					if two && tt.two > 0 {
						want = tt.two
					}
					if j.State != tt.state || r.used() != want {
						t.Errorf("the job has used %d blank tapes, want %d, and is %s, want %s:\n%s", r.used(), want, j.State, tt.state, r.says(id))
					}
					r.wantEmpty()
					if name != "it is never whole" {
						return
					}
					r.wantSays(id, "T101 does not have everything that is on T001: 1 file is missing, namely “a/2”. The job has read T001 twice", "the next job goes on with T101 and needs no blank tape.")
					if again := strings.Count(r.says(id), "So T001 is read again, and only what is missing is written."); again != 1 {
						t.Errorf("the original was read %d times more, want once:\n%s", again, r.says(id))
					}
					r.after = nil
					id, err = r.queue(Request{Tape: number, Copy: 2})
					r.must(err)
					if j := bring(nil); j.State != job.Done || r.used() != 1 {
						t.Errorf("the next job has used %d blank tapes:\n%s", r.used(), r.says(id))
					}
					r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], "T101")
				})
			})
		}
	}
}
