package drives

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// room is a computer with simulated drives and a registry.
type room struct {
	*testing.T
	store *store.Store
	bus   *events.Bus
	log   *lockedBuffer
	shelf *fake.Shelf
	*Registry
	events *events.Subscription
	stop   func()

	mu        sync.Mutex
	connected []tape.Drive
	scanError error
}

// lockedBuffer keeps the log.
type lockedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *lockedBuffer) count(text string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.String(), text)
}

// bubble runs a test on the fake clock, in a room where the given drives are
// connected and the registry does not run yet.
func bubble(t *testing.T, test func(t *testing.T, r *room)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { test(t, newRoom(t)) })
}

func newRoom(t *testing.T) *room {
	shelf, err := fake.Open(t.TempDir())
	must(t, err)
	r := &room{T: t, store: storetest.New(t), log: &lockedBuffer{}, shelf: shelf}
	r.open(r.source)
	return r
}

func (r *room) source(context.Context) ([]tape.Drive, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.connected), r.scanError
}

// open starts the application again: a new registry with the old catalog.
func (r *room) open(source Source) {
	r.Helper()
	r.bus = events.New()
	registry, err := Open(r.Context(), slog.New(slog.NewTextHandler(r.log, nil)), r.store, r.bus, source)
	must(r.T, err)
	r.Registry = registry
	r.events = r.bus.Subscribe()
}

// run starts the registry and returns after its first scan and the first answers.
func (r *room) run() {
	ctx, cancel := context.WithCancel(r.Context())
	done := make(chan struct{})
	go func() {
		r.Registry.Run(ctx)
		close(done)
	}()
	r.stop = sync.OnceFunc(func() { cancel(); <-done; r.events.Close() })
	r.Cleanup(r.stop)
	synctest.Wait()
}

// connect makes exactly these drives visible to the source.
func (r *room) connect(drives ...tape.Drive) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connected = drives
}

func (r *room) failScans(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scanError = err
}

func (r *room) addDrive(serial string) *fake.Drive {
	r.Helper()
	d, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
	must(r.T, err)
	return d
}

// withDrive connects one LTO-5 drive and starts the registry.
func (r *room) withDrive() *fake.Drive {
	r.Helper()
	d := r.addDrive("HU1")
	r.connect(deviceOf(d))
	r.run()
	r.forget()
	return d
}

func (r *room) insert(d *fake.Drive, opts fake.TapeOptions) *fake.Tape {
	r.Helper()
	if opts.Generation == 0 {
		opts.Generation = 5
	}
	t, err := r.shelf.AddTape(opts)
	must(r.T, err)
	must(r.T, d.Insert(t))
	return t
}

// insertBlank puts in a blank tape and waits until the registry knows it.
func (r *room) insertBlank(d *fake.Drive) {
	r.Helper()
	r.insert(d, fake.TapeOptions{})
	settle(time.Minute)
	if got := r.get("HU1"); got.State != StateIdle || got.Loaded == nil || !got.Loaded.Blank {
		r.Fatalf("after inserting a blank tape: %+v", got)
	}
	r.forget()
}

func (r *room) get(serial string) Drive {
	r.Helper()
	d, err := r.Get(serial)
	must(r.T, err)
	return d
}

func (r *room) wantState(serial string, want State) Drive {
	r.Helper()
	d := r.get(serial)
	if d.State != want {
		r.Errorf("drive %s is %s, want %s", serial, d.State, want)
	}
	return d
}

// published returns the events since the last call.
func (r *room) published() []events.Event {
	var list []events.Event
	for {
		select {
		case m := <-r.events.C:
			list = append(list, m.Event)
		default:
			return list
		}
	}
}

func (r *room) forget() { r.published() }

func (r *room) wantEvents(what string, want ...string) {
	r.Helper()
	var got []string
	for _, e := range r.published() {
		got = append(got, e.(events.DriveUpdated).Drive)
	}
	if !slices.Equal(got, want) {
		r.Errorf("%s: drive.updated for %v, want %v", what, got, want)
	}
}

