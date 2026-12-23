package job_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// These tests are about jobs that use two drives, with the real registry.

// bothParams say what a job of these tests does.
type bothParams struct {
	Both  bool // whether it can use two drives
	Alone bool // whether it can do without the second one
	Does  string
}

// bothKind returns a kind that calls step with the parameters of the job.
func bothKind(step func(context.Context, *job.Run, bothParams) (job.Outcome, error)) *jobtest.Kind {
	return &jobtest.Kind{
		OnDescribe: func(raw json.RawMessage) (job.Description, error) {
			var p bothParams
			err := json.Unmarshal(raw, &p)
			d := job.Description{Title: p.Does, Access: job.ReadTape, Steps: []string{job.StepWrite, job.StepVerify}}
			if p.Both {
				d.Pair = &job.Pair{Reads: "T001", Least: 5}
			}
			return d, err
		},
		OnAlone: func(r job.Record) (bool, error) {
			var p bothParams
			err := r.Params(&p)
			return p.Alone, err
		},
		OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			var p bothParams
			if err := run.Params(&p); err != nil {
				return job.Outcome{}, err
			}
			return step(ctx, run, p)
		},
	}
}

func (r *rig) queueBoth(p bothParams) int64 {
	r.t.Helper()
	content, err := json.Marshal(p)
	if err != nil {
		r.t.Fatal(err)
	}
	j, err := r.Queue(r.t.Context(), job.Spec{Kind: "test", Params: content})
	if err != nil {
		r.t.Fatal(err)
	}
	return j.ID
}

// holding says which drives a job has.
func holding(j *job.Job) string {
	if !j.HoldsDrive {
		return ""
	}
	return strings.TrimSuffix(j.Drive+"+"+j.SecondDrive, "+")
}

func (r *rig) wantHolds(id int64, want string) *job.Job {
	r.t.Helper()
	j := r.get(id)
	if got := holding(j); got != want {
		lines, _ := r.Log(r.t.Context(), id)
		r.t.Fatalf("job %d is %s and has the drives %q, want %q; its log: %v\n%s", id, j.State, got, want, lines, r.log)
	}
	return j
}

// twoDrives runs f in a bubble with the drives HU1 and HU2.
func twoDrives(t *testing.T, f func(t *testing.T, first, second *fake.Drive)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		shelf := newShelf(t)
		f(t, newDrive(t, shelf, "HU1"), newDrive(t, shelf, "HU2"))
	})
}

// addAll gives both drives to the jobs. The registry takes only the first one by itself.
func (r *rig) addAll(t *testing.T, registry *drives.Registry) {
	t.Helper()
	for _, d := range registry.List() {
		if !d.Chosen() {
			if _, err := registry.Add(d.Serial, func(_ drives.Addition, store drives.Store) error {
				return r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return store(t.Context(), q) })
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Nobody else gets one of the drives while the job needs both, and the second one is free as soon
// as the step ends that needs it.
func TestAJobUsesTwoDrives(t *testing.T) {
	twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
		r, registry, _ := startWithRegistry(t, one(bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
			reads := run.Second()
			if want := p.Both && run.Step() == job.StepWrite; (reads != nil) != want {
				return job.Outcome{}, fmt.Errorf("the second drive of %s in the step %s is %v", p.Does, run.Step(), reads)
			}
			if reads != nil {
				if reads.Info().Serial == run.Drive().Info().Serial {
					return job.Outcome{}, errors.New("both drives are the same")
				}
				if _, err := reads.Status(ctx); err != nil {
					return job.Outcome{}, err
				}
			}
			if err := sleep(ctx, time.Hour); err != nil || reads == nil {
				return job.End(), err
			}
			return job.End(), run.SetPair(nil)
		})), real{first}, real{second})
		r.addAll(t, registry)
		copies := r.queueBoth(bothParams{Both: true, Does: "copies"})
		next := r.queueBoth(bothParams{Does: "next"})
		time.Sleep(time.Minute)
		j := r.wantHolds(copies, "HU1+HU2")
		r.wantState(next, job.Queued)
		for _, d := range registry.List() {
			if d.Job != copies {
				t.Errorf("the drive %s works for job %d", d.Serial, d.Job)
			}
			if err := registry.Eject(t.Context(), d.Serial); err == nil {
				t.Errorf("somebody ejects the tape in %s", d.Serial)
			}
		}
		if lines, _ := r.Log(t.Context(), copies); lines[0].Text != "Started on drive HU1, and HU2 reads for it." {
			t.Errorf("its log begins with %q", lines[0].Text)
		}
		if j.Pair == nil {
			t.Error("nobody can see that the job uses two drives")
		}
		time.Sleep(time.Hour)
		r.wantHolds(copies, "HU1")
		r.wantHolds(next, "HU2")
		time.Sleep(2 * time.Hour)
		r.wantState(copies, job.Done)
		r.wantState(next, job.Done)
	})
}

