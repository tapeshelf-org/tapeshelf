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

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// These tests run the engine with the real registry instead of jobtest.Drives.

// plugs are the drives that are connected, for the registry.
type plugs struct {
	mu   sync.Mutex
	list []tape.Drive
}

func (p *plugs) set(list ...tape.Drive) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.list = list
}

func (p *plugs) find(context.Context) ([]tape.Drive, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.list, nil
}

// counted is a drive that counts how often it is asked for its state.
type counted struct {
	tape.Drive
	asked atomic.Int64
}

func (c *counted) Status(ctx context.Context) (tape.Status, error) {
	c.asked.Add(1)
	return c.Drive.Status(ctx)
}

// real is a simulated drive that does not say so. The registry forgets a simulated
// one that is not connected, and shows a real one as gone.
type real struct{ *fake.Drive }

func (r real) Info() tape.DriveInfo {
	info := r.Drive.Info()
	info.Simulated = false
	return info
}

func startWithRegistry(t *testing.T, kinds map[string]job.Kind, connected ...tape.Drive) (*rig, *drives.Registry, *plugs) {
	t.Helper()
	r := &rig{t: t, store: storetest.New(t), bus: events.New(), log: &logBuffer{}}
	p := &plugs{list: connected}
	registry, err := drives.Open(t.Context(), r.logger(), r.store, r.bus, p.find)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); registry.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done }) // after the engine has stopped
	r.startWith(kinds, registry)
	// Until the drives are known and have answered.
	if err := sleep(t.Context(), 10*time.Second); err != nil {
		t.Fatal(err)
	}
	return r, registry, p
}

func wantBusyWith(t *testing.T, registry *drives.Registry, id int64) {
	t.Helper()
	err := registry.Eject(t.Context(), "HU1")
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.DriveBusy || f.Details["job"] != id {
		t.Errorf("eject during job %d: %v, want drive_busy with the job", id, err)
	}
}

// While a job runs, the registry does not ask the drive and nobody can eject the
// tape. While it waits for a person, that person can.
func TestTheRegistryLeavesTheDriveToTheJob(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, fakeDrive *fake.Drive) {
		drive := &counted{Drive: fakeDrive}
		insertBlank(t, shelf, fakeDrive, "first")
		var asked atomic.Int64
		work := func(ctx context.Context) error {
			before := drive.asked.Load()
			err := sleep(ctx, 10*time.Minute)
			asked.Add(drive.asked.Load() - before)
			return err
		}
		r, registry, _ := startWithRegistry(t, one(&jobtest.Kind{
			Steps: []string{job.StepWrite, job.StepVerify},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				if run.Step() == job.StepVerify {
					status, err := run.Drive().Status(ctx)
					if err != nil {
						return job.Outcome{}, err
					}
					if status.Tape == nil {
						return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape}), nil
					}
				}
				if err := errors.Join(run.Drive().Load(ctx), work(ctx)); err != nil {
					return job.Outcome{}, err
				}
				if run.Step() == job.StepWrite {
					return job.End(), run.Drive().Eject()
				}
				return job.End(), nil
			},
			OnLook: func(_ job.Record, status tape.Status) (job.Sight, error) {
				if status.Tape == nil {
					return job.NotYet, nil
				}
				return job.Right, nil
			},
		}), drive)

		idle := drive.asked.Load()
		time.Sleep(time.Minute)
		if n := drive.asked.Load() - idle; n < 25 {
			t.Errorf("the registry asked an idle drive %d times in a minute", n)
		}
		id := r.queue("test")
		time.Sleep(5 * time.Minute)
		r.wantState(id, job.Running)
		wantBusyWith(t, registry, id)
		if d, err := registry.Get("HU1"); err != nil || d.Job != id || d.State != drives.StateBusy {
			t.Errorf("the registry shows %+v, %v", d, err)
		}

		time.Sleep(10 * time.Minute)
		r.wantState(id, job.Waiting)
		if d, err := registry.Get("HU1"); err != nil || d.Job != 0 || d.State != drives.StateIdle {
			t.Errorf("while the job waits, the registry shows %+v, %v", d, err)
		}
		// The person changes their mind about the tape, so it is ejected once more.
		if err := fakeDrive.TakeOut(); err != nil {
			t.Fatal(err)
		}
		if err := registry.Eject(t.Context(), "HU1"); err != nil {
			t.Errorf("eject while the job waits: %v", err)
		}
		insertBlank(t, shelf, fakeDrive, "second")
		time.Sleep(5 * time.Minute)
		r.wantState(id, job.Running)
		wantBusyWith(t, registry, id)
		time.Sleep(10 * time.Minute)
		r.wantState(id, job.Done)
		if n := asked.Load(); n != 0 {
			t.Errorf("the registry asked the drive %d times during the job", n)
		}
	})
}

