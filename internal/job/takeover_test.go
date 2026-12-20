package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// takeOver gives the jobs to a drive as the application does, without the tapes.
func (r *rig) takeOver(registry *drives.Registry, serial string) error {
	_, err := registry.Choose(serial, func(c drives.Change, store func(context.Context, *gen.Queries) error) error {
		return r.TakeOver(r.t.Context(), c, func(ctx context.Context, q *gen.Queries) (func(), error) { return nil, store(ctx, q) })
	})
	return err
}

// scripted is a kind whose first parameter says what happens on the drive HU1. On every other
// drive, its step is over at once. ran has what each job found there, by its parameter.
type scripted struct {
	*jobtest.Kind
	mu  sync.Mutex
	ran map[string]string
}

func newScripted() *scripted {
	s := &scripted{ran: map[string]string{}}
	called := func(run *job.Run, how string) (does string) {
		if err := run.Params(&does); err != nil {
			panic(err)
		}
		if run.Drive().Info().Serial != "HU1" {
			s.mu.Lock()
			defer s.mu.Unlock()
			if w := run.Wait; w != nil {
				how += " after " + string(w.Reason) + " " + w.Answer
			}
			s.ran[does] += strings.TrimSpace(how) + ";"
			return ""
		}
		return does
	}
	s.Kind = &jobtest.Kind{
		OnDescribe: func(params json.RawMessage) (d job.Description, err error) {
			err = json.Unmarshal(params, &d.Title)
			d.Access, d.Steps = job.AppendToTape, []string{job.StepWrite}
			if d.Title == "only HU1" {
				d.Drive = "HU1"
			}
			return d, err
		},
		OnResume: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			called(run, "resumed")
			return job.Continue(), nil
		},
		OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			switch called(run, "stepped") {
			case "asks":
				run.Detail("May I?")
				return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape, Generation: 5}).Opening(problem.New{Kind: problem.Erase}), nil
			case "tape":
				return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}), nil
			case "blank":
				return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: 5}), nil
			case "source":
				return job.TryAgain(job.Retry{Every: 15 * time.Minute, For: 6 * time.Hour}).Opening(problem.New{Kind: problem.Source}), nil
			case "gone":
				return job.Outcome{}, tape.ErrDriveGone
			case "full":
				return job.Stop("The tape is full.", 0).Opening(problem.New{Kind: problem.WriteError}), nil
			case "works":
				if err := run.Drive().Load(ctx); err != nil {
					return job.Outcome{}, err
				}
				for !run.PauseRequested() {
					if _, err := run.Drive().Status(ctx); err != nil {
						return job.Outcome{}, err
					}
					if err := sleep(ctx, time.Second); err != nil {
						return job.Outcome{}, err
					}
				}
				return job.Pause(), nil
			}
			return job.End(), nil
		},
	}
	return s
}

func (s *scripted) wantRan(t *testing.T, does, want string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if got := s.ran[does]; got != want {
		t.Errorf("the job %q found on the new drive %q, want %q", does, got, want)
	}
}

// TestAnotherDriveTakesOver has every state that a job can be in when its drive breaks.
// The job that holds the drive is another one in each case.
func TestAnotherDriveTakesOver(t *testing.T) {
	t.Parallel()
	for holder, found := range map[string]string{
		"asks":   "stepped after drive;",
		"tape":   "stepped after drive;",
		"source": "stepped after source;",
		"paused": "stepped;",
		"works":  "resumed after drive;stepped;", // in the middle of the work
	} {
		t.Run(holder, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T, shelf *fake.Shelf, old *fake.Drive) {
				s := newScripted()
				r, registry, plugs := startWithRegistry(t, map[string]job.Kind{"test": s}, real{old})
				add := func(does string) int64 {
					t.Helper()
					j, err := r.Queue(t.Context(), job.Spec{Kind: "test", Params: json.RawMessage(fmt.Sprintf("%q", does))})
					if err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					jobtest.Settle()
					return j.ID
				}
				full, gone, skipped := add("full"), add("gone"), add("blank")
				r.wantState(full, job.Stopped)
				if j := r.wantState(gone, job.Stopped); r.problem(*j.Problem).Kind != problem.DriveGone {
					t.Fatalf("the job has the problem %+v", r.problem(*j.Problem))
				}
				lost := *r.get(gone).Problem
				r.must(r.Skip, skipped)
				does := strings.Replace(holder, "paused", "works", 1)
				insertBlank(t, shelf, old, "blank")
				holds := add(does)
				only, queued := add("only HU1"), add("queued")
				if holder == "paused" {
					r.must(r.Pause, holds)
					time.Sleep(time.Minute)
					r.wantState(holds, job.Paused)
				}

				next := newDrive(t, shelf, "HU2")
				plugs.set(real{old}, real{next})
				time.Sleep(10 * time.Second)
				if holder == "works" {
					err := r.takeOver(registry, "HU2")
					if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.DriveBusy || f.Details["job"] != holds {
						t.Errorf("while a job works: %v", err)
					}
					if d, _ := registry.Get("HU2"); d.Chosen() {
						t.Error("the refused drive gets jobs")
					}
				}
				problemOf := r.get(holds).Problem
				old.PowerOff()
				time.Sleep(20 * time.Second)
				if err := r.takeOver(registry, "HU2"); err != nil {
					t.Fatal(err)
				}
				if holder == "asks" && r.problem(*problemOf).ResolvedAt == nil {
					t.Error("somebody can still answer the question about the tape in the old drive")
				}
				if j := r.get(skipped); j.Wait.Reason != job.ReasonBlankTape || j.Wait.Generation != 5 || j.Steps[0].Detail != "Insert a blank LTO-5 tape." || j.HoldsDrive {
					t.Errorf("the skipped job waits for %+v: %s", j.Wait, j.Steps[0].Detail)
				}
				if holder == "paused" {
					if j := r.wantState(holds, job.Paused); j.Drive != "HU2" || !j.HoldsDrive {
						t.Errorf("the paused job: %+v", j)
					}
					r.must(r.Resume, holds)
				}
				time.Sleep(20 * time.Minute)
				if j := r.wantState(holds, job.Done); j.Drive != "HU2" {
					t.Errorf("it ran on %s", j.Drive)
				}
				s.wantRan(t, does, found)
				if problemOf != nil && r.problem(*problemOf).ResolvedAt == nil {
					t.Error("its problem is open for ever")
				}
				r.wantState(gone, job.Done)
				s.wantRan(t, "gone", "resumed after decision continue;stepped;")
				if p := r.problem(lost); p.ResolvedAt == nil {
					t.Error("the problem of the old drive is open for ever")
				}
				r.wantState(only, job.Cancelled)
				r.wantState(queued, job.Done)
				r.wantState(skipped, job.Waiting)

				// The old drive comes back and gets nothing, whoever waits.
				old.PowerOn()
				j := r.wantState(full, job.Stopped)
				if _, err := r.Answer(t.Context(), *j.Problem, problem.UseBlankTape, yes); err != nil {
					t.Fatal(err)
				}
				last := add("last")
				for _, id := range []int64{full, last} {
					if j := r.wantState(id, job.Done); j.Drive != "HU2" {
						t.Errorf("job %d ran on %s", id, j.Drive)
					}
				}
				s.wantRan(t, "full", "stepped after decision use_blank_tape;")
			})
		})
	}
}
