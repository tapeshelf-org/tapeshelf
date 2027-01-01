package drives

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

var volumeNames = tape.FormatOptions{Name: "PS5 Vol. 3", Barcode: "T00008L5"}

func TestJobHasTheDriveForItself(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		f := r.addDrive("HU1")
		d := deviceOf(f)
		r.connect(d)
		r.run()
		r.insertBlank(f)

		err := r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
			if got := r.wantState("HU1", StateBusy); got.Job != 57 || got.Loaded == nil {
				t.Errorf("during the job: %+v", got)
			}
			r.wantEvents("the job starts", "HU1")

			asked := d.asked.Load()
			settle(time.Hour)
			if n := d.asked.Load(); n != asked {
				t.Errorf("the registry asked the drive %d times during a job", n-asked)
			}
			r.wantEvents("the job is busy")

			err := r.Use(t.Context(), "HU1", 58, func(tape.Drive) error { t.Error("two jobs use the drive"); return nil })
			wantFault(t, "another job", err, fault.DriveBusy)
			err = r.Eject(t.Context(), "HU1")
			wantFault(t, "Eject", err, fault.DriveBusy)
			if f, ok := errors.AsType[*fault.Error](err); ok && f.Details["job"] != int64(57) {
				t.Errorf("the error does not name the job: %v", f.Details)
			}
			_, err = r.Status("HU1")
			wantError(t, "Status for others", err, tape.ErrBusy)
			r.wantEvents("refusals change nothing")
			status, err := drive.Status(t.Context())
			if err != nil || status.State != tape.StateLoaded {
				t.Errorf("after the refused eject: %+v, %v", status, err)
			}
			return errors.New("the error of the job")
		})
		if err == nil || err.Error() != "the error of the job" {
			t.Errorf("Use = %v", err)
		}
		if got := r.wantState("HU1", StateIdle); got.Job != 0 {
			t.Errorf("after the job: %+v", got)
		}
	})
}

// A server that stops waits as long as LTFS works with a tape, and no longer.
func TestTapesInUse(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		want := func(when string, inUse bool) {
			t.Helper()
			if got := r.TapesInUse(); inUse != slices.Equal(got, []string{"HU1"}) || !inUse && len(got) > 0 {
				t.Errorf("%s: TapesInUse = %q, want that it is %v", when, got, inUse)
			}
		}
		// during looks while f runs, which takes more than a second.
		during := func(what string, f func() error) error {
			t.Helper()
			ended := make(chan error)
			go func() { ended <- f() }()
			time.Sleep(time.Second)
			want(what, true)
			return <-ended
		}
		must(t, r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
			want("a job that has the drive", false)
			must(t, during("Format", func() error { return drive.Format(t.Context(), volumeNames) }))
			want("after Format", false)
			_, err := drive.Mount(canceled(t), tape.ReadWrite)
			wantError(t, "Mount without time", err, context.Canceled)
			want("after a Mount that failed", false)

			var v tape.Volume
			must(t, during("Mount", func() (err error) { v, err = drive.Mount(t.Context(), tape.ReadWrite); return err }))
			want("a mounted tape", true)
			_, err = drive.Mount(t.Context(), tape.ReadWrite)
			wantError(t, "a second Mount", err, tape.ErrBusy)
			want("after a second Mount", true)
			w, err := v.Create(t.Context(), "file", time.Time{})
			must(t, err)
			wantError(t, "Unmount with an open file", v.Unmount(), tape.ErrBusy)
			want("after an Unmount that was refused", true)
			w.Abort()
			must(t, during("Unmount", v.Unmount))
			want("after Unmount", false)

			_, err = drive.Mount(t.Context(), tape.ReadWrite)
			must(t, err)
			return nil // and leaves it mounted
		}))
		want("after the job", false)
	})
}

func canceled(t *testing.T) context.Context {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

// What a job does to the tape shows while it still has the drive.
func TestRegistryLearnsFromTheJob(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		must(t, r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
			must(t, drive.Format(t.Context(), volumeNames))
			if got := r.get("HU1").Loaded; got == nil || got.Blank || !got.LTFS || got.Cartridge.Volume.Barcode != "T00008L5" || got.Tape != "" {
				t.Errorf("after Format: Loaded = %+v", got)
			}
			v, err := drive.Mount(t.Context(), tape.ReadWrite)
			must(t, err)
			wantError(t, "Eject with a mounted volume", drive.Eject(), tape.ErrBusy)
			must(t, v.Unmount())
			must(t, drive.Erase(t.Context(), r.get("HU1").Loaded.Cartridge.Cartridge))
			if got := r.get("HU1").Loaded; got == nil || !got.Blank {
				t.Errorf("after Erase: Loaded = %+v", got)
			}
			must(t, drive.Eject())
			if got := r.wantState("HU1", StateBusy); got.Loaded != nil {
				t.Errorf("after Eject: Loaded = %+v", got.Loaded)
			}
			must(t, drive.Load(t.Context()))
			if got := r.get("HU1"); got.Loaded == nil || *got.Loads != 2 {
				t.Errorf("after Load: %+v", got)
			}
			if info := drive.Info(); info.Serial != "HU1" {
				t.Errorf("Info = %+v", info)
			}
			return nil
		}))
	})
}

