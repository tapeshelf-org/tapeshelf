package drives

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// use runs a job with the drive.
func (r *room) use(f func(d tape.Drive) error) {
	r.Helper()
	must(r.T, r.Use(r.Context(), "HU1", 1, f))
}

func (r *room) write() {
	r.Helper()
	r.use(func(d tape.Drive) error {
		v, err := d.Mount(r.Context(), tape.ReadWrite)
		if err != nil {
			return err
		}
		return v.Unmount()
	})
}

// wantUsed checks what a page sees, and what the next job hears.
func (r *room) wantUsed(when string, want bool) {
	r.Helper()
	if l := r.get("HU1").Loaded; l == nil || l.Used != want {
		r.Errorf("%s: the page sees %+v, want a used tape: %v", when, l, want)
	}
	r.use(func(d tape.Drive) error {
		if Used(d) != want {
			r.Errorf("%s: the next job hears %v, want %v", when, Used(d), want)
		}
		return nil
	})
}

// restart ends the process and starts another one.
func (r *room) restart() {
	r.Helper()
	r.stop()
	r.open(r.source)
	r.run()
	settle(time.Minute)
}

// The tape of the job before is not one that somebody has inserted by mistake.
func TestUsedTape(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do   func(t *testing.T, r *room, d *fake.Drive, in *fake.Tape)
		used bool
	}{
		"just inserted":  {func(*testing.T, *room, *fake.Drive, *fake.Tape) {}, false},
		"written":        {func(_ *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) { r.write() }, true},
		"written, later": {func(_ *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) { r.write(); settle(24 * time.Hour) }, true},
		"read, the right": {func(_ *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			r.use(func(d tape.Drive) error { Uses(d); return nil })
		}, true},
		// A job that only looks for a blank tape mounts a strange one to see what is on it.
		"only looked at": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			r.use(func(d tape.Drive) error {
				v, err := d.Mount(t.Context(), tape.ReadOnly)
				if err != nil {
					return err
				}
				return v.Unmount()
			})
		}, false},
		"erased and formatted": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			r.use(func(d tape.Drive) error {
				if err := d.Erase(t.Context(), r.get("HU1").Loaded.Cartridge.Cartridge); err != nil {
					return err
				}
				return d.Format(t.Context(), tape.FormatOptions{Name: "T001", Barcode: "AAAAAAL5"})
			})
		}, true},
		"the drive refuses to format it": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			r.use(func(d tape.Drive) error {
				wantError(t, "Format", d.Format(t.Context(), tape.FormatOptions{Name: "T001", Barcode: "AAAAAAL5"}), tape.ErrNotBlank)
				return nil
			})
		}, false},
		"inserted again": {func(t *testing.T, r *room, d *fake.Drive, in *fake.Tape) {
			r.write()
			must(t, d.Eject())
			settle(pollEvery)
			must(t, d.Insert(in))
		}, false},
		"inserted again between two looks": {func(t *testing.T, r *room, d *fake.Drive, in *fake.Tape) {
			r.write()
			settle(time.Minute)
			must(t, d.PullOut())
			must(t, d.Insert(in))
		}, false},
		"exchanged": {func(t *testing.T, r *room, d *fake.Drive, _ *fake.Tape) {
			r.write()
			must(t, d.PullOut())
			r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
		}, false},
		"the drive is off for a moment": {func(_ *testing.T, r *room, d *fake.Drive, _ *fake.Tape) {
			r.write()
			d.PowerOff()
			settle(time.Minute)
			d.PowerOn()
			settle(2 * time.Minute) // it starts first
		}, true},
		"restart":                         {func(_ *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) { r.write(); r.restart() }, true},
		"restart, and nobody has used it": {func(_ *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) { settle(time.Minute); r.restart() }, false},
		"exchanged while nobody looked": {func(t *testing.T, r *room, d *fake.Drive, _ *fake.Tape) {
			r.write()
			r.stop()
			must(t, d.PullOut())
			r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
			r.restart()
		}, false},
		"inserted again while nobody looked, after it was ejected": {func(t *testing.T, r *room, d *fake.Drive, in *fake.Tape) {
			r.write()
			r.use(func(d tape.Drive) error { return d.Eject() })
			r.stop()
			must(t, d.Insert(in))
			r.restart()
		}, false},
		// Nobody can know, so the page must not blame anybody.
		"a catalog from before": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			r.stop()
			must(t, r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.DeleteDriveTapes(t.Context()) }))
			r.restart()
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *room) {
				d := r.withDrive()
				in := r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
				settle(time.Minute)
				tt.do(t, r, d, in)
				settle(time.Minute)
				r.wantUsed(name, tt.used)
			})
		})
	}
}

// After a crash, the tape has another volume or none, and still nobody has exchanged it.
func TestUsedAfterCrashDuringFormat(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		f := r.withDrive()
		r.insert(f, fake.TapeOptions{})
		settle(time.Minute)
		// The drive stops to answer in the middle, and the process ends.
		wantError(t, "Use", r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
			return d.(*lease).changing(func() error {
				f.PowerOff()
				return tape.ErrDriveGone
			})
		}), tape.ErrDriveGone)
		r.stop()
		f.PowerOn()
		settle(3 * time.Minute)
		must(t, f.Format(t.Context(), tape.FormatOptions{Name: "T001", Barcode: "AAAAAAL5"}))
		r.restart()
		r.wantUsed("after the crash", true)
	})
}

// Each drive has an answer of its own.
func TestUsedWithTwoDrives(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		one, two := r.addDrive("HU1"), r.addDrive("HU2")
		r.connect(deviceOf(one), deviceOf(two))
		r.run()
		for _, d := range []*fake.Drive{one, two} {
			r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
		}
		settle(time.Minute)
		r.write()
		r.restart()
		r.wantUsed("the drive that has written", true)
		if l := r.get("HU2").Loaded; l == nil || l.Used {
			t.Errorf("the other drive has %+v, want one that nobody has used", l)
		}
	})
}
