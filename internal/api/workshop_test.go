package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/rebuilding"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking/drivecheck"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/recovery"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/cleaning"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/ejecting"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
)

// workshop is a client for the whole application on the fake clock, with the
// simulated drive of TAPESHELF_DEV=1 and jobs that run.
type workshop struct {
	*client
	app      *app.App
	bus      *events.Bus
	store    *store.Store
	sim      *simulator.Simulator
	plugged  atomic.Pointer[fake.Drive] // one more drive, besides that of sim
	registry *drives.Registry
	library  *library.Library
	setup    *setup.Setup
	settings *settings.Service
	exporter *summarytest.Exporter
	data     string // where the recovery keeps what it has read
	flows    *buffer.Records
	scanner  *scan.Scanner      // a test that wants a scan runs it
	staging  int64              // how much the staging folder has free
	stop     context.CancelFunc // as a signal does
}

const (
	jobsURL   = "/api/v1/jobs"
	drivesURL = "/api/v1/drives"
	driveURL  = drivesURL + "/" + simulator.Serial

	problemsURL = "/api/v1/problems"
)

// withWorkshop runs a test after the drive has answered. Besides the drive test
// and the write job there are the kinds of the map, which can have another write job.
func withWorkshop(t *testing.T, kinds map[string]*jobtest.Kind, test func(t *testing.T, w *workshop)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		w, end := openWorkshop(t, kinds)
		w.must(w.setup.End(t.Context()))
		test(t, w)
		end()
	})
}

// inSetup is withWorkshop for a fresh installation, before the setup has ended.
func inSetup(t *testing.T, kinds map[string]*jobtest.Kind, test func(t *testing.T, w *workshop)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		w, end := openWorkshop(t, kinds)
		test(t, w)
		end()
	})
}

// withDrive is withWorkshop with a drive of any generation.
func withDrive(t *testing.T, g tape.Generation, test func(t *testing.T, w *workshop)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		w, end := openWorkshop(t, nil, g)
		w.must(w.setup.End(t.Context()))
		test(t, w)
		end()
	})
}