func TestDriveIsAlwaysGivenBack(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		var kept tape.Drive
		func() {
			defer func() {
				if recover() == nil {
					t.Error("the panic was swallowed")
				}
			}()
			r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
				kept = drive
				must(t, drive.Format(t.Context(), volumeNames))
				_, err := drive.Mount(t.Context(), tape.ReadWrite)
				must(t, err)
				panic("a bug in a job")
			})
		}()
		r.wantState("HU1", StateIdle)

		// The volume is unmounted, so the next job can mount it, also read-only.
		must(t, r.Use(t.Context(), "HU1", 58, func(drive tape.Drive) error {
			v, err := drive.Mount(t.Context(), tape.ReadOnly)
			must(t, err)
			return v.Unmount()
		}))

		_, statusErr := kept.Status(t.Context())
		_, mountErr := kept.Mount(t.Context(), tape.ReadOnly)
		for what, err := range map[string]error{
			"Status": statusErr,
			"Mount":  mountErr,
			"Load":   kept.Load(t.Context()),
			"Eject":  kept.Eject(),
			"Format": kept.Format(t.Context(), volumeNames),
			"Erase":  kept.Erase(t.Context(), "FAKE"),
		} {
			wantError(t, what+" of a drive that was given back", err, ErrGivenBack)
		}
	})
}

// Finding out what is on a new tape can take the drive a minute. Nobody waits for
// the registry then.
func TestJobInterruptsAQuestion(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		f := r.addDrive("HU1")
		slow := deviceOf(f)
		var interrupted atomic.Int32
		slow.status = func(ctx context.Context) (tape.Status, error) {
			select {
			case <-time.After(time.Minute):
				return f.Status(ctx)
			case <-ctx.Done():
				interrupted.Add(1)
				return tape.Status{}, ctx.Err()
			}
		}
		r.connect(slow)
		r.run()
		r.wantState("HU1", StateBusy) // it has not answered yet
		start := time.Now()
		must(t, r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
			if interrupted.Load() != 1 || time.Since(start) > 0 {
				t.Errorf("the job waited %s for %d interrupted questions", time.Since(start), interrupted.Load())
			}
			return nil
		}))

		// A backend that cannot be interrupted makes the job wait, but not longer than
		// it wants to.
		stubborn := deviceOf(f)
		stubborn.status = func(ctx context.Context) (tape.Status, error) {
			time.Sleep(time.Minute)
			return f.Status(ctx)
		}
		r.connect(stubborn)
		settle(90 * time.Second) // asked at second 5, 65 and 67
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := r.Use(ctx, "HU1", 57, func(tape.Drive) error { t.Error("the job has the drive"); return nil })
		wantError(t, "Use", err, context.DeadlineExceeded)
		if got := r.get("HU1"); got.Job != 0 {
			t.Errorf("the job that gave up still has the drive: %+v", got)
		}
		must(t, r.Use(t.Context(), "HU1", 57, func(tape.Drive) error { return nil }))
	})
}

func TestEject(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		must(t, r.Eject(t.Context(), "HU1")) // without a tape it does nothing
		r.insertBlank(d)

		ctx, cancel := context.WithCancel(t.Context())
		start, first := time.Now(), make(chan error)
		go func() { first <- r.Eject(ctx, "HU1") }()
		settle(time.Second)
		r.wantState("HU1", StateBusy)
		wantFault(t, "a second Eject", r.Eject(t.Context(), "HU1"), fault.DriveBusy)
		err := r.Use(t.Context(), "HU1", 57, func(tape.Drive) error { return nil })
		wantFault(t, "a job during Eject", err, fault.DriveBusy)
		cancel() // the browser is closed, and the tape moves on
		must(t, <-first)
		if time.Since(start) < 20*time.Second {
			t.Errorf("Eject returned after %s, before the tape was out", time.Since(start))
		}
		// This is the state before the next poll.
		if got := r.wantState("HU1", StateIdle); got.Loaded != nil {
			t.Errorf("after Eject: Loaded = %+v", got.Loaded)
		}
	})
}

// stuck is a drive whose Eject takes as long as it is told, and then fails.
type stuck struct {
	tape.Drive
	takes time.Duration
}

func (s stuck) Eject() error {
	time.Sleep(s.takes)
	panic("the tape is torn")
}