func settle(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantFault(t *testing.T, what string, err error, code fault.Code) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
		t.Errorf("%s: %v, want %s", what, err, code)
	}
}

func wantError(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", what, err, want)
	}
}

// device is a drive that counts as a real one, and whose details a test can
// change.
type device struct {
	tape.Drive
	info   tape.DriveInfo
	status func(context.Context) (tape.Status, error) // nil: ask the drive
	asked  atomic.Int32
}

func deviceOf(d tape.Drive) *device {
	info := d.Info()
	info.Simulated = false
	return &device{Drive: d, info: info}
}

func (d *device) Info() tape.DriveInfo { return d.info }

func (d *device) Status(ctx context.Context) (tape.Status, error) {
	d.asked.Add(1)
	if d.status != nil {
		return d.status(ctx)
	}
	return d.Drive.Status(ctx)
}

func TestFirstDriveIsIdleAfterStartUp(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.connect(r.addDrive("HU1"))
		if list := r.List(); len(list) != 0 {
			t.Errorf("before the first scan: %+v", list)
		}
		r.run()
		want := Drive{
			DriveInfo: tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 5-SCSI", Firmware: "FAKE",
				Device: "fake:HU1", Generation: 5, Simulated: true},
			Role: RoleAll, Version: 1, State: StateIdle,
			AlertsKnown: true, PowerOnHours: new(0), Loads: new(0), AddedAt: time.Unix(time.Now().Unix(), 0),
		}
		if list := r.List(); len(list) != 1 || !reflect.DeepEqual(list[0], want) {
			t.Errorf("List = %+v\nwant %+v", list, want)
		}
		r.wantEvents("found, and then its first answer", "HU1", "HU1")

		settle(50 * time.Minute)
		r.wantEvents("nothing happened")
		_, err := r.Get("HU2")
		wantFault(t, "Get of an unknown drive", err, fault.NotFound)
	})
}

func TestNoDrive(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.open(nil)
		r.run()
		settle(time.Hour)
		if list := r.List(); len(list) != 0 {
			t.Errorf("List = %+v, want none", list)
		}
		if r.log.Len() > 0 {
			t.Errorf("log:\n%s", r.log)
		}
		wantFault(t, "Eject", r.Eject(t.Context(), "HU1"), fault.NotFound)
	})
}

// After a restart only what is in the catalog is known, until the drive answers.
func TestRestart(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := deviceOf(r.addDrive("HU1"))
		r.connect(d)
		r.run()
		r.insert(d.Drive.(*fake.Drive), fake.TapeOptions{})
		d.Drive.(*fake.Drive).RaiseAlert(tape.AlertCleanNow)
		settle(2 * time.Hour)
		if got := r.wantState("HU1", StateNeedsCleaning); *got.PowerOnHours != 2 || *got.Loads != 1 {
			t.Errorf("health = %+v", got)
		}
		r.stop()

		check := func(when string, want State) {
			t.Helper()
			got := r.wantState("HU1", want)
			if got.Loaded != nil || got.Role != RoleAll || *got.PowerOnHours != 2 || *got.Loads != 1 || !slices.Equal(got.Alerts, []tape.Alert{tape.AlertCleanNow}) {
				t.Errorf("%s: %+v", when, got)
			}
		}
		r.open(r.source)
		check("before the first scan", StateBusy)
		wantError(t, "Use before the first scan", r.Use(t.Context(), "HU1", 1, nil), tape.ErrDriveGone)
		_, err := r.Status("HU1")
		wantError(t, "Status before the first answer", err, tape.ErrBusy)
		r.connect()
		r.run()
		check("not connected", StateGone)
		_, err = r.Status("HU1")
		wantError(t, "Status without the drive", err, tape.ErrDriveGone)

		r.connect(d)
		settle(scanEvery)
		if got := r.wantState("HU1", StateNeedsCleaning); got.Loaded == nil {
			t.Error("the tape is not known after the first answer")
		}
	})
}