// A job that is added while a person ejects the tape starts afterwards.
func TestAJobStartsAfterTheTapeIsOut(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		insertBlank(t, shelf, drive, "tape")
		r, registry, _ := startWithRegistry(t, one(&jobtest.Kind{}), drive)
		time.Sleep(time.Minute) // until the tape is loaded
		ejected := make(chan error, 1)
		go func() { ejected <- registry.Eject(t.Context(), "HU1") }()
		jobtest.Settle()
		select {
		case err := <-ejected:
			t.Fatalf("the simulated drive ejects at once: %v", err)
		default:
		}
		id := r.queue("test")
		r.wantState(id, job.Queued)
		if err := <-ejected; err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second)
		r.wantState(id, job.Done)
		if strings.Contains(r.log.String(), "level=WARN") {
			t.Errorf("ejecting a tape is trouble:\n%s", r.log)
		}
	})
}

// beforeUse calls a function once at the last moment before a job gets a drive.
type beforeUse struct {
	*jobtest.Drives
	once func(job int64) error
	used []int64
}

func (b *beforeUse) Use(ctx context.Context, serial string, id int64, f func(tape.Drive) error) error {
	if once := b.once; once != nil {
		b.once = nil
		if err := once(id); err != nil {
			return err
		}
	}
	return b.Drives.Use(ctx, serial, id, func(d tape.Drive) error {
		b.used = append(b.used, id)
		return f(d)
	})
}

// Between the choice of a job and the use of the drive, the user changes the
// queue or ejects the tape.
func TestSomethingHappensBeforeAJobGetsTheDrive(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"moved", "cancelled", "ejecting"} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				var ran []int64
				r := &rig{t: t, store: storetest.New(t), bus: events.New(), drives: &jobtest.Drives{}, log: &logBuffer{}}
				r.drives.Set(drive)
				r.drives.SetRole("HU1", "") // nothing starts yet
				d := &beforeUse{Drives: r.drives}
				r.startWith(one(&jobtest.Kind{OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
					ran = append(ran, run.ID)
					return job.End(), nil
				}}), d)
				first, second := r.queue("test"), r.queue("test")
				r.wantState(first, job.Queued)
				want := []int64{first, second}
				// used also has the job that did not run in the end.
				wantUsed := want
				d.once = func(id int64) error {
					if id != first {
						t.Errorf("job %d gets the drive first", id)
					}
					switch name {
					case "moved":
						_, err := r.Move(t.Context(), second, job.ToFront)
						return err
					case "cancelled":
						_, err := r.Cancel(t.Context(), first)
						return err
					}
					return fault.New(fault.DriveBusy, "The drive is ejecting a tape already.")
				}
				switch name {
				case "moved":
					want, wantUsed = []int64{second, first}, []int64{first, second, first}
				case "cancelled":
					want, wantUsed = []int64{second}, []int64{first, second}
				}
				r.drives.SetRole("HU1", drives.RoleAll)
				time.Sleep(20 * time.Second)
				r.wantState(second, job.Done)
				if !slices.Equal(ran, want) || !slices.Equal(d.used, wantUsed) {
					t.Errorf("the jobs %v ran, want %v; the drive was used for %v, want %v", ran, want, d.used, wantUsed)
				}
				if strings.Contains(r.log.String(), "level=WARN") {
					t.Errorf("this is no trouble:\n%s", r.log)
				}
			})
		})
	}
}