func openWorkshop(t *testing.T, kinds map[string]*jobtest.Kind, drive ...tape.Generation) (w *workshop, end func()) {
	t.Helper()
	w = &workshop{client: newClient(t, app.Versions{}), bus: events.New(), store: storetest.New(t)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var err error
	w.sim, err = simulator.OpenWith(t.TempDir(), append(drive, 5)[0])
	w.must(err)
	w.registry, err = drives.Open(t.Context(), log, w.store, w.bus, func(ctx context.Context) ([]tape.Drive, error) {
		found, err := w.sim.Find(ctx)
		if d := w.plugged.Load(); d != nil {
			found = append(found, d)
		}
		return found, err
	})
	w.must(err)
	current := openSettings(t, w.store)
	w.settings = current
	w.library = library.New(w.store, w.bus, current)
	w.registry.Recognize(w.library.Numbers)
	w.library.WatchDrives(w.registry.Volumes)
	ctx, stop := context.WithCancel(t.Context())
	w.stop = stop
	engine := job.New(job.Config{Log: log, Store: w.store, Bus: w.bus, Drives: w.registry, Explain: app.Explain})
	blank := blanktape.New(w.store, w.library, w.registry)
	engine.Register(selftest.Name, selftest.New(w.registry, blank))
	engine.Register(cleaning.Name, cleaning.New(w.registry))
	driveChecks := drivecheck.New(drivecheck.Config{
		Log: log, Store: w.store, Bus: w.bus, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry,
		Checking: checking.New(checking.Config{Log: log, Store: w.store, Bus: w.bus, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry, Settings: current.Get}),
	})
	engine.Register(drivecheck.Name, driveChecks)
	folders := storage.New(storage.Config{Root: w.storage, Staging: "/staging", Log: log, Bus: w.bus})
	collections := collection.New(w.store, w.bus, folders)
	w.flows = buffer.New(log, w.store, w.bus, func(context.Context) string { return "" })
	w.exporter = summarytest.Start(t)
	summaries := describing.New(describing.Config{
		Log: log, Collections: collections, Catalog: catalog.New(w.store), Bus: w.bus, Folder: filepath.Join(t.TempDir(), "summaries"),
		Dial: w.exporter.Dial, Free: storage.FreeSpace, Size: w.store.Size, Tapes: w.library.Tapes,
	})
	summariesEnded := make(chan struct{})
	go func() { defer close(summariesEnded); summaries.Run(ctx) }()
	if kinds[archiving.Name] == nil {
		writes := archiving.New(archiving.Config{
			Log: log, Collections: collections, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry, Blank: blank, Folders: folders, Summaries: summaries, Settings: current.Get, Flows: w.flows, StorageDir: w.storage,
		})
		engine.Register(archiving.Name, writes)
		engine.Register(archiving.SnapshotName, writes.Snapshots())
		engine.Register(archiving.SnapshotCopyName, writes.SnapshotCopies())
	}
	for name, kind := range kinds {
		engine.Register(name, kind)
	}
	relayed := relay.Config{
		Log: log, Store: w.store, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry, Blank: blank, Settings: current.Get, Flows: w.flows, StagingDir: t.TempDir(),
		Checking: checking.New(checking.Config{Log: log, Store: w.store, Bus: w.bus, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry, Settings: current.Get}),
		Free:     func(string) (int64, error) { return w.staging, nil },
	}
	copies, rebuilds := copying.New(relayed), rebuilding.New(rebuilding.Config{Config: relayed, StorageDir: w.storage, Folders: folders})
	engine.Register(rebuilding.Name, rebuilds)
	moves := rebuilding.NewMover(rebuilding.Config{Config: relayed, StorageDir: w.storage, Folders: folders})
	engine.Register(rebuilding.MoveName, moves)
	if kinds[copying.Name] == nil {
		engine.Register(copying.Name, copies)
	}
	w.setup, w.data = setup.New(w.store, w.bus), t.TempDir()
	env, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + w.data})
	w.must(err)
	recovered := recovery.New(recovery.Config{
		Log: log, Bus: w.bus, Store: w.store, DataDir: w.data, Env: env, Free: storage.FreeSpace, Drives: w.registry.List, Again: func() {},
	}, w.setup)
	engine.Register(recovery.Name, &recovery.Kind{Recovery: recovered, Library: w.library})
	ejector := ejecting.New(ejecting.Config{Log: log, Store: w.store, Bus: w.bus, Drives: w.registry, Settings: current.Get, Ready: w.setup.Done})
	w.registry.AnnounceEjects(ejector.Leaving)
	ejectorEnded := make(chan struct{})
	go func() { defer close(ejectorEnded); ejector.Run(ctx) }()
	registryEnded := make(chan struct{})
	go func() { defer close(registryEnded); w.registry.Run(ctx) }()
	w.must(engine.Start(ctx))
	w.app = app.New(log, w.store, w.registry, engine, app.Versions{})
	w.app.UseCatalog(catalog.New(w.store), nil)
	w.app.UseCollections(collections)
	w.app.UseSummaries(summaries)
	w.scanner = newScanner(log, w.store, w.bus, collections, folders, w.storage)
	w.app.UseScanner(w.scanner)
	w.app.UseLibrary(w.library)
	w.app.UseSettings(current)
	w.app.UseEvents(w.bus)
	w.app.UseEjector(ejector)
	w.app.UseBlankTapes(blank)
	w.app.UseCopies(copies)
	w.app.UseRestores(restoring.New(restoring.Config{
		Log: log, Store: w.store, Collections: collections, Catalog: catalog.New(w.store), Library: w.library, Drives: w.registry, Folders: folders, Settings: current.Get, StorageDir: w.storage,
	}))
	w.app.UseRebuilds(rebuilds)
	w.app.UseMoves(moves)
	w.app.UseStorage(folders, current.Get)
	w.app.UseFlows(w.flows)
	w.app.UseDriveChecks(driveChecks)
	w.app.UseLabels(printing.New(w.store, w.bus, w.library, current))
	w.app.UseSetup(w.setup)
	w.app.UseRecovery(recovered)
	w.api = New(slog.New(slog.NewTextHandler(w.log, nil)), w.app, w.bus)
	w.pass(6 * time.Second)
	return w, func() {
		engine.Stop()
		stop()
		<-registryEnded
		<-summariesEnded
		<-ejectorEnded
	}
}

func (w *workshop) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// insertBlank puts a new blank tape into the drive.
func (w *workshop) insertBlank() {
	w.t.Helper()
	w.must(w.sim.AddTape(simulator.TapeBlank, 5, false))
	tapes := w.sim.State().Tapes
	w.must(w.sim.Insert(tapes[len(tapes)-1].ID))
}

// job sends a request whose answer is a job.
func (w *workshop) job(method, url, body string, headers ...string) Job {
	w.t.Helper()
	rec := w.call(method, url, body, headers...)
	want := http.StatusAccepted
	if method == http.MethodGet {
		want = http.StatusOK
	}
	var j Job
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil || rec.Code != want {
		w.t.Fatalf("%s %s %s = %d %s, want a job", method, url, body, rec.Code, rec.Body)
	}
	jobtest.Settle()
	return j
}

