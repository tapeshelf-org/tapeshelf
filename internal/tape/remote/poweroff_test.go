package remote

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// button is a PowerSwitch that switches nothing off.
type button struct {
	mu                sync.Mutex
	pressed, released int
	broken            error
	taken             bool // the computer takes each request at once
}

func (b *button) Usable() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.broken
}

func (b *button) Press() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.broken == nil {
		b.pressed++
	}
	return b.broken
}

func (b *button) Release() (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.released++
	return b.taken, nil
}

func (b *button) times() (pressed, released int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pressed, b.released
}

// powerRig has a drive with a blank tape, a spool and a button, over a line.
func powerRig(t *testing.T, o fake.DriveOptions) (*rig, *button, *line) {
	r := newRig(t, usual, o, 0, withSpool(t, 1e6))
	b := &button{}
	r.agent.o.Power = b
	l := newLine()
	r.connect(l.way)
	return r, b, l
}

func (r *rig) powerState() PowerState {
	r.Helper()
	p := r.conn.Computer().Power
	if p == nil {
		r.Fatal("the agent does not allow it")
	}
	return *p
}

// It is asked once, and afterwards nothing begins and no drive is offered, also to another
// connection.
func TestPowerOff(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, b, _ := powerRig(t, fake.DriveOptions{})
		r.ready()
		d := r.drive()
		r.ok(r.conn.PowerOff(t.Context()))
		r.ok(r.conn.PowerOff(t.Context())) // the second click
		if pressed, released := b.times(); pressed != 1 || released != 0 {
			t.Errorf("pressed %d times, released %d times", pressed, released)
		}
		for what, err := range map[string]error{
			"load": d.Load(t.Context()), "eject": d.Eject(), "format": d.Format(t.Context(), names),
			"erase": d.Erase(t.Context(), r.cartridge()), "chip": tape.WriteChip(t.Context(), d, r.cartridge(), "x"),
		} {
			if !errors.Is(err, tape.ErrDriveGone) {
				t.Errorf("%s afterwards: %v", what, err)
			}
		}
		_, err := d.Mount(t.Context(), tape.ReadOnly)
		r.is(err, tape.ErrDriveGone)
		synctest.Wait()
		check := func() {
			t.Helper()
			if o := r.conn.Offers(); len(o) != 1 || o[0].Drive != nil || o[0].Work != PoweringOff || !r.powerState().Off {
				t.Errorf("offered: %+v, %+v", o, r.powerState())
			}
		}
		check()
		r.conn.Close()
		r.connect(newLine().way)
		check()
	})
}