// The drive disappears during a job: somebody switches it off, or pulls the cable
// so that the registry does not find it any more.
func TestTheDriveDisappearsFromTheRegistry(t *testing.T) {
	t.Parallel()
	for _, pulled := range []bool{false, true} {
		name := "switched off"
		if pulled {
			name = "pulled out"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bubble(t, func(t *testing.T, shelf *fake.Shelf, _ *fake.Drive) {
				drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU9", Generation: 5, Speed: 100})
				if err != nil {
					t.Fatal(err)
				}
				r, registry, plugs := startWithRegistry(t, one(volumes{}), real{drive})
				j, err := r.Queue(t.Context(), job.Spec{Kind: "test", Params: json.RawMessage(`{"Files": 5, "Size": 300000}`)})
				if err != nil {
					t.Fatal(err)
				}
				id := j.ID
				p := &person{t: t, shelf: shelf, drive: drive, tapes: map[string]*fake.Tape{}}
				drive.PowerOffAtSync(2, fake.AfterIndex)
				for !r.waitsFor(id, job.ReasonDrive) {
					p.help(r.get(id))
					time.Sleep(3 * time.Second)
					jobtest.Settle()
				}
				if pulled {
					plugs.set()
				}
				time.Sleep(10 * time.Minute)
				r.wantState(id, job.Waiting)
				if d, err := registry.Get("HU9"); err != nil || d.State != drives.StateGone || d.Job != 0 {
					t.Errorf("the registry shows %+v, %v", d, err)
				}

				// Another drive is connected instead. It is new, so it gets nothing, also
				// when the user skips the job so that any drive could take it.
				other := newDrive(t, shelf, "HU2")
				plugs.set(real{drive}, real{other})
				r.must(r.Skip, id)
				insertBlank(t, shelf, other, "other")
				time.Sleep(10 * time.Minute)
				r.wantState(id, job.Waiting)

				drive.PowerOn()
				if j := p.finish(r, id); j.State != job.Done || j.Drive != "HU9" {
					t.Errorf("the job is %s on %s:\n%s", j.State, j.Drive, r.log)
				}
				p.wantEachFileOnce()
			})
		})
	}
}

func (r *rig) waitsFor(id int64, reason job.Reason) bool {
	j := r.get(id)
	return j.State == job.Waiting && j.Wait.Reason == reason
}

// Using the drive is an event that wakes the worker. A step that cannot use what
// Look has reported must not run without a break because of that.
func TestAJobThatKeepsWaitingRests(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		var steps atomic.Int64
		r, _, _ := startWithRegistry(t, one(&jobtest.Kind{
			OnStep: func(context.Context, *job.Run) (job.Outcome, error) {
				steps.Add(1)
				return job.WaitFor(job.Wait{Reason: job.ReasonSource}), nil
			},
			OnLook: func(job.Record, tape.Status) (job.Sight, error) { return job.Right, nil },
		}), drive)
		id := r.queue("test")
		time.Sleep(time.Minute)
		r.wantState(id, job.Waiting)
		if n := steps.Load(); n < 5 || n > 13 {
			t.Errorf("the step ran %d times in a minute, want about every five seconds", n)
		}
	})
}

