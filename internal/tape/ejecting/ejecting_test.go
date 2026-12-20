package ejecting_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ejecting"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

const serial = "HU1"

// device is the drive. It can refuse to give out a tape.
type device struct {
	*fake.Drive
	mu     sync.Mutex
	jammed error
	asked  int // how often somebody has wanted the tape out
}

func (d *device) jam(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.jammed = err
}

func (d *device) ejects() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.asked
}

func (d *device) Eject() error {
	d.mu.Lock()
	d.asked++
	err := d.jammed
	d.mu.Unlock()
	if err != nil {
		return err
	}
	return d.Drive.Eject()
}

// registry calls before right before the ejector reserves the drive, and during when nobody
// else can get it any more.
type registry struct {
	*drives.Registry
	before, during once
	replaced       atomic.Bool // the drive has lost its role
}

// once is a function that another goroutine calls, at most one time.
type once struct{ f atomic.Pointer[func()] }

func (o *once) set(f func()) { o.f.Store(&f) }

func (o *once) call() {
	if f := o.f.Swap(nil); f != nil {
		(*f)()
	}
}

func (r *registry) List() []drives.Drive {
	all := r.Registry.List()
	if r.replaced.Load() {
		all[0].Role, all[0].State = "", drives.StateNew
	}
	return all
}

func (r *registry) EjectIf(ctx context.Context, serial, stay string, allow func(context.Context) (bool, error)) (bool, error) {
	r.before.call()
	return r.Registry.EjectIf(ctx, serial, stay, func(ctx context.Context) (bool, error) {
		ok, err := allow(ctx)
		r.during.call()
		return ok, err
	})
}

type rig struct {
	t     *testing.T
	shelf *fake.Shelf
	drive *device
	store *store.Store

	mu      sync.Mutex
	numbers map[string]string // by the UUID of the volume
	minutes int
	setUp   bool

	// These are new after each start.
	bus      *events.Bus
	registry *registry
	engine   *job.Engine
	ejector  *ejecting.Ejector
	stop     func()
}

// with runs f in a bubble with a drive, an engine and an ejector that waits for some minutes.
func with(t *testing.T, minutes int, f func(t *testing.T, r *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, minutes: minutes, setUp: true, numbers: map[string]string{}, store: storetest.New(t)}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
		r.must(err)
		r.drive = &device{Drive: drive}
		r.start()
		defer func() { r.stop() }()
		f(t, r)
	})
}

// start is the start of a process.
func (r *rig) start() {
	r.t.Helper()
	log := slog.New(slog.DiscardHandler)
	r.bus = events.New()
	opened, err := drives.Open(r.t.Context(), log, r.store, r.bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.drive}, nil })
	r.must(err)
	opened.Recognize(func(context.Context, []string) (map[string]string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return maps.Clone(r.numbers), nil
	})
	r.registry = &registry{Registry: opened}
	r.ejector = ejecting.New(ejecting.Config{
		Log: log, Store: r.store, Bus: r.bus, Drives: r.registry,
		Settings: func(context.Context) (config.Settings, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			var s config.Settings
			s.Drives.EjectAfterMinutes.Value = r.minutes
			return s, nil
		},
		Ready: func(context.Context) (bool, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.setUp, nil
		},
	})
	opened.AnnounceEjects(r.ejector.Leaving)
	r.engine = job.New(job.Config{Log: log, Store: r.store, Bus: r.bus, Drives: opened, Explain: func(err error) *fault.Error {
		return &fault.Error{Code: fault.Internal, Message: err.Error()}
	}})
	// works needs a tape for as long as its parameter says, and asks for one if there is none.
	r.engine.Register("works", &jobtest.Kind{
		OnDescribe: func(params json.RawMessage) (job.Description, error) {
			var p work
			err := json.Unmarshal(params, &p)
			return job.Description{Title: "Works", Tapes: p.Tapes, Access: job.AppendToTape, Steps: []string{job.StepWrite}}, err
		},
		OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
			var p work
			if err := run.Params(&p); err != nil {
				return job.Outcome{}, err
			}
			if in, err := tape.Inside(ctx, run.Drive()); in == nil || err != nil {
				return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}), err
			}
			for end := time.Now().Add(p.For); time.Now().Before(end) && ctx.Err() == nil; {
				if run.PauseRequested() {
					return job.Pause(), nil
				}
				select {
				case <-time.After(10 * time.Second):
				case <-ctx.Done():
				}
			}
			return job.End(), ctx.Err()
		},
		OnLook: func(_ job.Record, s tape.Status) (job.Sight, error) {
			if s.Tape != nil {
				return job.Right, nil
			}
			return job.NotYet, nil
		},
	})
	ctx, cancel := context.WithCancel(r.t.Context())
	var running sync.WaitGroup
	running.Go(func() { opened.Run(ctx) })
	running.Go(func() { r.ejector.Run(ctx) })
	r.must(r.engine.Start(ctx))
	r.stop = func() {
		cancel()
		r.engine.Stop()
		running.Wait()
	}
	r.wait(10 * time.Second)
}

