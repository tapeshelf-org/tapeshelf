package app

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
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
		a.UseSetup(setuptest.Done(t, st, events.New()))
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
		wantCode(a.EjectDrive(t.Context(), "HU1", ""), fault.NotFound)

		must(registry.Use(t.Context(), simulator.Serial, 57, func(tape.Drive) error {
			wantCode(a.EjectDrive(t.Context(), simulator.Serial, ""), fault.DriveBusy)
			return nil
		}))
		d, err := a.Drive(simulator.Serial)
		if err != nil || d.Loaded == nil {
			t.Errorf("after the refused eject: %+v, %v", d, err)
		}
		must(a.EjectDrive(t.Context(), simulator.Serial, ""))
		if d, err := a.Drive(simulator.Serial); err != nil || d.State != drives.StateIdle || d.Loaded != nil {
			t.Errorf("after the eject: %+v, %v", d, err)
		}

		must(sim.FailDrive(simulator.FaultPowerOff, 0))
		time.Sleep(5 * time.Second)
		err = a.EjectDrive(t.Context(), simulator.Serial, "")
		wantCode(err, fault.NoDrive)
		if !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("EjectDrive = %v, want %v", err, tape.ErrDriveGone)
		}
	})
}

// The simulated drive of TAPESHELF_DEV=1 is tested as in the running server. The
// package selftest has the tests of the job itself.
func TestTestDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		sim, err := simulator.Open(t.TempDir())
		must(err)
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		registry, err := drives.Open(t.Context(), log, st, bus, sim.Find)
		must(err)
		ctx, cancel := context.WithCancel(access.With(t.Context(), accesstest.Owner))
		defer cancel()
		go registry.Run(ctx)
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
		cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
		must(err)
		current, err := settings.Open(ctx, cfg, st)
		must(err)
		engine.Register(selftest.Name, selftest.New(registry, blanktape.New(st, library.New(st, bus, current), registry)))
		must(engine.Start(ctx))
		defer engine.Stop()
		a := New(log, st, registry, engine, Versions{})
		a.UseSetup(setuptest.Done(t, st, bus))
		time.Sleep(5 * time.Second)

		// lastTest is the test that the setup shows for the drive.
		lastTest := func() *job.Job {
			t.Helper()
			list, err := a.DriveTests(ctx)
			if err != nil || len(list) != 1 || list[0].Serial != simulator.Serial {
				t.Fatalf("DriveTests = %+v, %v", list, err)
			}
			return list[0].Test
		}
		if j := lastTest(); j != nil {
			t.Errorf("before the first test: %+v", j)
		}

		wantBusy := func(when string, id int64) {
			t.Helper()
			_, err := a.TestDrive(ctx, simulator.Serial)
			if f := Explain(err); err == nil || f.Code != fault.DriveBusy || f.Details["job"] != id {
				t.Errorf("%s: %v, want drive_busy with job %d", when, err, id)
			}
		}

		// Two clicks.
		clicks := make(chan error, 2)
		for range cap(clicks) {
			go func() {
				_, err := a.TestDrive(ctx, simulator.Serial)
				clicks <- err
			}()
		}
		first, second := <-clicks, <-clicks
		if (first == nil) == (second == nil) || Explain(errors.Join(first, second)).Code != fault.DriveBusy {
			t.Errorf("two clicks: %v and %v, want one drive_busy", first, second)
		}
		const id = 1
		time.Sleep(10 * time.Second)
		j, err := a.Job(ctx, id)
		if err != nil || j.State != job.Waiting || j.AddedBy != accesstest.Owner.Name || j.Kind != "drive_test" {
			t.Fatalf("the job is %+v, %v", j, err)
		}
		if shown := lastTest(); shown == nil || shown.ID != id || shown.State != job.Waiting {
			t.Errorf("the setup shows %+v", shown)
		}
		wantBusy("while the test waits for a tape", id)
		_, err = a.PauseJob(ctx, id)
		must(err)
		wantBusy("while it is paused", id)
		_, err = a.ResumeJob(ctx, id)
		must(err)
		must(sim.AddTape(simulator.TapeBlank, 5, false))
		must(sim.Insert("tape-1"))
		for j.State != job.Done && !j.State.Finished() {
			time.Sleep(time.Second)
			jobtest.Settle()
			j, err = a.Job(ctx, id)
			must(err)
			if j.State == job.Running {
				wantBusy("while it runs", id)
			}
		}
		d, err := a.Drive(simulator.Serial)
		if err != nil || j.State != job.Done || d.Loaded == nil || !d.Loaded.Blank {
			t.Errorf("the job is %+v, and the drive %+v, %v", j, d, err)
		}
		if shown := lastTest(); shown == nil || shown.ID != id || shown.State != job.Done {
			t.Errorf("the setup shows %+v", shown)
		}

		// Any other job that holds the drive has the same effect, also when the test
		// is not added by this method.
		if _, err := a.TestDrive(ctx, simulator.Serial); err != nil {
			t.Errorf("after the test: %v", err)
		}
		if shown := lastTest(); shown == nil || shown.ID == id {
			t.Errorf("the setup shows %+v, want the new test", shown)
		}
		if _, err := a.QueueJob(ctx, selftest.Spec(simulator.Serial)); Explain(err).Code != fault.DriveBusy {
			t.Errorf("QueueJob = %v, want drive_busy", err)
		}
		if _, err := a.TestDrive(ctx, "HU9"); Explain(err).Code != fault.NotFound {
			t.Errorf("TestDrive of an unknown drive = %v", err)
		}
	})
}