func (w *workshop) jobs(query string) (ids []int64, next string) {
	w.t.Helper()
	rec := w.call("GET", jobsURL+query, "")
	var page struct {
		Items      []Job   `json:"items"`
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("GET %s%s = %d %s", jobsURL, query, rec.Code, rec.Body)
	}
	for _, j := range page.Items {
		ids = append(ids, j.ID)
	}
	if page.NextCursor != nil {
		next = *page.NextCursor
	}
	return ids, next
}

func (w *workshop) drive() Drive {
	w.t.Helper()
	rec := w.call("GET", driveURL, "")
	var d Drive
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || rec.Code != http.StatusOK {
		w.t.Fatalf("GET %s = %d %s", driveURL, rec.Code, rec.Body)
	}
	return d
}

// jobURL returns the URL of a job, with an action such as "/pause".
func jobURL(id int64, action string) string { return fmt.Sprintf("%s/%d%s", jobsURL, id, action) }

// event is one server-sent event.
type event struct {
	name, id, data string
	at             time.Time
}

// job returns the data of an event about a job.
func (e event) job(t *testing.T) Job {
	t.Helper()
	var j Job
	if err := json.Unmarshal([]byte(e.data), &j); err != nil {
		t.Fatalf("%+v has no job: %v", e, err)
	}
	return j
}

// stream is an open request for the events. Nothing is buffered on the way.
type stream struct {
	client *client
	lines  *bufio.Reader
	opened time.Time
	close  func()
}

// listener is the http.ResponseWriter of a stream.
type listener struct {
	*io.PipeWriter
	header http.Header
	status int
}

func (l *listener) Header() http.Header    { return l.header }
func (l *listener) WriteHeader(status int) { l.status = status }
func (l *listener) Flush()                 {}
func (l *listener) Write(p []byte) (int, error) {
	if l.status == 0 {
		l.status = http.StatusOK
	}
	return l.PipeWriter.Write(p)
}

// listen opens the event stream.
func (c *client) listen(lastEventID string) *stream {
	c.t.Helper()
	ctx, cancel := context.WithCancel(c.t.Context())
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/events", nil)
	if lastEventID != "" {
		r.Header.Set("Last-Event-ID", lastEventID)
	}
	here, there := io.Pipe()
	l := &listener{PipeWriter: there, header: http.Header{}}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		requestid.Middleware(accesstest.As(c.caller, c.api)).ServeHTTP(l, r)
		there.Close()
	}()
	s := &stream{client: c, lines: bufio.NewReader(here), opened: time.Now(), close: func() { cancel(); here.Close(); <-ended }}
	if _, err := s.lines.Peek(1); err != nil {
		c.t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	maps.Copy(rec.Header(), l.header)
	rec.WriteHeader(l.status)
	if err := c.spec.check("GET /api/v1/events", r, "", rec); err != nil {
		c.t.Error(err)
	}
	return s
}

// next returns the next event, and checks its data against the contract.
func (s *stream) next() event {
	s.client.t.Helper()
	var e event
	for {
		line, err := s.lines.ReadString('\n')
		if err != nil {
			return event{name: "end"}
		}
		if line == "\n" {
			break
		}
		field, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), ": ")
		switch field {
		case "event":
			e.name = value
		case "id":
			e.id = value
		case "data":
			e.data += value
		}
	}
	e.at = time.Now()
	if e.at.Sub(s.opened) > time.Hour { // heartbeats come for ever
		s.client.t.Fatal("what the test waits for has not come within an hour")
	}
	if schema := map[string]string{"job.updated": "Job", "job.progress": "Job", "drive.updated": "Drive", "tape.updated": "Tape", "collection.updated": "Collection", "summary.updated": "Summary", "snapshot.taken": "Snapshot", "trip.updated": "Trip", "problem.opened": "Problem", "problem.resolved": "Problem"}[e.name]; schema != "" {
		if err := s.client.spec.checkSchema(schema, e.data); err != nil {
			s.client.t.Errorf("%s: %s\nis not what the OpenAPI document says: %v", e.name, e.data, err)
		}
	}
	return e
}

// until returns the next event with one of the names, and skips the others.
func (s *stream) until(names ...string) event {
	s.client.t.Helper()
	for {
		e := s.next()
		for _, name := range names {
			if e.name == name {
				return e
			}
		}
		if e.name == "end" {
			s.client.t.Fatalf("the stream has ended without %q", names)
		}
	}
}

// checkSchema compares JSON with a schema under components.
func (c *contract) checkSchema(name, text string) error {
	schema, err := c.compile("#/components/schemas/" + name)
	if err != nil {
		return err
	}
	value, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return err
	}
	return schema.Validate(value)
}