type work struct {
	For   time.Duration
	Tapes []string
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func codeOf(err error) fault.Code {
	f, ok := errors.AsType[*fault.Error](err)
	if !ok {
		return ""
	}
	return f.Code
}

func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

// set changes the setting as the application does.
func (r *rig) set(minutes int) {
	r.mu.Lock()
	r.minutes = minutes
	r.mu.Unlock()
	r.ejector.Wake()
	jobtest.Settle()
}

// insert puts in a new tape with a number, or without one a blank one, and waits until it is
// loaded.
func (r *rig) insert(number string) *fake.Tape {
	r.t.Helper()
	opts := fake.TapeOptions{Generation: 5}
	if number != "" {
		opts.Content = tape.ContentVolume
	}
	tp, err := r.shelf.AddTape(opts)
	r.must(err)
	r.put(tp)
	if in := r.loaded(); number != "" {
		r.mu.Lock()
		r.numbers[in.Cartridge.Volume.UUID] = number
		r.mu.Unlock()
	}
	return tp
}

func (r *rig) put(tp *fake.Tape) {
	r.t.Helper()
	r.must(r.drive.Insert(tp))
	r.wait(30 * time.Second)
	if r.loaded() == nil {
		r.t.Fatal("the tape is not in the drive")
	}
}

func (r *rig) loaded() *drives.Loaded {
	r.t.Helper()
	d, err := r.registry.Get(serial)
	r.must(err)
	return d.Loaded
}

func (r *rig) add(spec job.Spec, p work) int64 {
	r.t.Helper()
	content, err := json.Marshal(p)
	r.must(err)
	spec.Kind, spec.Params = "works", content
	j, err := r.engine.Queue(r.t.Context(), spec)
	r.must(err)
	return j.ID
}

func (r *rig) wantState(when string, id int64, want job.State) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	if j.State != want {
		r.t.Fatalf("%s: the job is %s, want %s", when, j.State, want)
	}
	return j
}

// wantIn says that the tape is in the drive, and when it comes out. 0 is never.
func (r *rig) wantIn(when string, in time.Duration) {
	r.t.Helper()
	l := r.loaded()
	if l == nil {
		r.t.Fatalf("%s: the drive is empty", when)
	}
	if l.Leaving.Kept || l.Leaving.Stuck {
		r.t.Fatalf("%s: %+v", when, l.Leaving)
	}
	got := time.Duration(0)
	if at := l.Leaving.At; !at.IsZero() {
		got = time.Until(at)
	}
	// The registry notices everything some seconds later.
	if (got == 0) != (in == 0) || (got-in).Abs() > 15*time.Second {
		r.t.Fatalf("%s: it comes out in %v, want %v", when, got, in)
	}
}

// wantOut says that the drive is empty, and what the user has to know.
func (r *rig) wantOut(when string, want ...ejecting.Ejection) {
	r.t.Helper()
	if l := r.loaded(); l != nil {
		r.t.Fatalf("%s: the drive has %+v", when, l)
	}
	r.wantTold(when, want...)
}

