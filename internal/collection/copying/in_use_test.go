package copying

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
)

// A copy says at each moment which of its two tapes it uses. With one drive that is one tape, and with
// two drives it is both as long as the original is read.
func TestTheTapesInUse(t *testing.T) {
	t.Parallel()
	t.Run("one drive", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			tp, number := r.original()
			id, err := r.queue(Request{Tape: number, Copy: 2})
			r.must(err)
			r.waitsFor(id, number)
			seen := &jobtest.InUse{}
			r.insert(tp)
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
			r.insert(r.blank())
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.State == job.Done })
			if !seen.Has("read T001", "format T101", "write T101", "verify T101", "finalize T101") {
				t.Errorf("the job has used %q", seen.Steps)
			}
		})
	})
	t.Run("two drives", func(t *testing.T) {
		withTwo(t, func(t *testing.T, r *rig) {
			tp, number := r.original()
			r.insert(r.blank())
			r.insert2(tp)
			id, err := r.queue(Request{Tape: number, Copy: 2})
			r.must(err)
			seen := &jobtest.InUse{}
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.State == job.Done })
			if !seen.Has("format T001 T101", "write T001 T101", "verify T101", "finalize T101") {
				t.Errorf("the job has used %q", seen.Steps)
			}
		})
	})
}

// Nobody ever sees a step with the tapes of another one, and not all tapes of the job before its first
// step has begun to work either.
func TestTheTapesInUseAroundEveryCall(t *testing.T) {
	t.Parallel()
	t.Run("one drive", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			tp, number := r.original()
			r.calls = &jobtest.InUse{}
			// Planned for later, because a job in the queue can start before anybody looks at it.
			spec := Request{Tape: number, Copy: 2}.Spec()
			spec.ScheduledAt = new(time.Now().Add(time.Hour))
			j, err := r.engine.Queue(t.Context(), spec)
			r.must(err)
			if j.State != job.Scheduled || len(j.TapesInUse()) != 2 {
				t.Errorf("before it starts, the job is %s and names %q", j.State, j.TapesInUse())
			}
			id := j.ID
			_, err = r.engine.RunNow(t.Context(), id)
			r.must(err)
			r.waitsFor(id, number)
			r.insert(tp)
			r.waitsFor(id, "")
			r.insert(r.blank())
			r.until(id, func(j *job.Job) bool { return j.State == job.Done })
			if !r.calls.Has("read T001", "format T101", "write T101", "verify T101", "finalize T101") {
				t.Errorf("the job has used %q", r.calls.Steps)
			}
		})
	})
	t.Run("two drives", func(t *testing.T) {
		withTwo(t, func(t *testing.T, r *rig) {
			tp, number := r.original()
			r.insert(r.blank())
			r.insert2(tp)
			r.calls = &jobtest.InUse{}
			id, err := r.queue(Request{Tape: number, Copy: 2})
			r.must(err)
			r.until(id, func(j *job.Job) bool { return j.State == job.Done })
			if !r.calls.Has("format T001 T101", "write T001 T101", "verify T101", "finalize T101") {
				t.Errorf("the job has used %q", r.calls.Steps)
			}
		})
	})
}
