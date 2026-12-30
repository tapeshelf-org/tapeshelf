package job_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// rig is an engine with everything around it. Create it inside a bubble.
type rig struct {
	*job.Engine
	t      *testing.T
	store  *store.Store
	bus    *events.Bus
	drives *jobtest.Drives
	log    *logBuffer
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// explain does what app.Explain does, which this package cannot import.
func explain(err error) *fault.Error {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f
	}
	return &fault.Error{Code: fault.Internal, Message: "explained", Cause: err}
}

// start runs an engine with the kinds on st until the test ends.
func start(t *testing.T, st *store.Store, kinds map[string]job.Kind, drives ...tape.Drive) *rig {
	t.Helper()
	r := &rig{t: t, store: st, bus: events.New(), drives: &jobtest.Drives{}, log: &logBuffer{}}
	r.drives.Set(drives...)
	return r.startWith(kinds, r.drives)
}

func (r *rig) logger() *slog.Logger { return slog.New(slog.NewTextHandler(r.log, nil)) }

func (r *rig) startWith(kinds map[string]job.Kind, drives job.Drives) *rig {
	t := r.t
	t.Helper()
	r.Engine = job.New(job.Config{Log: r.logger(), Store: r.store, Bus: r.bus, Drives: drives, Explain: explain})
	for name, k := range kinds {
		r.Register(name, k)
	}
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Stop)
	return r
}

// one is for tests with a single kind, called "test".
func one(k job.Kind) map[string]job.Kind { return map[string]job.Kind{"test": k} }

func newShelf(t *testing.T) *fake.Shelf {
	t.Helper()
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return shelf
}

func newDrive(t *testing.T, shelf *fake.Shelf, serial string) *fake.Drive {
	t.Helper()
	d, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func insertBlank(t *testing.T, shelf *fake.Shelf, d *fake.Drive, id string) *fake.Tape {
	t.Helper()
	blank, err := shelf.AddTape(fake.TapeOptions{ID: id, Generation: 5})
	if err != nil {
		t.Fatal(err)
	}
	insert(t, d, blank)
	return blank
}

func insert(t *testing.T, d *fake.Drive, tp *fake.Tape) {
	t.Helper()
	if err := d.Insert(tp); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) queue(kind string) int64 {
	r.t.Helper()
	j, err := r.Queue(r.t.Context(), job.Spec{Kind: kind})
	if err != nil {
		r.t.Fatal(err)
	}
	return j.ID
}

func (r *rig) get(id int64) *job.Job {
	r.t.Helper()
	j, err := r.Get(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

// must calls an action of the user.
func (r *rig) must(f func(context.Context, int64) (*job.Job, error), id int64) *job.Job {
	r.t.Helper()
	j, err := f(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

// wantState waits until nothing moves any more without time passing.
func (r *rig) wantState(id int64, want job.State) *job.Job {
	r.t.Helper()
	jobtest.Settle()
	j := r.get(id)
	if j.State != want {
		lines, _ := r.Log(r.t.Context(), id)
		r.t.Fatalf("job %d is %s, want %s; its log: %v\n%s", id, j.State, want, lines, r.log)
	}
	return j
}

func stepStates(j *job.Job) string {
	var all []string
	for _, s := range j.Steps {
		all = append(all, s.Name+":"+string(s.State))
	}
	return strings.Join(all, " ")
}

// bubble runs f on the fake clock with a drive that has no tape.
func bubble(t *testing.T, f func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		shelf := newShelf(t)
		f(t, shelf, newDrive(t, shelf, "HU1"))
	})
}

// sleep is work that stops when the context ends.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestStepsAreStoredBeforeAndAfterTheyRun(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		var seen []string
		cleaned := 0
		r = start(t, storetest.New(t), one(&jobtest.Kind{
			Steps: []string{job.StepPlan, job.StepWrite},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				seen = append(seen, stepStates(r.get(run.ID)))
				if err := sleep(ctx, time.Minute); err != nil {
					return job.Outcome{}, err
				}
				if run.Step() == job.StepPlan {
					// Takes the place of the step that was expected.
					return job.End(job.StepFormat, job.StepVerify), nil
				}
				return job.End(), nil
			},
			OnCleanup: func(rec job.Record) error {
				cleaned++
				if rec.State != job.Done {
					t.Errorf("cleaned up in the state %s", rec.State)
				}
				return nil
			},
		}), drive)
		id := r.queue("test")
		time.Sleep(time.Hour)
		j := r.wantState(id, job.Done)
		want := []string{
			"plan:running write:pending",
			"plan:done format:running verify:pending",
			"plan:done format:done verify:running",
		}
		if !slices.Equal(seen, want) {
			t.Errorf("the steps saw %q, want %q", seen, want)
		}
		if got := stepStates(j); got != "plan:done format:done verify:done" || j.Drive != "HU1" || j.HoldsDrive {
			t.Errorf("at the end: %s on drive %q, holds it %t", got, j.Drive, j.HoldsDrive)
		}
		for i, s := range j.Steps {
			if s.FinishedAt.Sub(*s.StartedAt) != time.Minute {
				t.Errorf("step %d took from %s to %s", i, s.StartedAt, s.FinishedAt)
			}
		}
		if d := j.FinishedAt.Sub(*j.StartedAt); d != 3*time.Minute || cleaned != 1 {
			t.Errorf("the job took %s and was cleaned up %d times", d, cleaned)
		}
	})
}

// One worker for each drive: never two jobs on one drive, and both drives work.
func TestTwoDrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shelf := newShelf(t)
		var mu sync.Mutex
		running := map[string]int{}
		most := 0
		first := newDrive(t, shelf, "HU1")
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				serial := run.Drive().Info().Serial
				mu.Lock()
				running[serial]++
				if running[serial] > 1 {
					t.Errorf("drive %s runs %d jobs", serial, running[serial])
				}
				most = max(most, len(running))
				mu.Unlock()
				defer func() {
					mu.Lock()
					defer mu.Unlock()
					if running[serial]--; running[serial] == 0 {
						delete(running, serial)
					}
				}()
				return job.End(), sleep(ctx, time.Minute)
			},
		}), first)
		var ids []int64
		for range 7 {
			ids = append(ids, r.queue("test"))
		}
		time.Sleep(30 * time.Second)
		// The second drive is connected while the first one works.
		r.drives.Set(first, newDrive(t, shelf, "HU2"))
		r.bus.Publish(events.DriveUpdated{Drive: "HU2"}) // as the registry does
		time.Sleep(10 * time.Second)
		jobtest.Settle()
		mu.Lock()
		if len(running) != 2 {
			t.Errorf("jobs run on %v, want both drives", running)
		}
		mu.Unlock()
		time.Sleep(4 * time.Minute)
		used := map[string]int{}
		for _, id := range ids {
			used[r.wantState(id, job.Done).Drive]++
		}
		if used["HU1"] != 4 || used["HU2"] != 3 || most != 2 {
			t.Errorf("the drives ran %v jobs, at most %d at once", used, most)
		}
	})
}

// needsBlank waits for a blank tape and ejects any other one.
func needsBlank() *jobtest.Kind {
	return &jobtest.Kind{
		OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			status, err := run.Drive().Status(ctx)
			if err != nil {
				return job.Outcome{}, err
			}
			wait := job.Wait{Reason: job.ReasonBlankTape, Generation: 5}
			switch {
			case status.Tape == nil:
				return job.WaitFor(wait), nil
			case status.Tape.Content != tape.ContentBlank:
				wait.WrongTape = status.Tape.Volume.Name
				return job.WaitFor(wait), run.Drive().Eject()
			}
			return job.End(), nil
		},
		OnLook: func(_ job.Record, status tape.Status) (job.Sight, error) {
			switch {
			case status.Tape == nil:
				return job.NotYet, nil
			case status.Tape.Content != tape.ContentBlank:
				return job.Wrong, nil
			}
			return job.Right, nil
		},
	}
}

func TestWaitForATape(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(needsBlank()), drive)
		id, behind := r.queue("test"), r.queue("test")
		time.Sleep(5 * time.Minute)
		j := r.wantState(id, job.Waiting)
		if w := j.Wait; w.Reason != job.ReasonBlankTape || w.Generation != 5 || time.Since(w.Since) > 6*time.Minute || !j.HoldsDrive {
			t.Errorf("the job waits for %+v", w)
		}
		r.wantState(behind, job.Queued) // until the first one is skipped

		other, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentOther})
		if err != nil {
			t.Fatal(err)
		}
		insert(t, drive, other)
		time.Sleep(5 * time.Minute)
		r.wantState(id, job.Waiting)
		if status, _ := drive.Status(t.Context()); status.State != tape.StateNoTape {
			t.Errorf("the wrong tape is still in the drive: %s", status.State)
		}

		// No event tells the engine about the tape. Loading takes 20 seconds, and
		// the engine looks every 5.
		insertBlank(t, shelf, drive, "blank")
		time.Sleep(19 * time.Second)
		r.wantState(id, job.Waiting)
		time.Sleep(6 * time.Second)
		r.wantState(id, job.Done)
	})
}

func TestAnEventMakesTheEngineLookSooner(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var looks atomic.Int64
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				return job.WaitFor(job.Wait{Reason: job.ReasonTape}), nil
			},
			OnLook: func(job.Record, tape.Status) (job.Sight, error) { looks.Add(1); return job.NotYet, nil },
		}), drive)
		r.queue("test")
		time.Sleep(12 * time.Second)
		jobtest.Settle()
		before := looks.Load()
		r.bus.Publish(events.DriveUpdated{Drive: "HU1"})
		jobtest.Settle()
		if looks.Load() != before+1 {
			t.Errorf("the event led to %d looks", looks.Load()-before)
		}
		// Nor does a flood of events that drops the subscription stop the engine.
		for range 2000 {
			r.bus.Publish(events.DriveUpdated{Drive: "HU1"})
		}
		time.Sleep(10 * time.Second)
		jobtest.Settle()
		before = looks.Load()
		time.Sleep(10 * time.Second)
		jobtest.Settle()
		if looks.Load() <= before {
			t.Error("the engine no longer looks at the drive")
		}
	})
}