func TestLaterDriveIsNew(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.withDrive()
		r.connect(r.connected[0], deviceOf(r.addDrive("HU2")))
		settle(scanEvery)
		if got := r.wantState("HU2", StateNew); got.Role != "" {
			t.Errorf("the role is %q, want none", got.Role)
		}
		r.wantState("HU1", StateIdle)

		// Real drives do not make the first simulated one a later one, and the other
		// way round.
		r.connect(append(r.connected, r.addDrive("HU3"))...)
		settle(scanEvery)
		r.wantState("HU3", StateIdle)

		var order []string
		for _, d := range r.List() {
			order = append(order, d.Serial)
		}
		if want := []string{"HU1", "HU2", "HU3"}; !slices.Equal(order, want) {
			t.Errorf("List has the order %v, want %v", order, want)
		}
	})
}

// A catalog from development must not bring a simulated drive into production.
func TestSimulatedDriveExistsOnlyWhileItIsSimulated(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.connect(r.addDrive("HU1"))
		r.run()
		r.wantState("HU1", StateIdle)
		r.stop()
		r.open(nil)
		check := func() {
			t.Helper()
			if list := r.List(); len(list) != 0 {
				t.Errorf("List = %+v, want none", list)
			}
			_, err := r.Get("HU1")
			wantFault(t, "Get", err, fault.NotFound)
			wantFault(t, "Eject", r.Eject(t.Context(), "HU1"), fault.NotFound)
		}
		check()
		r.run()
		settle(time.Minute)
		check()
		r.wantEvents("in production")
	})
}

func TestTapeInAndOut(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		blank := r.insert(d, fake.TapeOptions{})
		settle(pollEvery)
		if got := r.wantState("HU1", StateBusy); got.Loaded != nil {
			t.Errorf("while the tape is moving: Loaded = %+v", got.Loaded)
		}
		r.wantEvents("the tape is moving", "HU1")
		settle(time.Minute)
		got := r.wantState("HU1", StateIdle)
		if got.Loaded == nil || !got.Loaded.Blank || got.Loaded.Cartridge.Cartridge == "" || *got.Loads != 1 {
			t.Errorf("with a blank tape: %+v, %+v", got, got.Loaded)
		}
		status, err := r.Status("HU1")
		if err != nil || status.State != tape.StateLoaded || status.Tape == nil {
			t.Errorf("Status = %+v, %v", status, err)
		}
		r.wantEvents("the tape is ready", "HU1")

		must(t, d.Eject()) // the button on the drive
		settle(pollEvery)
		if got := r.wantState("HU1", StateIdle); got.Loaded != nil {
			t.Errorf("after the tape was ejected: Loaded = %+v", got.Loaded)
		}
		r.forget()

		must(t, d.Insert(blank))
		settle(time.Minute)
		r.forget()
		must(t, d.PullOut())
		settle(pollEvery)
		if got := r.wantState("HU1", StateIdle); got.Loaded != nil {
			t.Errorf("after the tape was pulled out: Loaded = %+v", got.Loaded)
		}
		r.wantEvents("pulled out", "HU1")
	})
}

func TestLoadedTape(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		opts fake.TapeOptions
		want Loaded
	}{
		"blank":           {fake.TapeOptions{}, Loaded{Blank: true}},
		"write-protected": {fake.TapeOptions{WriteProtected: true}, Loaded{Blank: true, WriteProtected: true}},
		"LTFS":            {fake.TapeOptions{Content: tape.ContentVolume}, Loaded{LTFS: true, Foreign: true}},
		"other data":      {fake.TapeOptions{Content: tape.ContentOther}, Loaded{Foreign: true}},
		// What cannot be read may be data. It must never look blank.
		"too new to read": {fake.TapeOptions{Generation: 8}, Loaded{Foreign: true}},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *room) {
				d := r.withDrive()
				r.insert(d, tt.opts)
				settle(time.Minute)
				got := r.get("HU1").Loaded
				if got == nil {
					t.Fatal("no tape is loaded")
				}
				if got.Cartridge.Cartridge == "" {
					t.Error("the serial number of the cartridge is missing")
				}
				summary := *got
				summary.Cartridge, summary.Stay = tape.Tape{}, ""
				if summary != tt.want {
					t.Errorf("Loaded = %+v\nwant %+v", summary, tt.want)
				}
			})
		})
	}
}

