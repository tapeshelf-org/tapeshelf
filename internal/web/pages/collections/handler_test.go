package collections

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	appsettings "github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with actions that are written down.
type recorder struct {
	*fixture.App
	did    []string
	set    collection.Changes // of CreateCollection
	err    error              // what the actions return
	broken error              // what Collections returns

	change  func(c *collection.Collection) // to every collection that is returned, if it is set
	version int64                          // of UpdateCollection
	asked   collection.PreviewRequest      // of PreviewCollection
	summary func(s *describing.Summary)    // to what Summary returns, if it is set
	tested  *describing.Tested             // what TestExporter returns
	// outlook is what ChainOutlook returns, if it is set.
	outlook func(set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error)
}

func newRecorder() *recorder { return &recorder{App: fixture.Open(fixture.Everyday)} }

func (a *recorder) Collections(ctx context.Context) ([]collection.Collection, error) {
	if a.broken != nil {
		return nil, a.broken
	}
	all, err := a.App.Collections(ctx)
	for i := range all {
		a.changed(&all[i])
	}
	return all, err
}

func (a *recorder) Collection(ctx context.Context, id string) (*collection.Collection, error) {
	c, err := a.App.Collection(ctx, id)
	if err == nil {
		a.changed(c)
	}
	return c, err
}

func (a *recorder) Changes(ctx context.Context) (*collection.NASChanges, error) {
	n, err := a.App.Changes(ctx)
	if err != nil {
		return nil, err
	}
	for i := range n.Collections {
		c := *n.Collections[i].Collection
		a.changed(&c)
		n.Collections[i].Collection = &c
	}
	return n, nil
}

func (a *recorder) changed(c *collection.Collection) {
	c.Version = 7
	if a.change != nil {
		a.change(c)
	}
}

func (a *recorder) PreviewCollection(ctx context.Context, request collection.PreviewRequest) (*app.CollectionPreview, error) {
	a.asked = request
	return a.App.PreviewCollection(ctx, request)
}

func (a *recorder) ChainOutlook(ctx context.Context, id string, set collection.Changes, more catalog.Amount) (*collection.ChainOutlook, error) {
	if a.outlook != nil {
		return a.outlook(set, more)
	}
	return a.App.ChainOutlook(ctx, id, set, more)
}

func (a *recorder) UpdateCollection(_ context.Context, id string, version int64, set collection.Changes) (*collection.Collection, error) {
	a.did, a.version, a.set = append(a.did, "update "+id), version, set
	return nil, a.err
}

func (a *recorder) StopCollection(_ context.Context, id string) error {
	a.did = append(a.did, "stop "+id)
	return a.err
}

func (a *recorder) DeleteCollection(_ context.Context, id string) error {
	a.did = append(a.did, "delete "+id)
	return a.err
}

func (a *recorder) RemoveFolder(_ context.Context, id string, folder int64) error {
	a.did = append(a.did, fmt.Sprint("remove ", id, " ", folder))
	return a.err
}

func (a *recorder) AddFolders(_ context.Context, id string, folders []collection.NewFolder) ([]collection.Folder, error) {
	a.did = append(a.did, fmt.Sprint("add ", id, folders))
	return nil, a.err
}

func (a *recorder) SetExclusions(_ context.Context, change app.ExclusionsChange) (*app.Exclusions, error) {
	if change.Paths != nil {
		a.did = append(a.did, fmt.Sprint("leave out ", change.Paths))
	}
	if change.Patterns != nil {
		a.did = append(a.did, fmt.Sprintf("patterns %q", change.Patterns))
	}
	return &app.Exclusions{Paths: change.Paths, Patterns: change.Patterns}, a.err
}

func (a *recorder) CreateCollection(_ context.Context, set collection.Changes, folders []collection.NewFolder) (*collection.Collection, error) {
	a.did, a.set = append(a.did, fmt.Sprint("create ", *set.Name, " ", *set.Kind, folders)), set
	if a.err != nil {
		return nil, a.err
	}
	c := collection.Collection{ID: "work", Kind: *set.Kind}
	if set.Archive != nil {
		c.Settings.Archive = &collection.ArchiveSettings{NewItems: *set.Archive.NewItems}
	}
	return &c, nil
}

// pages is an App with what the fragment in the sidebar needs.
type pages interface {
	App
	SettingsApp
	ChooserApp
	sse.App
}

func handler(a pages) *Handler {
	h, _ := handlers(a)
	return h
}

func handlers(a pages) (*Handler, *SettingsHandler) {
	rd, live := parts(a)
	AddLeftOut(live, a, now)
	AddScan(live, a, now)
	choose := NewChooser(rd, live, a, now)
	return New(rd, live, a, choose, now), NewSettings(rd, live, a, choose, now)
}