// waitsFor waits until the tape with the given cartridge is in the drive, and
// then works for a minute.
func waitsFor(cartridge *string) *jobtest.Kind {
	there := func(s tape.Status) bool { return s.Tape != nil && s.Tape.Cartridge == *cartridge }
	return &jobtest.Kind{
		OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			status, err := run.Drive().Status(ctx)
			if err != nil {
				return job.Outcome{}, err
			}
			if !there(status) {
				if status.Tape != nil {
					if err := run.Drive().Eject(); err != nil {
						return job.Outcome{}, err
					}
				}
				return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: run.Step()}), nil
			}
			return job.End(), sleep(ctx, time.Minute)
		},
		OnLook: func(_ job.Record, status tape.Status) (job.Sight, error) {
			switch {
			case there(status):
				return job.Right, nil
			case status.Tape != nil:
				return job.Wrong, nil
			}
			return job.NotYet, nil
		},
	}
}

func cartridge(t *testing.T, shelf *fake.Shelf, drive *fake.Drive, tp *fake.Tape) string {
	t.Helper()
	insert(t, drive, tp)
	if err := drive.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	status, err := drive.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(drive.Eject(), drive.TakeOut()); err != nil {
		t.Fatal(err)
	}
	return status.Tape.Cartridge
}

func TestSkip(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		var tapes [2]*fake.Tape
		var serials [2]string
		for i := range tapes {
			tp, err := shelf.AddTape(fake.TapeOptions{Generation: 5})
			if err != nil {
				t.Fatal(err)
			}
			tapes[i], serials[i] = tp, cartridge(t, shelf, drive, tp)
		}
		r := start(t, storetest.New(t), map[string]job.Kind{
			"a": waitsFor(&serials[0]), "b": waitsFor(&serials[1]), "short": &jobtest.Kind{},
		}, drive)

		a, short, b, last := r.queue("a"), r.queue("short"), r.queue("b"), r.queue("short")
		r.wantState(a, job.Waiting)
		r.wantState(short, job.Queued)
		r.must(r.Skip, a)
		r.wantState(short, job.Done)
		r.wantState(b, job.Waiting)
		r.wantState(last, job.Queued)

		// The tape of the skipped job comes while the next one waits for another.
		// It is used and not ejected, and the other job gets the drive back.
		insert(t, drive, tapes[0])
		time.Sleep(30 * time.Second)
		if j := r.wantState(a, job.Running); !j.HoldsDrive {
			t.Error("the skipped job runs without a drive")
		}
		if j := r.wantState(b, job.Queued); j.Position != 1 || j.HoldsDrive {
			t.Errorf("the job that gave up the drive is at %d", j.Position)
		}
		time.Sleep(5 * time.Minute)
		r.wantState(a, job.Done)
		r.wantState(b, job.Waiting)
		r.wantState(last, job.Queued)
		insert(t, drive, tapes[1])
		time.Sleep(5 * time.Minute)
		r.wantState(b, job.Done)
		r.wantState(last, job.Done)
	})
}

// A job can wait without the drive. Others run meanwhile, and it goes on with its tape.
func TestWaitAside(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		tp, err := shelf.AddTape(fake.TapeOptions{Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		serial := cartridge(t, shelf, drive, tp)
		aside := waitsFor(&serial)
		step := aside.OnStep
		aside.OnStep = func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			out, err := step(ctx, run)
			return out.Aside(), err
		}
		r := start(t, storetest.New(t), map[string]job.Kind{"aside": aside, "short": &jobtest.Kind{}}, drive)
		waiting, first := r.queue("aside"), r.queue("short")
		r.wantState(first, job.Done)
		if j := r.wantState(waiting, job.Waiting); j.HoldsDrive || !j.Wait.Aside || j.Wait.Reason != job.ReasonTape {
			t.Errorf("the job waits for %+v, with the drive: %t", j.Wait, j.HoldsDrive)
		}
		r.wantState(r.queue("short"), job.Done)
		insert(t, drive, tp)
		time.Sleep(5 * time.Minute)
		r.wantState(waiting, job.Done) // the same as without Aside, when it does not wait
	})
}

func TestASkippedJobStartsWhenTheDriveIsFree(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var reachable atomic.Bool
		r := start(t, storetest.New(t), map[string]job.Kind{
			"source": &jobtest.Kind{
				OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
					if !reachable.Load() {
						return job.WaitFor(job.Wait{Reason: job.ReasonSource}), nil
					}
					return job.End(), nil
				},
				OnLook: func(job.Record, tape.Status) (job.Sight, error) {
					if reachable.Load() {
						return job.Right, nil
					}
					return job.NotYet, nil
				},
			},
			"long": &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
				return job.End(), sleep(ctx, 10*time.Minute)
			}},
		}, drive)
		waiting, first, second := r.queue("source"), r.queue("long"), r.queue("long")
		r.wantState(waiting, job.Waiting)
		r.must(r.Skip, waiting)
		r.wantState(first, job.Running)
		reachable.Store(true)
		time.Sleep(5 * time.Minute)
		r.wantState(waiting, job.Waiting) // the drive is busy
		time.Sleep(6 * time.Minute)
		r.wantState(first, job.Done)
		r.wantState(waiting, job.Done) // before the queue
		r.wantState(second, job.Running)
	})
}

// files is a kind with ten files of a minute each. It can pause after each file.
func files() *jobtest.Kind {
	return &jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
		done := 0
		if err := run.Load(&done); err != nil {
			return job.Outcome{}, err
		}
		for ; done < 10; done++ {
			if run.PauseRequested() {
				return job.Pause(), nil
			}
			if err := sleep(ctx, time.Minute); err != nil {
				return job.Outcome{}, err
			}
			if err := run.Save(done+1, nil); err != nil {
				return job.Outcome{}, err
			}
			run.Progress(job.Amount{Files: int64(done) + 1}, job.Amount{Files: 10})
		}
		return job.End(), nil
	}}
}

func TestPauseAfterTheCurrentFile(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(files()), drive)
		id, behind := r.queue("test"), r.queue("test")
		time.Sleep(150 * time.Second) // in the middle of the third file
		jobtest.Settle()
		if j := r.must(r.Pause, id); j.State != job.Pausing {
			t.Errorf("the job is %s, want pausing", j.State)
		}
		r.wantState(id, job.Pausing)
		time.Sleep(31 * time.Second)
		if j := r.wantState(id, job.Paused); j.Progress.Done.Files != 3 || !j.HoldsDrive {
			t.Errorf("paused after %d files, holds its drive %t", j.Progress.Done.Files, j.HoldsDrive)
		}
		time.Sleep(5 * time.Minute)
		r.wantState(behind, job.Queued) // a pause is quiet
		r.must(r.Resume, id)
		r.wantState(id, job.Running)
		time.Sleep(7*time.Minute + time.Second)
		r.wantState(id, job.Done)
		r.wantState(behind, job.Running)

		// A pause that the user takes back has no effect.
		r.must(r.Pause, behind)
		r.must(r.Resume, behind)
		time.Sleep(10 * time.Minute)
		r.wantState(behind, job.Done)

		// Skipping a paused job lets the next one run. Resumed, it goes first.
		first, second, third := r.queue("test"), r.queue("test"), r.queue("test")
		r.wantState(first, job.Running)
		r.must(r.Pause, first)
		time.Sleep(time.Minute)
		r.wantState(first, job.Paused)
		r.must(r.Skip, first)
		r.wantState(second, job.Running)
		r.must(r.Resume, first)
		time.Sleep(10 * time.Minute)
		r.wantState(second, job.Done)
		r.wantState(first, job.Running)
		r.wantState(third, job.Queued)
	})
}

// The user and the step act at the same moment. The step waits for the go-ahead
// of the test, so the request is always committed first.
func TestTheUserActsWhileAStepEnds(t *testing.T) {
	t.Parallel()
	type action = func(*rig) func(context.Context, int64) (*job.Job, error)
	pause := func(r *rig) func(context.Context, int64) (*job.Job, error) { return r.Pause }
	cancel := func(r *rig) func(context.Context, int64) (*job.Job, error) { return r.Cancel }
	broken := errors.New("broken")
	for name, tt := range map[string]struct {
		act    action
		out    job.Outcome
		err    error
		last   bool
		want   job.State
		steps  string
		called int // how often Step runs in all, after the job was resumed
	}{
		"cancel, then the step ends":            {act: cancel, out: job.End(), want: job.Cancelled, steps: "write:done verify:pending"},
		"cancel, then the last step ends":       {act: cancel, out: job.End(), last: true, want: job.Done, steps: "write:done"},
		"cancel, then the step waits":           {act: cancel, out: job.WaitFor(job.Wait{Reason: job.ReasonTape}), want: job.Cancelled, steps: "write:cancelled verify:pending"},
		"cancel, then the step stops":           {act: cancel, out: job.Stop("The tape is torn.", 3), want: job.Cancelled, steps: "write:cancelled verify:pending"},
		"cancel, then the step fails":           {act: cancel, err: broken, want: job.Cancelled, steps: "write:cancelled verify:pending"},
		"pause, then the step ends":             {act: pause, out: job.End(), want: job.Paused, steps: "write:done verify:pending"},
		"pause, then the last step ends":        {act: pause, out: job.End(), last: true, want: job.Done, steps: "write:done"},
		"pause, then the step begins to wait":   {act: pause, out: job.WaitFor(job.Wait{Reason: job.ReasonTape}), want: job.Paused, steps: "write:running verify:pending"},
		"pause, then the step meets a problem":  {act: pause, out: job.Stop("The tape is torn.", 3), want: job.Stopped, steps: "write:running verify:pending"},
		"pause, then the step returns an error": {act: pause, err: broken, want: job.Failed, steps: "write:failed verify:pending"},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				goOn := make(chan struct{})
				steps := []string{job.StepWrite, job.StepVerify}
				if tt.last {
					steps = steps[:1]
				}
				r := start(t, storetest.New(t), one(&jobtest.Kind{
					Steps: steps,
					OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
						<-goOn // a tape operation that cannot be interrupted
						return tt.out, tt.err
					},
				}), drive)
				id := r.queue("test")
				r.wantState(id, job.Running)
				tt.act(r)(t.Context(), id)
				close(goOn)
				j := r.wantState(id, tt.want)
				if got := stepStates(j); got != tt.steps {
					t.Errorf("the steps are %s, want %s", got, tt.steps)
				}
				if j.Cancelling || j.HoldsDrive != (tt.want == job.Paused) {
					t.Errorf("cancelling %t, holds its drive %t", j.Cancelling, j.HoldsDrive)
				}
			})
		})
	}
}