func TestNumbersOfTapes(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		var broken error
		known := map[string]string{}
		r.Recognize(func(context.Context, []string) (map[string]string, error) { return known, broken })
		d := r.withDrive()
		r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
		settle(time.Minute)
		want := func(number string, foreign bool) {
			t.Helper()
			for _, got := range []*Loaded{r.get("HU1").Loaded, r.List()[0].Loaded} {
				if got.Tape != number || got.Foreign != foreign {
					t.Errorf("the tape is %q, foreign %v, want %q, %v", got.Tape, got.Foreign, number, foreign)
				}
			}
		}
		want("", true)
		known[r.get("HU1").Loaded.Cartridge.Volume.UUID] = "T007"
		want("T007", false)
		known, broken = nil, errors.New("disk full")
		want("", true)
		if r.log.count("disk full") == 0 {
			t.Error("the log does not say why")
		}
	})
}

func TestCleaning(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		d.RaiseAlert(tape.AlertCleanPeriodic)
		settle(pollEvery)
		r.wantState("HU1", StateNeedsCleaning)
		r.wantEvents("asks for cleaning", "HU1")

		r.insert(d, fake.TapeOptions{Cleaning: true})
		settle(time.Minute)
		r.wantState("HU1", StateBusy)
		wantError(t, "Eject", r.Eject(t.Context(), "HU1"), tape.ErrBusy)
		if got := r.get("HU1"); !got.WantsCleaning() || !got.CleanedAt.IsZero() {
			t.Errorf("during the cleaning: %+v", got)
		}
		settle(5 * time.Minute)
		got := r.wantState("HU1", StateIdle)
		if got.WantsCleaning() || time.Since(got.CleanedAt) > 5*time.Minute {
			t.Errorf("after the cleaning: %+v", got)
		}
		r.forget()
		settle(30 * time.Minute)
		r.wantEvents("nothing new")

		// The date is in the catalog, and a drive that has forgotten it changes nothing.
		r.stop()
		r.open(r.source)
		if again := r.get("HU1"); !again.CleanedAt.Equal(got.CleanedAt) {
			t.Errorf("after a restart, the date is %v, want %v", again.CleanedAt, got.CleanedAt)
		}
		forgetful := deviceOf(d)
		forgetful.status = func(ctx context.Context) (tape.Status, error) {
			st, err := d.Status(ctx)
			st.CleanedAt = time.Time{}
			return st, err
		}
		r.connect(forgetful)
		r.run()
		if again := r.wantState("HU1", StateIdle); forgetful.asked.Load() == 0 || !again.CleanedAt.Equal(got.CleanedAt) {
			t.Errorf("the date is %v, want %v", again.CleanedAt, got.CleanedAt)
		}
	})
}

// A cleaning cartridge that a job was waiting for is noticed, too.
func TestCleaningDuringAJob(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insert(d, fake.TapeOptions{Cleaning: true})
		wantError(t, "Use", r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error { return d.Load(t.Context()) }), tape.ErrNoTape)
		if r.get("HU1").CleanedAt.IsZero() {
			t.Error("nobody has noticed the cleaning")
		}
	})
}