func parts(a sse.App) (render.Renderer, *sse.Live) {
	rd := render.New(slog.New(slog.DiscardHandler))
	still := func(context.Context) error { return nil }
	return rd, sse.New(rd, a, eventstream.New(events.New(), still))
}

func now() time.Time { return golden.Now }

// ask sends a request to one handler, with a form that may be nil.
func ask(h http.HandlerFunc, method, pattern, path string, form url.Values) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, h)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, r)
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	rec := ask(handler(newRecorder()).Page, "GET", "/collections", "/collections", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	for _, id := range []string{listID, undecidedID} {
		if n := strings.Count(rec.Body.String(), ` id="`+id+`"`); n != 1 {
			t.Errorf("the page has the fragment %s %d times", id, n)
		}
	}
	golden.Check(t, "page", templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
}

// The job of a card comes every second, alone, and says the same as the list.
func TestJobFragment(t *testing.T) {
	h := handler(newRecorder())
	page := ask(h.Page, "GET", "/collections", "/collections", nil).Body.String()
	for _, tt := range []struct{ collection, name string }{{"ps5", "job-writing"}, {"ps4", "job-none"}, {"gone", "job-gone"}} {
		part, err := h.job(t.Context(), tt.collection)
		if err != nil {
			t.Fatal(err)
		}
		golden.Check(t, tt.name, part)
		var html strings.Builder
		if err := part.Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		if tt.collection != "gone" && !strings.Contains(page, html.String()) {
			t.Errorf("the list has another job for %s than\n%s", tt.collection, html.String())
		}
		_, stream, _ := strings.Cut(page, "/events?show=")
		stream, _, _ = strings.Cut(stream, `"`)
		if id := sse.ID(jobID, tt.collection); slices.Contains(strings.Split(stream, ","), id) == (tt.collection == "gone") {
			t.Errorf("the stream of the page is %s, and %s", stream, id)
		}
	}
}

func TestPageWithoutItsData(t *testing.T) {
	a := newRecorder()
	a.broken = errors.New("disk I/O error")
	body := ask(handler(a).Page, "GET", "/collections", "/collections", nil).Body.String()
	if !strings.Contains(body, `<div id="collections-list" class="error" role="alert">`) || !strings.Contains(body, "How volumes work") || strings.Contains(body, "I/O") {
		t.Errorf("want a message in place of the list:\n%s", body)
	}
}

// The lists have no button for somebody who may only read, also not the one that the notice
// about a missing scan has.
func TestListsForReaders(t *testing.T) {
	a := newRecorder()
	a.change = func(c *collection.Collection) {
		c.Folders = append(slices.Clone(c.Folders), collection.Folder{Path: "/storage/new"})
	}
	for name, page := range map[string]http.HandlerFunc{"Collections": handler(a).Page, "What changed": changesHandler(a).Page} {
		for _, reader := range []bool{false, true} {
			rec := ask(func(w http.ResponseWriter, r *http.Request) {
				page(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" || !reader })))
			}, "GET", "/", "/", nil)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || strings.Contains(body, `hx-method="p`) == reader {
				t.Errorf("%s, reader %t: %d %s", name, reader, rec.Code, body)
			}
			if !strings.Contains(body, "No scan has gone through all folders of") {
				t.Errorf("%s, reader %t: the notice is not there", name, reader)
			}
		}
	}
}

// The buttons name one folder. The rest of the list is the one of now, so a page that was
// loaded long ago undoes nothing.
func TestFolderActions(t *testing.T) {
	a := newRecorder()
	h := handler(a)
	e, err := a.Exclusions(t.Context())
	if err != nil || len(e.Paths) < 2 || len(e.Patterns) < 2 {
		t.Fatalf("left out are %v, %v", e, err)
	}
	out, patterns := e.Paths, e.Patterns
	const undecided, leftOut = "collections-undecided", LeftOutID
	for _, tt := range []struct {
		handler               http.HandlerFunc
		method, pattern, path string
		form                  url.Values
		did                   string
		fragment              string
	}{
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldLeaveOut: {"/storage/cloud"}}, fmt.Sprint("leave out ", append(slices.Clone(out), "/storage/cloud")), undecided},
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldLeaveOut: out[:1]}, fmt.Sprint("leave out ", out), undecided},
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldPutBack: out[:1]}, fmt.Sprint("leave out ", out[1:]), undecided},
		// The patterns of names are another list, and the folders stay as they are.
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldAddPattern: {"*.iso"}}, fmt.Sprintf("patterns %q", append(slices.Clone(patterns), "*.iso")), leftOut},
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldAddPattern: patterns[1:2]}, fmt.Sprintf("patterns %q", patterns), leftOut},
		{h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions",
			url.Values{fieldRemovePattern: patterns[:1]}, fmt.Sprintf("patterns %q", patterns[1:]), leftOut},
	} {
		a.did, a.err = nil, nil
		rec := ask(tt.handler, tt.method, tt.pattern, tt.path, tt.form)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ` id="`+tt.fragment+`"`) || !slices.Equal(a.did, []string{tt.did}) {
			t.Errorf("%d %q, want %q and the fragment %s:\n%s", rec.Code, a.did, tt.did, tt.fragment, rec.Body)
		}
		a.err = fault.New(fault.Conflict, "/storage/cloud belongs to PS4. Remove it there first.")
		rec = ask(tt.handler, tt.method, tt.pattern, tt.path, tt.form)
		if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<hx-partial hx-target="#`+tt.fragment+`-error"`) || !strings.Contains(body, "belongs to PS4") {
			t.Errorf("%s: an error is %d %s", tt.did, rec.Code, body)
		}
	}
}

// realApp has a storage folder with the given folders, and no collection.
func realApp(t *testing.T, folders ...string) (a *app.App, root string) {
	t.Helper()
	shelf := newShelf(t, folders...)
	return shelf.App, shelf.root
}

// shelf is the real application with what a test needs to fill it.
type shelf struct {
	*app.App
	t     *testing.T
	root  string
	store *store.Store
	bus   *events.Bus
}

func newShelf(t *testing.T, folders ...string) *shelf {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range folders {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := appsettings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	tapes := library.New(st, bus, current)
	a.UseLibrary(tapes)
	files := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	a.UseStorage(files, current.Get)
	collections := collection.New(st, bus, files)
	a.UseCollections(collections)
	a.UseSummaries(describing.New(describing.Config{Log: log, Collections: collections, Catalog: catalog.New(st), Bus: bus, Folder: filepath.Join(t.TempDir(), "summaries"), Tapes: tapes.Tapes}))
	scanner := scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Arrange: collections.Arrange, Files: files, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	})
	a.UseScanner(scanner)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); scanner.Run(ctx) }()
	t.Cleanup(func() { stop(); <-ended })
	return &shelf{App: a, t: t, root: root, store: st, bus: bus}
}

// TestWithTheRealApplication creates collections of every kind from the untouched form,
// and looks at what the real errors become.
func TestWithTheRealApplication(t *testing.T) {
	a, root := realApp(t, "work", "games", "games/ps5", "photos")
	h := handler(a)
	choose := h.choose
	create := func(change func(v url.Values)) *httptest.ResponseRecorder {
		v := defaults()
		v.Set(fieldFor, "+")
		change(v)
		return ask(choose.Create, "POST", "/collections", "/collections", v)
	}
	for kind, folder := range map[string]string{"archive": "games", "snapshot": "work", "photos": "photos"} {
		rec := create(func(v url.Values) {
			v.Set(fieldKind, kind)
			v.Set(fieldName, "My "+kind)
			v[fieldFolder] = []string{root + "/" + folder}
		})
		if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "" {
			t.Errorf("%s: %d %s", kind, rec.Code, rec.Body)
		}
		c, err := a.Collection(t.Context(), "my-"+kind)
		if err != nil || string(c.Kind) != kind || c.Folders[0].Path != root+"/"+folder || c.Copies != 1 {
			t.Fatalf("%s: %+v, %v", kind, c, err)
		}
		want, got := valuesOf(app.DefaultSettings(collection.Kind(kind))), valuesOf(c.Settings)
		if want.Encode() != got.Encode() {
			t.Errorf("%s has the settings %v, want %v", kind, got, want)
		}
	}

	for _, tt := range []struct {
		change func(v url.Values)
		status int
		want   string
	}{
		{func(v url.Values) { v.Set(fieldName, " ") }, 400, `id="collections-new-name-error" class="text-bad" role="alert">Name is required.`},
		{func(v url.Values) { v.Set(fieldName, "A"); v.Set(fieldColour, "pink") }, 400, `role="alert">Color on the labels must be one of`},
		{func(v url.Values) { v.Set(fieldName, "A"); v.Set(fieldDepth, "x") }, 400, `id="collections-new-archive-item_depth-error"`},
		{func(v url.Values) { v.Set(fieldName, "A"); v[fieldFolder] = []string{root + "/none"} }, 400, `role="alert">There is no folder ` + root + "/none"},
		{func(v url.Values) { v.Set(fieldName, "A"); v[fieldFolder] = []string{"/elsewhere"} }, 400, `role="alert">The folder must be a folder in ` + root},
		{func(v url.Values) { v.Set(fieldName, "A"); v[fieldFolder] = []string{root + "/games"} }, 409, `class="small text-bad" role="alert">` + root + "/games belongs to My archive."},
		{func(v url.Values) { v.Set(fieldName, "A"); v.Set(fieldKind, "other") }, 400, `hx-target="#collections-chooser-chosen-error"`},
	} {
		rec := create(tt.change)
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%d, want %d with %s in\n%s", rec.Code, tt.status, tt.want, rec.Body)
		}
	}

	path := root + "/games/ps5"
	add := func(folders ...string) *httptest.ResponseRecorder {
		return ask(choose.Add, "POST", "/collections/{id}/folders/batch", "/collections/my-snapshot/folders/batch", url.Values{fieldFolder: folders})
	}
	// All or none, and the answer names the one that was refused.
	rec := add(path, root+"/photos")
	if c, err := a.Collection(t.Context(), "my-snapshot"); err != nil || len(c.Folders) != 1 || rec.Code != 409 || !strings.Contains(rec.Body.String(), root+"/photos belongs to My photos.") {
		t.Errorf("%+v, %v: %d %s", c, err, rec.Code, rec.Body)
	}
	if rec = add(path); rec.Code != 200 {
		t.Errorf("a folder for a collection: %d %s", rec.Code, rec.Body)
	}
	rec = ask(h.LeaveOut, "PUT", "/storage/exclusions", "/storage/exclusions", url.Values{fieldLeaveOut: {root + "/photos/tmp", root + "/work/tmp"}})
	if out, err := a.Exclusions(t.Context()); rec.Code != 200 || err != nil || len(out.Paths) != 2 {
		t.Errorf("left out are %v, %v: %d %s", out, err, rec.Code, rec.Body)
	}
	body := ask(h.Page, "GET", "/collections", "/collections", nil).Body.String()
	if !strings.Contains(body, "Not scanned yet") || !strings.Contains(body, path) || !strings.Contains(body, "2 folders left out on purpose") {
		t.Errorf("the page is\n%s", body)
	}
}

// A misspelt class does nothing in a browser.
func TestClassesHaveStyles(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	h := handler(newRecorder())
	body := ask(h.Page, "GET", "/collections", "/collections", nil).Body.String() +
		ask(h.Page, "GET", "/collections/new", "/collections/new?folder=/storage/games/ps5&folder=/storage/cloud", nil).Body.String()
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}

func (a *recorder) ArchiveCollection(_ context.Context, id string, force bool) (*job.Job, error) {
	a.did = append(a.did, fmt.Sprint("archive ", id, " ", force))
	return nil, a.err
}

func TestArchive(t *testing.T) {
	a := newRecorder()
	h := handler(a)
	for _, tt := range []struct {
		form url.Values
		did  string
	}{
		{url.Values{"force": {"true"}}, "archive photos true"},
		{url.Values{"force": {"yes"}}, "archive photos false"},
		{nil, "archive photos false"},
	} {
		a.did, a.err = nil, nil
		rec := ask(h.Archive, "POST", "/collections/{id}/archive", "/collections/photos/archive", tt.form)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), `<section id="collections-list"`) || !slices.Equal(a.did, []string{tt.did}) {
			t.Errorf("%d %q, want %q and the list", rec.Code, a.did, tt.did)
		}
	}
	a.err = fault.New(fault.Conflict, "Job 62 already writes what waits of Photos.")
	rec := ask(h.Archive, "POST", "/collections/{id}/archive", "/collections/photos/archive", nil)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.HasPrefix(body, `<hx-partial hx-target="#collections-list-error"`) || !strings.Contains(body, "Job 62 already") {
		t.Errorf("an error is %d %s", rec.Code, body)
	}
}

// lastScan is the sample data after another scan.
type lastScan struct {
	*recorder
	status scan.Status
}

func (a lastScan) Scan(context.Context) (scan.Status, error) { return a.status, nil }

// renderPart returns a fragment as a browser gets it.
func renderPart(t *testing.T, c templ.Component, err error) string {
	t.Helper()
	var html strings.Builder
	if err == nil {
		err = c.Render(t.Context(), &html)
	}
	if err != nil {
		t.Fatal(err)
	}
	return html.String()
}

// What the last scan could not read is on the page, also if every other folder has a place.
func TestNotReadOnThePage(t *testing.T) {
	a := lastScan{newRecorder(), scan.Status{State: scan.Idle, Report: scan.Report{
		Result: scan.Complete, NotRead: []scan.NotRead{{Path: "/storage/closed", Reason: scan.Forbidden, At: now()}},
	}}}
	c, err := handler(a).undecided(t.Context())
	if html := renderPart(t, c, err); !strings.Contains(html, "1 folder could not be read") || !strings.Contains(html, "/storage/closed") {
		t.Errorf("the box is %s", html)
	}
}
