package app

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

func TestWhatAJobHasProved(t *testing.T) {
	step := func(state job.StepState, warning bool) job.Step {
		return job.Step{Name: job.StepVerify, State: state, Warning: warning}
	}
	done := []job.Step{step(job.StepDone, false)}
	for name, tt := range map[string]struct {
		kind  string
		steps []job.Step
		want  Proof
	}{
		"a write":                    {"write", done, ReadBack},
		"a snapshot":                 {"snapshot", done, ReadBack},
		"its second copy":            {"snapshot_copy", done, ReadBack},
		"a copy":                     {"copy", done, ReadBack},
		"a rebuild":                  {"rebuild", done, ReadBack},
		"a move":                     {"migrate", done, ReadBack},
		"the test of a drive":        {"drive_test", done, ReadBack},
		"a restore":                  {"restore", done, ComparedOnTheWay},
		"a check":                    {"check", done, NoProof},
		"the check of a drive":       {"drive_check", done, NoProof},
		"a kind that is new":         {"new", done, NoProof},
		"a write with a warning":     {"write", []job.Step{step(job.StepDone, true)}, NoProof},
		"the second tape is wrong":   {"write", []job.Step{step(job.StepDone, false), step(job.StepDone, true)}, NoProof},
		"a restore with a warning":   {"restore", []job.Step{step(job.StepDone, true)}, NoProof},
		"it did not come that far":   {"write", []job.Step{step(job.StepPending, false)}, NoProof},
		"another step has a warning": {"write", []job.Step{{Name: job.StepSummary, State: job.StepDone, Warning: true}, step(job.StepDone, false)}, ReadBack},
	} {
		if got := ProofOf(job.Job{Kind: tt.kind, Steps: tt.steps}); got != tt.want {
			t.Errorf("%s: %d, want %d", name, got, tt.want)
		}
	}
}