// What the user does with the job is the same for both drives.
func TestTheUserActsOnAJobWithTwoDrives(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		paused bool // whether the job is paused before that
		act    func(r *rig, id int64)
		holds  string
		others bool // whether the other jobs work after that
	}{
		{name: "pause", act: func(r *rig, id int64) { r.must(r.Pause, id) }, holds: "HU1+HU2"},
		{name: "skip", paused: true, act: func(r *rig, id int64) { r.must(r.Skip, id) }, others: true},
		{name: "cancel", act: func(r *rig, id int64) { r.must(r.Cancel, id) }, others: true},
		{name: "resume", paused: true, act: func(r *rig, id int64) { r.must(r.Resume, id) }, holds: "HU1+HU2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				r, registry, _ := startWithRegistry(t, one(bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
					if p.Both && run.Second() == nil {
						return job.Outcome{}, errors.New("the second drive is missing")
					}
					for !run.PauseRequested() {
						if err := sleep(ctx, time.Second); err != nil {
							return job.Outcome{}, err
						}
					}
					return job.Pause(), nil
				})), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queueBoth(bothParams{Both: true, Does: "copies"})
				others := []int64{r.queueBoth(bothParams{Does: "1"}), r.queueBoth(bothParams{Does: "2"})}
				time.Sleep(time.Minute)
				r.wantHolds(id, "HU1+HU2")
				if tt.paused {
					r.must(r.Pause, id)
					time.Sleep(time.Minute)
				}
				tt.act(r, id)
				time.Sleep(time.Minute)
				r.wantHolds(id, tt.holds)
				for _, other := range others {
					if works := r.get(other).State == job.Running; works != tt.others {
						t.Errorf("the job %d works: %t", other, works)
					}
				}
			})
		})
	}
}

// A drive breaks while the job does nothing with it: it was just resumed, or waits for an answer. Then
// the other drive is free after a while too.
func TestOneOfTwoDrivesIsGoneMeanwhile(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"HU1", "HU2"} {
		for _, what := range []string{"resumed", "asks"} {
			t.Run(gone+" "+what, func(t *testing.T) {
				twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
					all := map[string]*fake.Drive{"HU1": first, "HU2": second}
					r, registry, _ := startWithRegistry(t, one(bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
						switch {
						case !p.Both:
							return job.End(), sleep(ctx, time.Minute)
						case what == "asks":
							return job.WaitFor(job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}).Opening(problem.New{Kind: "erase", Message: "May I?"}), nil
						}
						for !run.PauseRequested() {
							if _, err := run.Drive().Status(ctx); err != nil {
								return job.Outcome{}, err
							}
							if _, err := run.Second().Status(ctx); err != nil {
								return job.Outcome{}, job.SecondGone{Err: err}
							}
							if err := sleep(ctx, time.Second); err != nil {
								return job.Outcome{}, err
							}
						}
						return job.Pause(), nil
					})), real{first}, real{second})
					r.addAll(t, registry)
					id := r.queueBoth(bothParams{Both: true, Does: "copies"})
					next := r.queueBoth(bothParams{Does: "next"})
					time.Sleep(time.Minute)
					if what == "resumed" {
						r.must(r.Pause, id)
						time.Sleep(time.Minute)
					}
					r.wantHolds(id, "HU1+HU2")
					all[gone].PowerOff()
					if what == "resumed" {
						r.must(r.Resume, id)
					}
					time.Sleep(4 * time.Minute)
					r.wantHolds(id, "HU1+HU2")
					r.wantState(next, job.Queued)
					time.Sleep(4 * time.Minute)
					r.wantHolds(id, "")
					r.wantState(next, job.Done)
					if j := r.get(id); j.Problem != nil || j.State.Finished() {
						t.Errorf("the job is %s with the problem %v", j.State, j.Problem)
					}
					// It goes on by itself when both are there again.
					all[gone].PowerOn()
					time.Sleep(time.Minute)
					if j := r.get(id); holding(j) != "HU1+HU2" && holding(j) != "HU2+HU1" { // no tape says which one writes
						t.Errorf("the job is %s and has the drives %q", j.State, holding(j))
					}
				})
			})
		}
	}
}

