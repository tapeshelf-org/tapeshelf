package fixture

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

// The first job asks about the tape in the drive. The pages find the same question in every place.
func TestUsedTape(t *testing.T) {
	t.Parallel()
	a := Open(UsedTape)
	r, err := a.TapeRequest(t.Context(), 1)
	if err != nil || r.Job.State != job.Waiting || r.Erase == nil || r.Drive == nil || r.Drive.Loaded == nil {
		t.Fatalf("%+v, %v", r, err)
	}
	if l := r.Drive.Loaded; l.Stay != r.Erase.Stay || l.Cartridge.Cartridge != r.Erase.Cartridge || l.Tape != "" {
		t.Errorf("the tape in the drive is %+v, and the question is about %+v", l, r.Erase)
	}
	if r.Want.Number != "T001" || r.Example {
		t.Errorf("the job wants %+v", r.Want)
	}
	p, err := a.Problems(t.Context())
	if err != nil || len(p.All) != 1 || p.All[0].Kind != app.ProblemErase || p.All[0].ID != r.Job.Wait.Problem {
		t.Errorf("the problems are %+v, %v", p, err)
	}
	o, err := a.Overview(t.Context())
	if err != nil || len(o.TapeChanges) != 11 || !o.TapeChanges[0].Asks || o.TapeChanges[1].Asks || o.FirstDay == nil || o.FirstDay.Plan.Begun != 0 || o.FirstDay.LabelsPrinted {
		t.Errorf("Overview has %+v, %v", o, err)
	}
	if tapes, err := a.Tapes(t.Context()); err != nil || len(tapes) != 0 {
		t.Errorf("the library has the tapes %+v, %v", tapes, err)
	}
	if after, err := a.TapeRequest(t.Context(), 2); err != nil || after.Erase != nil || after.Notified == nil {
		t.Errorf("the next job has %+v, %v", after, err)
	}
}
