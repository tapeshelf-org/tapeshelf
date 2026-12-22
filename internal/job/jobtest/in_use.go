package jobtest

import (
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

// Has reports whether the job has named these tapes in this order, in these steps and no other ones.
func (u *InUse) Has(steps ...string) bool { return slices.Equal(u.Steps, steps) }
