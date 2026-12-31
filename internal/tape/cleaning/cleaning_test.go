package cleaning_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/cleaning"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

const serial = "HU1"

// guard is the drive of the server. A cleaning must not write to any tape.
type guard struct {
	*fake.Drive
	t     *testing.T
	dirty atomic.Bool // it asks for cleaning whatever happens
}

func (g *guard) Status(ctx context.Context) (tape.Status, error) {
	s, err := g.Drive.Status(ctx)
	if g.dirty.Load() && err == nil {
		s.Alerts = append(s.Alerts, tape.AlertCleanPeriodic)
	}
	return s, err
}

func (g *guard) Format(context.Context, tape.FormatOptions) error {
	g.t.Error("a cleaning formats a tape")
	return tape.ErrNotBlank
}

func (g *guard) Erase(context.Context, string) error {
	g.t.Error("a cleaning erases a tape")
	return tape.ErrWrongTape
}

func (g *guard) Mount(context.Context, tape.MountMode) (tape.Volume, error) {
	g.t.Error("a cleaning mounts a tape")
	return nil, tape.ErrNoVolume
}

type rig struct {
	t        *testing.T
	shelf    *fake.Shelf
	drive    *guard
	registry *drives.Registry
	engine   *job.Engine
	store    *store.Store
	bus      *events.Bus
	ours     atomic.Bool                // every tape with a volume is T001
	next     atomic.Pointer[fake.Drive] // one that is plugged in later, or nil
}

func with(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
		r.must(err)
		r.drive = &guard{Drive: drive, t: t}
		log, bus, st := slog.New(slog.DiscardHandler), events.New(), storetest.New(t)
		r.store, r.bus = st, bus
		r.registry, err = drives.Open(t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) {
			if next := r.next.Load(); next != nil {
				return []tape.Drive{r.drive, next}, nil
			}
			return []tape.Drive{r.drive}, nil
		})
		r.must(err)
		r.registry.Recognize(func(_ context.Context, uuids []string) (map[string]string, error) {
			if !r.ours.Load() {
				return nil, nil
			}
			return map[string]string{uuids[0]: "T001"}, nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); r.registry.Run(ctx) }()
		r.engine = job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: r.registry, Explain: func(err error) *fault.Error {
			if f, ok := errors.AsType[*fault.Error](err); ok {
				return f
			}
			return &fault.Error{Code: fault.Internal, Message: err.Error()}
		}})
		r.engine.Register(cleaning.Name, cleaning.New(r.registry))
		// works needs the drive for an hour, and waits for a tape first if it is empty.
		r.engine.Register("works", &jobtest.Kind{
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				if in, err := tape.Inside(ctx, run.Drive()); in == nil || err != nil {
					return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape}), err
				}
				select {
				case <-time.After(time.Hour):
				case <-ctx.Done():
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
		r.must(r.engine.Start(ctx))
		defer func() { r.engine.Stop(); cancel(); <-done }()
		r.wait(6 * time.Second)
		f(t, r)
	})
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

func (r *rig) insert(opts fake.TapeOptions) *fake.Tape {
	r.t.Helper()
	opts.Generation = 5
	tp, err := r.shelf.AddTape(opts)
	r.must(err)
	r.must(r.drive.Insert(tp))
	r.wait(time.Minute)
	return tp
}

func (r *rig) queue(spec job.Spec) int64 {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), spec)
	r.must(err)
	r.wait(time.Second)
	return j.ID
}

// want compares the state of a job and what its step says.
func (r *rig) want(id int64, state, says string) *job.Job {
	r.t.Helper()
	j, err := r.engine.Get(r.t.Context(), id)
	r.must(err)
	got := string(j.State)
	if j.Wait != nil {
		got += " " + string(j.Wait.Reason)
	}
	if got != state || !strings.Contains(j.Steps[0].Detail, says) {
		r.t.Fatalf("the job is %s: %q, want %s: %q", got, j.Steps[0].Detail, state, says)
	}
	return j
}

func (r *rig) get() drives.Drive {
	r.t.Helper()
	d, err := r.registry.Get(serial)
	r.must(err)
	return d
}

func (r *rig) refused(code fault.Code, says string) {
	r.t.Helper()
	_, err := r.engine.Queue(r.t.Context(), cleaning.Spec(serial))
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
		r.t.Errorf("a cleaning is refused with %v, want %s: %s", err, code, says)
	}
}

func TestCleaning(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.RaiseAlert(tape.AlertCleanNow)
		data := r.insert(fake.TapeOptions{Content: tape.ContentVolume})
		volume := data.State().Volume
		if d := r.get(); d.State != drives.StateNeedsCleaning {
			t.Errorf("the drive is %s", d.State)
		}
		id := r.queue(cleaning.Spec(serial))
		r.wait(time.Minute)
		j := r.want(id, "waiting cleaning", "The tape “BACKUP” was in the drive. It was ejected, and nothing was written to it. Insert a cleaning cartridge.")
		if j.Wait.WrongTape != "BACKUP" || j.Wait.WrongNumber != "" || !data.State().Ejected || data.State().Volume != volume {
			t.Errorf("the wait is %+v, and the tape %+v", j.Wait, data.State())
		}
		r.refused(fault.Conflict, "Job 1 cleans this drive already.")

		// Another tape is not a cleaning cartridge, blank or not.
		if blank := r.insert(fake.TapeOptions{}); !blank.State().Ejected || blank.State().Content != tape.ContentBlank {
			t.Errorf("the blank tape is %+v", blank.State())
		}
		r.want(id, "waiting cleaning", "was ejected")

		// A tape of the library has a number, and people look for that on its label. It stays in
		// the drive until somebody ejects it, as with every job.
		r.ours.Store(true)
		ours := r.insert(fake.TapeOptions{Content: tape.ContentVolume})
		r.wait(time.Minute)
		if j = r.want(id, "waiting cleaning", "The tape T001, “BACKUP”, was in the drive. It was left in the drive, "); j.Wait.WrongTape != "BACKUP" || j.Wait.WrongNumber != "T001" || ours.State().Ejected {
			t.Errorf("the wait for the cartridge is %+v, and the tape %+v", j.Wait, ours.State())
		}
		r.must(r.drive.Eject())
		r.wait(time.Minute)

		before := time.Now().Truncate(time.Second)
		r.insert(fake.TapeOptions{Cleaning: true})
		r.want(id, "running", "The drive is cleaning itself.")
		r.wait(5 * time.Minute)
		r.want(id, "done", "The drive was cleaned.")
		if d := r.get(); d.State != drives.StateIdle || d.CleanedAt.Before(before) {
			t.Errorf("the drive is %s and was cleaned at %v", d.State, d.CleanedAt)
		}
	})
}