func TestNobodyWaitsForEverForAnEject(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.connect(stuck{deviceOf(r.addDrive("HU1")), time.Hour})
		r.run()
		start := time.Now()
		wantError(t, "Eject", r.Eject(t.Context(), "HU1"), tape.ErrDriveGone)
		if waited := time.Since(start); waited != ejectLimit {
			t.Errorf("Eject waited %v, want %v", waited, ejectLimit)
		}
		// It may still be at work, so nobody else gets it.
		wantFault(t, "Use", r.Use(t.Context(), "HU1", 57, func(tape.Drive) error { return nil }), fault.DriveBusy)
		settle(time.Hour)
		if r.log.count("the tape is torn") != 1 {
			t.Errorf("the log does not say how it ended: %s", r.log)
		}
		must(t, r.Use(t.Context(), "HU1", 57, func(tape.Drive) error { return nil }))
	})
}

func TestEjectDoesNotKeepTheServerFromStopping(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		start, ended := time.Now(), make(chan error)
		go func() { ended <- r.Eject(t.Context(), "HU1") }()
		settle(time.Second)
		r.stop()
		wantError(t, "Eject", <-ended, ErrStopping)
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("Eject returned after %v", waited)
		}
		settle(time.Minute) // the drive finishes, and nobody is left
	})
}

// While a job waits for another tape it does not hold the drive, so the wrong one
// can be ejected.
// Tapeshelf itself works with the tape that it has looked at, or with none.
func TestUseStay(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insert(d, fake.TapeOptions{Content: tape.ContentOther})
		settle(time.Minute)
		stay, calls := r.List()[0].Loaded.Stay, 0
		f := func(tape.Drive) error {
			calls++
			err := r.Use(t.Context(), "HU1", 57, func(tape.Drive) error { return nil })
			if wantFault(t, "Use", err, fault.DriveBusy); err == nil || err.Error() != "It writes a note." {
				t.Errorf("a job gets %v", err)
			}
			return nil
		}
		must(t, r.UseStay(t.Context(), "HU1", stay, "It writes a note.", f))
		wantFault(t, "another stay", r.UseStay(t.Context(), "HU1", stay+"0", "It writes a note.", f), fault.Conflict)
		must(t, d.Eject())
		must(t, d.TakeOut())
		wantFault(t, "no tape", r.UseStay(t.Context(), "HU1", stay, "It writes a note.", f), fault.Conflict)
		if calls != 1 {
			t.Errorf("%d calls", calls)
		}
	})
}

func TestWaitingJobLooksAndLetsOthersEject(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insert(d, fake.TapeOptions{Content: tape.ContentOther})
		settle(time.Minute)
		status, err := r.Status("HU1")
		if err != nil || status.Tape == nil || status.Tape.Content != tape.ContentOther {
			t.Fatalf("Status = %+v, %v", status, err)
		}
		must(t, r.Eject(t.Context(), "HU1"))
		status, err = r.Status("HU1")
		if err != nil || status.State != tape.StateNoTape {
			t.Errorf("Status = %+v, %v", status, err)
		}
	})
}

func TestTapeIsPulledOutDuringAJob(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		err := r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
			time.AfterFunc(time.Minute, func() { d.PullOut() })
			err := drive.Format(t.Context(), volumeNames)
			if got := r.wantState("HU1", StateBusy); got.Loaded != nil {
				t.Errorf("without the tape: Loaded = %+v", got.Loaded)
			}
			return err
		})
		wantError(t, "Use", err, tape.ErrNoTape)
		r.wantState("HU1", StateIdle)
	})
}

func TestDriveDisappearsDuringAJob(t *testing.T) {
	t.Parallel()
	disappear := map[string]func(r *room, d *fake.Drive){
		// The cable is pulled, and the source notices.
		"disconnected": func(r *room, d *fake.Drive) { r.connect(); d.PowerOff() },
		// The device stays, and only the job notices.
		"switched off": func(_ *room, d *fake.Drive) { d.PowerOff() },
	}
	for name, off := range disappear {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *room) {
				d := r.withDrive()
				r.insertBlank(d)
				err := r.Use(t.Context(), "HU1", 57, func(drive tape.Drive) error {
					must(t, drive.Format(t.Context(), volumeNames))
					v, err := drive.Mount(t.Context(), tape.ReadWrite)
					must(t, err)
					off(r, d)
					settle(scanEvery)
					wantError(t, "Sync", v.Unmount(), tape.ErrDriveGone)
					wantError(t, "Load", drive.Load(t.Context()), tape.ErrDriveGone)
					if got := r.wantState("HU1", StateGone); got.Job != 57 || got.Loaded != nil {
						t.Errorf("without the drive: %+v", got)
					}

					// It comes back as another device while the job still has the old one.
					d.PowerOn()
					back := deviceOf(d)
					back.info.Device = "/dev/nst1"
					r.connect(back)
					settle(scanEvery)
					if got := r.get("HU1"); got.Job != 57 || got.Device != "/dev/nst1" {
						t.Errorf("after the drive came back: %+v", got)
					}
					if back.asked.Load() != 0 {
						t.Error("the registry asked a drive that a job has")
					}
					return tape.ErrDriveGone
				})
				wantError(t, "Use", err, tape.ErrDriveGone)
				settle(3 * time.Minute)
				if got := r.wantState("HU1", StateIdle); got.Loaded == nil || got.Job != 0 {
					t.Errorf("after the job: %+v", got)
				}
			})
		})
	}
}