func TestCancel(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var cleaned []int64
		kind := files()
		kind.OnCleanup = func(rec job.Record) error {
			cleaned = append(cleaned, rec.ID)
			if rec.State != job.Cancelled || len(cleaned) == 1 {
				return errors.New("the staging folder is busy")
			}
			return nil
		}
		waiting := &jobtest.Kind{
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				return job.WaitFor(job.Wait{Reason: job.ReasonTape}), nil
			},
			OnCleanup: kind.OnCleanup,
		}
		r := start(t, storetest.New(t), map[string]job.Kind{"files": kind, "waits": waiting}, drive)
		running, queued, waits := r.queue("files"), r.queue("files"), r.queue("waits")
		time.Sleep(90 * time.Second)
		jobtest.Settle()
		if j := r.must(r.Cancel, running); !j.Cancelling && j.State != job.Cancelled {
			t.Errorf("the job is %s", j.State)
		}
		// At once, not only after the file.
		if j := r.wantState(running, job.Cancelled); stepStates(j) != "write:cancelled" {
			t.Errorf("the steps are %s", stepStates(j))
		}
		r.wantState(queued, job.Running)
		r.must(r.Cancel, queued)
		r.wantState(waits, job.Waiting)
		r.must(r.Cancel, waits)
		r.wantState(waits, job.Cancelled)
		// The first attempt to clean up failed, so it was repeated.
		if want := []int64{running, running, queued, waits}; !slices.Equal(cleaned, want) {
			t.Errorf("cleaned up %v, want %v", cleaned, want)
		}
		if strings.Contains(r.log.String(), "a step returned an error") {
			t.Errorf("a cancelled job is reported as an error:\n%s", r.log)
		}
	})
}

// What a step does through a cancel goes on after it, and ends when the server stops.
func TestThroughCancel(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		type contexts struct{ step, through context.Context }
		began := make(chan contexts, 1)
		kind := &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			through, done := job.ThroughCancel(ctx)
			defer done()
			began <- contexts{ctx, through}
			<-through.Done()
			return job.Outcome{}, through.Err()
		}}
		r := start(t, storetest.New(t), one(kind), drive)
		id := r.queue("test")
		c := <-began
		r.must(r.Cancel, id)
		time.Sleep(time.Minute)
		synctest.Wait()
		if !job.EndedByUser(c.step) || c.through.Err() != nil {
			t.Fatalf("after the cancel, the step has %v and the work %v", context.Cause(c.step), c.through.Err())
		}
		r.Stop()
		if err := c.through.Err(); err == nil || job.EndedByUser(c.through) {
			t.Errorf("after the stop, the work has %v", context.Cause(c.through))
		}
	})
}

func TestAFailureEndsOnlyItsJob(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		step    func() (job.Outcome, error)
		message string
		log     string
	}{
		"fault": {func() (job.Outcome, error) {
			return job.Outcome{}, fmt.Errorf("verify: %w", fault.New(fault.WrongTape, "T008 differs from the catalog."))
		}, "T008 differs from the catalog.", "T008 differs"},
		"unknown error": {func() (job.Outcome, error) { return job.Outcome{}, errors.New("token ts_secret") },
			"Something went wrong. The server log says what, under job 1.", "ts_secret"},
		"panic": {func() (job.Outcome, error) { panic("token ts_secret") },
			"Something went wrong. The server log says what, under job 1.", "engine_test.go"},
		"no outcome": {func() (job.Outcome, error) { return job.Outcome{}, nil },
			"Something went wrong. The server log says what, under job 1.", "neither an outcome nor an error"},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				r := start(t, storetest.New(t), map[string]job.Kind{
					"bad":  &jobtest.Kind{OnStep: func(context.Context, *job.Run) (job.Outcome, error) { return tt.step() }},
					"good": &jobtest.Kind{},
				}, drive)
				bad, good := r.queue("bad"), r.queue("good")
				r.wantState(good, job.Done)
				j := r.wantState(bad, job.Failed)
				if j.Steps[0].State != job.StepFailed || j.Steps[0].Detail != tt.message {
					t.Errorf("the step is %+v, want the message %q", j.Steps[0], tt.message)
				}
				lines, err := r.Log(t.Context(), bad)
				if err != nil {
					t.Fatal(err)
				}
				if last := lines[len(lines)-1].Text; last != "Failed: "+tt.message {
					t.Errorf("the log of the job ends with %q", last)
				}
				if !strings.Contains(r.log.String(), tt.log) || !strings.Contains(r.log.String(), "job=1") {
					t.Errorf("the server log lacks %q:\n%s", tt.log, r.log)
				}
			})
		})
	}
}

func TestAKindThatCannotLook(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var broken atomic.Bool
		broken.Store(true)
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				if broken.Load() {
					return job.WaitFor(job.Wait{Reason: job.ReasonSource}), nil
				}
				return job.End(), nil
			},
			OnLook: func(job.Record, tape.Status) (job.Sight, error) {
				if broken.Load() {
					panic("cannot look")
				}
				return job.Right, nil
			},
		}), drive)
		id := r.queue("test")
		time.Sleep(5 * time.Minute)
		r.wantState(id, job.Waiting)
		if n := strings.Count(r.log.String(), "cannot look whether"); n != 1 {
			t.Errorf("the log has the error %d times, want once:\n%.2000s", n, r.log)
		}
		broken.Store(false)
		time.Sleep(5 * time.Second)
		r.wantState(id, job.Done)
	})
}

func TestStopAndAnswerAProblem(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var solved atomic.Bool
		r := start(t, storetest.New(t), map[string]job.Kind{
			"problem": &jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
				if !solved.Load() {
					run.Detail("item 2 of 5")
					return job.Stop("The folder is gone.", 3), nil
				}
				return job.End(), nil
			}},
			"other": &jobtest.Kind{},
		}, drive)
		id, other := r.queue("problem"), r.queue("other")
		r.wantState(other, job.Done) // the drive is free
		j := r.wantState(id, job.Stopped)
		if j.Problem == nil || *j.Problem != 3 || j.Steps[0].Detail != "The folder is gone." {
			t.Errorf("the job has the problem %v and the detail %q", j.Problem, j.Steps[0].Detail)
		}
		solved.Store(true)
		r.must(r.Resume, id)
		if j := r.wantState(id, job.Done); j.Problem != nil || j.Steps[0].Detail != "" {
			t.Errorf("the problem is still there: %v, %q", j.Problem, j.Steps[0].Detail)
		}
	})
}

func TestScheduledJobs(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(files()), drive)
		schedule := func(in time.Duration) int64 {
			at := time.Now().Add(in)
			j, err := r.Queue(t.Context(), job.Spec{Kind: "test", ScheduledAt: &at, Automatic: true})
			if err != nil {
				t.Fatal(err)
			}
			return j.ID
		}
		later, soon, past := schedule(time.Hour), schedule(30*time.Minute), schedule(-time.Hour)
		r.wantState(past, job.Running)
		if j := r.get(soon); j.State != job.Scheduled || j.Position != 1 || !j.Automatic {
			t.Errorf("the job is %s at %d, automatic %t", j.State, j.Position, j.Automatic)
		}
		time.Sleep(29 * time.Minute)
		r.wantState(soon, job.Scheduled)
		time.Sleep(time.Minute + 5*time.Second)
		r.wantState(soon, job.Running)

		queued := r.queue("test")
		r.must(r.RunNow, later)
		time.Sleep(11 * time.Minute)
		r.wantState(later, job.Running) // before the queue
		r.wantState(queued, job.Queued)
	})
}

// Whoever has scheduled a job can change its time or take it back, until it joins the queue. Who
// asks in the same moment learns that it did.
func TestReschedule(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		kind := &leaves{Kind: files()}
		r := start(t, storetest.New(t), one(kind), drive)
		hour := func(n int) time.Time { return time.Now().Add(time.Duration(n) * time.Hour).Truncate(time.Second) }
		schedule := func(at time.Time) int64 {
			j, err := r.Queue(t.Context(), job.Spec{Kind: "test", ScheduledAt: &at, Automatic: true})
			if err != nil {
				t.Fatal(err)
			}
			return j.ID
		}
		moved, removed, refused, run := schedule(hour(5)), schedule(hour(6)), schedule(hour(7)), schedule(hour(8))
		sooner := hour(1)
		if err := r.Reschedule(t.Context(), moved, &sooner, nil); err != nil {
			t.Fatal(err)
		}
		if j := r.get(moved); j.State != job.Scheduled || !j.ScheduledAt.Equal(sooner) {
			t.Errorf("the job is %s at %v, want %v", j.State, j.ScheduledAt, sooner)
		}
		if err := r.Reschedule(t.Context(), removed, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Get(t.Context(), removed); err == nil {
			t.Error("the job is there after it was taken back")
		}
		no := errors.New("no")
		if err := r.Reschedule(t.Context(), refused, nil, func(context.Context, *gen.Queries) error { return no }); !errors.Is(err, no) || r.get(refused).State != job.Scheduled {
			t.Errorf("the error is %v, want %v and no change", err, no)
		}
		time.Sleep(time.Hour + 5*time.Second)
		r.wantState(moved, job.Running)
		if err := r.Reschedule(t.Context(), moved, nil, nil); err == nil {
			t.Error("a job that runs was rescheduled")
		}
		r.must(r.Cancel, moved)
		jobtest.Settle()
		r.must(r.RunNow, run)
		jobtest.Settle()
		r.must(r.Cancel, run)
		jobtest.Settle()
		if err := r.Remove(t.Context(), refused); err != nil {
			t.Fatal(err)
		}
		// Its kind learns for when a job was scheduled that leaves the queue before that.
		want := []string{fmt.Sprintf("%d true", removed), fmt.Sprintf("%d false", moved), fmt.Sprintf("%d false", run), fmt.Sprintf("%d true", refused)}
		kind.Lock()
		defer kind.Unlock()
		if !slices.Equal(kind.ended, want) {
			t.Errorf("the jobs that ended, and whether before their time: %q, want %q", kind.ended, want)
		}
	})
}