func (r *rig) wantTold(when string, want ...ejecting.Ejection) {
	r.t.Helper()
	got, err := ejecting.Ejections(r.t.Context(), r.store.Read())
	r.must(err)
	for i := range got {
		if at := &got[i].At; at.IsZero() || at.After(time.Now()) {
			r.t.Errorf("%s: it was at %v", when, at)
		} else {
			*at = time.Time{}
		}
		if got[i].Tape != "" {
			got[i].Name = "" // what the chip says
		}
	}
	if !reflect.DeepEqual(got, want) {
		r.t.Fatalf("%s: the ejections are %+v, want %+v", when, got, want)
	}
}

func TestNothingComesOutWithoutTheSetting(t *testing.T) {
	with(t, 0, func(t *testing.T, r *rig) {
		r.insert("T001")
		r.wantIn("at first", 0)
		id := r.add(job.Spec{}, work{For: time.Hour})
		r.wait(26 * time.Hour) // the longest time that somebody can set is a day
		r.wantState("later", id, job.Done)
		r.wantIn("the next day", 0)
		if err := r.ejector.Keep(t.Context(), serial, ""); codeOf(err) != fault.Conflict {
			t.Errorf("Keep = %v", err)
		}
		r.wantTold("the next day")
		if n := storetest.Rows(t, r.store, "ejections"); n != 0 || r.drive.ejects() != 0 {
			t.Errorf("there are %d rows, and the drive was asked %d times", n, r.drive.ejects())
		}
	})
}

func TestATapeThatNobodyNeeds(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		changes := r.bus.Subscribe()
		defer changes.Close()
		r.insert("T001")
		r.wantIn("after it was inserted", 30*time.Minute)
		r.wait(29 * time.Minute)
		r.wantIn("shortly before", time.Minute)
		for len(changes.C) > 0 {
			<-changes.C
		}
		r.wait(2 * time.Minute)
		first := ejecting.Ejection{Drive: serial, Tape: "T001"}
		r.wantOut("after the time", first)
		if len(changes.C) == 0 {
			t.Error("nobody was told that the tape is out")
		}
		r.wait(24 * time.Hour)
		r.wantOut("a day later", first)
		if n := r.drive.ejects(); n != 1 {
			t.Errorf("the drive was asked %d times", n)
		}

		// The next one has its own time, also the same one again.
		second := r.insert("")
		r.wantIn("a blank one", 30*time.Minute)
		r.wantTold("another tape is in the drive")
		r.wait(31 * time.Minute)
		r.wantOut("the blank one", ejecting.Ejection{Drive: serial, Blank: true, Name: r.told().Name})
		r.put(second)
		r.wantIn("once more", 30*time.Minute)

		// Whoever takes it out himself knows it.
		r.must(r.registry.Eject(t.Context(), serial))
		r.wait(time.Hour)
		r.wantOut("somebody has ejected it")
	})
}

func (r *rig) told() ejecting.Ejection {
	r.t.Helper()
	all, err := ejecting.Ejections(r.t.Context(), r.store.Read())
	if r.must(err); len(all) != 1 {
		r.t.Fatalf("the ejections are %+v", all)
	}
	return all[0]
}

func TestJobsThatComeAndGo(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		r.insert("T001")
		r.wait(20 * time.Minute)
		first := r.add(job.Spec{}, work{For: time.Hour})
		second := r.add(job.Spec{}, work{For: time.Hour})
		r.wait(30 * time.Minute)
		r.wantIn("during the first job", 0)
		r.wait(40 * time.Minute) // one and a half hours in all
		r.wantState("then", first, job.Done)
		r.wantIn("during the second job", 0)
		_, err := r.engine.Pause(t.Context(), second)
		r.must(err)
		r.wait(5 * time.Hour)
		r.wantState("then", second, job.Paused)
		r.wantIn("while it is paused", 0)
		_, err = r.engine.Cancel(t.Context(), second)
		r.must(err)
		r.wait(time.Second)
		r.wantIn("after the last job", 30*time.Minute)

		// A job of tomorrow needs the tape, and one of next week does not.
		tomorrow := r.add(job.Spec{ScheduledAt: new(time.Now().Add(24 * time.Hour))}, work{Tapes: []string{"T001"}})
		r.wait(10 * time.Hour)
		r.wantIn("the day before a job", 0)
		_, err = r.engine.Cancel(t.Context(), tomorrow)
		r.must(err)
		r.add(job.Spec{ScheduledAt: new(time.Now().Add(7 * 24 * time.Hour))}, work{Tapes: []string{"T001"}})
		r.wait(time.Second)
		r.wantIn("the week before a job", 30*time.Minute)
		r.wait(31 * time.Minute)
		r.wantOut("nobody needs it before next week", ejecting.Ejection{Drive: serial, Tape: "T001"})
	})
}