// A drive that is gone for a moment interrupts nothing. One that stays away does not keep the other
// drive from working, and the job goes on alone if it can.
func TestOneOfTwoDrivesIsGone(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"HU1", "HU2"} {
		for _, back := range []time.Duration{time.Minute, time.Hour} {
			t.Run(fmt.Sprint(gone, " for ", back), func(t *testing.T) {
				twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
					all := map[string]*fake.Drive{"HU1": first, "HU2": second}
					r, registry, _ := startWithRegistry(t, one(bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
						if !p.Both {
							return job.End(), sleep(ctx, 10*time.Minute)
						}
						if run.Second() == nil {
							return job.Outcome{}, errors.New("the second drive is missing")
						}
						for i := range 600 {
							run.Progress(job.Amount{Bytes: int64(i)}, job.Amount{Bytes: 600})
							if _, err := run.Drive().Status(ctx); err != nil {
								return job.Outcome{}, err
							}
							if _, err := run.Second().Status(ctx); err != nil {
								return job.Outcome{}, job.SecondGone{Err: err}
							}
							if err := sleep(ctx, time.Second); err != nil {
								return job.Outcome{}, err
							}
						}
						return job.End(), nil
					})), real{first}, real{second})
					r.addAll(t, registry)
					id := r.queueBoth(bothParams{Both: true, Does: "copies"})
					next := r.queueBoth(bothParams{Does: "next"})
					time.Sleep(time.Minute)
					all[gone].PowerOff()
					time.Sleep(30 * time.Second)
					j := r.wantState(id, job.Waiting)
					if want := strings.Replace(gone, "HU1", "", 1); j.Wait.Reason != job.ReasonDrive || j.Wait.Drive != want {
						t.Errorf("it waits for %+v", j.Wait)
					}
					r.wantHolds(id, "HU1+HU2")
					r.wantState(next, job.Queued)
					time.Sleep(back)
					if back == time.Hour {
						r.wantHolds(id, "")
						r.wantState(next, job.Done)
					}
					all[gone].PowerOn()
					time.Sleep(time.Minute)
					if back == time.Hour {
						// Without tapes inside, any of them can write.
						if got := holding(r.wantState(id, job.Running)); len(got) != len("HU1+HU2") {
							t.Errorf("it goes on with %q", got)
						}
					}
					time.Sleep(time.Hour)
					r.wantState(id, job.Done)
					r.wantState(next, job.Done)
				})
			})
		}
	}
}

// After three times at the same place, trying again would go on for ever. The problem names the
// drive that is to blame.
func TestTheSecondDriveFailsAgainAndAgain(t *testing.T) {
	twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
		r, registry, _ := startWithRegistry(t, one(bothKind(func(context.Context, *job.Run, bothParams) (job.Outcome, error) {
			return job.Outcome{}, job.SecondGone{Err: errors.New("it does not answer")}
		})), real{first}, real{second})
		r.addAll(t, registry)
		id := r.queueBoth(bothParams{Both: true})
		time.Sleep(time.Minute)
		p := r.problem(*r.wantState(id, job.Stopped).Problem)
		if p.Kind != problem.DriveGone || p.Drive != "HU2" {
			t.Errorf("the problem is %+v", p)
		}
		r.wantHolds(id, "")
	})
}