// leaves records which jobs ended, and whether before their time.
type leaves struct {
	*jobtest.Kind
	sync.Mutex
	ended []string
}

func (l *leaves) Ended(_ context.Context, _ *gen.Queries, ended job.Record) (func(), error) {
	l.Lock()
	defer l.Unlock()
	l.ended = append(l.ended, fmt.Sprint(ended.ID, " ", ended.Scheduled != nil))
	return nil, nil
}

// asked counts how often the engine asks which drives there are, which it does each time when it
// looks whether there is something to do.
type asked struct {
	*jobtest.Drives
	times atomic.Int64
}

func (a *asked) List() []drives.Drive {
	a.times.Add(1)
	return a.Drives.List()
}

// While no job waits for anything, the engine looks once a minute, and otherwise only the worker
// looks every five seconds. It still begins at once what comes, and what was scheduled to the
// second.
func TestTheEngineRests(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		list := &asked{Drives: &jobtest.Drives{}}
		list.Set(drive)
		r := &rig{t: t, store: storetest.New(t), bus: events.New(), drives: list.Drives, log: &logBuffer{}}
		var ready atomic.Bool
		r.startWith(map[string]job.Kind{"test": &jobtest.Kind{}, "waits": &jobtest.Kind{
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				if !ready.Load() {
					return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: 5}), nil
				}
				return job.End(), nil
			},
			OnLook: func(job.Record, tape.Status) (job.Sight, error) {
				if !ready.Load() {
					return job.NotYet, nil
				}
				return job.Right, nil
			},
		}}, list)
		hour := func(when string, most int64) {
			t.Helper()
			before := list.times.Load()
			time.Sleep(time.Hour)
			if n := list.times.Load() - before; n == 0 || n > most {
				t.Errorf("%s: the engine looked %d times in an hour, want at most %d", when, n, most)
			}
		}
		hour("without jobs", 60*2+5)
		for range 3 { // at any moment of its rest
			time.Sleep(17 * time.Second)
			r.wantState(r.queue("test"), job.Done)
		}
		at := time.Now().Add(5*time.Hour + 13*time.Second).Truncate(time.Second)
		scheduled, err := r.Queue(t.Context(), job.Spec{Kind: "test", ScheduledAt: &at})
		if err != nil {
			t.Fatal(err)
		}
		hour("with a scheduled job", 60*2+5)
		time.Sleep(time.Until(at) - 20*time.Millisecond)
		r.wantState(scheduled.ID, job.Scheduled)
		time.Sleep(time.Until(at))
		r.wantState(scheduled.ID, job.Done)

		// Nothing tells the engine that this one can go on.
		id := r.queue("waits")
		hour("while a job waits", 60*12+60+10)
		r.wantState(id, job.Waiting)
		ready.Store(true)
		time.Sleep(5 * time.Second)
		r.wantState(id, job.Done)
		hour("after the jobs", 60*2+5)
	})
}

func TestSnoozeEndsByItself(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(needsBlank()), drive)
		id := r.queue("test")
		r.wantState(id, job.Waiting)
		sub := r.bus.Subscribe()
		defer sub.Close()
		j, err := r.Snooze(t.Context(), id, 10*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if u := j.Wait.SnoozedUntil; u == nil || time.Until(*u).Round(time.Second) != 10*time.Minute || !j.HoldsDrive {
			t.Errorf("snoozed until %v", u)
		}
		time.Sleep(10*time.Minute - time.Second)
		if j := r.wantState(id, job.Waiting); j.Wait.SnoozedUntil == nil || len(sub.C) != 1 {
			t.Errorf("the snooze has ended too early, after %d events", len(sub.C))
		}
		time.Sleep(6 * time.Second)
		if j := r.wantState(id, job.Waiting); j.Wait.SnoozedUntil != nil || len(sub.C) != 2 {
			t.Errorf("the snooze did not end: %v, %d events", j.Wait.SnoozedUntil, len(sub.C))
		}
	})
}

func TestEvents(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			Steps: []string{job.StepWrite, job.StepVerify},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				// It ends while a progress event is still held back.
				for i := range 97 {
					run.Progress(job.Amount{Bytes: int64(i) * 1000}, job.Amount{Bytes: 100_000})
					if err := sleep(ctx, 100*time.Millisecond); err != nil {
						return job.Outcome{}, err
					}
				}
				return job.End(), nil
			},
		}), drive)
		sub := r.bus.Subscribe()
		defer sub.Close()
		started := time.Now()
		id := r.queue("test")

		var names []string
		var lastProgress time.Time
		rates := 0
		finished := false
		for !finished {
			select {
			case m := <-sub.C:
				// Every event comes after its commit, so the state is there already.
				j := r.get(id)
				finished = j.State == job.Done
				if _, ok := m.Event.(events.JobProgress); ok {
					if !lastProgress.IsZero() && time.Since(lastProgress) < time.Second {
						t.Errorf("two progress events within %s", time.Since(lastProgress))
					}
					lastProgress = time.Now()
					if j.Progress.Rate > 9_000 && j.Progress.Rate < 11_000 {
						rates++
						left := time.Duration(float64(100_000-j.Progress.Done.Bytes) / float64(j.Progress.Rate) * float64(time.Second))
						if diff := (j.Progress.Remaining - left).Abs(); diff > time.Second {
							t.Errorf("%s remain, want about %s", j.Progress.Remaining, left)
						}
					}
				}
				if len(names) == 0 || names[len(names)-1] != m.Event.Name() {
					names = append(names, m.Event.Name())
				}
			case <-time.After(time.Minute):
				t.Fatalf("the job does not end; events so far: %v", names)
			}
		}
		time.Sleep(time.Minute)
		jobtest.Settle()
		for len(sub.C) > 0 {
			names = append(names, (<-sub.C).Event.Name())
		}
		// Queued and started, the first step, the next step, the second step, the end.
		want := "job.updated queue.changed job.updated queue.changed job.progress job.updated job.progress job.updated queue.changed"
		if got := strings.Join(names, " "); got != want {
			t.Errorf("events: %s\nwant: %s", got, want)
		}
		if rates < 15 {
			t.Errorf("the rate was about 10 kB/s in %d events, want at least 15", rates)
		}
		if d := lastProgress.Sub(started); d > 21*time.Second {
			t.Errorf("the last progress event came after %s", d)
		}
	})
}

// crash returns an engine in a new process: it has the database as it is now and
// the same drives. The old engine goes on without any effect on it.
func (r *rig) crash(kinds map[string]job.Kind, drives ...tape.Drive) *rig {
	r.t.Helper()
	return start(r.t, storetest.AfterCrash(r.t, r.store), kinds, drives...)
}

// A process can die at any moment. Whatever it leaves behind, the next one calls
// Resume if a call did not return, and the job is done once.
func TestCrashAtEveryPoint(t *testing.T) {
	t.Parallel()
	// The kind has two steps of three pieces. It stores a checkpoint after each
	// piece and counts the pieces that it did.
	const pieces = 3
	type checkpoint struct{ Write, Verify int }
	type moment struct {
		step  string
		piece int
	}
	kind := func(work map[moment]int, resumed *[]string, at func(run *job.Run, m moment) error) *jobtest.Kind {
		return &jobtest.Kind{
			Steps: []string{job.StepWrite, job.StepVerify},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				var c checkpoint
				if err := run.Load(&c); err != nil {
					return job.Outcome{}, err
				}
				n := &c.Write
				if run.Step() == job.StepVerify {
					n = &c.Verify
				}
				for {
					// Before the work, between two pieces and after all of them.
					if err := at(run, moment{run.Step(), *n}); err != nil {
						return job.Outcome{}, err
					}
					if run.PauseRequested() {
						return job.Pause(), nil
					}
					if *n == pieces {
						return job.End(), nil
					}
					work[moment{run.Step(), *n}]++
					*n++
					run.Progress(job.Amount{Files: int64(*n)}, job.Amount{Files: pieces})
					if err := run.Save(c, nil); err != nil {
						return job.Outcome{}, err
					}
				}
			},
			OnResume: func(_ context.Context, run *job.Run) (job.Outcome, error) {
				*resumed = append(*resumed, run.Step())
				return job.Continue(), nil
			},
		}
	}

	for _, request := range []string{"", "pause", "cancel"} {
		for _, step := range []string{job.StepWrite, job.StepVerify} {
			for piece := range pieces + 1 {
				t.Run(fmt.Sprintf("%s %d %s", step, piece, request), func(t *testing.T) {
					t.Parallel()
					bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
						ctx := t.Context()
						work := map[moment]int{}
						var resumed []string
						reached := make(chan struct{})
						first := start(t, storetest.New(t), one(kind(work, &resumed, func(_ *job.Run, m moment) error {
							if m != (moment{step, piece}) {
								return nil
							}
							close(reached)
							<-ctx.Done() // until the test ends
							return ctx.Err()
						})), drive)
						id := first.queue("test")
						<-reached
						jobtest.Settle()
						switch request {
						case "pause":
							first.must(first.Pause, id)
						case "cancel":
							first.must(first.Cancel, id)
						}
						jobtest.Settle()

						second := first.crash(one(kind(work, &resumed, func(*job.Run, moment) error { return nil })), drive)
						switch request {
						case "cancel":
							second.wantState(id, job.Cancelled)
							if len(resumed) != 0 {
								t.Errorf("a cancelled job was resumed in %v", resumed)
							}
							return
						case "pause":
							j := second.wantState(id, job.Paused)
							if piece > 0 && j.Progress.Done.Files != int64(piece) {
								t.Errorf("the progress is %+v, want %d pieces", j.Progress, piece)
							}
							second.must(second.Resume, id)
						}
						j := second.wantState(id, job.Done)
						if !slices.Equal(resumed, []string{step}) {
							t.Errorf("Resume was called in %v, want once in %s", resumed, step)
						}
						if stepStates(j) != "write:done verify:done" || len(work) != 2*pieces {
							t.Errorf("at the end: %s, %v", stepStates(j), work)
						}
						for m, n := range work {
							if n != 1 {
								t.Errorf("%v was done %d times", m, n)
							}
						}
					})
				})
			}
		}
	}
}