// TestTemperatureDuringAJob: a job that writes for hours does not hide what the drive says about
// itself, and an answer that fails meanwhile changes nothing.
func TestTemperatureDuringAJob(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		inner := r.addDrive("HU1")
		d := deviceOf(inner)
		var fails atomic.Pointer[error]
		d.status = func(ctx context.Context) (tape.Status, error) {
			if err := fails.Load(); err != nil {
				return tape.Status{}, *err
			}
			return inner.Status(ctx)
		}
		r.connect(d)
		r.run()
		r.insertBlank(inner)
		if got := r.get("HU1").Temperature; got != nil {
			t.Errorf("a drive that says none: %+v", got)
		}
		must(t, r.Use(t.Context(), "HU1", 7, func(lent tape.Drive) error {
			must(t, lent.Format(t.Context(), tape.FormatOptions{Name: "Movies", Barcode: "T00001L5"}))
			d.asked.Store(0)
			settle(10 * time.Minute)
			if n := d.asked.Load(); n != 0 {
				t.Errorf("asked %d times without a volume", n)
			}

			v, err := lent.Mount(t.Context(), tape.ReadWrite)
			must(t, err)
			stay := r.get("HU1").Loaded.Stay
			inner.Warm(52)
			inner.RaiseAlert(tape.AlertCleanNow)
			d.asked.Store(0)
			r.forget()
			settle(10 * time.Minute)
			if n := d.asked.Load(); n != 10 {
				t.Errorf("asked %d times in ten minutes, want 10", n)
			}
			got := r.wantState("HU1", StateBusy)
			if got.Temperature == nil || got.Temperature.Celsius != 52 || !got.WantsCleaning() || got.Loaded.Stay != stay || got.Job != 7 {
				t.Errorf("while the volume is mounted: %+v", got)
			}
			r.wantEvents("one temperature", "HU1")

			for _, err := range []error{errors.New("odd"), tape.ErrDriveGone, tape.ErrBusy} {
				fails.Store(&err)
				settle(listenEvery)
				if got := r.wantState("HU1", StateBusy); got.Temperature == nil || got.Loaded == nil || got.Loaded.Stay != stay {
					t.Errorf("after %v: %+v", err, got)
				}
			}
			fails.Store(nil)

			must(t, v.Unmount())
			d.asked.Store(0)
			settle(10 * time.Minute)
			if n := d.asked.Load(); n != 0 {
				t.Errorf("asked %d times after the unmount", n)
			}

			// Whoever forgets the volume leaves no question behind.
			_, err = lent.Mount(t.Context(), tape.ReadOnly)
			return err
		}))
		inner.PowerOff()
		settle(time.Minute)
		if got := r.wantState("HU1", StateGone); got.Temperature != nil {
			t.Errorf("a drive that is gone: %+v", got.Temperature)
		}
	})
}

// calmDevice is a drive that is not asked often.
type calmDevice struct{ *device }

func (calmDevice) PollEvery() time.Duration { return time.Minute }

func TestCalmDrive(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := deviceOf(r.addDrive("HU1"))
		r.connect(calmDevice{d})
		r.run()
		d.asked.Store(0)
		settle(time.Hour)
		if n := d.asked.Load(); n != 60 {
			t.Errorf("asked %d times in an hour, want 60", n)
		}
		// But at once when a job gives it back.
		d.asked.Store(0)
		must(t, r.Use(t.Context(), "HU1", 1, func(tape.Drive) error { return nil }))
		settle(0)
		if n := d.asked.Load(); n != 1 {
			t.Errorf("asked %d times after a job, want once", n)
		}
	})
}

func TestDriveComesBackUnderAnotherName(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)

		r.connect()
		settle(scanEvery)
		if got := r.wantState("HU1", StateGone); got.Loaded != nil || got.Device != "fake:HU1" {
			t.Errorf("disconnected: %+v", got)
		}
		r.wantEvents("disconnected", "HU1")
		wantError(t, "Eject", r.Eject(t.Context(), "HU1"), tape.ErrDriveGone)
		settle(time.Hour)
		r.wantEvents("still disconnected")

		back := deviceOf(d)
		back.info.Device = "/dev/nst1"
		r.connect(back)
		settle(scanEvery)
		got := r.wantState("HU1", StateIdle)
		if got.Device != "/dev/nst1" || got.Role != RoleAll || got.Loaded == nil || len(r.List()) != 1 {
			t.Errorf("after it came back: %+v of %d drives", got, len(r.List()))
		}

		// Two drives can swap names between two scans, so it was never missing.
		swapped := deviceOf(d)
		swapped.info.Device = "/dev/nst0"
		r.forget()
		r.connect(swapped)
		settle(scanEvery)
		if got := r.wantState("HU1", StateIdle); got.Device != "/dev/nst0" || swapped.asked.Load() == 0 {
			t.Errorf("after the swap: %+v", got)
		}
		r.wantEvents("swapped", "HU1")

		// The name is in the catalog too.
		r.stop()
		r.open(nil)
		if rows, err := r.store.Read().ListDrives(t.Context()); err != nil || len(rows) != 1 || rows[0].Device != "/dev/nst0" {
			t.Errorf("rows = %+v, %v", rows, err)
		}
	})
}