// A job that waits for tapes in two drives leaves a tape of the catalog in one of them, as
// TestAWrongTapeOfTheCatalogStays has it for one drive. It looks at that tape once more after somebody
// has taken it out and inserted it again, and never while nobody has.
func TestAWrongTapeComesBackIntoOneOfTwoDrives(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		works   bool // whether another job works in the other drive meanwhile
		pauses  bool // whether somebody pauses the job and resumes it, first
		restart string
	}{
		{name: "nothing else"},
		{name: "the other drive works", works: true},
		{name: "a pause", pauses: true},
		{name: "a restart with the tape inside", restart: "inside"},
		{name: "a restart with the tape outside", restart: "outside"},
	} {
		for _, kept := range []string{"HU1", "HU2"} {
			t.Run(tt.name+", "+kept, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					shelf := newShelf(t)
					all := map[string]*fake.Drive{"HU1": newDrive(t, shelf, "HU1"), "HU2": newDrive(t, shelf, "HU2")}
					var steps atomic.Int64
					kinds := one(waitsForBoth(&steps))
					r, registry, _ := startWithRegistry(t, kinds, real{all["HU1"]}, real{all["HU2"]})
					r.addAll(t, registry)
					restart := func(when string) {
						if tt.restart == when {
							r = r.restarted(t, kinds, real{all["HU1"]}, real{all["HU2"]})
							time.Sleep(time.Minute)
						}
					}
					id := r.queueBoth(bothParams{Both: true, Does: "copies"})
					time.Sleep(time.Minute)
					ours, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentVolume})
					if err != nil {
						t.Fatal(err)
					}
					// looks checks how often the job looks at the tape within 10 minutes.
					looks := func(when string, want int64) {
						t.Helper()
						before := steps.Load()
						time.Sleep(10 * time.Minute)
						if got := steps.Load() - before; got != want || ours.State().Ejected {
							t.Errorf("%s, the job took %d steps, want %d; T004 is %+v", when, got, want, ours.State())
						}
						if j := r.wantState(id, job.Waiting); j.Wait.WrongNumber != "T004" || j.Wait.Kept == "" {
							t.Errorf("%s, the job waits for %+v", when, j.Wait)
						}
					}
					insert(t, all[kept], ours)
					looks("after the first insert", 1)
					looks("while the tape stays", 0)
					restart("inside")
					if tt.pauses {
						r.must(r.Pause, id)
						looked := steps.Load()
						time.Sleep(time.Minute)
						r.must(r.Resume, id)
						time.Sleep(time.Minute)
						if got := steps.Load() - looked; got != 1 {
							t.Errorf("after a pause, the job took %d steps, want 1", got)
						}
					}
					looks("while the tape still stays", 0)

					for range 2 {
						if tt.works {
							r.queueBoth(bothParams{Does: "works"})
							time.Sleep(time.Minute)
						}
						if err := all[kept].PullOut(); err != nil {
							t.Fatal(err)
						}
						time.Sleep(time.Minute)
						restart("outside")
						insert(t, all[kept], ours)
						looks("when the tape came back", 1)
						looks("while it stays again", 0)
					}

					// The right tape ends the job.
					if err := all[kept].PullOut(); err != nil {
						t.Fatal(err)
					}
					insertBlank(t, shelf, all[kept], "blank")
					time.Sleep(time.Minute)
					r.wantState(id, job.Done)
				})
			})
		}
	}
}

// waitsForBoth is a kind whose jobs use two drives and need a blank tape in the one that writes. Any
// volume of LTFS is T004. A job for one drive works there for a few minutes and does not touch the tape.
func waitsForBoth(steps *atomic.Int64) *jobtest.Kind {
	kind := bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
		if !p.Both {
			return job.End(), sleep(ctx, 5*time.Minute)
		}
		steps.Add(1)
		if err := sleep(ctx, time.Second); err != nil {
			return job.Outcome{}, err
		}
		wait, blank := job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, false
		for _, d := range []tape.Drive{run.Drive(), run.Second()} {
			status, err := d.Status(ctx)
			if err != nil {
				return job.Outcome{}, err
			}
			switch in := status.Tape; {
			case in == nil:
			case in.Content == tape.ContentBlank:
				blank = true
			default:
				run.Detail(job.Another(d, &wait, in, "T004", "It is not blank."))
			}
		}
		if blank {
			return job.End(), nil
		}
		return job.WaitFor(wait).InBoth(run.Drive().Info().Serial, nil), nil
	})
	kind.OnLookAtBoth = func(_ job.Record, writes, reads job.InDrive) (job.Sight, error) {
		for _, in := range []*tape.Tape{writes.Status.Tape, reads.Status.Tape} {
			if in != nil && in.Content != tape.ContentBlank {
				return job.Wrong, nil
			}
		}
		if writes.Status.Tape == nil {
			return job.NotYet, nil
		}
		return job.Right, nil
	}
	return kind
}