// Each reason alone keeps the computer on, whatever the main program wants. Afterwards everything
// works, and it can be switched off.
func TestReasonsToStayOn(t *testing.T) {
	t.Parallel()
	loaded := func(r *rig) { r.ok(r.real.Load(r.Context())) }
	formatted := func(r *rig) { r.ready() }
	during := func(f func(r *rig, ctx context.Context) error) func(*rig) func() {
		return func(r *rig) func() {
			ctx, stop := context.WithCancel(r.Context())
			done := make(chan struct{})
			go func() { defer close(done); _ = f(r, ctx) }()
			return func() { stop(); <-done; pass(time.Hour) }
		}
	}
	mount := func(mode tape.MountMode) func(*rig) func() {
		return func(r *rig) func() {
			v, err := r.drive().Mount(r.Context(), mode)
			r.ok(err)
			return func() { r.ok(v.Unmount()) }
		}
	}
	for name, tt := range map[string]struct {
		before func(*rig)
		// begin begins it, and returns what ends it.
		begin func(*rig) func()
		drive fake.DriveOptions
		why   string
	}{
		"load":              {func(*rig) {}, during(func(r *rig, ctx context.Context) error { return r.drive().Load(ctx) }), fake.DriveOptions{}, "loads a tape"},
		"eject":             {loaded, during(func(r *rig, _ context.Context) error { return r.drive().Eject() }), fake.DriveOptions{}, "ejects a tape"},
		"format":            {loaded, during(func(r *rig, ctx context.Context) error { return r.drive().Format(ctx, names) }), fake.DriveOptions{}, "formats a tape"},
		"erase":             {formatted, during(func(r *rig, ctx context.Context) error { return r.drive().Erase(ctx, r.cartridge()) }), fake.DriveOptions{}, "erases a tape"},
		"mount":             {formatted, during(func(r *rig, ctx context.Context) error { _, err := r.drive().Mount(ctx, tape.ReadOnly); return err }), fake.DriveOptions{}, "A tape is mounted"},
		"mounted for a job": {formatted, mount(tape.ReadWrite), fake.DriveOptions{}, "A tape is mounted"},
		"mounted to check":  {formatted, mount(tape.ReadOnly), fake.DriveOptions{}, "A tape is mounted"},
		"unmount": {formatted, func(r *rig) func() {
			v := r.mount()
			r.ok(put(r.Context(), v, "a", bytesOf("a", 1000)))
			done := make(chan struct{})
			go func() { defer close(done); r.ok(v.Unmount()) }()
			return func() { <-done }
		}, fake.DriveOptions{}, "still writes what waits in the spool"},
		"somebody has pushed a tape in": {func(*rig) {}, func(r *rig) func() {
			r.ok(r.real.Load(r.Context()))
			r.ok(r.real.Eject())
			r.ok(r.real.TakeOut())
			r.ok(r.real.Insert(r.tape))
			return func() { pass(time.Hour) }
		}, fake.DriveOptions{}, "loads or ejects a tape"},
		"a cleaning cartridge": {loaded, func(r *rig) func() {
			r.ok(r.real.Eject())
			r.ok(r.real.TakeOut())
			cleaner, err := r.shelf.AddTape(fake.TapeOptions{Cleaning: true})
			r.ok(err)
			r.ok(r.real.Insert(cleaner))
			return func() { pass(time.Hour) }
		}, fake.DriveOptions{}, "cleaning cartridge"},
		"a new tape is measured": {func(*rig) {}, func(r *rig) func() {
			fresh, err := r.shelf.AddTape(fake.TapeOptions{Generation: 9, Calibration: time.Hour})
			r.ok(err)
			r.ok(r.real.Eject())
			r.ok(r.real.TakeOut())
			r.ok(r.real.Insert(fresh))
			return func() { pass(2 * time.Hour) }
		}, fake.DriveOptions{Serial: "HU9", Generation: 9}, "measures a new tape"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r, b, _ := powerRig(t, tt.drive)
				tt.before(r)
				end := tt.begin(r)
				synctest.Wait()
				err := r.conn.PowerOff(t.Context())
				if !errors.Is(err, tape.ErrBusy) || !strings.Contains(err.Error(), tt.why) {
					t.Errorf("%v, want %q", err, tt.why)
				}
				if pressed, _ := b.times(); pressed != 0 {
					t.Error("the computer goes off")
				}
				if o := r.conn.Offers(); len(o) != 1 || o[0].Drive == nil {
					t.Errorf("the drive is not offered any more: %+v", o)
				}
				end()
				r.ok(r.conn.PowerOff(t.Context()))
				if pressed, _ := b.times(); pressed != 1 {
					t.Error("the computer stays on")
				}
			})
		})
	}
}

// What an interrupted job has left in the spool keeps the computer on, and so does a tape that an
// earlier connection still writes.
func TestSpoolKeepsTheComputerOn(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, b, l := powerRig(t, fake.DriveOptions{})
		r.ready()
		v := r.spooled()
		r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{Everything: true, Total: 1e9}))
		r.ok(put(t.Context(), v, "a", bytesOf("a", 1000)))
		_, err := v.Mark()
		r.ok(err)
		l.cut()
		pass(time.Hour)
		r.connect(newLine().way)
		if err := r.conn.PowerOff(t.Context()); !errors.Is(err, tape.ErrBusy) || !strings.Contains(err.Error(), "Files wait in the spool") {
			t.Errorf("%v", err)
		}
		v = r.spooled()
		r.ok(v.Begin(t.Context(), "key", tape.SpoolOptions{})) // writes them
		r.ok(v.Unmount())
		if got := r.onTape(); len(got) != 1 {
			t.Errorf("the tape has %q", got)
		}
		r.ok(r.conn.PowerOff(t.Context()))
		if pressed, _ := b.times(); pressed != 1 {
			t.Errorf("pressed %d times", pressed)
		}
	})
}

// asked is a drive whose volume says how much room it has only when the test lets it, as LTFS says
// nothing while it writes an index.
type asked struct {
	tape.Drive
	answers chan struct{}
	open    atomic.Int32 // questions without an answer
}

