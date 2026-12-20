package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/cleaning"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// waitJob is the description of a job for tests. It waits for what Wait says, or ends if
// there is nothing to wait for.
type waitJob struct {
	Title string
	Drive string
	Tapes []string
	Wait  *job.Wait
	// Stops and Fails are the two ways in which a job can go wrong.
	Stops, Fails bool
	// Problem is the kind of a stored problem. The job stops with it, or tries again.
	Problem problem.Kind
}

func waitKind() *jobtest.Kind {
	return &jobtest.Kind{
		OnDescribe: func(params json.RawMessage) (job.Description, error) {
			var w waitJob
			err := json.Unmarshal(params, &w)
			return job.Description{Title: w.Title, Drive: w.Drive, Tapes: w.Tapes, Access: job.ReadTape, Steps: []string{job.StepWrite}}, err
		},
		OnStep: func(_ context.Context, run *job.Run) (job.Outcome, error) {
			var w waitJob
			if err := run.Params(&w); err != nil {
				return job.Outcome{}, err
			}
			p := problem.New{Kind: w.Problem, Drive: "HU1", Message: "Why.", Facts: problem.SourceFacts{Path: "/storage/a", Why: "It is gone.", Items: 9, ItemsLeft: 4}}
			switch {
			case w.Problem == problem.Source:
				return job.TryAgain(job.Retry{Every: 15 * time.Minute, For: time.Hour, Waiting: "Again.", GivenUp: "No more."}).Opening(p), nil
			case w.Problem != "":
				p.Tape, p.Facts = "T001", problem.WrittenFacts{Volume: 1, Bytes: 42}
				return job.Stop("Why.", 0).Opening(p), nil
			case w.Stops:
				return job.Stop("The tape is full.", 0), nil
			case w.Fails:
				return job.Outcome{}, tape.ErrWrongTape
			case w.Wait != nil && w.Wait.Drive != "":
				return job.WaitFor(*w.Wait).InBoth(w.Wait.Drive, w.Wait.Also), nil
			case w.Wait != nil:
				return job.WaitFor(*w.Wait), nil
			}
			return job.End(), nil
		},
	}
}

// newLibrary returns a library with the collection PS5, and T001 on tape, at home, and T002
// reserved for job 2.
func newLibrary(t *testing.T, st *store.Store, bus *events.Bus) *library.Library {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(t.Context(), cfg, st)
	must(err)
	tapes := library.New(st, bus, current)
	_, err = catalog.New(st).AddCollection(t.Context(), catalog.Collection{Slug: "ps5", Name: "PS5", LabelName: "PS5", Kind: "archive", Copies: 1})
	must(err)
	must(tapes.Change(t.Context(), func(tx *library.Tx) error {
		_, err1 := tx.Reserve(1, library.Target{Collection: "ps5", Copy: 1})
		begun, err2 := tx.Begin(1, tape.Tape{Generation: 5})
		_, err3 := tx.Formatted(1, tape.VolumeInfo{UUID: "u", Barcode: begun.Barcode}, tape.Usage{Capacity: 1500, Free: 100})
		return errors.Join(err1, err2, err3, tx.Written("T001", tape.Usage{Capacity: 1500, Free: 100}), tx.Fill("T001"))
	}))
	must(tapes.Change(t.Context(), func(tx *library.Tx) error {
		_, err := tx.Reserve(2, library.Target{Collection: "ps5", Copy: 1})
		return err
	}))
	return tapes
}

func TestTapeRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := access.With(t.Context(), accesstest.Owner)
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		shelf, err := fake.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var both []tape.Drive
		for _, serial := range []string{"HU1", "HU2"} {
			d, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
			if err != nil {
				t.Fatal(err)
			}
			both = append(both, d)
		}
		chooseAll(t, st, both)
		registry, err := drives.Open(ctx, log, st, bus, func(context.Context) ([]tape.Drive, error) { return both, nil })
		if err != nil {
			t.Fatal(err)
		}
		go registry.Run(t.Context())
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
		engine.Register("wait", waitKind())
		if err := engine.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer engine.Stop()
		a := New(log, st, registry, engine, Versions{})
		a.UseSetup(setuptest.Done(t, st, bus))
		a.UseLibrary(newLibrary(t, st, bus))
		time.Sleep(5 * time.Second)
		jobtest.Settle()

		add := func(w waitJob) int64 {
			t.Helper()
			params, err := json.Marshal(w)
			if err != nil {
				t.Fatal(err)
			}
			j, err := a.QueueJob(ctx, job.Spec{Kind: "wait", Params: params})
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(5 * time.Second)
			jobtest.Settle()
			return j.ID
		}
		// want checks a request, written as "drive wants, next, others, before".
		want := func(id int64, want string) TapeRequest {
			t.Helper()
			r, err := a.TapeRequest(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			drive, next, before := "no drive", "nothing", "nothing"
			if r.Drive != nil {
				drive = r.Drive.Serial
			}
			if r.Next != nil {
				next = r.Next.Title
			}
			if r.Before != nil {
				before = r.Before.Title
			}
			var others []string
			for _, other := range r.Others {
				others = append(others, other.Title)
			}
			if got := fmt.Sprintf("%s wants %s %s, next %s, others [%s], before %s", drive, r.Want.Kind, r.Want.Number, next, strings.Join(others, " "), before); got != want {
				t.Errorf("job %d: %s\nwant %s", id, got, want)
			}
			return r
		}

		earlier := add(waitJob{Title: "earlier", Drive: "HU1"})
		blank := add(waitJob{Title: "blank", Drive: "HU1", Tapes: []string{"T001", "T002"}, Wait: &job.Wait{Reason: job.ReasonBlankTape, Generation: 5}})
		old := add(waitJob{Title: "old", Drive: "HU2", Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T001"}})
		elsewhere := add(waitJob{Title: "for the other drive", Drive: "HU2"})
		next := add(waitJob{Title: "next", Tapes: []string{"T001"}})

		r := want(blank, "HU1 wants reserved T002, next next, others [old], before earlier")
		if !r.SeveralDrives || r.Want.Tape.Name == "" || r.Job.Wait == nil {
			t.Errorf("the request is %+v", r)
		}
		want(old, "HU2 wants tape T001, next for the other drive, others [blank], before nothing")
		want(next, "no drive wants tape T001, next nothing, others [blank old], before nothing")

		// After skip, the job waits without a drive. The next one does not ask for T001 in the
		// drive that is free now, because the job in the other one already does.
		if _, err := a.SkipJob(ctx, blank, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		jobtest.Settle()
		want(blank, "no drive wants reserved T002, next next, others [old], before nothing")
		want(old, "HU2 wants tape T001, next for the other drive, others [], before nothing")

		// A copy with two drives asks for two tapes, and keeps none of the drives.
		copies := add(waitJob{Title: "both", Drive: "HU1", Tapes: []string{"T001", "T002"}, Wait: &job.Wait{
			Reason: job.ReasonBlankTape, Generation: 5, Drive: "HU1", Also: &job.Wanted{Reason: job.ReasonTape, Tape: "T001", Drive: "HU2"},
		}})
		r = want(copies, "HU1 wants reserved T002, next next, others [old], before earlier")
		if a := r.Also; r.Job.HoldsDrive || a == nil || a.Want.Number != "T001" || a.Want.Kind != library.CaseTape || a.Drive == nil || a.Drive.Serial != "HU2" {
			t.Errorf("the other tape is %+v", a)
		}

		// An old notification leads to a job that is done.
		want(earlier, "no drive wants  , next nothing, others [], before nothing")
		if _, err := a.TapeRequest(ctx, elsewhere+100); Explain(err).Code != fault.NotFound {
			t.Errorf("the request of a job that does not exist is %v", err)
		}
	})
}

func TestProblemsOfJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := access.With(t.Context(), accesstest.Owner)
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		shelf, err := fake.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		source := &jobtest.Drives{}
		var all []tape.Drive
		for i := range 6 {
			d, err := shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HU", i), Generation: 5})
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, d)
		}
		source.Set(all...)
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: source, Explain: Explain})
		engine.Register("wait", waitKind())
		if err := engine.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer engine.Stop()
		a := New(log, st, nil, engine, Versions{})
		a.UseLibrary(newLibrary(t, st, bus))
		a.UseSetup(setuptest.Done(t, st, bus))
		want := func(step, want string) {
			t.Helper()
			jobtest.Settle()
			p, err := a.Problems(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var titles []string
			for _, one := range p.All {
				if one.Job == nil || (one.ID == 0) != (one.Kind == ProblemJob) {
					t.Errorf("%s: the problem is %+v", step, one)
				}
				titles = append(titles, one.Job.Title)
			}
			if got := strings.Join(titles, ", "); got != want {
				t.Errorf("%s: the problems are %q, want %q", step, got, want)
			}
		}
		want("at the start", "")
		ids := map[string]int64{}
		for _, w := range []waitJob{
			{Title: "tape", Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T001"}}, // only has to be inserted
			{Title: "blank", Wait: &job.Wait{Reason: job.ReasonBlankTape}},
			{Title: "source", Problem: problem.Source},
			{Title: "stops", Stops: true},
			{Title: "media", Problem: problem.WriteError},
			{Title: "fails", Fails: true}, // has ended, so there is nothing to decide
		} {
			params, err := json.Marshal(w)
			if err != nil {
				t.Fatal(err)
			}
			j, err := a.QueueJob(ctx, job.Spec{Kind: "wait", Params: params})
			if err != nil {
				t.Fatal(err)
			}
			ids[w.Title] = j.ID
		}
		want("three of six jobs have a problem", "source, stops, media")
		stored, err := a.ListProblems(ctx, true, paging.Request{Limit: 10})
		if err != nil || len(stored.Items) != 2 {
			t.Fatalf("the stored problems are %+v, %v", stored.Items, err)
		}
		media, gone := stored.Items[0], stored.Items[1]
		if media.Kind != ProblemWriteError {
			media, gone = gone, media
		}
		if media.Written != 42 || media.Tape != "T001" || media.Volume != "PS5 Vol. 1" || media.Collection != "ps5" || media.Message != "Why." || len(media.Actions()) != 1 || !media.GaveUp() || media.Trying() {
			t.Errorf("the write error is %+v", media)
		}
		if gone.Path != "/storage/a" || gone.Why != "It is gone." || gone.Items != 9 || gone.ItemsLeft != 4 || len(gone.Actions()) != 2 || gone.GaveUp() || gone.Trying() {
			t.Errorf("the folder is %+v", gone)
		}
		time.Sleep(2 * time.Hour)
		want("after the last try", "source, stops, media")
		if again, err := a.Problem(ctx, gone.ID); err != nil || !again.GaveUp() || len(again.Actions()) != 2 {
			t.Errorf("after the last try, the problem is %+v, %v", again, err)
		}
		for _, title := range []string{"stops", "source", "media"} {
			if _, err := a.CancelJob(ctx, ids[title]); err != nil {
				t.Fatal(err)
			}
		}
		want("after they were cancelled", "")
	})
}