func TestCrashWhileNoStepRuns(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		resumes := 0
		kind := needsBlank()
		kind.OnResume = func(context.Context, *job.Run) (job.Outcome, error) { resumes++; return job.Continue(), nil }
		r := start(t, storetest.New(t), one(kind), drive)
		waiting, queued := r.queue("test"), r.queue("test")
		at := time.Now().Add(time.Hour)
		scheduled, err := r.Queue(t.Context(), job.Spec{Kind: "test", ScheduledAt: &at})
		if err != nil {
			t.Fatal(err)
		}
		before := r.wantState(waiting, job.Waiting)

		time.Sleep(2 * time.Minute)
		r.Stop()
		time.Sleep(2 * time.Hour) // nothing runs, and the time of the third job passes
		r = r.crash(one(kind), drive)
		after := r.wantState(waiting, job.Waiting)
		if after.Wait.Reason != job.ReasonBlankTape || !after.Wait.Since.Equal(before.Wait.Since) || !after.HoldsDrive {
			t.Errorf("after the restart, the job waits for %+v, want %+v", after.Wait, before.Wait)
		}
		r.wantState(queued, job.Queued)
		r.wantState(scheduled.ID, job.Queued)
		insertBlank(t, shelf, drive, "blank")
		time.Sleep(time.Minute)
		r.wantState(waiting, job.Done)
		r.wantState(queued, job.Done)
		r.wantState(scheduled.ID, job.Done)
		// Waiting and queued jobs have returned properly.
		if resumes != 0 {
			t.Errorf("Resume was called %d times", resumes)
		}
	})
}

// Resume itself can be interrupted, wait, stop and find that the step is over.
func TestResume(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		hang := func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			<-ctx.Done()
			return job.Outcome{}, ctx.Err()
		}
		r := start(t, storetest.New(t), one(&jobtest.Kind{OnStep: hang}), drive)
		id := r.queue("test")
		r.wantState(id, job.Running)
		r = r.crash(one(&jobtest.Kind{OnResume: hang}), drive)
		r.wantState(id, job.Running)

		answers := []job.Outcome{
			job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T008"}),
			job.Stop("The power was cut.", 7),
			job.End(job.StepVerify),
		}
		var steps []string
		r = r.crash(one(&jobtest.Kind{
			OnResume: func(context.Context, *job.Run) (job.Outcome, error) {
				out := answers[0]
				answers = answers[1:]
				return out, nil
			},
			OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
				steps = append(steps, run.Step())
				return job.End(), nil
			},
			OnLook: func(job.Record, tape.Status) (job.Sight, error) { return job.Right, nil },
		}), drive)
		if j := r.wantState(id, job.Waiting); j.Wait.Tape != "T008" {
			t.Errorf("the job waits for %+v", j.Wait)
		}
		time.Sleep(5 * time.Second)
		r.wantState(id, job.Stopped)
		r.must(r.Resume, id)
		r.wantState(id, job.Done)
		if len(answers) != 0 || !slices.Equal(steps, []string{job.StepVerify}) {
			t.Errorf("%d answers of Resume are left, and Step ran for %v", len(answers), steps)
		}
	})
}

// The drive of an interrupted job does not come back. The user can skip the job,
// and another drive continues it.
func TestRestartWithoutTheDrive(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(files()), drive)
		id := r.queue("test")
		time.Sleep(90 * time.Second)
		jobtest.Settle()
		r = r.crash(one(files()), newDrive(t, shelf, "HU2"))
		time.Sleep(time.Minute)
		if j := r.wantState(id, job.Waiting); j.Wait.Reason != job.ReasonDrive || j.Drive != "HU1" {
			t.Errorf("the job waits for %+v on %s", j.Wait, j.Drive)
		}
		r.must(r.Skip, id)
		if j := r.wantState(id, job.Running); j.Drive != "HU2" {
			t.Errorf("the job runs on %s", j.Drive)
		}
		time.Sleep(9 * time.Minute)
		r.wantState(id, job.Done)
	})
}

func TestStopLetsStepsEnd(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		slow := make(chan struct{})
		saved := 0
		st := storetest.New(t)
		r := start(t, st, one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			<-ctx.Done()
			time.Sleep(2 * time.Second) // writes the index
			return job.Outcome{}, errors.Join(run.Save("clean", nil), ctx.Err())
		}}), drive)
		id := r.queue("test")
		r.wantState(id, job.Running)
		began := time.Now()
		r.Stop()
		if d := time.Since(began).Round(time.Millisecond); d != 2*time.Second {
			t.Errorf("Stop took %s, want the 2 s of the step", d)
		}
		if strings.Contains(r.log.String(), "level=ERROR") {
			t.Errorf("stopping is an error:\n%s", r.log)
		}

		// The next process finds the checkpoint. Its step does not end in time.
		r = start(t, st, one(&jobtest.Kind{
			OnResume: func(_ context.Context, run *job.Run) (job.Outcome, error) {
				saved++
				var text string
				if err := run.Load(&text); err != nil || text != "clean" {
					t.Errorf("the checkpoint is %q, %v", text, err)
				}
				return job.Continue(), nil
			},
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) { <-slow; return job.End(), nil },
		}), drive)
		r.wantState(id, job.Running)
		began = time.Now()
		r.Stop()
		if d := time.Since(began).Round(time.Millisecond); d != 5*time.Second || saved != 1 {
			t.Errorf("Stop took %s, want the limit of 5 s; Resume ran %d times", d, saved)
		}
		if !strings.Contains(r.log.String(), "did not stop in time") {
			t.Errorf("the log does not say that a job was left behind:\n%s", r.log)
		}
		if j := r.get(id); j.State != job.Running {
			t.Errorf("the job is %s, want running, for the next process", j.State)
		}
		close(slow)
		jobtest.Settle()
	})
}

// Nothing goes on before the end of a step is stored.
func TestTheDatabaseFailsWhenAStepEnds(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var calls []string
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			Steps: []string{job.StepWrite, job.StepVerify},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				calls = append(calls, run.Step())
				return job.End(), sleep(ctx, time.Minute)
			},
		}), drive)
		id := r.queue("test")
		time.Sleep(30 * time.Second)
		// Without its steps, the job cannot be stored.
		steps := func(f func(*gen.Queries) error) {
			if err := r.store.WriteTx(t.Context(), f); err != nil {
				t.Fatal(err)
			}
		}
		steps(func(q *gen.Queries) error {
			return q.DeleteJobStepsAfter(t.Context(), gen.DeleteJobStepsAfterParams{Job: id})
		})
		time.Sleep(5 * time.Minute)
		r.wantState(id, job.Running)
		if !slices.Equal(calls, []string{job.StepWrite}) {
			t.Errorf("the engine called %v", calls)
		}
		steps(func(q *gen.Queries) error {
			for i, name := range []string{job.StepWrite, job.StepVerify} {
				if err := q.AddJobStep(t.Context(), gen.AddJobStepParams{Job: id, N: int64(i) + 1, Name: name, State: "pending"}); err != nil {
					return err
				}
			}
			return nil
		})
		time.Sleep(70 * time.Second)
		r.wantState(id, job.Done)
		if !slices.Equal(calls, []string{job.StepWrite, job.StepVerify}) {
			t.Errorf("the engine called %v", calls)
		}
	})
}

// A checkpoint and other changes of the catalog are stored together or not at all.
func TestSaveWithOtherChanges(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		full := errors.New("no")
		set := func(value string, err error) func(context.Context, *gen.Queries) error {
			return func(ctx context.Context, q *gen.Queries) error {
				return errors.Join(q.SetSetting(ctx, gen.SetSettingParams{Key: "k", Value: value}), err)
			}
		}
		r := start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			if err := run.Save(1, set("one", nil)); err != nil {
				return job.Outcome{}, err
			}
			if err := run.Save(2, set("two", full)); !errors.Is(err, full) {
				t.Errorf("Save = %v", err)
			}
			var n int
			err := run.Load(&n)
			if n != 1 {
				t.Errorf("the checkpoint is %d, want 1", n)
			}
			return job.End(), errors.Join(err, run.SetTapes("T008", "T010"), run.SetTapeCount(2, 3), run.Log("%d files", 3))
		}}), drive)
		id := r.queue("test")
		if j := r.wantState(id, job.Done); !slices.Equal(j.Tapes, []string{"T008", "T010"}) {
			t.Errorf("the job has the tapes %v", j.Tapes)
		} else if j.TapeIndex != 2 || j.TapeCount != 3 || !slices.Equal(j.PresentTapes(), []string{"T010"}) {
			t.Errorf("the job is at tape %d of %d, %v", j.TapeIndex, j.TapeCount, j.PresentTapes())
		}
		settings, err := r.store.Read().ListSettings(t.Context())
		if err != nil || len(settings) != 1 || settings[0].Value != "one" {
			t.Errorf("stored %v, %v, want only the first change", settings, err)
		}
		lines, err := r.Log(t.Context(), id)
		if err != nil || len(lines) != 3 || lines[1].Text != "3 files" {
			t.Errorf("the log is %v, %v", lines, err)
		}
	})
}

