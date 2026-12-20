package jobs

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// The history says how far a cancelled job came, and not what the job has asked for or done at
// that moment.
func TestHowFarACancelledJobCame(t *testing.T) {
	step := func(name string, state job.StepState, detail string) job.Step {
		return job.Step{Name: name, State: state, Detail: detail}
	}
	write := func(s ...job.Step) []job.Step {
		return append([]job.Step{step(job.StepPlan, job.StepDone, "12 items, 96 GB")}, s...)
	}
	moved := &job.Progress{Done: job.Amount{Bytes: 60e9}, Total: job.Amount{Bytes: 96e9}}
	const kept = "What was written stays on T010."
	for name, tt := range map[string]struct {
		job  job.Job
		want string
	}{
		"it waited for a tape": {job.Job{Kind: "write", Steps: write(step(job.StepFormat, job.StepCancelled, ""), step(job.StepWrite, job.StepPending, ""))},
			"It came to the step “Format the tape”."},
		"it wrote": {job.Job{Kind: "write", Tapes: []string{"T010"}, Progress: moved, Steps: write(step(job.StepWrite, job.StepCancelled, kept), step(job.StepVerify, job.StepPending, ""))},
			"It came to the step “Write to T010”, 60 of 96 GB. " + kept},
		"it waited for the second tape": {job.Job{Kind: "write", TapeIndex: 2, TapeCount: 3, Progress: moved, Steps: write(step(job.StepFinalize, job.StepDone, "Archived 12 files, 96 GB, on T010."),
			step(job.StepPlan, job.StepDone, "3 items, 9 GB"), step(job.StepFormat, job.StepCancelled, ""))},
			"It came to the step “Format the tape”, for tape 2 of 3. The tape before: Archived 12 files, 96 GB, on T010."},
		"it was paused between two steps": {job.Job{Kind: "check", Progress: moved, Steps: []job.Step{step(job.StepRead, job.StepDone, ""), step(job.StepVerify, job.StepPending, "")}},
			"It came to the step “Read back and compare sha256”."},
		"a restore": {job.Job{Kind: "restore", Progress: moved, Steps: []job.Step{step(job.StepPlan, job.StepDone, "9 files found"), step(job.StepRead, job.StepCancelled, "")}},
			"It came to the step “Read from the tape”, 60 of 96 GB."},
		"the server has stopped meanwhile": {job.Job{Kind: "clean", Steps: []job.Step{step(job.StepClean, job.StepCancelled, "")}},
			"It came to the step “Clean the drive”."},
		"it never began": {job.Job{Kind: "write", Steps: []job.Step{step(job.StepPlan, job.StepPending, "")}}, "It had not begun."},
	} {
		tt.job.State, tt.job.FinishedAt = job.Cancelled, new(golden.Now)
		if name != "it never began" {
			tt.job.StartedAt = new(golden.Now.Add(-time.Hour))
		}
		if got := newDoneRow(tt.job, nil, golden.Now); got.What != tt.want || got.Result != "cancelled" {
			t.Errorf("%s: the history says %q, %q, want %q", name, got.What, got.Result, tt.want)
		}
	}
}