// A drive on another computer stays there in the catalog, so a page can say which computer to
// switch on after a restart, and a drive that moves to this computer is here.
func TestDriveOnAnotherComputer(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := deviceOf(r.addDrive("HU1"))
		d.info.Computer = "workshop"
		r.connect(d)
		r.run()
		r.connect()
		settle(scanEvery)
		if got := r.wantState("HU1", StateGone); got.Computer != "workshop" {
			t.Errorf("gone: %+v", got)
		}
		r.stop()
		r.open(r.source)
		if got := r.get("HU1"); got.Computer != "workshop" {
			t.Errorf("after a restart: %+v", got)
		}
		here := deviceOf(d.Drive)
		r.connect(here)
		r.run()
		if got := r.wantState("HU1", StateIdle); got.Computer != "" {
			t.Errorf("in this computer: %+v", got)
		}
	})
}

func TestDriveIsSwitchedOff(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		r.insertBlank(d)
		d.PowerOff()
		settle(pollEvery)
		if got := r.wantState("HU1", StateGone); got.Loaded != nil {
			t.Errorf("Loaded = %+v", got.Loaded)
		}
		r.wantEvents("switched off", "HU1")
		settle(time.Hour)
		r.wantEvents("still off")
		d.PowerOn()
		settle(time.Minute)
		if got := r.wantState("HU1", StateBusy); got.Loaded != nil {
			t.Errorf("Loaded = %+v while the drive starts", got.Loaded)
		}
		settle(2 * time.Minute)
		if got := r.wantState("HU1", StateIdle); got.Loaded == nil {
			t.Error("the tape that stayed inside is not known")
		}
	})
}

func TestFailedScan(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.withDrive()
		r.failScans(errors.New("read /sys: too many open files"))
		settle(time.Minute)
		r.wantState("HU1", StateIdle)
		r.wantEvents("a failed scan says nothing")
		if n := r.log.count("too many open files"); n != 1 {
			t.Errorf("the problem is %d times in the log, want once", n)
		}
	})
}

func TestUselessDrivesAreIgnored(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		first, nameless := r.addDrive("HU1"), deviceOf(r.addDrive("HU2"))
		second := deviceOf(first)
		second.info.Device = "/dev/nst7"
		nameless.info.Serial = ""
		r.connect(first, second, nameless)
		r.run()
		if list := r.List(); len(list) != 1 || list[0].Device != "fake:HU1" {
			t.Errorf("List = %+v, want only the first one", list)
		}
		settle(time.Minute)
		if n := r.log.count("cannot find all tape drives"); n != 1 {
			t.Errorf("the problem is in %d lines of the log, want one", n)
		}
	})
}

// LTFS or another program can hold the device without the registry knowing.
func TestDriveThatAnotherProgramUsesIsBusyAndNotGone(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		f := r.addDrive("HU1")
		d := deviceOf(f)
		var answer atomic.Value
		answer.Store(errors.New(""))
		d.status = func(ctx context.Context) (tape.Status, error) {
			if err := answer.Load().(error); err.Error() != "" {
				return tape.Status{}, err
			}
			return f.Status(ctx)
		}
		r.connect(d)
		r.run()
		r.insertBlank(f)

		// All values in an atomic.Value must have the same type.
		answer.Store(errors.New("i/o error"))
		settle(time.Minute)
		if got := r.wantState("HU1", StateIdle); got.Loaded == nil {
			t.Error("an unknown error made the registry forget the tape")
		}
		r.wantEvents("an unknown error ends the stay of the tape", "HU1")
		if n := r.log.count("i/o error"); n != 1 {
			t.Errorf("the problem is %d times in the log, want once", n)
		}

		d2 := deviceOf(f)
		d2.status = func(context.Context) (tape.Status, error) { return tape.Status{}, tape.ErrBusy }
		r.connect(d2)
		settle(time.Minute)
		if got := r.wantState("HU1", StateBusy); got.Loaded == nil {
			t.Error("a busy drive made the registry forget the tape")
		}
		_, err := r.Status("HU1")
		wantError(t, "Status", err, tape.ErrBusy)
	})
}