// With two drives of the same model, the title of the job says which one.
func TestTitleNamesTheDrive(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		d := r.get()
		title := func() string {
			about, err := cleaning.New(r.registry).Describe(t.Context(), cleaning.Spec(serial).Params)
			r.must(err)
			return about.Title
		}
		if got, want := title(), "Cleaning of the drive "+d.Vendor+" "+d.Model; got != want {
			t.Errorf("one drive: %q, want %q", got, want)
		}
		next, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5})
		r.must(err)
		r.next.Store(next)
		r.wait(time.Minute)
		if got, want := title(), "Cleaning of the drive "+d.Vendor+" "+d.Model+" "+serial; got != want {
			t.Errorf("two drives: %q, want %q", got, want)
		}
	})
}

// A cartridge can be used about 50 times. A used up one comes out, and cleans nothing.
func TestUsedUpCartridge(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		id := r.queue(cleaning.Spec(serial))
		for range 2 {
			r.insert(fake.TapeOptions{Cleaning: true, UsedUp: true})
			r.wait(time.Minute)
			r.want(id, "waiting cleaning", "The last cleaning cartridge is used up.")
			if d := r.get(); !d.CleanedAt.IsZero() {
				t.Errorf("a used up cartridge has cleaned the drive at %v", d.CleanedAt)
			}
		}
		r.insert(fake.TapeOptions{Cleaning: true})
		r.wait(5 * time.Minute)
		r.want(id, "done", "The drive was cleaned.")
	})
}

func TestDriveThatGoesOnAsking(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.dirty.Store(true)
		id := r.queue(cleaning.Spec(serial))
		r.insert(fake.TapeOptions{Cleaning: true})
		r.wait(5 * time.Minute)
		r.want(id, "done", "It still asks for cleaning. Clean it once more.")
	})
}

func TestCleaningIsInterrupted(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		id := r.queue(cleaning.Spec(serial))
		r.insert(fake.TapeOptions{Cleaning: true})
		r.want(id, "running", "cleaning itself")
		r.drive.PowerOff()
		r.wait(time.Minute)
		r.want(id, "waiting drive", "")
		r.drive.PowerOn()
		r.wait(10 * time.Minute)
		r.want(id, "done", "The drive was cleaned.")
	})
}

// A job that can write all the time goes on although the drive asks for cleaning. The
// cleaning comes between two jobs.
func TestDirtyDriveGetsJobs(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.dirty.Store(true)
		r.insert(fake.TapeOptions{})
		first, second := r.queue(job.Spec{Kind: "works"}), r.queue(job.Spec{Kind: "works"})
		r.want(first, "running", "")
		if d := r.get(); len(d.Alerts) == 0 {
			t.Error("the drive does not ask for cleaning")
		}
		clean := r.queue(cleaning.Spec(serial))
		r.wait(time.Hour + 5*time.Minute)
		r.want(first, "done", "")
		r.want(clean, "waiting cleaning", "Insert a cleaning cartridge")
		r.want(second, "queued", "")

		// Skipped, it does not keep the others from the drive, and the cartridge still counts.
		_, err := r.engine.Skip(t.Context(), clean)
		r.must(err)
		r.wait(time.Minute)
		r.want(second, "waiting blank_tape", "")
		r.insert(fake.TapeOptions{Cleaning: true})
		r.wait(10 * time.Minute)
		r.want(second, "waiting blank_tape", "")
		_, err = r.engine.Cancel(t.Context(), second)
		r.must(err)
		r.wait(time.Minute)
		r.want(clean, "done", "The drive was cleaned.")
	})
}

func TestRefusedCleanings(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		id := r.queue(job.Spec{Kind: "works"})
		r.want(id, "waiting blank_tape", "")
		r.refused(fault.DriveBusy, "Insert the cleaning cartridge now")
		_, err := r.engine.Cancel(t.Context(), id)
		r.must(err)
		for _, params := range []string{`{"drive":"HU2"}`, `{}`, `{"drive":"HU1","tape":"T001"}`} {
			if _, err := r.engine.Queue(t.Context(), job.Spec{Kind: cleaning.Name, Params: []byte(params)}); err == nil {
				t.Errorf("a cleaning with %s is accepted", params)
			}
		}
		r.drive.PowerOff()
		r.wait(time.Minute)
		if _, err := r.engine.Queue(t.Context(), cleaning.Spec(serial)); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("without the drive, a cleaning returns %v", err)
		}
	})
}