func (d *asked) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := d.Drive.Mount(ctx, mode)
	return askedVolume{v, d}, err
}

type askedVolume struct {
	tape.Volume
	d *asked
}

func (v askedVolume) Usage() (tape.Usage, error) {
	v.d.open.Add(1)
	defer v.d.open.Add(-1)
	<-v.d.answers
	return v.Volume.Usage()
}

// Once Unmount has returned, the tape is no reason to stay on. The call that has mounted it still
// waits then for the answer to a question of its own.
func TestPowerOffRightAfterUnmount(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		d := &asked{answers: make(chan struct{}, 1)}
		defer close(d.answers)
		r := newRig(t, usual, fake.DriveOptions{}, 0, func(real tape.Drive) tape.Drive { d.Drive = real; return d })
		b := &button{}
		r.agent.o.Power = b
		r.connect(newLine().way)
		r.ready()
		d.answers <- struct{}{} // for the mount
		v := r.mount()
		pass(usual.usage + time.Second) // it asks again
		r.ok(v.Unmount())
		r.ok(r.conn.PowerOff(t.Context()))
		if pressed, _ := b.times(); pressed != 1 {
			t.Error("the computer stays on")
		}
		if d.open.Load() != 1 {
			t.Error("the question has its answer, so this test shows nothing")
		}
	})
}

// slow is a drive that needs a while to say how it is.
type slow struct {
	tape.Drive
	takes time.Duration
	err   error
}

func (d *slow) Status(ctx context.Context) (tape.Status, error) {
	time.Sleep(d.takes)
	if d.err != nil {
		return tape.Status{}, d.err
	}
	return d.Drive.Status(ctx)
}

// A mount that comes while the agent makes up its mind waits for that. It never runs in a computer
// that goes off, and it does not fail because of a question that was answered with no.
func TestMountWhileDeciding(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]error{"off": nil, "on": errors.New("the cable is loose")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				d := &slow{takes: 5 * time.Second, err: broken}
				r := newRig(t, usual, fake.DriveOptions{}, 0, func(real tape.Drive) tape.Drive { d.Drive = real; return d })
				b := &button{}
				r.agent.o.Power = b
				r.ready()
				r.connect(newLine().way)
				off := make(chan error, 1)
				go func() { off <- r.conn.PowerOff(t.Context()) }()
				time.Sleep(time.Second)
				v, err := r.drive().Mount(t.Context(), tape.ReadOnly)
				pressed, _ := b.times()
				if broken == nil {
					r.ok(<-off)
					r.is(err, tape.ErrDriveGone)
					if pressed != 1 {
						t.Error("the computer stays on")
					}
					return
				}
				r.is(<-off, tape.ErrBusy)
				r.ok(err)
				r.ok(v.Unmount())
				if pressed != 0 {
					t.Error("the computer goes off")
				}
			})
		})
	}
}

// A computer that is still on after some minutes works again, and says what went wrong.
func TestStillOn(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		taken bool
		says  string
	}{"nobody took the request": {false, "tapeshelf-poweroff.path"}, "it does not go off": {true, "journalctl -u tapeshelf-poweroff.service"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, func(t *testing.T) {
				r, b, _ := powerRig(t, fake.DriveOptions{})
				r.ready()
				b.taken = tt.taken
				r.ok(r.conn.PowerOff(t.Context()))
				pass(usual.patience - time.Second)
				if o := r.conn.Offers(); o[0].Drive != nil {
					t.Error("the drive is back too early")
				}
				pass(2 * time.Second)
				p := r.powerState()
				if p.Off || !strings.Contains(p.Failed, tt.says) || time.Since(p.FailedAt) > 2*time.Second {
					t.Errorf("%+v", p)
				}
				if _, released := b.times(); released != 1 {
					t.Errorf("released %d times", released)
				}
				v, err := r.drive().Mount(t.Context(), tape.ReadOnly)
				r.ok(err)
				r.ok(v.Unmount())
				r.ok(r.conn.PowerOff(t.Context()))
				pass(time.Second)
				if p := r.powerState(); !p.Off || p.Failed != "" {
					t.Errorf("the next time: %+v", p)
				}
			})
		})
	}
}

