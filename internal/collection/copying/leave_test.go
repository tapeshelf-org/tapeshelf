package copying

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (r *rig) damage(number string) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.Damage(number) }))
}

// The job has begun to write T101, and that tape does not come back, or is of no use to the drive
// that has the jobs now. The files are in the staging folder, so nobody needs the original.
func TestLeavesItsTape(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		drive tape.Generation // the new one, or 0
		then  func(*rig)
		says  string
		was   library.Condition
	}{
		"marked as damaged":            {0, func(r *rig) { r.damage("T101") }, "T101 is marked as damaged, so the job goes on with another tape.", library.Replaced},
		"a drive that only reads it":   {7, func(*rig) {}, "T101 is an LTO-5 tape, which the LTO-7 drive cannot write, so the job goes on with another tape.", library.Retired},
		"a drive that cannot read it":  {8, func(*rig) {}, "T101 is an LTO-5 tape, which the LTO-8 drive cannot write, so the job goes on with another tape.", library.Retired},
		"and the original is gone too": {8, func(r *rig) { r.damage("T001") }, "T101 is an LTO-5 tape, which the LTO-8 drive", library.Retired},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				id := r.staged(tp, number)
				held, release := r.drive.HoldAfter(19)
				r.insert(r.blank())
				<-held
				restart := r.crash(func() {
					r.fake.AwaitStart()
					r.must(r.fake.Eject())
					r.must(r.fake.TakeOut())
					r.inside = nil
					if tt.drive != 0 {
						r.another(tt.drive)
					}
				})
				go release()
				restart()
				if tt.drive == 0 { // it waits for the tape, or asks about the power cut first
					if r.get(id).State == job.Stopped {
						_, err := r.engine.Resume(t.Context(), id)
						r.must(err)
					}
					r.waitsFor(id, "T101")
				}
				tt.then(r)
				r.waitsFor(id, "") // for the next blank one, and without a question
				r.wantSays(id, tt.says)
				tape := r.blank()
				r.insert(tape)
				j := r.until(id, func(j *job.Job) bool { return j.State.Finished() })
				if j.State != job.Done || fmt.Sprint(j.Tapes) != "[T001 T002]" {
					t.Fatal(j.Tapes, r.says(id))
				}
				r.wantCopyOf(tp, number, tape, "T002")
				r.wantEmpty()
				if left := r.tapeOf("T101"); left.Condition != tt.was {
					t.Errorf("T101 is %s, want %s", left.Condition, tt.was)
				}
				r.wantNotQueued("")
			})
		})
	}
}

// Nothing has been read yet, or not everything, and the original is of no use any more.
func TestLosesTheOriginal(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		then func(*rig)
		says string
	}{
		"marked as damaged": {func(r *rig) { r.damage("T001") }, "T001 is marked as damaged, so it cannot be copied."},
		"without an end of data": {func(r *rig) {
			r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.NoEnd("T001") }))
			r.wantRefused(Request{Tape: "T001", Copy: 3}, fault.Conflict, "T001 has no end of data, so it does not count and cannot be copied. Rebuild it instead.")
		}, "T001 has no end of data, so it cannot be copied."},
		"without an end of data, which the job finds": {func(r *rig) {
			jobtest.LoseEnd(r.t, r.shelf, r.originals[0])
			r.insert(r.originals[0])
		}, "T001 has no end of data, so it does not count"},
		"a drive that cannot read it": {func(r *rig) { r.another(8) }, "T001 is an LTO-5 tape, which the LTO-8 drive cannot read, so it cannot be copied."},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				_, number := r.original()
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.waitsFor(id, number)
				tt.then(r)
				if j := r.until(id, func(j *job.Job) bool { return j.State.Finished() }); j.State != job.Failed {
					t.Error("the job has not failed")
				}
				r.wantSays(id, tt.says)
				r.wantEmpty()
			})
		})
	}
}

// The tapes that the new drive writes are too small for what the old one has written.
func TestNewDriveWithSmallTapes(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		r.kind.Capacity = 100_000
		blank := r.blank()
		r.insert(blank)
		if j := r.until(id, func(j *job.Job) bool { return j.State.Finished() }); j.State != job.Failed || blank.State().Content != tape.ContentBlank {
			t.Errorf("the job is %s, and the tape %s", j.State, blank.State().Content)
		}
		r.wantSays(id, "a tape that this drive writes has room for 100 KB.")
		r.wantEmpty()
	})
}

// A job was cancelled in the middle, and then another drive came. The next job does not ask for
// the tape that this drive cannot write.
func TestPlansForTheNewDrive(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		held, release := r.drive.HoldAfter(19)
		r.insert(r.blank())
		<-held
		go func() { time.Sleep(time.Second); release() }()
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		r.until(id, func(j *job.Job) bool { return j.State == job.Cancelled })
		r.must(r.fake.Eject())
		r.must(r.fake.TakeOut())
		r.another(7)
		p, err := r.kind.Plan(t.Context(), Request{Tape: number})
		if err != nil || p.GoesOn || p.Leaves != "T101" || p.To != "T002" || p.Copy != 2 {
			t.Fatalf("the next job would do %+v, %v", p, err)
		}
		id, err = r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if left := r.tapeOf("T101"); left.Condition != library.Retired {
			t.Errorf("T101 is %s", left.Condition)
		}
		if j := r.serve(id, tp, nil); j.State != job.Done || fmt.Sprint(j.Tapes) != "[T001 T002]" {
			t.Fatal(j.Tapes, r.says(id))
		}
		r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], "T002")
	})
}

// The copy is complete, except that its description was not read back.
func TestNewDriveBeforeTheLastLook(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id := r.staged(tp, number)
		r.insert(r.blank())
		closed := func() bool {
			var c checkpoint
			row, err := r.store.Read().GetJob(t.Context(), id)
			r.must(err)
			r.must(json.Unmarshal([]byte(*row.Checkpoint), &c))
			return c.Closed
		}
		for n := 0; !closed(); n++ {
			if n > 30_000 || r.get(id).State.Finished() {
				t.Fatalf("too late: %s", r.says(id))
			}
			time.Sleep(time.Millisecond)
		}
		restart := r.crash(func() { r.another(8) })
		restart()
		if j := r.until(id, func(j *job.Job) bool { return j.State.Finished() }); j.State != job.Done {
			t.Error("the job is not done")
		}
		r.wantSays(id, "T101 is an LTO-5 tape, which the LTO-8 drive cannot read, so its description was not read back.", "T101 is copy 2")
		if strings.Contains(r.says(id), "another tape") {
			t.Error(r.says(id))
		}
	})
}