func TestNewDriveWaitsForTheCatalog(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		must(t, r.store.Close())
		r.connect(r.addDrive("HU1"))
		r.run()
		settle(time.Minute)
		if list := r.List(); len(list) != 0 {
			t.Errorf("List = %+v, but a drive without a row would lose its role", list)
		}
		r.wantEvents("nothing is stored")
		if n := r.log.count("store the new drive HU1"); n != 1 {
			t.Errorf("the problem is %d times in the log, want once", n)
		}
	})
}

// The state is true even when the catalog cannot be written, for example because
// the disk is full.
func TestStateDoesNotNeedTheCatalog(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		must(t, r.store.Close())
		r.insert(d, fake.TapeOptions{})
		settle(time.Minute)
		if got := r.wantState("HU1", StateIdle); got.Loaded == nil {
			t.Error("the tape is not known")
		}
		r.wantEvents("inserted and ready", "HU1", "HU1")
		if n := r.log.count("cannot store the state"); n != 1 {
			t.Errorf("the problem is %d times in the log, want once", n)
		}
	})
}

func TestWhichDriveNeedsSomebody(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		drive              Drive
		you, clean, decide bool
	}{
		"nothing is wrong":             {Drive{Role: RoleAll, State: StateIdle}, false, false, false},
		"it asks for cleaning":         {Drive{Role: RoleAll, State: StateNeedsCleaning, Alerts: []tape.Alert{tape.AlertCleanNow}}, true, true, false},
		"a cartridge is at work":       {Drive{Role: RoleAll, State: StateBusy, Cleaning: true, Alerts: []tape.Alert{tape.AlertCleaningMedia, tape.AlertCleanNow}}, false, false, false},
		"another flag meanwhile":       {Drive{Role: RoleAll, State: StateBusy, Cleaning: true, Alerts: []tape.Alert{tape.AlertTemperature}}, true, false, false},
		"another flag":                 {Drive{Role: RoleAll, State: StateIdle, Alerts: []tape.Alert{tape.AlertTemperature}}, true, false, false},
		"gone, and it has asked":       {Drive{Role: RoleAll, State: StateGone, Alerts: []tape.Alert{tape.AlertCleanPeriodic}}, true, true, false},
		"replaced and gone":            {Drive{State: StateGone, Version: 2, Alerts: []tape.Alert{tape.AlertCleanNow, tape.AlertCleaningExpired}}, false, false, false},
		"new":                          {Drive{State: StateNew, Version: 1}, true, false, true},
		"new, and somebody said later": {Drive{State: StateNew, Version: 1, Dismissed: true}, false, false, false},
		"replaced":                     {Drive{State: StateNew, Version: 2}, false, false, false},
	} {
		if you, clean, decide := tt.drive.NeedsYou(), tt.drive.AsksForCleaning(), tt.drive.Undecided(); you != tt.you || clean != tt.clean || decide != tt.decide {
			t.Errorf("%s: needs somebody %t, asks for cleaning %t, waits for a decision %t; want %t, %t, %t", name, you, clean, decide, tt.you, tt.clean, tt.decide)
		}
	}
	expired := Drive{Role: RoleAll, State: StateIdle, Alerts: []tape.Alert{tape.AlertCleaningExpired}}
	if !expired.CartridgeExpired() || !expired.NeedsYou() {
		t.Error("nobody hears that the cleaning cartridge is used up")
	}
}
