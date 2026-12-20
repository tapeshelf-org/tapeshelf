package ltfs

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// newLTO9 is an LTO-9 drive with a new tape that it has begun to calibrate.
func newLTO9(t *testing.T) (r *rig, commands func() [][]byte) {
	r = newRig(t)
	r.scsi.product, r.scsi.density = "Ultrium 9-SCSI", 0x60
	r.scsi.state, r.scsi.calibrating = loading, true
	r.Drive = restarted(t, r)
	var sent [][]byte
	r.scsi.onCommand = func(cdb []byte) { r.scsi.set(func() { sent = append(sent, slices.Clone(cdb)) }) }
	return r, func() (all [][]byte) {
		r.scsi.set(func() { all, sent = sent, nil })
		return all
	}
}

// restarted is the same drive for a process that has just begun.
func restarted(t *testing.T, r *rig) *Drive {
	return assemble(DriveConfig{
		Info:     tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 9-SCSI", Device: "/dev/sg1", Generation: 9},
		StateDir: "/nowhere",
		Log:      slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, r.ltfs, r.scsi.device)
}

// wantQuiet fails the test for a command that could disturb a calibration.
func wantQuiet(t *testing.T, sent [][]byte) {
	t.Helper()
	if len(sent) == 0 {
		t.Error("nobody has asked the drive")
	}
	for _, cdb := range sent {
		if cdb[0] != 0x00 && (cdb[0] != 0x4D || cdb[2]&0x3F != 0x11) {
			t.Errorf("the drive got % X while it calibrates a tape", cdb)
			return
		}
	}
}

// wantStill fails the test for a command that loads or ejects the tape.
func wantStill(t *testing.T, sent [][]byte) {
	t.Helper()
	for _, cdb := range sent {
		if cdb[0] == 0x1B {
			t.Errorf("the drive got % X", cdb)
		}
	}
}

// TestCalibration is a new LTO-9 tape that takes the longest time that the makers allow.
func TestCalibration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, commands := newLTO9(t)
		begun := time.Now()
		if st := r.status(); st.State != tape.StateMoving || st.Tape != nil || !st.Calibrating.Equal(begun) {
			t.Errorf("at first: %+v", st)
		}
		done := make(chan error)
		go func() { done <- r.Load(t.Context()) }()
		time.Sleep(90 * time.Minute)
		synctest.Wait()
		if st := r.status(); !st.Calibrating.Equal(begun) {
			t.Errorf("after 90 minutes it calibrates since %v, want %v", st.Calibrating, begun)
		}
		r.want("Eject", r.Eject(), tape.ErrBusy)
		r.want("Format", r.Format(t.Context(), options), tape.ErrBusy)
		wantQuiet(t, commands())

		// A job that is cancelled, and tapeshelf that starts again. Neither stops the drive.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r.want("Load", r.Load(ctx), context.Canceled)
		again := restarted(t, r)
		if st, err := again.Status(t.Context()); err != nil || st.Calibrating.IsZero() {
			t.Errorf("after a restart: %+v, %v", st, err)
		}
		wantQuiet(t, commands())

		time.Sleep(30 * time.Minute)
		r.scsi.set(func() { r.scsi.state, r.scsi.calibrating = sense{}, false })
		r.must(<-done)
		if took := time.Since(begun); took > 2*time.Hour+time.Minute {
			t.Errorf("Load has noticed the end only after %v", took)
		}
		if st := r.status(); !st.Calibrating.IsZero() || st.Tape == nil || st.Tape.Generation != 9 || st.Tape.Content != tape.ContentBlank {
			t.Errorf("afterwards: %+v", st)
		}
		r.wantCalls()
		wantStill(t, commands())
	})
}

// TestCalibrationUnsaid is a drive without the page that tells about it.
func TestCalibrationUnsaid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, commands := newLTO9(t)
		r.scsi.unknown = 0x11
		begun := time.Now()
		if st := r.status(); st.State != tape.StateMoving || !st.Calibrating.IsZero() {
			t.Errorf("at first: %+v", st)
		}
		time.Sleep(calibrationAssumed)
		if st := r.status(); !st.Calibrating.Equal(begun) {
			t.Errorf("after %v: %+v", calibrationAssumed, st)
		}
		wantStill(t, commands())

		// A new tape begins from the start, also if nobody has looked in between.
		r.scsi.set(func() { r.scsi.news = []sense{resetNews} })
		time.Sleep(time.Minute)
		if st := r.status(); !st.Calibrating.IsZero() {
			t.Errorf("after a reset: %+v", st)
		}
		// Even that ends.
		begun = time.Now()
		err := r.Load(t.Context())
		if took := time.Since(begun); err == nil || errors.Is(err, tape.ErrDriveGone) || took < 2*time.Hour || took > 4*time.Hour {
			t.Errorf("a tape that never becomes ready: %v after %v", err, took)
		}
		wantStill(t, commands())
	})
}

// TestOnlyLTO9Calibrates is a drive of another generation, which has nothing to say about it.
func TestOnlyLTO9Calibrates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.scsi.state = loading
		asked := false
		r.scsi.onCommand = func(cdb []byte) { asked = asked || cdb[0] == 0x4D && cdb[2]&0x3F == 0x11 }
		for range 10 {
			if st := r.status(); st.State != tape.StateMoving || !st.Calibrating.IsZero() {
				t.Fatalf("%+v", st)
			}
			time.Sleep(time.Minute)
		}
		if asked {
			t.Error("an LTO-5 drive was asked whether it calibrates a tape")
		}
	})
}

// TestIncompatibleCartridge is a tape that the drive does not pull in. The chip still says
// what it is.
func TestIncompatibleCartridge(t *testing.T) {
	for _, state := range []sense{{key: 2, code: 0x3000}, {key: 3, code: 0x3000}} {
		r := newRig(t)
		r.scsi.state, r.scsi.override = state, map[uint16][]byte{0x0405: memoryValue(0x0405, 0x80, []byte{0x46})}
		st := r.status()
		if st.State != tape.StateLoaded || st.Tape == nil || st.Tape.Content != tape.ContentUnknown || st.Tape.Generation != 4 || st.Tape.Cartridge != "ABC1234567" {
			t.Fatalf("%+v", st)
		}
		r.want("Format", r.Format(t.Context(), options), tape.ErrGeneration)
		r.want("Erase", r.Erase(t.Context(), st.Tape.Cartridge), tape.ErrGeneration)
		_, err := r.Mount(t.Context(), tape.ReadWrite)
		if err == nil {
			t.Error("it was mounted")
		}
		r.wantCalls()
		r.must(r.Eject())
	}
}
