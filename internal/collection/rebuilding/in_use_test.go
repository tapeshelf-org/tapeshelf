package rebuilding

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// A rebuild and a move say at each moment which of their tapes they use: the one that they read, the new
// one, or both if a second drive reads.
func TestTheTapesInUse(t *testing.T) {
	t.Parallel()
	t.Run("rebuild", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.damaged()
			id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
			r.must(err)
			seen := &jobtest.InUse{}
			for _, number := range []string{"T001", "T101"} {
				r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.Wait != nil && j.Wait.Tape == number })
				r.insert(r.tape(number))
			}
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
			r.insert(r.blank())
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.State == job.Done })
			if !seen.Has("read T001", "read T101", "format T002", "write T002", "verify T002", "finalize T002") {
				t.Errorf("the job has used %q", seen.Steps)
			}
		})
	})
	t.Run("rebuild, and the tapes are in the drive already", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.deletes("a/1", "b/one")
			r.mark("T001", library.Lost)
			r.insert(r.tape("T101"))
			id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
			r.must(err)
			seen := &jobtest.InUse{}
			r.until(id, func(j *job.Job) bool { return seen.Look(j) && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
			if !slices.Contains(seen.Steps, "read T101") {
				t.Errorf("the job has used %q", seen.Steps)
			}
		})
	})
	for two, want := range map[bool][]string{
		false: {"read T001", "format T004", "write T004", "read T002", "write T004", "read T003", "write T004", "verify T004", "finalize T004"},
		true:  {"format T001 T004", "write T001 T004", "write T002 T004", "write T003 T004", "verify T004", "finalize T004"},
	} {
		t.Run(fmt.Sprintf("move, two drives %v", two), func(t *testing.T) {
			withMoves(t, two, func(t *testing.T, m *moving) {
				m.three()
				if !two {
					m.insert(m.tape("T001")) // so the job begins to read at once
				}
				seen := &jobtest.InUse{}
				m.serve(m.start(), func(j *job.Job) bool { return !seen.Look(j) })
				if !seen.Has(want...) {
					t.Errorf("the job has used %q", seen.Steps)
				}
			})
		})
	}
}

// Nobody ever sees a step with the tapes of another one, and not all tapes of the job before its first
// step has begun to work either.
func TestTheTapesInUseAroundEveryCall(t *testing.T) {
	t.Parallel()
	t.Run("rebuild", func(t *testing.T) {
		with(t, func(t *testing.T, r *rig) {
			r.damaged()
			r.calls = &jobtest.InUse{}
			id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
			r.must(err)
			for _, number := range []string{"T001", "T101"} {
				r.until(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.Tape == number })
				r.insert(r.tape(number))
			}
			r.until(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
			r.insert(r.blank())
			r.until(id, func(j *job.Job) bool { return j.State == job.Done })
			if !r.calls.Has("read T001", "read T101", "format T002", "write T002", "verify T002", "finalize T002") {
				t.Errorf("the job has used %q", r.calls.Steps)
			}
		})
	})
	for two, want := range map[bool][]string{
		false: {"read T001", "format T004", "write T004", "read T002", "write T004", "read T003", "write T004", "verify T004", "finalize T004"},
		true:  {"format T001 T004", "write T001 T004", "write T002 T004", "write T003 T004", "verify T004", "finalize T004"},
	} {
		t.Run(fmt.Sprintf("move, two drives %v", two), func(t *testing.T) {
			withMoves(t, two, func(t *testing.T, m *moving) {
				m.three()
				m.calls = &jobtest.InUse{}
				m.done(m.start())
				if !m.calls.Has(want...) {
					t.Errorf("the job has used %q", m.calls.Steps)
				}
			})
		})
	}
}