func TestProblemsOfDrives(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(access.With(t.Context(), accesstest.Owner))
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		shelf, err := fake.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		d, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		registry, err := drives.Open(ctx, log, st, bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{d}, nil })
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { registry.Run(ctx); close(done) }()
		watched := make(chan struct{})
		watcher := cleaning.Watcher{Log: log, Store: st, Bus: bus, Drives: registry}
		go func() { watcher.Run(ctx); close(watched) }()
		defer func() { stop(); <-done; <-watched }()
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
		a := New(log, st, registry, engine, Versions{})
		a.UseSetup(setuptest.Done(t, st, bus))
		want := func(step string, want int) {
			t.Helper()
			time.Sleep(10 * time.Second)
			synctest.Wait()
			p, err := a.Problems(ctx)
			if err != nil || len(p.All) != want {
				t.Fatalf("%s: %+v, %v", step, p.All, err)
			}
			for _, one := range p.All {
				if one.Kind != ProblemDriveDirty || one.Drive != "HU1" || one.Dirty == nil || one.Dirty.Serial != "HU1" || one.ID == 0 || one.OpenedAt.IsZero() || len(one.Actions()) > 0 {
					t.Errorf("%s: %+v", step, one)
				}
			}
		}
		want("a clean drive", 0)
		d.RaiseAlert(tape.AlertReadFailure)
		want("another flag", 0)
		d.RaiseAlert(tape.AlertCleanPeriodic)
		want("the drive asks", 1)
		if err := registry.Use(ctx, "HU1", 1, func(tape.Drive) error { want("during a job", 1); return nil }); err != nil {
			t.Fatal(err)
		}
		d.PowerOff()
		want("switched off", 0)
		d.PowerOn()
		d.RaiseAlert(tape.AlertCleanPeriodic)
		want("switched on", 1)
		cleaner, err := shelf.AddTape(fake.TapeOptions{Cleaning: true})
		if err == nil {
			err = d.Insert(cleaner)
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Minute)
		want("cleaned", 0)
	})
}

