package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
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

// A share that shows the folder for the backups by another path has an advice, until somebody
// leaves that place out.
func TestBackupsInAShare(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir()) // no path in the table of the mounts has a link
	if err != nil {
		t.Fatal(err)
	}
	root, nas, elsewhere := base+"/storage", base+"/nas", base+"/elsewhere"
	for _, folder := range []string{root, elsewhere} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(nas+"/media/tapeshelf", 0o755); err != nil {
		t.Fatal(err)
	}
	// A link stands for a mount of the share, and the table says that it is one.
	if err := os.Symlink(nas+"/media", root+"/media"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nas+"/media/tapeshelf", elsewhere+"/backups"); err != nil {
		t.Fatal(err)
	}
	const line = "%d 1 0:%d / %s rw - nfs4 nas:/%s rw\n"
	info := "1 0 0:50 / / rw - overlay overlay rw\n" + fmt.Sprintf(line, 2, 59, root+"/media", "media") + fmt.Sprintf(line, 3, 60, elsewhere+"/backups", "media/tapeshelf")

	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	a := New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain}), Versions{})
	folders := storage.New(storage.Config{Root: root, Data: t.TempDir(), Log: log, Bus: bus, Mountinfo: func() (io.Reader, error) { return strings.NewReader(info), nil }})
	a.UseCollections(collection.New(st, bus, folders))
	a.UseStorage(folders, func(context.Context) (config.Settings, error) {
		return config.Settings{Catalog: config.CatalogSettings{BackupDir: config.Setting[string]{Value: elsewhere + "/backups"}}}, nil
	})
	want := func(when, at string) {
		t.Helper()
		s, err := a.Storage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Mounts) != 1 || s.Mounts[0].BackupsAt != at || slices.Contains(s.Mounts[0].Advice, storage.HasBackups) != (at != "") {
			t.Errorf("%s: %+v, want the backups at %q", when, s.Mounts, at)
		}
		var places []BackupPlace
		if at != "" {
			places = []BackupPlace{{Folder: at, Another: true}}
		}
		// Settings asks only for the places, and gets the same.
		alone, err := a.BackupPlaces(t.Context())
		if err != nil || !slices.Equal(s.Backups, places) || !slices.Equal(alone, places) {
			t.Errorf("%s: the places are %+v and %+v, want %+v, %v", when, s.Backups, alone, places, err)
		}
	}
	want("at first", root+"/media/tapeshelf")
	ctx := access.With(t.Context(), accesstest.Owner)
	for _, paths := range [][]string{{root + "/media/films"}, {root + "/media/tapeshelf"}, {root + "/media"}, {}} {
		if _, err := a.SetExclusions(ctx, ExclusionsChange{Paths: paths}); err != nil {
			t.Fatal(err)
		}
		at := root + "/media/tapeshelf"
		if len(paths) > 0 && paths[0] != root+"/media/films" {
			at = ""
		}
		want(fmt.Sprint("with ", paths, " left out"), at)
	}
}

// The folder for the backups can be in a collection by its own path. That is said, until the
// folder is left out or the collection writes nothing any more.
func TestBackupsInACollection(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const inside = "/backup/tapeshelf"
	if err := os.MkdirAll(root+inside, 0o755); err != nil {
		t.Fatal(err)
	}
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	a := New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain}), Versions{})
	folders := storage.New(storage.Config{Root: root, Data: t.TempDir(), Log: log, Bus: bus})
	a.UseCollections(collection.New(st, bus, folders))
	dir := root + inside
	a.UseStorage(folders, func(context.Context) (config.Settings, error) {
		return config.Settings{Catalog: config.CatalogSettings{BackupDir: config.Setting[string]{Value: dir}}}, nil
	})
	ctx := access.With(t.Context(), accesstest.Owner)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, places ...BackupPlace) {
		t.Helper()
		got, err := a.BackupPlaces(ctx)
		must(err)
		s, err := a.Storage(ctx)
		must(err)
		if !slices.Equal(got, places) || !slices.Equal(s.Backups, places) {
			t.Errorf("%s, the backups are in %+v and %+v, want %+v", when, got, s.Backups, places)
		}
	}
	want("in no collection")
	c, err := a.CreateCollection(ctx, collection.Changes{Name: new("My home"), Kind: new(collection.Archive)}, []collection.NewFolder{{Path: root + "/backup", IncludeSubfolders: true}})
	must(err)
	place := BackupPlace{Folder: dir, Collection: c.ID, Name: "My home"}
	want("with the folder around it", place)
	_, err = a.SetExclusions(ctx, ExclusionsChange{Paths: []string{dir}})
	must(err)
	want("left out")
	_, err = a.SetExclusions(ctx, ExclusionsChange{Paths: []string{}})
	must(err)
	must(a.StopCollection(ctx, c.ID))
	want("stopped")

	other, err := a.CreateCollection(ctx, collection.Changes{Name: new("Backups"), Kind: new(collection.Archive)}, []collection.NewFolder{{Path: dir, IncludeSubfolders: true}})
	must(err)
	want("chosen by its path", BackupPlace{Folder: dir, Collection: other.ID, Name: "Backups", Chosen: true})
	for _, dir = range []string{"", "/elsewhere/tapeshelf", root, root + "/not-there"} {
		want("in " + dir)
	}
}