// What waits for the tape has a speed of its own. It is there only while the kind says it, and is gone with the
// step, as the news that the NAS is quiet.
func TestBuffered(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var quiet time.Time
		r := start(t, storetest.New(t), one(&jobtest.Kind{Steps: []string{job.StepWrite, job.StepVerify}, OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			if run.Step() == job.StepWrite {
				run.Progress(job.Amount{}, job.Amount{Bytes: 10_000})
				for i := range int64(60) {
					run.Buffered(&job.Buffer{Arrived: i * 100, Waiting: i * 100, Room: 20_000, Starts: 7000})
					if err := sleep(ctx, time.Second); err != nil {
						return job.Outcome{}, err
					}
				}
				quiet = time.Now()
				run.Quiet(quiet)
				run.Advance(job.Amount{Bytes: 3000})
				run.Advance(job.Amount{Bytes: 2000}) // never less
				run.Buffered(&job.Buffer{Arrived: 12_000, Waiting: 9000, Room: 20_000, Runs: true})
				err := sleep(ctx, time.Minute)
				run.Buffered(nil)
				run.Quiet(time.Time{})
				return job.End(), err
			}
			return job.End(), sleep(ctx, time.Minute)
		}}), drive)
		id := r.queue("test")
		time.Sleep(50*time.Second + time.Millisecond)
		jobtest.Settle()
		j := r.get(id)
		if b := j.Buffer; b == nil || b.Rate < 95 || b.Rate > 105 || j.Progress.Rate != 0 || !j.Quiet.IsZero() {
			t.Fatalf("while files arrive: %+v, %+v", b, j.Progress)
		}
		if in, ok := j.Buffer.StartsIn(); !ok || in < 19*time.Second || in > 23*time.Second {
			t.Errorf("the tape starts in %s, %v", in, ok)
		}
		time.Sleep(20 * time.Second)
		jobtest.Settle()
		j = r.get(id)
		if b := j.Buffer; b == nil || b.Arrived != 10_000 || !j.Quiet.Equal(quiet) || j.Progress.Done.Bytes != 3000 {
			t.Errorf("with more than was planned: %+v, %+v, quiet since %v", b, j.Progress, j.Quiet)
		}
		if _, ok := j.Buffer.StartsIn(); ok {
			t.Error("the tape runs, and still starts")
		}
		time.Sleep(time.Minute)
		jobtest.Settle()
		if j = r.get(id); j.Buffer != nil || !j.Quiet.IsZero() {
			t.Errorf("after the step: %+v, %v", j.Buffer, j.Quiet)
		}
		time.Sleep(2 * time.Minute)
	})
}

func TestProgressIsStoredFromTimeToTime(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		r := start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			for i := range int64(1000) {
				run.Progress(job.Amount{Bytes: i}, job.Amount{Bytes: 1000})
				run.Detail(fmt.Sprintf("file %d", i))
				if err := sleep(ctx, time.Second); err != nil {
					return job.Outcome{}, err
				}
			}
			return job.End(), nil
		}}), drive)
		id := r.queue("test")
		time.Sleep(100 * time.Second)
		jobtest.Settle()
		if j := r.get(id); j.Progress.Done.Bytes < 99 || j.Steps[0].Detail != fmt.Sprintf("file %d", j.Progress.Done.Bytes) {
			t.Errorf("the job shows %+v, %q", j.Progress, j.Steps[0].Detail)
		}
		r = r.crash(one(&jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			return job.End(), sleep(ctx, time.Hour)
		}}))
		// No drive, so it only waits, and does not say that it works.
		if j := r.wantState(id, job.Waiting); j.Progress.Done.Bytes < 60 || j.Progress.Rate != 0 || j.Steps[0].Detail != "" {
			t.Errorf("after the crash, the job shows %+v, %q", j.Progress, j.Steps[0].Detail)
		}
	})
}

// Many users do what they like while two drives work. The table of transitions
// and the index on the drives would turn a mistake into an error.
func TestManyActionsAtOnce(t *testing.T) {
	t.Parallel()
	for seed := range uint64(2) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				shelf := newShelf(t)
				var mu sync.Mutex
				onDrive, ended := map[string]int64{}, map[int64]int{}
				r := start(t, storetest.New(t), one(&jobtest.Kind{
					Steps: []string{job.StepPlan, job.StepWrite, job.StepVerify},
					OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
						serial := run.Drive().Info().Serial
						mu.Lock()
						if other, busy := onDrive[serial]; busy {
							t.Errorf("drive %s runs the jobs %d and %d", serial, other, run.ID)
						}
						onDrive[serial] = run.ID
						mu.Unlock()
						defer func() { mu.Lock(); delete(onDrive, serial); mu.Unlock() }()
						for range rand.N(5) {
							if run.PauseRequested() {
								return job.Pause(), nil
							}
							if err := sleep(ctx, rand.N(3*time.Second)); err != nil {
								return job.Outcome{}, err
							}
						}
						switch rand.N(8) {
						case 0:
							return job.WaitFor(job.Wait{Reason: job.ReasonTape}), nil
						case 1:
							return job.Stop("Help!", 0), nil
						}
						return job.End(), nil
					},
					OnLook: func(job.Record, tape.Status) (job.Sight, error) { return job.Sight(rand.N(3)), nil },
					OnCleanup: func(rec job.Record) error {
						mu.Lock()
						defer mu.Unlock()
						ended[rec.ID]++
						return nil
					},
				}), newDrive(t, shelf, "HU1"), newDrive(t, shelf, "HU2"))

				const jobs = 12
				for range jobs {
					r.queue("test")
				}
				ctx := t.Context()
				var users sync.WaitGroup
				for user := range uint64(4) {
					users.Go(func() {
						random := rand.New(rand.NewPCG(seed, user))
						for range 60 {
							id := 1 + random.Int64N(jobs)
							var err error
							switch random.IntN(12) {
							case 0:
								_, err = r.Cancel(ctx, id)
							case 1, 2:
								_, err = r.Pause(ctx, id)
							case 3, 4, 5, 6:
								_, err = r.Resume(ctx, id)
							case 7, 8:
								_, err = r.Skip(ctx, id)
							case 9:
								_, err = r.Move(ctx, id, []job.Direction{job.ToFront, job.Up, job.Down}[random.IntN(3)])
							default:
								_, err = r.List(ctx, nil, paging.Request{Limit: 5})
							}
							if _, ok := errors.AsType[*fault.Error](err); err != nil && !ok {
								t.Errorf("job %d: %v", id, err)
							}
							// Often at the same moment as another user.
							time.Sleep(time.Duration(random.IntN(4)) * time.Second)
						}
					})
				}
				users.Wait()

				// Somebody puts everything right, and all jobs end.
				for range 200 {
					page, err := r.List(ctx, []job.State{job.Paused, job.Stopped}, paging.Request{Limit: 100})
					if err != nil {
						t.Fatal(err)
					}
					for _, j := range page.Items {
						r.must(r.Resume, j.ID)
					}
					time.Sleep(20 * time.Second)
				}
				jobtest.Settle()
				mu.Lock()
				defer mu.Unlock()
				for id := range int64(jobs) {
					j := r.get(id + 1)
					if !j.State.Finished() || j.State == job.Failed {
						t.Errorf("job %d is %s: %+v", j.ID, j.State, j)
					}
					if want := min(1, len(j.Drive)); ended[j.ID] != want {
						t.Errorf("job %d on drive %q was cleaned up %d times", j.ID, j.Drive, ended[j.ID])
					}
				}
				if log := r.log.String(); strings.Contains(log, "level=ERROR") || strings.Contains(log, "level=WARN") {
					t.Errorf("the log has errors:\n%.3000s", log)
				}
			})
		})
	}
}

// A kind decides in the transaction that adds a job whether it may be added, so
// of many requests at the same time only one passes.
func TestAKindRefusesAJob(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var seen atomic.Int64
		r := start(t, storetest.New(t), map[string]job.Kind{
			"test": &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
				return job.End(), sleep(ctx, time.Hour)
			}},
			"single": &jobtest.Kind{OnDescribe: func(json.RawMessage) (job.Description, error) {
				return job.Description{
					Title: "Single", Access: job.ReadTape, Drive: "HU1", Steps: []string{job.StepWrite},
					Refuse: func(unfinished []job.Job) error {
						seen.Add(1)
						for _, j := range unfinished {
							if j.Kind == "single" && j.OnlyDrive == "HU1" && len(j.Steps) == 1 {
								return fault.New(fault.Conflict, "Job %d is there already.", j.ID)
							}
						}
						return nil
					},
				}, nil
			}},
		}, drive)
		running := r.queue("test")
		r.wantState(running, job.Running)

		added := make(chan error, 10)
		for range cap(added) {
			go func() {
				_, err := r.Queue(t.Context(), job.Spec{Kind: "single"})
				added <- err
			}()
		}
		passed := 0
		for range cap(added) {
			err := <-added
			if f, ok := errors.AsType[*fault.Error](err); err != nil && (!ok || f.Message != "Job 2 is there already.") {
				t.Errorf("Queue = %v", err)
			}
			if err == nil {
				passed++
			}
		}
		if passed != 1 || seen.Load() != int64(cap(added)) {
			t.Errorf("%d of %d jobs were added, and Refuse was called %d times", passed, cap(added), seen.Load())
		}
		// A finished job does not count.
		r.must(r.Cancel, 2)
		if _, err := r.Queue(t.Context(), job.Spec{Kind: "single"}); err != nil {
			t.Errorf("after the first one was cancelled: %v", err)
		}
	})
}