// A job that is added in the last moment before the decision has its tape.
func TestAJobIsAddedBeforeTheDecision(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		r.insert("T001")
		added := make(chan int64, 1)
		r.registry.before.set(func() {
			added <- r.add(job.Spec{ScheduledAt: new(time.Now().Add(time.Hour))}, work{Tapes: []string{"T001"}, For: time.Minute})
		})
		r.wait(31 * time.Minute)
		if len(added) == 0 {
			t.Fatal("the tape was not due")
		}
		id := <-added
		r.wantIn("the job needs it", 0)
		r.wait(65 * time.Minute)
		r.wantState("the job has begun", id, job.Done)
		r.wantTold("the job needs it")
		if n := r.drive.ejects(); n != 0 {
			t.Errorf("the drive was asked %d times", n)
		}
	})
}

// A job that is added later finds the drive empty and asks for its tape like any other.
func TestAJobIsAddedAfterTheDecision(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		tp := r.insert("T001")
		added, kept := make(chan int64, 1), make(chan error, 1)
		r.registry.during.set(func() {
			added <- r.add(job.Spec{}, work{Tapes: []string{"T001"}, For: time.Minute})
			kept <- r.ejector.Keep(t.Context(), serial, "")
		})
		r.wait(33 * time.Minute)
		if len(kept) == 0 {
			t.Fatal("the tape was not due")
		}
		id, keeping := <-added, <-kept
		r.wantOut("the job came too late", ejecting.Ejection{Drive: serial, Tape: "T001"})
		if codeOf(keeping) != fault.DriveBusy {
			t.Errorf("Keep during the eject = %v", keeping)
		}
		if j := r.wantState("the job came too late", id, job.Waiting); j.Wait.Reason != job.ReasonTape {
			t.Errorf("it waits for %+v", j.Wait)
		}
		r.put(tp)
		r.wait(2 * time.Minute)
		r.wantState("the tape is back", id, job.Done)
		r.wantTold("the tape is back")
	})
}

func TestARestart(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		tp := r.insert("T001")
		r.wait(29 * time.Minute)
		r.stop()
		r.wait(2 * time.Hour)
		r.start()
		r.wantIn("nobody knows how long it was there", 30*time.Minute)

		// The server stops while the drive ejects the tape, which the drive finishes by itself.
		stopped := make(chan struct{})
		r.registry.during.set(func() { go func() { defer close(stopped); time.Sleep(time.Second); r.stop() }() })
		r.wait(31 * time.Minute)
		<-stopped
		r.wantTold("the server has stopped")
		r.start()
		r.wantOut("the next start has found it", ejecting.Ejection{Drive: serial, Tape: "T001"})

		// It has stopped before the drive got the command.
		r.put(tp)
		r.stop()
		row := gen.SetEjectionParams{Drive: serial, State: "leaving", Stay: "old", Tape: "T001"}
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetEjection(t.Context(), row) }))
		r.start()
		r.wantIn("it is still there", 30*time.Minute)
		r.wantTold("it is still there")
	})
}

