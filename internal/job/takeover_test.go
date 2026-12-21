package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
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

// setRole changes a role as the application does, without the tapes.
func (r *rig) setRole(registry *drives.Registry, serial string, role drives.Role) {
	r.t.Helper()
	d, _ := registry.Get(serial)
	_, err := registry.SetRole(serial, d.Version, role, func(store drives.Store) error {
		return r.ChangeRoles(r.t.Context(), func(ctx context.Context, q *gen.Queries) (func(), error) { return nil, store(ctx, q) })
	})
	if err != nil {
		r.t.Fatal(err)
	}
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
				if j := r.get(skipped); j.Wait.Reason != job.ReasonBlankTape || j.Wait.Generation != 5 || j.Steps[0].Detail != "Insert a blank LTO-5 tape." || j.HoldsDrive || j.Drive != "HU2" {
					t.Errorf("the skipped job waits on %s for %+v: %s", j.Drive, j.Wait, j.Steps[0].Detail)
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

// Each job does something else in the drive HU1, and then that drive may only read.
func TestJobsAfterAChangeOfRoles(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		waits job.Wait
		begun bool // whether the job has its list
		skip  bool
		want  string // the state, and the drive that it has
	}{
		{name: "a blank tape", waits: job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, want: "waiting HU2"},
		{name: "a question about the tape inside", waits: job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape, Generation: 5}, want: "waiting HU2"},
		{name: "it was skipped", waits: job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, skip: true, want: "waiting HU2"},
		{name: "it has begun", waits: job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, begun: true, want: "waiting HU1"},
		{name: "it has begun and was skipped", waits: job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, begun: true, skip: true, want: "waiting "},
		{name: "something else", waits: job.Wait{Reason: job.ReasonDecision}, want: "waiting HU1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				r, registry, _ := startWithRegistry(t, one(&jobtest.Kind{
					OnDescribe: func(json.RawMessage) (job.Description, error) {
						return job.Description{Title: "writes", Access: job.WriteNewTape, Tapes: []string{"T050"}, Steps: []string{job.StepWrite}}, nil
					},
					OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
						if tt.begun {
							if err := run.SetTapeCount(2, 2); err != nil {
								return job.Outcome{}, err
							}
						}
						return job.WaitFor(tt.waits), nil
					},
				}), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queue("test")
				if j := r.wantState(id, job.Waiting); j.Drive != "HU1" {
					t.Fatalf("it begins in %s", j.Drive)
				}
				if tt.skip {
					r.must(r.Skip, id)
				}
				r.setRole(registry, "HU1", drives.RoleReadOnly)
				time.Sleep(time.Minute)
				jobtest.Settle()
				j := r.get(id)
				got := string(j.State) + " "
				if j.HoldsDrive {
					got += j.Drive
				}
				if got != tt.want {
					t.Errorf("the job: %q, want %q", got, tt.want)
				}
			})
		})
	}
}

// A job that was skipped plans again if it would choose another tape now, and else it is left alone.
func TestLookAgain(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		chosen := job.Description{Title: "writes", Access: job.AppendToTape, Tapes: []string{"T001"}, Steps: []string{job.StepWrite}}
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			OnDescribe: func(json.RawMessage) (job.Description, error) { return chosen, nil },
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: chosen.Tapes[0]}), nil
			},
		}), drive)
		skipped := r.queue("test")
		r.wantState(skipped, job.Waiting)
		r.must(r.Skip, skipped)
		holds := r.queue("test")
		r.wantState(holds, job.Waiting)
		for _, want := range []job.State{job.Waiting, job.Queued} {
			if err := r.LookAgain(t.Context(), skipped); err != nil {
				t.Fatal(err)
			}
			if j := r.wantState(skipped, want); j.HoldsDrive {
				t.Error("it has the drive of the other job")
			}
			chosen.Access, chosen.Tapes = job.WriteNewTape, []string{"T002"}
		}
		if err := r.LookAgain(t.Context(), holds); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		if j := r.wantState(holds, job.Waiting); !j.HoldsDrive || j.Wait.Tape != "T002" {
			t.Errorf("the job with the drive waits for %+v", j.Wait)
		}
	})
}

// The role counts again for a job that stays in its drive, until it has begun.
func TestTheRoleOfAJobThatStays(t *testing.T) {
	t.Parallel()
	for tapeIndex, want := range map[int]drives.Role{1: drives.RoleFinishVolumes, 2: drives.RoleAll} {
		t.Run(string(want), func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				var found atomic.Value
				r, registry, _ := startWithRegistry(t, one(&jobtest.Kind{
					OnDescribe: func(json.RawMessage) (job.Description, error) {
						return job.Description{Title: "writes", Access: job.AppendToTape, Tapes: []string{"T001"}, Steps: []string{job.StepWrite}}, nil
					},
					OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
						found.Store(run.Role())
						return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}), run.SetTapeCount(tapeIndex, 2)
					},
				}), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queue("test")
				r.wantState(id, job.Waiting)
				r.must(r.Pause, id)
				r.setRole(registry, "HU1", drives.RoleFinishVolumes)
				r.must(r.Resume, id)
				time.Sleep(time.Minute)
				if j := r.wantState(id, job.Waiting); j.Drive != "HU1" || !j.HoldsDrive || found.Load() != want {
					t.Errorf("it waits in %s and has found the role %v", j.Drive, found.Load())
				}
			})
		})
	}
}

