package drives

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// withLTO9 connects an LTO-9 drive with a new tape, which needs the longest time.
func (r *room) withLTO9() *fake.Drive {
	r.Helper()
	d, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 9})
	must(r.T, err)
	r.connect(deviceOf(d))
	r.run()
	r.insert(d, fake.TapeOptions{Generation: 9, Calibration: 2 * time.Hour})
	settle(time.Minute)
	return d
}

func TestCalibration(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.withLTO9()
		since := r.wantState("HU1", StateBusy).Calibrating
		if since.IsZero() || time.Since(since) > 2*time.Minute {
			t.Errorf("it calibrates since %v", since)
		}
		r.forget()
		settle(30 * time.Minute)
		r.wantEvents("nothing has changed")
		settle(30 * time.Minute)
		if got := r.wantState("HU1", StateBusy); !got.Calibrating.Equal(since) || got.Loaded != nil {
			t.Errorf("an hour later: %+v", got)
		}

		err := r.Eject(t.Context(), "HU1")
		wantFault(t, "Eject", err, fault.DriveBusy)
		if !strings.Contains(err.Error(), "up to 2 hours") || !strings.Contains(err.Error(), "normal") {
			t.Errorf("Eject: %v", err)
		}
		// Another process knows it at once, though not how long it has been going on.
		r.stop()
		r.open(r.source)
		r.run()
		if got := r.wantState("HU1", StateBusy); got.Calibrating.IsZero() {
			t.Errorf("after a restart: %+v", got)
		}
		settle(time.Hour)
		if got := r.wantState("HU1", StateIdle); !got.Calibrating.IsZero() || got.Loaded == nil || !got.Loaded.Blank || got.Refusal() != "" {
			t.Errorf("afterwards: %+v", got)
		}
	})
}

// TestJobWaitsForACalibration is a job that begins while the tape is in the drive already.
func TestJobWaitsForACalibration(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.withLTO9()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		load := func(d tape.Drive) error { return d.Load(ctx) }
		go func() { done <- r.Use(ctx, "HU1", 57, load) }()
		settle(time.Hour)
		if got := r.wantState("HU1", StateBusy); got.Job != 57 || got.Calibrating.IsZero() {
			t.Errorf("with a job: %+v", got)
		}
		cancel() // the job is cancelled, and the drive goes on
		wantError(t, "Use", <-done, context.Canceled)
		settle(time.Minute)
		if got := r.wantState("HU1", StateBusy); got.Job != 0 || got.Calibrating.IsZero() {
			t.Errorf("without the job: %+v", got)
		}
		ctx = t.Context()
		must(t, r.Use(ctx, "HU1", 58, load))
		settle(time.Minute)
		if got := r.wantState("HU1", StateIdle); got.Loaded == nil || !got.Loaded.Blank {
			t.Errorf("afterwards: %+v", got)
		}
	})
}

func TestRefusedDrives(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		old, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU4", Generation: 4})
		must(t, err)
		device := deviceOf(old)
		r.connect(device, deviceOf(r.addDrive("HU1")))
		r.run()
		if list := r.List(); len(list) != 1 || list[0].Serial != "HU1" {
			t.Errorf("List = %+v, want only the LTO-5 drive", list)
		}
		if list := r.Refused(); len(list) != 1 || list[0].Serial != "HU4" || list[0].Why != tape.Refusal(device.info, nil) {
			t.Errorf("Refused = %+v", list)
		}
		wantFault(t, "Use", r.Use(t.Context(), "HU4", 57, func(tape.Drive) error { return nil }), fault.NotFound)
		settle(time.Hour)
		if n := device.asked.Load(); n != 0 {
			t.Errorf("the drive was asked %d times", n)
		}
		r.forget()
		r.connect(r.connected[1])
		settle(time.Minute)
		if list := r.Refused(); len(list) != 0 {
			t.Errorf("after it was disconnected: %+v", list)
		}
		r.wantEvents("the drive is gone", "")
	})
}
