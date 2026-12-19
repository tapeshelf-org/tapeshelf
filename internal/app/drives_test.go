package app

import (
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

func TestDrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		wantCode := func(err error, code fault.Code) {
			t.Helper()
			if got := Explain(err).Code; err == nil || got != code {
				t.Errorf("error = %v, want the code %s", err, code)
			}
		}
		sim, err := simulator.Open(t.TempDir())
		must(err)
		log, st := slog.New(slog.DiscardHandler), storetest.New(t)
		registry, err := drives.Open(t.Context(), log, st, events.New(), sim.Find)
		must(err)
		a := New(log, st, registry, nil, Versions{})
		if list := a.Drives(); len(list) != 0 {
			t.Errorf("Drives = %+v before the first scan", list)
		}
		go registry.Run(t.Context())
		must(sim.AddTape(simulator.TapeBlank, 5, false))
		must(sim.Insert("tape-1"))
		time.Sleep(5 * time.Second)

		list := a.Drives()
		if len(list) != 1 || list[0].State != drives.StateIdle || list[0].Loaded == nil {
			t.Fatalf("Drives = %+v", list)
		}
		_, err = a.Drive("HU1")
		wantCode(err, fault.NotFound)
		wantCode(a.EjectDrive(t.Context(), "HU1"), fault.NotFound)

		must(registry.Use(t.Context(), simulator.Serial, 57, func(tape.Drive) error {
			wantCode(a.EjectDrive(t.Context(), simulator.Serial), fault.DriveBusy)
			return nil
		}))
		d, err := a.Drive(simulator.Serial)
		if err != nil || d.Loaded == nil {
			t.Errorf("after the refused eject: %+v, %v", d, err)
		}
		must(a.EjectDrive(t.Context(), simulator.Serial))
		if d, err := a.Drive(simulator.Serial); err != nil || d.State != drives.StateIdle || d.Loaded != nil {
			t.Errorf("after the eject: %+v, %v", d, err)
		}

		must(sim.FailDrive(simulator.FaultPowerOff, 0))
		time.Sleep(5 * time.Second)
		err = a.EjectDrive(t.Context(), simulator.Serial)
		wantCode(err, fault.NoDrive)
		if !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("EjectDrive = %v, want %v", err, tape.ErrDriveGone)
		}
	})
}