// A job that gives its drive back goes to its old place in the queue, so it is the first one for the
// other drive, before the jobs that were added after it. Either the roles change while it waits for a
// blank tape, or its next part needs the other drive.
func TestAJobKeepsItsPlaceInTheQueue(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"the roles change", "the next part needs the other drive"} {
		t.Run(how, func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				// "waits" waits for a blank tape. "next" adds to an open volume for half an hour, and
				// then waits for a blank tape for a new one. "long" works for two hours, and "new" is over at once.
				r, registry, _ := startWithRegistry(t, one(&jobtest.Kind{
					OnDescribe: func(raw json.RawMessage) (d job.Description, err error) {
						err = json.Unmarshal(raw, &d.Title)
						d.Access, d.Steps = job.WriteNewTape, []string{job.StepWrite, job.StepVerify}
						d.Tapes, d.TapeIndex, d.TapeCount = []string{"T050"}, 1, 1 // not formatted yet
						if d.Title == "next" {
							d.Access = job.AppendToTape
						}
						return d, err
					},
					OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
						var does string
						if err := run.Params(&does); err != nil {
							return job.Outcome{}, err
						}
						switch {
						case does == "next" && run.Step() == job.StepWrite:
							if err := sleep(ctx, 30*time.Minute); err != nil {
								return job.Outcome{}, err
							}
							return job.End(), run.SetNext(job.WriteNewTape)
						case does == "waits", does == "next":
							return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: 5}), nil
						case does == "long" && run.Step() == job.StepWrite:
							return job.End(), sleep(ctx, 2*time.Hour)
						}
						return job.End(), nil
					},
				}), real{first}, real{second})
				r.addAll(t, registry)
				queue := func(does string) int64 {
					t.Helper()
					j, err := r.Queue(t.Context(), job.Spec{Kind: "test", Params: json.RawMessage(fmt.Sprintf("%q", does))})
					if err != nil {
						t.Fatal(err)
					}
					time.Sleep(time.Minute)
					jobtest.Settle()
					return j.ID
				}
				var id int64
				if how == "the roles change" {
					r.setRole(registry, "HU2", drives.RoleReadOnly)
					id = queue("waits")
					r.wantHolds(id, "HU1")
				} else {
					r.setRole(registry, "HU1", drives.RoleFinishVolumes)
					r.wantHolds(queue("long"), "HU2")
					id = queue("next")
				}
				behind := []int64{queue("new"), queue("new")}
				if how == "the roles change" {
					r.setRole(registry, "HU1", drives.RoleReadOnly)
					time.Sleep(time.Minute)
					r.wantHolds(id, "")
					r.wantState(id, job.Queued)
					r.setRole(registry, "HU2", drives.RoleAll)
				} else {
					r.wantHolds(id, "HU1")
					time.Sleep(30 * time.Minute)
					r.wantHolds(id, "")
					r.wantState(id, job.Queued)
					time.Sleep(2 * time.Hour)
				}
				time.Sleep(time.Minute)
				if j := r.wantHolds(id, "HU2"); j.State != job.Waiting {
					t.Errorf("the job is %s in HU2", j.State)
				}
				for _, other := range behind {
					r.wantState(other, job.Queued) // HU2 took the job before them
				}
			})
		})
	}
}

// A job waits for its tapes in two drives without having either of them, and then the drive that was
// to write may only read. It asks again, in two drives that can do it together.
func TestAPairWaitsAndTheRolesChange(t *testing.T) {
	t.Parallel()
	for _, readOnly := range []string{"writes", "reads"} {
		t.Run("the drive that "+readOnly, func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				var mu sync.Mutex
				var steps []string
				r, registry, _ := startWithRegistry(t, one(bothKind(func(_ context.Context, run *job.Run, _ bothParams) (job.Outcome, error) {
					writes, reads := run.Drive().Info().Serial, ""
					if run.Second() != nil {
						reads = run.Second().Info().Serial
					}
					mu.Lock()
					steps = append(steps, writes+"+"+reads)
					n := len(steps)
					mu.Unlock()
					if n > 1 {
						return job.End(), nil
					}
					return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}).InBoth(reads, &job.Wanted{Reason: job.ReasonBlankTape, Generation: 5, Drive: writes}), nil
				})), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queueBoth(bothParams{Both: true, Does: "copies"})
				time.Sleep(time.Minute)
				j := r.wantHolds(id, "")
				if j.State != job.Waiting || j.Wait.Also == nil {
					t.Fatalf("the job is %s and waits for %+v", j.State, j.Wait)
				}
				writer, reader := j.Wait.Also.Drive, j.Wait.Drive
				role := map[string]string{"writes": writer, "reads": reader}[readOnly]
				r.setRole(registry, role, drives.RoleReadOnly)
				time.Sleep(time.Minute)
				mu.Lock()
				defer mu.Unlock()
				want := []string{writer + "+" + reader}
				if readOnly == "writes" {
					// The other way round: the drive that was to write reads now.
					want = append(want, reader+"+"+writer)
					r.wantState(id, job.Done)
				} else if r.wantState(id, job.Waiting).Wait.Also == nil {
					t.Error("the job does not ask for both tapes any more")
				}
				if len(steps) > len(want) {
					steps = steps[:len(want)] // the step after it has both drives too
				}
				if !slices.Equal(steps, want) {
					t.Errorf("the job had the drives %v, want %v", steps, want)
				}
			})
		})
	}
}