// However seldom the engine looks by itself, it must not be slower than this when something
// happens: the registry asks a drive every two seconds and looks for new ones every five, and
// nothing comes on top of that.
func TestHowSoonTheEngineReacts(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		r, registry, connected := startWithRegistry(t, map[string]job.Kind{
			"works": &jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				for !run.PauseRequested() {
					if err := sleep(ctx, time.Second); err != nil {
						return job.Outcome{}, err
					}
				}
				return job.Pause(), nil
			}},
			"blank": needsBlank(),
		}, drive)
		within := func(what string, limit time.Duration, id int64, want job.State) {
			t.Helper()
			begun := time.Now()
			for r.get(id).State != want {
				if time.Since(begun) > limit {
					t.Fatalf("%s: after %s, the job is %s and not %s", what, limit, r.get(id).State, want)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		const atOnce = 100 * time.Millisecond
		for i := range 3 { // at any moment of a rest
			time.Sleep(time.Hour + time.Duration(i)*17*time.Second)
			id := r.queue("works")
			within("a new job", atOnce, id, job.Running)
			time.Sleep(time.Minute)
			r.must(r.Pause, id)
			within("a pause", time.Second+atOnce, id, job.Paused)
			time.Sleep(time.Hour)
			r.must(r.Resume, id)
			within("the end of a pause", atOnce, id, job.Running)
			r.must(r.Cancel, id)
			within("a cancelled job", time.Second+atOnce, id, job.Cancelled)

			waits := r.queue("blank")
			within("an empty drive", atOnce, waits, job.Waiting)
			time.Sleep(time.Hour)
			insertBlank(t, shelf, drive, fmt.Sprint("tape-", i))
			if err := drive.Load(t.Context()); err != nil { // until it can be used
				t.Fatal(err)
			}
			within("a tape", 2*time.Second+atOnce, waits, job.Done)
			if err := errors.Join(drive.Eject(), drive.TakeOut()); err != nil {
				t.Fatal(err)
			}
		}

		// Another drive can take over a job that waits.
		waits := r.queue("blank")
		r.wantState(waits, job.Waiting)
		time.Sleep(time.Hour)
		second := newDrive(t, shelf, "HU2")
		insertBlank(t, shelf, second, "last")
		if err := second.Load(t.Context()); err != nil {
			t.Fatal(err)
		}
		connected.set(drive, second)
		time.Sleep(5*time.Second + atOnce)
		if err := r.takeOver(registry, "HU2"); err != nil {
			t.Fatal(err)
		}
		within("a new drive", atOnce, waits, job.Done)
	})
}

// A stop lets LTFS finish with the tape, which takes longer than a step without one may.
func TestStopWaitsForTheTape(t *testing.T) {
	names := tape.FormatOptions{Name: "PS5 Vol. 3", Barcode: "T00008L5"}
	for name, tt := range map[string]struct {
		// step gets a mounted tape. The fake drive needs 40 seconds to unmount it, and 10 for an index.
		step          func(ctx context.Context, v tape.Volume) error
		least, most   time.Duration
		says, saysNot string
	}{
		"the unmount": {
			step: func(ctx context.Context, v tape.Volume) error {
				<-ctx.Done()
				return errors.Join(ctx.Err(), v.Unmount())
			},
			least: 40 * time.Second, most: 2 * time.Minute, says: "waiting until LTFS has finished with the tape", saysNot: "level=WARN",
		},
		"something else after the unmount": {
			step: func(ctx context.Context, v tape.Volume) error {
				<-ctx.Done()
				err := v.Unmount()
				return errors.Join(err, sleep(context.WithoutCancel(ctx), time.Hour))
			},
			least: 45 * time.Second, most: 2 * time.Minute, says: "a job did not stop in time", saysNot: "a tape is still in use",
		},
		"a tape that hangs": {
			step: func(ctx context.Context, _ tape.Volume) error {
				return sleep(context.WithoutCancel(ctx), time.Hour)
			},
			least: 9 * time.Minute, most: 9 * time.Minute, says: "a tape is still in use", saysNot: "a job did not stop in time",
		},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
				insertBlank(t, shelf, drive, "first")
				mounted, returned := make(chan struct{}), make(chan struct{})
				r, _, _ := startWithRegistry(t, one(&jobtest.Kind{OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
					defer close(returned)
					if err := errors.Join(run.Drive().Load(ctx), run.Drive().Format(ctx, names)); err != nil {
						return job.Outcome{}, err
					}
					v, err := run.Drive().Mount(ctx, tape.ReadWrite)
					if err != nil {
						return job.Outcome{}, err
					}
					close(mounted)
					return job.Outcome{}, tt.step(ctx, v)
				}}), drive)
				r.queue("test")
				select {
				case <-mounted:
				case <-returned:
					t.Fatalf("the tape could not be mounted:\n%s", r.log)
				}
				began := time.Now()
				r.Stop()
				if d := time.Since(began); d < tt.least || d > tt.most {
					t.Errorf("Stop took %s, want %s to %s", d, tt.least, tt.most)
				}
				if log := r.log.String(); !strings.Contains(log, tt.says) || strings.Contains(log, tt.saysNot) || !strings.Contains(log, "drives=[HU1]") {
					t.Errorf("the log has to say %q and not %q:\n%s", tt.says, tt.saysNot, log)
				}
				<-returned
				time.Sleep(2 * time.Minute) // for the registry, which unmounts what is left
			})
		})
	}
}