// restarted is the rig after a crash of the program, with the same drives.
func (r *rig) restarted(t *testing.T, kinds map[string]job.Kind, connected ...tape.Drive) *rig {
	t.Helper()
	again := &rig{t: t, store: storetest.AfterCrash(t, r.store), bus: r.bus, log: &logBuffer{}}
	r.Stop()
	registry, err := drives.Open(t.Context(), again.logger(), again.store, again.bus, func(context.Context) ([]tape.Drive, error) {
		return connected, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	again.startWith(kinds, registry)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); registry.Run(ctx) }()
	t.Cleanup(func() { again.Stop(); cancel(); <-done })
	return again
}

// After a restart, a job has both drives again, and nobody has taken one of them in the meantime.
func TestARestartWithTwoDrives(t *testing.T) {
	twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
		var mu sync.Mutex
		var calls []string
		kinds := one(bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
			mu.Lock()
			calls = append(calls, fmt.Sprint(p.Does, run.Second() != nil))
			mu.Unlock()
			return job.End(), sleep(ctx, time.Hour)
		}))
		r, registry, _ := startWithRegistry(t, kinds, real{first}, real{second})
		r.addAll(t, registry)
		id := r.queueBoth(bothParams{Both: true, Does: "copies"})
		next := r.queueBoth(bothParams{Does: "next"})
		time.Sleep(time.Minute)
		r.wantHolds(id, "HU1+HU2")

		again := &rig{t: t, store: storetest.AfterCrash(t, r.store), bus: r.bus, log: &logBuffer{}}
		r.Stop()
		other, err := drives.Open(t.Context(), again.logger(), again.store, again.bus, func(context.Context) ([]tape.Drive, error) {
			return []tape.Drive{real{first}, real{second}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		again.startWith(kinds, other)
		again.wantHolds(id, "HU1+HU2") // although nobody knows yet whether the drives are there
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); other.Run(ctx) }()
		t.Cleanup(func() { again.Stop(); cancel(); <-done })
		time.Sleep(time.Minute)
		again.wantState(id, job.Running)
		again.wantHolds(id, "HU1+HU2")
		again.wantState(next, job.Queued)
		mu.Lock()
		defer mu.Unlock()
		if want := []string{"copiestrue", "copiestrue"}; !slices.Equal(calls, want) {
			t.Errorf("the calls were %v, want %v", calls, want)
		}
	})
}

// Another drive gets all jobs in place of two. So the job has only one left.
func TestAnotherDriveTakesThePlaceOfTwo(t *testing.T) {
	t.Parallel()
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprint("paused ", paused), func(t *testing.T) {
			twoDrives(t, func(t *testing.T, first, second *fake.Drive) {
				r, registry, plugs := startWithRegistry(t, one(bothKind(func(ctx context.Context, run *job.Run, _ bothParams) (job.Outcome, error) {
					if run.Drive().Info().Serial == "HU3" {
						return job.End(), nil
					}
					for !run.PauseRequested() {
						if _, err := run.Second().Status(ctx); err != nil {
							return job.Outcome{}, job.SecondGone{Err: err}
						}
						if err := sleep(ctx, time.Second); err != nil {
							return job.Outcome{}, err
						}
					}
					return job.Pause(), nil
				})), real{first}, real{second})
				r.addAll(t, registry)
				id := r.queueBoth(bothParams{Both: true})
				time.Sleep(30 * time.Second)
				if paused {
					r.must(r.Pause, id)
					time.Sleep(time.Minute)
				}
				plugs.set(real{first}, real{second}, real{newDrive(t, newShelf(t), "HU3")})
				time.Sleep(10 * time.Second)
				if err := r.takeOver(registry, "HU3"); paused != (err == nil) {
					t.Errorf("another drive takes over: %v", err)
				}
				if !paused {
					second.PowerOff()
					time.Sleep(time.Minute)
					r.wantState(id, job.Waiting)
					if err := r.takeOver(registry, "HU3"); err != nil {
						t.Fatal(err)
					}
				} else {
					r.wantHolds(id, "")
					r.must(r.Resume, id)
				}
				time.Sleep(time.Minute)
				if j := r.wantState(id, job.Done); j.Drive != "HU3" {
					t.Errorf("it was done in %s", j.Drive)
				}
			})
		})
	}
}