// A dry run has the description and the refusal of the real job, and leaves no trace. And
// whoever adds a job can look once more in the transaction that adds it.
func TestDryRunAndStill(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, _ *fake.Drive) {
		k := &keeper{}
		r := start(t, storetest.New(t), one(k))
		d, err := r.DryRun(t.Context(), job.Spec{Kind: "test"})
		if err != nil || d.Title != "Keep" {
			t.Errorf("the dry run is %+v, %v", d, err)
		}
		if _, err := r.DryRun(t.Context(), job.Spec{Kind: "other"}); err == nil || explain(err).Code != fault.BadRequest {
			t.Errorf("a dry run of an unknown kind: %v", err)
		}
		changed := fault.New(fault.Conflict, "It has changed.")
		still := func(context.Context, *gen.Queries) error { return changed }
		if _, err := r.Queue(t.Context(), job.Spec{Kind: "test", Still: still}); !errors.Is(err, changed) {
			t.Errorf("Queue = %v", err)
		}
		if page, err := r.List(t.Context(), nil, paging.Request{Limit: 10}); err != nil || len(page.Items) != 0 || k.committed.Load() != 0 {
			t.Errorf("there are %+v, %v, and the kind keeps something for %d", page.Items, err, k.committed.Load())
		}
		if id := r.queue("test"); id != 1 {
			t.Errorf("the first job is %d", id)
		}
	})
}

// keeper is a kind that keeps a setting with the name of each job until the job ends.
type keeper struct {
	jobtest.Kind
	refuse    error // Added returns it after it has stored something
	committed atomic.Int64
	ended     []string // the calls of Ended. The transactions come one after the other.
}

func (k *keeper) Describe(context.Context, json.RawMessage) (job.Description, error) {
	return job.Description{
		Title: "Keep", Access: job.ReadTape, Steps: []string{job.StepWrite}, Tapes: []string{"T001"},
		Added: func(ctx context.Context, q *gen.Queries, id int64) ([]string, func(), error) {
			err := q.SetSetting(ctx, gen.SetSettingParams{Key: fmt.Sprint("job ", id), Value: "kept"})
			return []string{fmt.Sprint("T00", id+1)}, func() { k.committed.Add(1) }, errors.Join(err, k.refuse)
		},
	}, nil
}

func (k *keeper) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	k.ended = append(k.ended, fmt.Sprintf("%d %s", ended.ID, ended.State))
	return func() { k.committed.Add(-1) }, q.DeleteSetting(ctx, fmt.Sprint("job ", ended.ID))
}

// What a kind stores together with a job is there as long as the job is, however it ends.
func TestAKindKeepsSomethingForAJob(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		k := &keeper{}
		k.OnStep = func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			if run.ID == 2 {
				return job.Outcome{}, errors.New("broken")
			}
			return job.End(), sleep(ctx, time.Hour)
		}
		r := start(t, storetest.New(t), one(k), drive)
		want := func(when string, keys ...string) {
			t.Helper()
			all, err := r.store.Read().ListSettings(t.Context())
			var got []string
			for _, s := range all {
				got = append(got, s.Key)
			}
			if err != nil || !slices.Equal(got, keys) || k.committed.Load() != int64(len(keys)) {
				t.Errorf("%s: %v are kept, and %d are committed, want %v; %v", when, got, k.committed.Load(), keys, err)
			}
		}
		for range 5 {
			r.queue("test")
		}
		if j := r.wantState(1, job.Running); !slices.Equal(j.Tapes, []string{"T002"}) {
			t.Errorf("the tapes are %v, want what Added returned", j.Tapes)
		}
		want("queued", "job 1", "job 2", "job 3", "job 4", "job 5")
		k.refuse = fault.New(fault.Conflict, "no")
		if _, err := r.Queue(t.Context(), job.Spec{Kind: "test"}); !errors.Is(err, k.refuse) {
			t.Errorf("Queue = %v", err)
		}
		want("refused", "job 1", "job 2", "job 3", "job 4", "job 5")
		if err := r.Remove(t.Context(), 5); err != nil {
			t.Error(err)
		}
		want("removed", "job 1", "job 2", "job 3", "job 4")
		r.must(r.Cancel, 4)
		want("cancelled before it began", "job 1", "job 2", "job 3")
		time.Sleep(time.Hour)
		r.wantState(1, job.Done)
		r.wantState(2, job.Failed)
		r.wantState(3, job.Running)
		want("done and failed", "job 3")
		r.must(r.Cancel, 3)
		r.wantState(3, job.Cancelled)
		want("cancelled")
		if want := []string{"5 cancelled", "4 cancelled", "1 done", "2 failed", "3 cancelled"}; !slices.Equal(k.ended, want) {
			t.Errorf("Ended was called with %q, want %q", k.ended, want)
		}
	})
}

// A job follows a change of what there is to do until it has begun with its items.
func TestFollow(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var k *jobtest.Kind
		describe := func(title string, steps ...string) job.Description {
			return job.Description{
				Title: title, Access: job.WriteNewTape, Steps: steps, Total: job.Amount{Bytes: 100}, Items: []int64{7, 8},
				Added: func(context.Context, *gen.Queries, int64) ([]string, func(), error) {
					return []string{title + "'s tape"}, nil, nil
				},
			}
		}
		next, nextErr := describe("small", job.StepWrite), error(nil)
		next.Total.Bytes, next.Items = 40, []int64{9}
		fixed := make(chan struct{})
		k = &jobtest.Kind{
			OnDescribe: func(json.RawMessage) (job.Description, error) {
				return describe("large", job.StepPlan, job.StepWrite), nil
			},
			OnFollow: func(json.RawMessage) (job.Description, error) { return next, nextErr },
			OnLook:   func(job.Record, tape.Status) (job.Sight, error) { return job.NotYet, nil },
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				if run.ID == 1 {
					return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape}), nil
				}
				select {
				case <-fixed:
					err := run.Save(nil, func(ctx context.Context, q *gen.Queries) error { return run.SetItems(ctx, q, []int64{5}, true) })
					return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape}), err
				case <-ctx.Done():
					return job.Outcome{}, ctx.Err()
				}
			},
		}
		r := start(t, storetest.New(t), one(k), drive)
		for range 4 {
			r.queue("test")
		}
		jobtest.Settle()
		want := func(id int64, want string) {
			t.Helper()
			jobtest.Settle()
			j := r.get(id)
			var items []int64
			rows, err := r.store.Read().ListJobItems(t.Context(), gen.ListJobItemsParams{Job: id, Limit: 10})
			for _, row := range rows {
				items = append(items, row.Item)
			}
			if got := fmt.Sprint(j.State, " ", j.Title, " ", j.Progress.Total.Bytes, " ", j.Tapes, " ", len(j.Steps), " ", items); got != want || err != nil {
				t.Errorf("job %d is %q, want %q; %v", id, got, want, err)
			}
		}
		follow := func(id int64, want bool) {
			t.Helper()
			if left, err := r.Follow(t.Context(), id); left != want || err != nil {
				t.Errorf("Follow(%d) = %v, %v", id, left, err)
			}
		}
		want(1, "waiting large 100 [large's tape] 2 [7 8]")
		want(2, "queued large 100 [large's tape] 2 [7 8]")
		follow(1, true)
		follow(2, true)
		want(1, "waiting small 40 [large's tape] 2 [9]") // it has its tape
		want(2, "queued small 40 [small's tape] 1 [9]")
		want(3, "queued large 100 [large's tape] 2 [7 8]")

		nextErr = fault.New(fault.Conflict, "no drive")
		if left, err := r.Follow(t.Context(), 2); left || !errors.Is(err, nextErr) {
			t.Errorf("Follow = %v, %v", left, err)
		}
		want(2, "queued small 40 [small's tape] 1 [9]")

		nextErr = job.ErrNothingLeft
		follow(3, false)
		if _, err := r.Get(t.Context(), 3); err == nil {
			t.Error("a job with nothing left is still in the queue")
		}
		follow(1, false)
		want(1, "cancelled small 40 [large's tape] 2 []")
		if lines, err := r.Log(t.Context(), 1); err != nil || !strings.Contains(fmt.Sprint(lines), "Nothing is left to write") {
			t.Errorf("the log is %v, %v", lines, err)
		}
		follow(1, false)

		// Its drive is free now, and the next one is at work.
		want(2, "running small 40 [small's tape] 1 [9]")
		follow(2, true)
		close(fixed)
		want(2, "waiting small 40 [small's tape] 1 [5]")
		follow(2, true)
		want(2, "waiting small 40 [small's tape] 1 [5]")
		follow(4, false)
		if _, err := r.Follow(t.Context(), 99); err == nil {
			t.Error("a job that does not exist follows")
		}
	})
}

// A job has a list of items, and what a transaction finds out goes into its checkpoint.
func TestItemsOfAJob(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		r = start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			var c struct{ Count int }
			// A page says from this moment on that no choice changes the list.
			if r.get(run.ID).ItemsFixed {
				t.Error("the job has a list before it has made one")
			}
			sub := r.bus.Subscribe()
			defer sub.Close()
			for _, items := range [][]int64{{9, 8}, {70, 50, 60}} { // the second list replaces the first one
				err := run.Save(&c, func(ctx context.Context, q *gen.Queries) error {
					c.Count = len(items)
					return run.SetItems(ctx, q, items, true)
				})
				if err != nil {
					return job.Outcome{}, err
				}
			}
			if len(sub.C) != 2 || !r.get(run.ID).ItemsFixed {
				t.Errorf("%d events for two lists, and the job is %+v", len(sub.C), r.get(run.ID))
			}
			c.Count = 0
			err := run.Load(&c)
			first, err1 := run.Items(t.Context(), 0, 2)
			rest, err2 := run.Items(t.Context(), 2, 2)
			if c.Count != 3 || !slices.Equal(first, []int64{70, 50}) || !slices.Equal(rest, []int64{60}) {
				t.Errorf("%d items: %v, %v", c.Count, first, rest)
			}
			return job.End(), errors.Join(err, err1, err2, run.SetTitle("Three items"))
		}}), drive)
		id := r.queue("test")
		if j := r.wantState(id, job.Done); j.Title != "Three items" {
			t.Errorf("the title is %q", j.Title)
		}
	})
}