func TestATapeThatTheDriveDoesNotGiveOut(t *testing.T) {
	t.Parallel()
	for _, why := range []error{io.ErrUnexpectedEOF, tape.ErrDriveGone} {
		t.Run(why.Error(), func(t *testing.T) {
			with(t, 30, func(t *testing.T, r *rig) {
				tp := r.insert("T001")
				r.drive.jam(why)
				r.wait(31 * time.Minute)
				told := ejecting.Ejection{Drive: serial, Tape: "T001", Stuck: true}
				r.wantTold("it is stuck", told)
				if l := r.loaded(); l == nil || l.Leaving != (drives.Leaving{Stuck: true}) {
					t.Errorf("it is stuck: %+v", l)
				}
				r.wait(48 * time.Hour)
				id := r.add(job.Spec{}, work{For: time.Minute})
				r.wait(2 * time.Hour)
				r.wantState("a job can still use it", id, job.Done)
				r.stop()
				r.start()
				r.wait(48 * time.Hour)
				r.wantTold("four days later", told)
				if n := r.drive.ejects(); n != 1 {
					t.Errorf("the drive was asked %d times", n)
				}

				r.drive.jam(nil)
				r.must(r.registry.Eject(t.Context(), serial))
				r.wait(time.Minute)
				r.wantOut("somebody has got it out")
				r.put(tp)
				r.wantIn("the next time", 30*time.Minute)
			})
		})
	}
}

func TestKeeping(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		fails := func(when, stay string, code fault.Code) {
			t.Helper()
			if err := r.ejector.Keep(t.Context(), serial, stay); codeOf(err) != code {
				t.Errorf("%s: %v, want %s", when, err, code)
			}
		}
		fails("an empty drive", "", fault.Conflict)
		tp := r.insert("T001")
		fails("another tape", "old", fault.Conflict)
		if err := r.ejector.Keep(t.Context(), "HU9", ""); codeOf(err) != fault.NotFound {
			t.Errorf("another drive: %v", err)
		}
		r.must(r.ejector.Keep(t.Context(), serial, r.loaded().Stay))
		kept := func(when string) {
			t.Helper()
			if l := r.loaded(); l == nil || l.Leaving != (drives.Leaving{Kept: true}) {
				t.Fatalf("%s: %+v", when, l)
			}
			r.wantTold(when)
		}
		kept("at once")
		r.wait(48 * time.Hour)
		kept("two days later")
		r.add(job.Spec{}, work{For: time.Minute})
		r.wait(time.Hour)
		kept("after a job")
		r.stop()
		r.start()
		kept("after a restart")

		r.must(r.registry.Eject(t.Context(), serial))
		r.wait(time.Minute)
		r.wantOut("somebody has ejected it")
		r.put(tp)
		r.wantIn("it is a new time", 30*time.Minute)

		// Switching it off forgets that too.
		r.must(r.ejector.Keep(t.Context(), serial, ""))
		r.set(0)
		r.wantIn("it is off", 0)
		r.set(60)
		r.wantIn("it is on again", time.Hour)
		r.wait(50 * time.Minute)
		r.set(30)
		r.wantIn("a change begins anew", 30*time.Minute)
	})
}

// The setting is switched off when the drive is reserved already.
func TestTheSettingChangesInTheLastMoment(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		r.insert("T001")
		r.registry.before.set(func() {
			r.mu.Lock()
			r.minutes = 0
			r.mu.Unlock()
		})
		r.wait(2 * time.Hour)
		r.wantIn("it is off", 0)
	})
}

func TestNothingComesOutDuringTheSetup(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		r.mu.Lock()
		r.setUp = false
		r.mu.Unlock()
		r.insert("T001")
		r.wait(5 * time.Hour)
		r.wantIn("during the setup", 0)
		r.mu.Lock()
		r.setUp = true
		r.mu.Unlock()
		r.bus.Publish(events.SetupUpdated{})
		r.wait(time.Second)
		r.wantIn("after the setup", 30*time.Minute)
	})
}

func TestADriveThatWasAwayOrGetsNoJobs(t *testing.T) {
	with(t, 30, func(t *testing.T, r *rig) {
		r.insert("T001")
		r.wait(20 * time.Minute)
		r.drive.PowerOff()
		r.wait(time.Hour)
		r.drive.PowerOn()
		r.wait(30 * time.Second)
		r.wantIn("the drive is back", 30*time.Minute)

		// Another one was chosen in its place, so its tape is somebody else's business.
		r.registry.replaced.Store(true)
		r.ejector.Wake()
		r.wait(time.Hour)
		r.wantIn("it gets no jobs", 0)
	})
}
