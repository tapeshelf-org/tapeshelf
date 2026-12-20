package app

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
)

func TestStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(access.With(t.Context(), accesstest.Owner))
		defer cancel()
		root, data := t.TempDir(), t.TempDir()
		must(os.Mkdir(root+"/games", 0o755))

		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		sim, err := simulator.Open(t.TempDir())
		must(err)
		registry, err := drives.Open(ctx, log, st, bus, sim.Find)
		must(err)
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
		slow := &jobtest.Kind{OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
			select {
			case <-time.After(time.Hour):
				return job.End(), nil
			case <-ctx.Done():
				return job.Outcome{}, ctx.Err()
			}
		}}
		engine.Register("write", slow)
		engine.Register(selftest.Name, slow)
		must(engine.Start(ctx))
		defer engine.Stop()

		a := New(log, st, registry, engine, Versions{})
		a.UseSetup(setuptest.Done(t, st, bus))
		folders := storage.New(storage.Config{Root: root, Data: data, Staging: root + "/none", Log: log, Bus: bus})
		a.UseCollections(collection.New(st, bus, folders))
		a.UseStorage(folders, func(context.Context) (config.Settings, error) {
			return config.Settings{
				Catalog: config.CatalogSettings{BackupDir: config.Setting[string]{Value: "/elsewhere"}},
				Writing: config.WritingSettings{StageBelowMBps: config.Setting[int]{Value: 60}},
			}, nil
		})

		// Before the first scan for drives, nothing is known about the speed of one.
		s, err := a.Storage(ctx)
		must(err)
		if s.Limits != (storage.Limits{StageBelow: 60e6, BackupDir: "/elsewhere", RestoreDir: root + "/restore"}) || len(s.Drives) != 0 {
			t.Errorf("without a drive: %+v", s)
		}
		go registry.Run(ctx)
		time.Sleep(5 * time.Second)
		jobtest.Settle()
		s, err = a.Storage(ctx)
		must(err)
		if s.Limits.DriveBytesPerSecond != 140e6 || s.Limits.TapeBytes != 1.5e12 || len(s.Drives) != 1 {
			t.Errorf("with an LTO-5 drive: %+v", s)
		}
		if len(s.Mounts) != 1 || !slices.Contains(s.Mounts[0].Advice, storage.Writable) {
			t.Errorf("the mounts are %+v, want one with advice", s.Mounts)
		}
		if len(s.Own) != 2 || s.Own[0].State != storage.Available || s.Own[1].State != storage.Missing {
			t.Errorf("the own folders are %+v", s.Own)
		}
		if nodes, err := a.StorageTree(ctx, ""); err != nil || len(nodes) != 1 || nodes[0].Path != root+"/games" {
			t.Errorf("StorageTree = %+v, %v", nodes, err)
		}

		speed := func() storage.SpeedState {
			t.Helper()
			s, err := a.Storage(ctx)
			must(err)
			return s.Mounts[0].Speed.State
		}
		start := func(kind string) (stop func()) {
			t.Helper()
			j, err := a.QueueJob(ctx, job.Spec{Kind: kind})
			must(err)
			jobtest.Settle()
			if j, err = a.Job(ctx, j.ID); err != nil || j.State != job.Running {
				t.Fatalf("the job is %+v, %v", j, err)
			}
			return func() {
				_, err := a.CancelJob(ctx, j.ID)
				must(err)
				jobtest.Settle()
			}
		}

		// A job reads files of the user, and the test would slow it down.
		stop := start("write")
		_, err = a.CheckStorage(ctx)
		if f := Explain(err); err == nil || f.Code != fault.Conflict || f.Details["job"] != int64(1) {
			t.Errorf("CheckStorage during a job = %v", err)
		}
		if err := a.FirstStorageCheck(ctx); err != nil || speed() != storage.NotMeasured {
			t.Errorf("FirstStorageCheck during a job = %v, the speed is %s", err, speed())
		}
		stop()

		// The test of the drive has data of its own.
		stop = start(selftest.Name)
		if s, err = a.CheckStorage(ctx); err != nil || s.Mounts[0].Speed.State != storage.Waiting {
			t.Errorf("CheckStorage during a drive test = %+v, %v", s, err)
		}
		stop()
		go folders.Run(ctx)
		jobtest.Settle()
		if got := speed(); got != storage.TooLittleData {
			t.Errorf("after the test, the speed is %s", got)
		}
		must(a.FirstStorageCheck(ctx))
		cancel()
		synctest.Wait()
	})
}