// The rate that a step has measured is there at once and stays in the history.
func TestTheRateOfAStep(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		st := storetest.New(t)
		r := start(t, st, one(&jobtest.Kind{
			Steps: []string{job.StepWrite, job.StepVerify, job.StepFinalize},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				switch run.Step() {
				case job.StepWrite:
					run.Measured(140e6)
					return job.End(), sleep(ctx, time.Minute)
				case job.StepVerify:
					run.Measured(150e6)
				}
				return job.End(), nil
			},
		}), drive)
		id := r.queue("test")
		rates := func(want ...int64) {
			t.Helper()
			jobtest.Settle()
			var got []int64
			for _, s := range r.get(id).Steps {
				got = append(got, s.Rate)
			}
			if !slices.Equal(got, want) {
				t.Errorf("the steps have the rates %v, want %v", got, want)
			}
		}
		rates(140e6, 0, 0)
		time.Sleep(2 * time.Minute)
		r.wantState(id, job.Done)
		rates(140e6, 150e6, 0)
	})
}

// A step that could not do what it should says so for good, and the job goes on.
func TestAStepEndsWithAWarning(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		st := storetest.New(t)
		r := start(t, st, one(&jobtest.Kind{
			Steps: []string{job.StepSummary, job.StepWrite},
			OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
				if run.Step() == job.StepSummary {
					run.Detail("asking")
					return job.EndWithWarning("It does not answer."), nil
				}
				return job.End(), nil
			},
		}), drive)
		id := r.queue("test")
		j := r.wantState(id, job.Done)
		if s := j.Steps[0]; s.State != job.StepDone || !s.Warning || s.Detail != "It does not answer." {
			t.Errorf("the step is %+v", s)
		}
		if j.Steps[1].Warning {
			t.Error("the next step has a warning too")
		}
		lines, err := r.Log(t.Context(), id)
		if err != nil || !slices.ContainsFunc(lines, func(l job.LogLine) bool { return l.Text == "Warning: It does not answer." }) {
			t.Errorf("the log has %v, %v", lines, err)
		}
	})
}

// The page about a collection finds its newest job of a kind, whatever its state.
func TestTheLastJobOfACollection(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		kind := &jobtest.Kind{OnDescribe: func(params json.RawMessage) (job.Description, error) {
			var collection string
			err := json.Unmarshal(params, &collection)
			return job.Description{Title: "Test", Collection: collection, Access: job.ReadTape, Steps: []string{job.StepWrite}}, err
		}}
		r := start(t, storetest.New(t), one(kind), drive)
		at := time.Now().Add(time.Hour)
		queue := func(collection string) int64 {
			params, _ := json.Marshal(collection)
			j, err := r.Queue(t.Context(), job.Spec{Kind: "test", Params: params, ScheduledAt: &at})
			if err != nil {
				t.Fatal(err)
			}
			return j.ID
		}
		if j, err := r.Last(t.Context(), "test", "a"); j != nil || err != nil {
			t.Errorf("before any job, the last one is %+v, %v", j, err)
		}
		queue("a")
		queue("b")
		last := queue("a")
		queue("")
		if j, err := r.Last(t.Context(), "test", "a"); err != nil || j == nil || j.ID != last || j.State != job.Scheduled || j.Collection != "a" {
			t.Errorf("the last job is %+v, %v; want %d", j, err, last)
		}
		if j, err := r.Last(t.Context(), "other", "a"); j != nil || err != nil {
			t.Errorf("the last job of another kind is %+v, %v", j, err)
		}
	})
}

// A kind that does not count its tapes says which of them it uses. The others stay tapes of the job.
func TestTheTapesInUse(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		r = start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			look := func(when string, want ...string) {
				if j := r.get(run.ID); !slices.Equal(j.TapesInUse(), want) || !slices.Equal(j.PresentTapes(), j.Tapes) || len(j.Tapes) != 2 {
					t.Errorf("%s, the job uses %v of %v", when, j.TapesInUse(), j.Tapes)
				}
			}
			if err := run.SetTapes("T001", "T101"); err != nil {
				return job.Outcome{}, err
			}
			look("before it says anything", "T001", "T101")
			for _, uses := range [][]string{{"T001"}, {"T001"}, {"T001", "T101"}, {"T101"}} {
				if err := run.SetPresent(uses...); err != nil {
					return job.Outcome{}, err
				}
				look("afterwards", uses...)
			}
			return job.End(), nil
		}}), drive)
		id := r.queue("test")
		r.wantState(id, job.Done)
		if j := r.get(id); !slices.Equal(j.TapesInUse(), []string{"T101"}) {
			t.Errorf("at the end, the job uses %v", j.TapesInUse())
		}
	})
}

// The engine stores the tapes that a Presenter uses together with the step. In each call, they are right
// before the kind has said anything, and what it says there holds until the step is over.
func TestPresenter(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		look := func(when string, id int64, want ...string) {
			if j := r.get(id); !slices.Equal(j.TapesInUse(), want) {
				t.Errorf("%s, the job uses %v, want %v", when, j.TapesInUse(), want)
			}
		}
		kind := jobtest.Presenter{
			Kind: &jobtest.Kind{
				OnDescribe: func(json.RawMessage) (job.Description, error) {
					return job.Description{Title: "Test", Access: job.ReadTape, Tapes: []string{"T001", "T002", "T101"}, Steps: []string{job.StepRead, job.StepWrite, job.StepVerify}}, nil
				},
				OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
					var done string
					if err := run.Load(&done); err != nil {
						return job.Outcome{}, err
					}
					switch run.Step() {
					case job.StepRead:
						look("at the first call", run.ID, "T001")
						if err := run.SetPresent("T002"); err != nil {
							return job.Outcome{}, err
						}
						err := run.Save("read", nil)
						look("before the end of read", run.ID, "T002")
						return job.End(), err
					case job.StepWrite:
						look("at the begin of write", run.ID, "T101")
						// The engine has changed what is stored, so this is a change too.
						if err := run.SetPresent("T002"); err != nil {
							return job.Outcome{}, err
						}
						look("in write", run.ID, "T002")
						return job.End(), run.Save("broken", nil)
					}
					look("without an answer of the kind", run.ID, "T002")
					return job.End(), nil
				},
			},
			OnPresent: func(r job.Record, tapes []string, two bool) ([]string, error) {
				var done string
				if err := r.Load(&done); err != nil || two {
					return nil, fmt.Errorf("two is %v, %w", two, err)
				}
				switch done {
				case "":
					return tapes[:1], nil
				case "read":
					return tapes[2:], nil
				}
				panic("broken")
			},
		}
		r = start(t, storetest.New(t), one(kind), drive)
		id := r.queue("test")
		r.wantState(id, job.Done)
		look("at the end", id, "T002")
	})
}

// The tapes and the place among them change at once, so nobody ever reads the new list with the old place.
func TestSetTapesAt(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		r = start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			if err := run.SetTapesAt(1, 2, "T001"); err != nil {
				return job.Outcome{}, err
			}
			ended, looked := make(chan struct{}), make(chan int)
			go func() {
				n := 0
				defer func() { looked <- n }()
				for {
					select {
					case <-ended:
						return
					default:
					}
					j, err := r.Get(ctx, run.ID)
					if err != nil || len(j.Tapes) != j.TapeIndex {
						t.Errorf("the job is at tape %d of %v, %v", j.TapeIndex, j.Tapes, err)
						return
					}
					n++
				}
			}()
			var err error
			for i := range 200 {
				err = errors.Join(err, run.SetTapesAt(1+i%2, 2, []string{"T001", "T002"}[:1+i%2]...))
			}
			close(ended)
			if n := <-looked; n == 0 {
				t.Error("nobody has looked in between")
			}
			return job.End(), err
		}}), drive)
		id := r.queue("test")
		r.wantState(id, job.Done)
		if j := r.get(id); !slices.Equal(j.PresentTapes(), []string{"T002"}) || j.TapeIndex != 2 || j.TapeCount != 2 {
			t.Errorf("the job is at %v, tape %d of %d", j.PresentTapes(), j.TapeIndex, j.TapeCount)
		}
	})
}

// CountTapes stores the tapes and the place together, so nobody sees one without the other.
func TestCountTapes(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		var r *rig
		r = start(t, storetest.New(t), one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			for _, tt := range []struct {
				done, left   []string
				want         string
				index, count int
			}{
				{nil, []string{"T002", "T001"}, "T002", 1, 2},
				{nil, []string{"T001", "T002"}, "T001", 1, 2},
				{[]string{"T001"}, []string{"T002"}, "T002", 2, 2},
				{[]string{"T001", "T002"}, nil, "T002", 2, 2},
			} {
				for range 2 {
					if err := run.CountTapes(tt.done, tt.left); err != nil {
						return job.Outcome{}, err
					}
				}
				j, err := r.Get(ctx, run.ID)
				if err != nil {
					return job.Outcome{}, err
				}
				if !slices.Equal(j.PresentTapes(), []string{tt.want}) || j.TapeIndex != tt.index || j.TapeCount != tt.count {
					t.Errorf("after %v and %v, the job is at %v, tape %d of %d", tt.done, tt.left, j.PresentTapes(), j.TapeIndex, j.TapeCount)
				}
			}
			return job.End(), nil
		}}), drive)
		r.wantState(r.queue("test"), job.Done)
	})
}
