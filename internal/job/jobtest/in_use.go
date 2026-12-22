package jobtest

import (
	"context"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// InUse collects which tapes a job names while it runs, for a test that looks at the job again and again.
type InUse struct {
	// Steps has such as "write T101", without the same one twice in a row.
	Steps []string
}

// Look remembers what the job says now. It always returns true.
func (u *InUse) Look(j *job.Job) bool {
	if j.State != job.Running {
		return true
	}
	for _, s := range j.Steps {
		if s.State != job.StepRunning {
			continue
		}
		now := s.Name + " " + strings.Join(j.TapesInUse(), " ")
		if len(u.Steps) == 0 || u.Steps[len(u.Steps)-1] != now {
			u.Steps = append(u.Steps, now)
		}
	}
	return true
}

// Step wraps the Step of a kind, and looks at the job right before and right after every call. Before the
// first one, the kind has said nothing yet, and after each one the engine has not stored what comes next.
// Whoever looks at any other time can only hit these moments by chance.
func (u *InUse) Step(ctx context.Context, run *job.Run, get func(id int64) *job.Job, step func(context.Context, *job.Run) (job.Outcome, error)) (job.Outcome, error) {
	u.Look(get(run.ID))
	out, err := step(ctx, run)
	u.Look(get(run.ID))
	return out, err
}

// Has reports whether the job has named these tapes in this order, in these steps and no other ones.
func (u *InUse) Has(steps ...string) bool { return slices.Equal(u.Steps, steps) }
