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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	appsettings "github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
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

func (a *recorder) AddFolder(_ context.Context, id string, f collection.NewFolder) (*collection.Folder, error) {
	a.did = append(a.did, fmt.Sprint("add ", id, f))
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
	sse.App
}

func handler(a pages) *Handler {
	rd, live := parts(a)
	AddLeftOut(live, a, now)
	return New(rd, live, a, now)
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

func TestNewPage(t *testing.T) {
	h := handler(newRecorder())
	for name, query := range map[string]string{
		"new":        "",
		"new-photos": "?kind=photos&name=Scans+of+family+photos&folder=/storage/home/shared/scans-1990s",
		// The folder in the link is gone.
		"new-missing": "?folder=/storage/gone",
	} {
		rec := ask(h.NewPage, "GET", "/collections/new", "/collections/new"+query, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(rec.Body.String(), "")))
	}
}

// Somebody who may only read gets neither the form nor a button of it.
func TestNewPageForReaders(t *testing.T) {
	h := handler(newRecorder())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/new", func(w http.ResponseWriter, r *http.Request) {
		h.NewPage(w, r.WithContext(ui.WithMay(r.Context(), func(method, _ string) bool { return method == "GET" })))
	})
	rec := httptest.NewRecorder()
	accesstest.As(access.Caller{Scope: access.Read}, mux).ServeHTTP(rec, httptest.NewRequest("GET", "/collections/new", nil))
	if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "<form") || !strings.Contains(body, "not to create a collection") {
		t.Errorf("%d %s", rec.Code, body)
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
		{h.AddFolder, "POST", "/collections/{id}/folders", "/collections/ps5/folders", url.Values{fieldFolder: {"/storage/cloud"}}, "add ps5{/storage/cloud true}", undecided},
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

// typed is a form in which somebody has chosen a snapshot after filling in an archive.
func typed() url.Values {
	v := defaults()
	v.Set(fieldKind, "snapshot")
	v.Set(fieldName, " Work ")
	v.Set(fieldColour, "red")
	v.Set(fieldDepth, "3")
	v.Set(fieldCommand, "forgejo dump")
	v[fieldFolder] = []string{"/storage/home/shared", ""}
	return v
}

func TestCreate(t *testing.T) {
	a := newRecorder()
	rec := ask(handler(a).Create, "POST", "/collections", "/collections", typed())
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "/collections" || rec.Body.Len() != 0 {
		t.Errorf("%d to %q: %s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body)
	}
	if want := []string{"create Work snapshot[{/storage/home/shared true}]"}; !slices.Equal(a.did, want) {
		t.Errorf("did %q, want %q", a.did, want)
	}
	if s := a.set; s.Archive != nil || s.Photos != nil || *s.Snapshot.PreCommand != "forgejo dump" || *s.Colour != "red" || *s.Copies != 1 {
		t.Errorf("the settings are %+v", s)
	}
}

// Who wants to choose first gets to the choice. A snapshot has none, also if the box was
// ticked before the kind was changed.
func TestCreateAndChoose(t *testing.T) {
	for _, tt := range []struct {
		kind  string
		ticks []string
		want  string
	}{
		{"archive", []string{"now"}, "/collections"},
		{"archive", []string{"now", "later"}, "/collections/work/items"},
		{"photos", []string{"now", "later"}, "/collections/work/items"},
		{"snapshot", []string{"now", "later"}, "/collections"},
	} {
		a, v := newRecorder(), typed()
		v.Set(fieldKind, tt.kind)
		v[fieldNew] = tt.ticks
		rec := ask(handler(a).Create, "POST", "/collections", "/collections", v)
		if got := rec.Header().Get("HX-Redirect"); got != tt.want {
			t.Errorf("%s with %q leads to %q, want %q: %d %s", tt.kind, tt.ticks, got, tt.want, rec.Code, rec.Body)
		}
		if s := a.set; s.Archive != nil && *s.Archive.NewItems != tt.ticks[len(tt.ticks)-1] {
			t.Errorf("%s with %q gives new items %q", tt.kind, tt.ticks, *s.Archive.NewItems)
		}
	}

	a, v := newRecorder(), typed()
	v.Set(fieldKind, "archive")
	v[fieldNew] = []string{"now", "later"}
	a.err = fault.Invalid("name", "must be one line.")
	if body := ask(handler(a).Create, "POST", "/collections", "/collections", v).Body.String(); !strings.Contains(body, `name="archive.new_items" value="later" checked`) {
		t.Errorf("after an error, the tick is gone from\n%s", body)
	}
	v = typed()
	v.Set(fieldKind, "archive")
	v[fieldNew] = []string{"now", "later"}
	if body := ask(handler(newRecorder()).Preview, "POST", "/collections/preview", "/collections/preview", v).Body.String(); !strings.Contains(body, `<dt>Goes on tape</dt><dd>0 B</dd><dt>Later</dt><dd>300 GB</dd>`) {
		t.Errorf("the preview counts what nobody has ticked:\n%s", body)
	}
}

// An error is next to its field, and everything that was typed is in the form again, also
// the fields of the other kinds.
func TestCreateFails(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		near   string // what is before the message
		want   string
	}{
		{fault.Invalid("name", "must be one line."), 400, `id="collections-new-name-error"`, "Name must be one line."},
		{fault.Invalid("snapshot.pre_command", "must be one line."), 400, `id="collections-new-snapshot-pre_command-error"`, "Command before each snapshot must be one line."},
		{fault.Invalid("copies", "must be 1, 2 or 3."), 400, `<details open>`, "Copies must be 1, 2 or 3."},
		{fault.New(fault.Conflict, "/storage/home/shared belongs to PS4. Remove it there first."), 409, `<code>/storage/home/shared</code>`, "/storage/home/shared belongs to PS4."},
	} {
		a := newRecorder()
		a.err = tt.err
		rec := ask(handler(a).Create, "POST", "/collections", "/collections", typed())
		body := rec.Body.String()
		at := strings.Index(body, tt.near)
		if rec.Code != tt.status || !strings.HasPrefix(body, `<form id="collections-new"`) || at < 0 || !strings.Contains(body[at:], tt.want) {
			t.Errorf("%v: %d, want %q after %s in\n%s", tt.err, rec.Code, tt.want, tt.near, body)
		}
		for _, kept := range []string{
			`name="kind" value="snapshot" checked`, `value=" Work "`, `value="forgejo dump"`, `value="3" selected`, `value="red" checked`,
			`name="folder" value="/storage/home/shared" checked`, "300 GB · 12,880 files",
		} {
			if !strings.Contains(body, kept) {
				t.Errorf("%v: the form has lost %s", tt.err, kept)
			}
		}
	}
	a := newRecorder()
	a.err = errors.New("disk I/O error")
	rec := ask(handler(a).Create, "POST", "/collections", "/collections", typed())
	if body := rec.Body.String(); rec.Code != 500 || !strings.HasPrefix(body, `<hx-partial hx-target="#collections-new-error"`) || strings.Contains(body, "I/O") {
		t.Errorf("an error of no field is %d %s", rec.Code, body)
	}
}

func TestPreview(t *testing.T) {
	h := handler(newRecorder())
	v := typed()
	v[fieldFolder] = []string{"/storage/home/shared", "/storage/cloud/"} // the second one was typed
	rec := ask(h.Preview, "POST", "/collections/preview", "/collections/preview", v)
	body := rec.Body.String()
	for _, want := range []string{"18,707 files · 610 GB", `name="folder" value="/storage/cloud" checked`, `id="collections-new-other-2"`, `value=" Work "`} {
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%d, and the form does not have %s", rec.Code, want)
		}
	}
	v[fieldFolder] = []string{"/storage/nowhere"}
	rec = ask(h.Preview, "POST", "/collections/preview", "/collections/preview", v)
	if body := rec.Body.String(); rec.Code != http.StatusBadRequest || !strings.Contains(body, `role="alert">There is no folder /storage/nowhere.`) || !strings.Contains(body, "there is no such folder") {
		t.Errorf("a folder that does not exist: %d %s", rec.Code, body)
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
	create := func(change func(v url.Values)) *httptest.ResponseRecorder {
		v := defaults()
		change(v)
		return ask(h.Create, "POST", "/collections", "/collections", v)
	}
	for kind, folder := range map[string]string{"archive": "games", "snapshot": "work", "photos": "photos"} {
		rec := create(func(v url.Values) {
			v.Set(fieldKind, kind)
			v.Set(fieldName, "My "+kind)
			v[fieldFolder] = []string{root + "/" + folder}
		})
		if rec.Header().Get("HX-Redirect") == "" {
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
		{func(v url.Values) { v.Set(fieldName, "A"); v[fieldFolder] = []string{root + "/games"} }, 409, `role="alert">` + root + "/games belongs to My archive."},
		{func(v url.Values) { v.Set(fieldName, "A"); v.Set(fieldKind, "other") }, 400, `hx-target="#collections-new-error"`},
	} {
		rec := create(tt.change)
		if rec.Code != tt.status || !strings.Contains(rec.Body.String(), tt.want) {
			t.Errorf("%d, want %d with %s in\n%s", rec.Code, tt.status, tt.want, rec.Body)
		}
	}

	path := root + "/games/ps5"
	rec := ask(h.AddFolder, "POST", "/collections/{id}/folders", "/collections/my-snapshot/folders", url.Values{fieldFolder: {path}})
	if rec.Code != 200 {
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
		ask(h.NewPage, "GET", "/collections/new", "/collections/new?folder=/storage/games/ps5", nil).Body.String()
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