// No job ever waits for the drive of another one while it has a drive itself. If one did, two jobs
// could wait for each other for ever. So here are many jobs that want two drives in all directions
// next to others that want one, and all of them must end by themselves. While they wait for tapes or
// for a drive that is gone, they come and go at random.
func TestNoTwoJobsWaitForEachOther(t *testing.T) {
	t.Parallel()
	for seed := range uint64(3) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				shelf := newShelf(t)
				var mu sync.Mutex
				random := rand.New(rand.NewPCG(seed, 7))
				chance := func(of int) bool { mu.Lock(); defer mu.Unlock(); return random.IntN(of) == 0 }
				works := map[string]int64{} // which job works with a drive
				kind := bothKind(func(ctx context.Context, run *job.Run, p bothParams) (job.Outcome, error) {
					has := []tape.Drive{run.Drive()}
					if second := run.Second(); second != nil {
						has = append(has, second)
					} else if p.Both && !p.Alone {
						t.Errorf("job %d cannot go on with one drive", run.ID)
					}
					mu.Lock()
					for _, d := range has {
						if other := works[d.Info().Serial]; other != 0 {
							t.Errorf("the drive %s works for the jobs %d and %d", d.Info().Serial, other, run.ID)
						}
						works[d.Info().Serial] = run.ID
					}
					mu.Unlock()
					defer func() {
						mu.Lock()
						defer mu.Unlock()
						for _, d := range has {
							delete(works, d.Info().Serial)
						}
					}()
					if err := sleep(ctx, time.Duration(1+run.ID%5)*time.Minute); err != nil {
						return job.Outcome{}, err
					}
					wait := job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"})
					switch {
					case chance(4) && len(has) == 2:
						return wait.InBoth(has[0].Info().Serial, nil), nil
					case chance(6) && len(has) == 2:
						return job.Outcome{}, job.SecondGone{Err: errors.New("gone")}
					case chance(6):
						return job.Outcome{}, tape.ErrDriveGone
					case chance(4) && len(has) == 1:
						return wait, nil
					}
					run.Progress(job.Amount{Bytes: 1}, job.Amount{Bytes: 1})
					return job.End(), nil
				})
				sees := func() (job.Sight, error) {
					mu.Lock()
					defer mu.Unlock()
					return []job.Sight{job.NotYet, job.Right, job.Wrong}[random.IntN(3)], nil
				}
				kind.OnLook = func(job.Record, tape.Status) (job.Sight, error) { return sees() }
				kind.OnLookAtBoth = func(job.Record, job.InDrive, job.InDrive) (job.Sight, error) { return sees() }
				var connected []tape.Drive
				for i := range 2 + seed%2 {
					connected = append(connected, real{newDrive(t, shelf, fmt.Sprint("HU", i+1))})
				}
				r, registry, _ := startWithRegistry(t, one(kind), connected...)
				r.addAll(t, registry)

				const jobs = 24
				for i := range jobs {
					r.queueBoth(bothParams{Both: i%3 != 0, Alone: i%3 == 1})
				}
				for range 200 {
					time.Sleep(5 * time.Minute)
					// A job that has stopped needs a person, whatever the others do.
					page, err := r.List(t.Context(), []job.State{job.Stopped}, paging.Request{Limit: 100})
					if err != nil {
						t.Fatal(err)
					}
					for _, j := range page.Items {
						if _, err := r.Resume(t.Context(), j.ID); err != nil {
							if f, ok := errors.AsType[*fault.Error](err); !ok {
								t.Fatal(f, err)
							}
						}
					}
				}
				jobtest.Settle()
				page, err := r.List(t.Context(), nil, paging.Request{Limit: 100})
				if err != nil {
					t.Fatal(err)
				}
				for _, j := range page.Items {
					if j.State != job.Done {
						lines, _ := r.Log(t.Context(), j.ID)
						t.Errorf("job %d is still %s with the drives %q and waits for %+v: %v", j.ID, j.State, holding(&j), j.Wait, lines)
					}
				}
			})
		})
	}
}