// The registry stores something while the database is busy, and a job wants the drive
// at the same moment. With a mutex, the fake clock would stand still for ever.
func TestUseWhileTheCatalogIsBusy(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		written := make(chan error)
		go func() {
			written <- r.store.WriteTx(t.Context(), func(*gen.Queries) error { time.Sleep(time.Minute); return nil })
		}()
		synctest.Wait()
		r.insert(d, fake.TapeOptions{}) // this counts as a load, which is stored
		time.Sleep(10 * time.Second)
		used := false
		err := r.Use(t.Context(), "HU1", 1, func(tape.Drive) error { used = true; return nil })
		if err != nil || !used {
			t.Errorf("Use = %v, and the job got the drive: %v", err, used)
		}
		must(t, <-written)
	})
}

// TestEverybodyAtOnce looks for data races and for two users at the same time. It
// runs on the real clock with a drive that needs no time.
func TestEverybodyAtOnce(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	must(t, err)
	f, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	must(t, err)
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5})
	must(t, err)

	// inside counts who is in a method of the drive that only one may call.
	var inside, collisions atomic.Int32
	guarded := &exclusive{Drive: deviceOf(f), inside: &inside, collisions: &collisions}
	var connected atomic.Bool
	connected.Store(true)
	bus := events.New()
	r, err := Open(t.Context(), slog.New(slog.DiscardHandler), storetest.New(t), bus, func(context.Context) ([]tape.Drive, error) {
		if connected.Load() {
			return []tape.Drive{guarded}, nil
		}
		return nil, nil
	})
	must(t, err)

	ctx := t.Context()
	r.scan(ctx)
	d := r.find("HU1")

	// Every worker gets the drive 20 times. Everybody else disturbs them until then,
	// much more often than in reality.
	var workers, others sync.WaitGroup
	for worker := range 4 {
		workers.Go(func() {
			for got := 0; got < 20; {
				err := r.Use(ctx, "HU1", int64(worker+1), func(drive tape.Drive) error {
					got++
					drive.Status(ctx)
					drive.Load(ctx)
					return nil
				})
				if f, ok := errors.AsType[*fault.Error](err); err != nil && !errors.Is(err, tape.ErrDriveGone) && !(ok && f.Code == fault.DriveBusy) {
					t.Errorf("Use = %v", err)
					return
				}
				runtime.Gosched()
			}
		})
	}
	done := make(chan struct{})
	for _, disturb := range []func(){
		func() { r.scan(ctx) },
		func() { r.poll(ctx, d) },
		func() { r.Eject(ctx, "HU1") },
		func() { f.Insert(blank) },
		func() { r.List(); r.Status("HU1") },
		func() { connected.Store(!connected.Load()); time.Sleep(100 * time.Microsecond) },
	} {
		others.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					disturb()
					runtime.Gosched()
				}
			}
		})
	}
	workers.Wait()
	close(done)
	others.Wait()

	if collisions.Load() > 0 {
		t.Errorf("%d calls of the drive came while somebody else used it", collisions.Load())
	}
	connected.Store(true)
	r.scan(t.Context())
	r.poll(t.Context(), d)
	if got, err := r.Get("HU1"); err != nil || got.State != StateIdle || got.Job != 0 {
		t.Errorf("at the end: %+v, %v", got, err)
	}
}

// exclusive finds calls that overlap. During a job, nobody but the job may ask.
type exclusive struct {
	tape.Drive
	inside, collisions *atomic.Int32
}

func (e *exclusive) enter() func() {
	if e.inside.Add(1) > 1 {
		e.collisions.Add(1)
	}
	return func() { e.inside.Add(-1) }
}

func (e *exclusive) Status(ctx context.Context) (tape.Status, error) {
	defer e.enter()()
	return e.Drive.Status(ctx)
}

func (e *exclusive) Load(ctx context.Context) error {
	defer e.enter()()
	return e.Drive.Load(ctx)
}

func (e *exclusive) Eject() error {
	defer e.enter()()
	return e.Drive.Eject()
}
