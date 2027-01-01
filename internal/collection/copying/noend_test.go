package copying

import (
	"fmt"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// cuts are the kinds of power cuts that matter for the end of the data. A drive that cannot say anything is
// tested from the first mount after the format on: before, nothing is on the tape, and the job has no record of it.
var cuts = []struct {
	name        string
	keeps       bool // the tape still has its end
	env         []string
	first, step int
}{
	{"the drive says it", false, nil, 2, 4},
	{"the drive cannot say it", false, []string{silent}, 4, 6},
	{"the drive cannot say that the end is there", true, []string{silent}, 5, 6},
}

// The power cut takes the end of the data from the copy, at every few operations. The job never writes to that
// tape again, and goes on with a blank one without a question and without the original.
func TestTheCopyLosesItsEnd(t *testing.T) {
	t.Parallel()
	const last = operations - 16 // those after the original was read
	for _, cut := range cuts {
		for n := cut.first; n <= last; n += cut.step {
			for _, after := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %d, after it: %v", cut.name, n, after), func(t *testing.T) {
					with(t, func(t *testing.T, r *rig) {
						tp, number := r.original()
						same := r.untouched(tp)
						id := r.staged(tp, number)
						lost := r.blank()
						release := func() {}
						var moment <-chan struct{}
						if after {
							moment, release = r.drive.HoldAfter(n)
						} else {
							moment = r.drive.Begins(n)
						}
						defer func() { release() }()
						r.insert(lost)
						if j := r.serve(id, tp, moment); j.State.Finished() {
							t.Log(r.drive.Operations())
							t.Fatalf("the job has only %d operations", len(r.drive.Operations()))
						}
						if !after {
							time.Sleep(time.Millisecond)
						}
						if !cut.keeps {
							r.fake.LoseEnd()
						}
						spared := false
						restart := r.crash(func() {
							if is := lost.State(); is.NoEnd || cut.keeps && is.Mounted {
								spared = true
								r.drive.Spare(t, lost)
							}
						})
						go release()
						restart()
						if !spared { // it was not mounted for writing
							if j := r.serve(id, tp, nil); j.State != job.Done {
								t.Error(r.says(id))
							}
							return
						}
						r.goesOn(id, tp, number, cut.keeps)
						same()
					}, cut.env...)
				})
			}
		}
	}
}

// goesOn follows a job that has lost T101 to the end, with another tape.
func (r *rig) goesOn(id int64, tp *fake.Tape, number string, unsure bool) {
	r.t.Helper()
	j := r.until(id, func(j *job.Job) bool {
		return j.State.Finished() || j.State == job.Stopped || j.State == job.Waiting && j.Wait.Reason != job.ReasonDrive
	})
	if j.State != job.Waiting || j.Wait.Reason != job.ReasonBlankTape {
		r.t.Fatalf("the job does not ask for a blank tape: %s %+v\n%s", j.State, j.Wait, r.says(id))
	}
	good := r.blank()
	r.insert(good)
	j = r.until(id, func(j *job.Job) bool {
		return j.State.Finished() || j.State == job.Stopped || j.State == job.Waiting && j.Wait.Reason != job.ReasonBlankTape
	})
	if j.State != job.Done {
		r.t.Fatalf("the job does not go on: %s\n%s", j.State, r.says(id))
	}
	lost, err := r.library.Tape(r.t.Context(), "T101")
	if err != nil { // the power was gone right after the format
		r.wantSays(id, "has no end of data after a power cut, so it cannot be used. Nothing was on it.")
		r.wantCopyOf(tp, number, good, j.Tapes[1])
		return
	}
	why := "T101 has no end of data after a power cut, so the job goes on with another tape."
	if unsure {
		why = "The power was gone while T101 was mounted for writing, and the drive cannot tell whether the tape still has its end of data, so the job goes on with another tape."
	}
	r.wantSays(id, why, j.Tapes[1]+" is copy 2 of Games Vol. 1 now")
	if lost.NoEndAt == nil || lost.InUse() {
		r.t.Errorf("T101 is %+v", lost)
	}
	r.wantCopyOf(tp, number, good, j.Tapes[1])
	r.wantEmpty()
}

// The power goes in the last unmount, when the copy counts already.
func TestACompleteCopyLosesItsEnd(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		lost := r.blank()
		r.fake.LoseEnd()
		r.insert(lost)
		r.until(id, func(*job.Job) bool {
			is, err := r.library.Tape(t.Context(), "T101")
			return err == nil && is.Full && lost.State().Mounted
		})
		// The watcher of the drives can be faster than the job, and then nobody else makes this copy.
		r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.NoEnd("T101") }))
		r.wantRefused(Request{Tape: number, Copy: 2}, fault.Conflict, "makes copy 2 of Games Vol. 1 already.")
		r.crash(func() { r.drive.Spare(t, lost) })()
		if !lost.State().NoEnd {
			t.Fatal("the tape has its end")
		}
		r.goesOn(id, tp, number, false)
		if is := r.tapeOf("T101"); is.Condition != library.Replaced || !is.WasDamaged {
			t.Errorf("T101 is %+v", is)
		}
	})
}

// With two drives, nothing is in the staging folder. So the job reads the original again, and the copy that has
// lost its end is not written to any more.
func TestTheCopyLosesItsEndWithTwoDrives(t *testing.T) {
	t.Parallel()
	for _, n := range []int{5, 11, 24} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				same := r.untouched(tp)
				lost := r.blank()
				r.insert(lost)
				r.insert2(tp)
				r.wait(time.Second)
				held, release := r.drive.HoldAfter(n)
				defer release()
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				if j := r.both(id, tp, held); j.State.Finished() {
					t.Fatalf("the job has only %d operations", len(r.drive.Operations()))
				}
				r.fake.LoseEnd()
				restart := r.crash(func() { r.drive.Spare(t, lost) })
				go release()
				restart()
				if !lost.State().NoEnd {
					t.Fatalf("the tape was not mounted for writing: %v", r.drive.Operations())
				}
				j := r.both(id, tp, nil)
				if j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantSays(id, "T101 has no end of data after a power cut, so the job goes on with another tape.")
				if is := r.tapeOf("T101"); is.NoEndAt == nil || is.InUse() {
					t.Errorf("T101 is %+v", is)
				}
				r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], j.Tapes[1])
				r.wantStraight(id)
				same()
			})
		})
	}
}