// The folders are real ones, and a real scan looks at them.
func TestProblemsOfFolders(t *testing.T) {
	ctx := access.With(t.Context(), accesstest.Owner)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(err)
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: &jobtest.Drives{}})
	a := New(log, st, nil, engine, Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	files := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	a.UseStorage(files, nil)
	collections := collection.New(st, bus, files)
	a.UseCollections(collections)
	known := catalog.New(st)
	scanner := scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: known, Layout: collections.Layout, Arrange: collections.Arrange, Files: files, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	})
	a.UseScanner(scanner)
	runs, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); scanner.Run(runs) }()
	defer func() { stop(); <-ended }()

	changes := bus.Subscribe()
	defer changes.Close()
	// finish waits until the scan is over.
	finish := func(_ scan.Status, err error) Problems {
		t.Helper()
		must(err)
		for {
			p, err := a.Problems(ctx)
			must(err)
			if !p.Scanning {
				return p
			}
			select {
			case <-changes.C:
			case <-time.After(10 * time.Second):
				t.Fatal("the scan does not end")
			}
		}
	}

	movies := filepath.Join(root, "movies")
	must(os.Mkdir(movies, 0o755))
	for _, name := range []string{"saved.mkv", "new.mkv"} {
		must(os.WriteFile(filepath.Join(movies, name), []byte(name), 0o644))
		long := time.Now().Add(-48 * time.Hour)
		must(os.Chtimes(filepath.Join(movies, name), long, long))
	}
	_, err = a.CreateCollection(ctx, collection.Changes{Name: new("Movies"), Kind: new(collection.Kind("archive"))}, []collection.NewFolder{{Path: movies, IncludeSubfolders: true}})
	must(err)
	if p := finish(a.StartScan(ctx, scan.Options{})); len(p.All) != 0 {
		t.Fatalf("with all files there, the problems are %+v", p)
	}

	// One of the two is on tape.
	const movieID = 1 // the first collection of the catalog
	folder, err := known.Folder(ctx, movieID, "movies")
	must(err)
	page, err := known.Files(ctx, folder.ID, paging.Request{Limit: 10})
	must(err)
	if len(page.Items) != 2 || page.Items[1].Path != "movies/saved.mkv" {
		t.Fatalf("the catalog has the files %+v", page.Items)
	}
	f := page.Items[1]
	ids, err := known.RecordWritten(ctx, catalogtest.Tape(t, st, movieID), 31, catalogtest.Now, []catalog.Written{{
		Partition: "b", Block: 1, Size: f.Size,
		Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: sha256.Sum256([]byte("saved.mkv"))},
	}})
	must(err)
	must(known.Verified(ctx, ids, catalogtest.Now))

	for _, name := range []string{"saved.mkv", "new.mkv"} {
		must(os.Remove(filepath.Join(movies, name)))
	}
	p := finish(a.StartScan(ctx, scan.Options{}))
	if len(p.All) != 1 || p.All[0].Scan == nil || p.All[0].Scan.Deletion == nil {
		t.Fatalf("with an emptied folder, the problems are %+v", p)
	}
	one := p.All[0]
	if one.Kind != ProblemFolder || one.Path != movies || one.Collection != "movies" || one.CollectionName != "Movies" || one.OpenedAt.IsZero() {
		t.Errorf("the problem is %+v", one)
	}
	if d := one.Scan.Deletion; d.Files != 2 || d.NotOnTape.Files != 1 {
		t.Errorf("the question is about %+v", d)
	}
	if p := finish(a.ConfirmDeleted(ctx, one.Path, one.Scan.Deletion.Version)); len(p.All) != 0 {
		t.Errorf("after the answer, the problems are %+v", p)
	}
}

func TestCollectionAt(t *testing.T) {
	at := func(id string, paths ...string) collection.Collection {
		c := collection.Collection{ID: id}
		for _, p := range paths {
			c.Folders = append(c.Folders, collection.Folder{Path: p})
		}
		return c
	}
	all := []collection.Collection{at("games", "/storage/games"), at("retro", "/storage/games/retro", "/storage/roms"), at("all", "/")}
	for path, want := range map[string]string{
		"/storage/games":         "games",
		"/storage/games/ps5":     "games",
		"/storage/games/retro/x": "retro",
		"/storage/games/retro2":  "games", // another folder with a similar name
		"/storage/roms":          "retro",
		"/somewhere/else":        "all",
	} {
		if got := collectionAt(all, path); got == nil || got.ID != want {
			t.Errorf("collectionAt(%s) = %v, want %s", path, got, want)
		}
	}
	if got := collectionAt(all[:2], "/storage"); got != nil {
		t.Errorf("the folder above all collections belongs to %v", got)
	}
}