// Only the settings of the agent allow it, and an agent from before this field looks like one that
// does not. The main program does not even ask then.
func TestPowerOffIsNotAllowed(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r := newRig(t, usual, fake.DriveOptions{}, 0, nil)
		r.connect(newLine().way)
		if p := r.conn.Computer().Power; p != nil {
			t.Errorf("%+v", p)
		}
		r.is(r.conn.PowerOff(t.Context()), errors.ErrUnsupported)
		// And whoever asks all the same gets no as an answer.
		_, err := r.conn.run(t.Context(), "/poweroff", struct{}{}, nil, func(k *running) { k.tell("go") })
		r.is(err, errors.ErrUnsupported)
		text, err := json.Marshal(r.agent.list(r.agent.session))
		if err != nil || strings.Contains(string(text), "Power") {
			t.Errorf("an older program gets %s, %v", text, err)
		}
	})
}

// A request that arrives after the computer has slept switches nothing off.
func TestLatePowerOff(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, b, _ := powerRig(t, fake.DriveOptions{})
		asked := 0
		r.agent.wall = func() time.Time {
			asked++
			return time.Now().Add(time.Duration(asked-1) * time.Hour)
		}
		r.is(r.conn.PowerOff(t.Context()), tape.ErrDriveGone)
		if pressed, _ := b.times(); pressed != 0 {
			t.Error("the computer goes off")
		}
	})
}

// An agent that ends takes back a request that nobody has taken, so that it cannot come true later.
func TestShutdownTakesTheRequestBack(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, b, _ := powerRig(t, fake.DriveOptions{})
		r.ready()
		r.ok(r.conn.PowerOff(t.Context()))
		r.agent.Shutdown(t.Context())
		if _, released := b.times(); released != 1 {
			t.Errorf("released %d times", released)
		}
		pass(time.Hour)
	})
}

func TestPowerFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	request := filepath.Join(dir, "request")
	f := PowerFolder(dir)
	if err := errors.Join(f.Usable(), f.Press()); err != nil {
		t.Fatal(err)
	}
	if text, err := os.ReadFile(request); err != nil || !strings.HasPrefix(string(text), "tapeshelf has asked at ") {
		t.Errorf("%q, %v", text, err)
	}
	if left, err := filepath.Glob(filepath.Join(dir, "*")); err != nil || len(left) != 1 {
		t.Errorf("the folder has %q, %v", left, err)
	}
	if taken, err := f.Release(); taken || err != nil {
		t.Errorf("%v, %v", taken, err)
	}
	if taken, err := f.Release(); !taken || err != nil {
		t.Errorf("after somebody has taken it: %v, %v", taken, err)
	}

	// A start takes away what an earlier one has left.
	if err := f.Press(); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	start := func(p PowerSwitch) string {
		log.Reset()
		NewAgent(AgentOptions{Power: p, Log: slog.New(slog.NewTextHandler(&log, nil))})
		return log.String()
	}
	if said := start(f); !strings.Contains(said, "may switch this computer off") {
		t.Errorf("the log says %q", said)
	}
	if _, err := os.Stat(request); err == nil {
		t.Error("an old request is still there after the start")
	}

	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{filepath.Join(dir, "none"): "is missing", file: "is no folder"} {
		f := PowerFolder(path)
		for _, err := range []error{f.Usable(), f.Press()} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", path, err, want)
			}
		}
		if said := start(f); !strings.Contains(said, "level=ERROR") || !strings.Contains(said, want) {
			t.Errorf("the log says %q", said)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "none")); err == nil {
		t.Error("a missing folder was made, and nobody looks into it")
	}
}

// A folder that is wrong is said to the main program, and the computer stays on.
func TestBrokenSwitch(t *testing.T) {
	t.Parallel()
	in(t, func(t *testing.T) {
		r, b, _ := powerRig(t, fake.DriveOptions{})
		r.ready()
		b.mu.Lock()
		b.broken = errors.New("the folder is missing")
		b.mu.Unlock()
		pass(5 * time.Second)
		if p := r.powerState(); p.Broken != "the folder is missing" {
			t.Errorf("%+v", p)
		}
		if err := r.conn.PowerOff(t.Context()); err == nil || !strings.Contains(err.Error(), "the folder is missing") {
			t.Errorf("%v", err)
		}
		if o := r.conn.Offers(); o[0].Drive == nil {
			t.Errorf("%+v", o)
		}
	})
}
