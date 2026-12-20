package job_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// chooser is a kind that chooses the drive HU1 when a job is added, and again what choose says.
type chooser struct {
	*jobtest.Kind
	choose func() (*job.Choice, error)
}

func (c *chooser) Choose(context.Context, *gen.Queries, job.Record) (*job.Choice, error) {
	return c.choose()
}

func (c *chooser) Fits(role drives.Role) bool { return role.Allows(drives.Copies) }

func newChooser() *chooser {
	return &chooser{choose: func() (*job.Choice, error) { return nil, job.ErrNoDrive }, Kind: &jobtest.Kind{
		OnDescribe: func(json.RawMessage) (job.Description, error) {
			return job.Description{Title: "copies", Access: job.WriteNewTape, Drive: "HU1", Tapes: []string{"T050"}, Steps: []string{job.StepWrite}}, nil
		},
		OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			if run.Drive().Info().Serial == "HU2" {
				return job.End(), nil
			}
			return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: 5}), nil
		},
	}}
}

// The drive that a copy has chosen is replaced. That says nothing about the copy, so it goes on with
// the new drive, whether it has begun or not.
func TestAnotherDriveForACopy(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, old *fake.Drive) {
		r, registry, plugs := startWithRegistry(t, one(newChooser()), real{old})
		waits := r.queue("test")
		r.wantState(waits, job.Waiting)
		queued := r.queue("test")
		old.PowerOff()
		plugs.set(real{old}, real{newDrive(t, shelf, "HU2")})
		time.Sleep(20 * time.Second)
		if j := r.wantState(queued, job.Queued); !strings.Contains(j.Blocked, "HU1, which is not connected") {
			t.Errorf("while its drive is gone, it says %q", j.Blocked)
		}
		if err := r.takeOver(registry, "HU2"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		for _, id := range []int64{waits, queued} {
			if j := r.wantState(id, job.Done); j.Drive != "HU2" {
				t.Errorf("job %d ran on %s", id, j.Drive)
			}
		}
	})
}

// What the kind says decides where a job goes whose drive may only read from now on.
func TestChooseAgain(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		choice *job.Choice
		err    error
		want   string // the state, and the drive of the job
		says   string
	}{
		"another drive":     {&job.Choice{Drive: "HU2"}, nil, "done HU2", ""},
		"any drive":         {&job.Choice{}, nil, "done HU2", ""},
		"no drive":          {nil, job.ErrNoDrive, "queued HU1", "Only the drive HU1 can do this job"},
		"it began to write": {nil, nil, "waiting HU1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				kind := newChooser()
				kind.choose = func() (*job.Choice, error) { return tt.choice, tt.err }
				r, registry, _ := startWithRegistry(t, one(kind), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queue("test")
				r.wantState(id, job.Waiting)
				r.setRole(registry, "HU1", drives.RoleReadOnly)
				time.Sleep(time.Minute)
				jobtest.Settle()
				if j := r.get(id); string(j.State)+" "+j.Drive != tt.want || !strings.Contains(j.Blocked, tt.says) || (tt.says == "") != (j.Blocked == "") {
					t.Errorf("the job is %s in %s and says %q", j.State, j.Drive, j.Blocked)
				}
			})
		})
	}
}

// A job that has never started gets the title and the steps of its new plan, and one that has keeps its
// own.
func TestANewPlanBeforeTheStart(t *testing.T) {
	twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
		kind := newChooser()
		kind.choose = func() (*job.Choice, error) {
			return &job.Choice{Drive: "HU1", Title: "copies anew", Steps: []string{job.StepRead, job.StepWrite}}, nil
		}
		r, registry, _ := startWithRegistry(t, one(kind), real{first}, real{second})
		r.addAll(t, registry)
		waits, queued := r.queue("test"), r.queue("test")
		r.wantState(waits, job.Waiting)
		r.setRole(registry, "HU1", drives.RoleNewVolumes)
		for id, want := range map[int64]string{waits: "copies 1", queued: "copies anew 2"} {
			if j := r.get(id); fmt.Sprint(j.Title, " ", len(j.Steps)) != want {
				t.Errorf("job %d is %s with %d steps, want %s", id, j.Title, len(j.Steps), want)
			}
		}
	})
}
