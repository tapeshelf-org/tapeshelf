package web

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/recovery"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/devcatalogue"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// usersRoutes returns the routes as users have them, without those for developers.
func usersRoutes(t *testing.T) *Mux {
	t.Helper()
	return newRoutes(t, nil)
}

// developerRoutes returns the routes with TAPESHELF_DEV=1.
func developerRoutes(t *testing.T) *Mux {
	t.Helper()
	sim, err := simulator.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newRoutes(t, sim)
}

func newRoutes(t *testing.T, sim *simulator.Simulator) *Mux {
	t.Helper()
	mux, _ := routesWith(t, sim)
	return mux
}

// routesInSetup returns the routes of a fresh installation with TAPESHELF_DEV=1.
func routesInSetup(t *testing.T) *Mux {
	t.Helper()
	sim, err := simulator.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mux, a := routesWith(t, sim)
	st, bus := storetest.New(t), events.New()
	steps := setup.New(st, bus)
	a.UseSetup(steps)
	a.UseRecovery(recovery.New(recovery.Config{Bus: bus, Store: st, DataDir: t.TempDir(), Drives: func() []drives.Drive { return nil }}, steps))
	return mux
}

func routesWith(t *testing.T, sim *simulator.Simulator) (*Mux, *app.App) {
	t.Helper()
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	var source drives.Source
	if sim != nil {
		source = sim.Find
	}
	registry, err := drives.Open(t.Context(), log, st, bus, source)
	if err != nil {
		t.Fatal(err)
	}
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry})
	a := withTapes(t, app.New(log, st, registry, jobs, app.Versions{}), st, bus)
	return Routes(log, a, bus, sim), a
}

// withTapes gives an application its settings, its tapes and collections, of which there are
// none, its labels, and its catalog, of which nobody makes backups.
func withTapes(t *testing.T, a *app.App, st *store.Store, bus *events.Bus) *app.App {
	t.Helper()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	a.UseSettings(current)
	a.UseSetup(setuptest.Done(t, st, bus))
	tapes := library.New(st, bus, current)
	a.UseLibrary(tapes)
	a.UseCopies(copying.New(relay.Config{Store: st, Catalog: catalog.New(st), Library: tapes, Free: func(string) (int64, error) { return 1 << 40, nil }}))
	a.UseLabels(printing.New(st, bus, tapes, current))
	log := slog.New(slog.DiscardHandler)
	files := storage.New(storage.Config{Root: t.TempDir(), Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value, Log: log, Bus: bus})
	a.UseStorage(files, current.Get)
	a.UseFlows(buffer.New(log, st, bus, nil))
	collections := collection.New(st, bus, files)
	a.UseCollections(collections)
	a.UseSummaries(describing.New(describing.Config{Log: log, Collections: collections, Catalog: catalog.New(st), Bus: bus, Folder: t.TempDir(), Tapes: tapes.Tapes}))
	a.UseRestores(restoring.New(restoring.Config{Log: log, Store: st, Collections: collections, Catalog: catalog.New(st), Library: tapes, Folders: files, Settings: current.Get}))
	never := func(context.Context) (*schedule.Daily, error) { return nil, nil }
	a.UseScanner(scan.New(scan.Config{Log: log, Bus: bus, Catalog: catalog.New(st), Files: files, Nightly: never}))
	backups, err := backup.Open(t.Context(), backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get})
	if err != nil {
		t.Fatal(err)
	}
	a.UseCatalog(catalog.New(st), backups)
	return a
}

func ask(h http.Handler, method, path string) *httptest.ResponseRecorder {
	return askAs(accesstest.Owner, h, method, path)
}

func askAs(caller access.Caller, h http.Handler, method, path string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := httptest.NewRecorder()
	accesstest.As(caller, h).ServeHTTP(&hangUp{rec, cancel}, httptest.NewRequestWithContext(ctx, method, path, nil))
	return rec
}

// hangUp ends the request after the first part of an event stream, which would
// otherwise never end. Nothing else is sent in parts.
type hangUp struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (h *hangUp) Flush() { h.cancel() }

func TestUnmatchedRequests(t *testing.T) {
	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/no-such-page", http.StatusNotFound},
		{http.MethodPost, "/files", http.StatusMethodNotAllowed},
	}
	mux := usersRoutes(t)
	for _, tt := range tests {
		rec := ask(mux, tt.method, tt.path)
		if rec.Code != tt.want {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.path, rec.Code, tt.want)
		}
		if body := rec.Body.String(); !strings.Contains(body, `<nav class="sidebar"`) || !strings.Contains(body, tt.path) {
			t.Errorf("%s %s: want a page with the menu that names the path, got\n%s", tt.method, tt.path, body)
		}
		if allow := rec.Header().Get("Allow"); (allow != "") != (tt.want == http.StatusMethodNotAllowed) {
			t.Errorf("%s %s: the header Allow is %q", tt.method, tt.path, allow)
		}

		// htmx asks for a part of a page, which must not become a page in a page.
		r := httptest.NewRequest(tt.method, tt.path, nil)
		r.Header.Set("HX-Request", "true")
		r.Header.Set("HX-Target", "section#jobs-queue")
		fragment := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, mux).ServeHTTP(fragment, r)
		if body := fragment.Body.String(); fragment.Code != tt.want || strings.Contains(body, "<html") || !strings.Contains(body, `id="jobs-queue`) {
			t.Errorf("%s %s by htmx: %d %s, want a message for its target", tt.method, tt.path, fragment.Code, body)
		}
	}
}

// builder is the request for an example URL, and the pattern that must answer it.
type builder struct{ method, url, pattern string }

// builders has a line for every function in the package routes. Those of an area are
// in screens_<area>_test.go. Use arguments that need escaping.
var builders = allBuilders(
	setupBuilders, overviewBuilders, collectionsBuilders, tapesBuilders, jobsBuilders, filesBuilders, photosBuilders,
	snapshotsBuilders, tripsBuilders, labelsBuilders, settingsBuilders, recoveryBuilders, migrationBuilders,
	map[string]builder{
		"Events":   {"GET", routes.Events("shell-job-badge", "jobs-queue"), "GET /events"},
		"Fragment": {"GET", routes.Fragment("shell-job-badge"), "GET /frag/{name}"},
		"Static":   {"GET", routes.Static("a b?c/d.css"), "GET /static/{version}/{path...}"},

		"DevUI":        {"GET", routes.DevUI(), "GET /dev/ui"},
		"DevScreens":   {"GET", routes.DevScreens(), "GET /dev/screens"},
		"DevUIQueue":   {"PUT", routes.DevUIQueue(), "PUT /dev/ui/queue"},
		"DevUIEntry":   {"DELETE", routes.DevUIEntry("5/8"), "DELETE /dev/ui/{id}"},
		"DevUIAction":  {"POST", routes.DevUIAction("5/8", "step"), "POST /dev/ui/{id}/{verb}"},
		"DevUIDialog":  {"GET", routes.DevUIDialog(), "GET /dev/ui/dialog"},
		"DevUIFolders": {"GET", routes.DevUIFolders("/a b", 3), "GET /dev/ui/folders"},
		"DevUIChosen":  {"GET", routes.DevUIChosen(), "GET /dev/ui/chosen"},

		"DevDrive":          {"GET", routes.DevDrive(), "GET /dev/drive"},
		"DevDriveOf":        {"GET", routes.DevDriveOf("a b/c"), "GET /dev/drive"},
		"DevDriveAdd":       {"POST", routes.DevDriveAdd(), "POST /dev/drive/drives"},
		"DevDriveTapes":     {"POST", routes.DevDriveTapes(), "POST /dev/drive/tapes"},
		"DevDriveInsert":    {"POST", routes.DevDriveInsert(), "POST /dev/drive/insert"},
		"DevDriveTakeOut":   {"POST", routes.DevDriveTakeOut(), "POST /dev/drive/take-out"},
		"DevDriveEject":     {"POST", routes.DevDriveEject(), "POST /dev/drive/eject"},
		"DevDriveTest":      {"POST", routes.DevDriveTest(), "POST /dev/drive/test"},
		"DevDriveFailDrive": {"POST", routes.DevDriveFailDrive(), "POST /dev/drive/fail-drive"},
		"DevDriveFailTape":  {"POST", routes.DevDriveFailTape(), "POST /dev/drive/fail-tape"},
	},
)

func allBuilders(areas ...map[string]builder) map[string]builder {
	all := map[string]builder{}
	for _, area := range areas {
		maps.Copy(all, area)
	}
	return all
}

// demoRoutes returns the routes of demo mode, with an example.
func demoRoutes() *Mux {
	return DemoRoutes(slog.New(slog.DiscardHandler), Demo{
		App: fixture.Open(fixture.Everyday), Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused(), Catalogue: true,
		Screens: []devcatalogue.ScreenSection{{Title: "Setup", Screens: []devcatalogue.ScreenVM{{Number: "1", File: "SetupDrive", Title: "Setup: drive"}}}},
	})
}

// Demo mode has every page and every action, also those that the real application
// cannot do yet. Only the simulated drive is not there.
func TestEveryURLBuilderResolvesToItsRoute(t *testing.T) {
	developer, demo := developerRoutes(t), demoRoutes()
	for name, b := range builders {
		mux := demo
		if strings.HasPrefix(b.url, "/dev/drive") {
			mux = developer
		}
		if _, pattern := mux.Handler(httptest.NewRequest(b.method, b.url, nil)); pattern != b.pattern {
			t.Errorf("routes.%s builds %s, which the route %q answers, want %q", name, b.url, pattern, b.pattern)
		}
	}
}

// The routes for developers are the ones under /dev/.
func TestDevRoutes(t *testing.T) {
	developer, users := developerRoutes(t), usersRoutes(t)
	found := 0
	for name, b := range builders {
		if !strings.HasPrefix(b.url, "/dev/") {
			continue
		}
		found++
		mux := developer
		if b.url == routes.DevScreens() { // it lists the pages of demo mode
			mux = demoRoutes()
		}
		// An action without its form is refused, but TestEveryURLBuilderResolvesToItsRoute
		// shows that it exists.
		if got := ask(mux, b.method, b.url).Code; b.method == http.MethodGet && got != http.StatusOK {
			t.Errorf("routes.%s with TAPESHELF_DEV=1: status = %d, want 200", name, got)
		}
		if got := ask(users, b.method, b.url).Code; got != http.StatusNotFound {
			t.Errorf("routes.%s without TAPESHELF_DEV=1: status = %d, want 404", name, got)
		}
	}
	if found == 0 {
		t.Error("no builder is for a route under /dev/")
	}
}

func TestEveryURLBuilderIsTested(t *testing.T) {
	defined := map[string]bool{}
	for _, file := range parseDir(t, "routes") {
		for _, decl := range file.Decls {
			if f, ok := decl.(*ast.FuncDecl); ok && f.Name.IsExported() {
				defined[f.Name.Name] = true
				if _, ok := builders[f.Name.Name]; !ok {
					t.Errorf("add a line for routes.%s to builders in this file", f.Name.Name)
				}
			}
		}
	}
	for name := range builders {
		if !defined[name] {
			t.Errorf("builders has a line for routes.%s, which does not exist", name)
		}
	}
}

func parseDir(t *testing.T, dir string) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), dir+"/"+e.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		t.Fatalf("no Go files in %s", dir)
	}
	return files
}

var reference = regexp.MustCompile(`(?:href|src)="([^"]*)"`)

// TestSamplePages follows every link and asset of the two shells, which must
// all be on this server.
func TestSamplePages(t *testing.T) {
	mux := usersRoutes(t)
	for _, page := range []string{routes.Overview(), routes.Setup()} {
		rec := ask(mux, http.MethodGet, page)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: status = %d, want 200", page, rec.Code)
		}
		found := reference.FindAllStringSubmatch(rec.Body.String(), -1)
		if len(found) == 0 {
			t.Errorf("GET %s: the page refers to nothing", page)
		}
		for _, m := range found {
			if !strings.HasPrefix(m[1], "/") || strings.HasPrefix(m[1], "//") {
				t.Errorf("GET %s: the page refers to %s, which is not on this server", page, m[1])
			} else if got := ask(mux, http.MethodGet, m[1]).Code; got != http.StatusOK {
				t.Errorf("GET %s: status of %s = %d, want 200", page, m[1], got)
			}
		}
	}
}

// examples are pages about something that the sample data has. The URLs in builders are
// for things with odd names, which do not exist.
var examples = []string{
	routes.TapesWith(routes.TapesView{Tape: "T007", Place: "home"}), routes.TapeCopy("T004"), routes.TapeCopy("T006"), routes.TapeCopy("T007"),
}

// pages returns builders with the examples.
func pages() map[string]builder {
	all := maps.Clone(builders)
	for _, url := range examples {
		all["the example "+url] = builder{method: http.MethodGet, url: url}
	}
	return all
}

var streamURL = regexp.MustCompile(`hx-sse:connect="([^"]*)"`)

// TestPagesStayCurrent opens every page with the menu. Each has one event stream,
// the number next to Jobs, and only fragments that GET returns in the same form.
func TestPagesStayCurrent(t *testing.T) {
	for mode, mux := range map[string]*Mux{"development": developerRoutes(t), "demo": demoRoutes()} {
		t.Run(mode, func(t *testing.T) { testPagesStayCurrent(t, mux) })
	}
}

func testPagesStayCurrent(t *testing.T, mux *Mux) {
	found := 0
	for name, b := range pages() {
		if _, pattern := mux.Handler(httptest.NewRequest(b.method, b.url, nil)); b.method != http.MethodGet || pattern == "" {
			continue
		}
		rec := ask(mux, b.method, b.url)
		if slices.Contains([]int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable}, rec.Code) {
			continue // nothing on the page for an error changes
		}
		page := rec.Body.String()
		if !strings.Contains(page, `<nav class="sidebar"`) || rec.Code == http.StatusNotFound { // nothing has the sample id
			continue
		}
		found++
		if rec.Header().Get(fromTapeshelf) == "" {
			t.Errorf("routes.%s: the page lacks the header that app.js looks for", name)
		}
		streams := streamURL.FindAllStringSubmatch(page, -1)
		if len(streams) != 1 {
			t.Errorf("routes.%s: the page has %d event streams, want 1", name, len(streams))
			continue
		}
		stream, err := url.Parse(html.UnescapeString(streams[0][1]))
		if err != nil {
			t.Fatal(err)
		}
		shown := strings.Split(stream.Query().Get("show"), ",")
		if !slices.Contains(shown, layout.JobBadgeID) {
			t.Errorf("routes.%s: the stream %s does not have the number next to Jobs", name, stream)
		}
		for _, id := range shown {
			fragment := ask(mux, http.MethodGet, routes.Fragment(id))
			if strings.HasPrefix(fragment.Body.String(), "<form") && strings.Contains(b.url, "?") {
				continue // the query has filled in its fields, and no event replaces a form
			}
			lazy := strings.Contains(page, `hx-get="`+routes.Fragment(id)+`"`)
			if fragment.Code != http.StatusOK || !lazy && !strings.Contains(page, fragment.Body.String()) {
				t.Errorf("routes.%s: the page does not have the fragment %s as GET returns it: %d %s", name, id, fragment.Code, fragment.Body)
			}
		}
	}
	if found == 0 {
		t.Error("no page has the menu")
	}
}

var action = regexp.MustCompile(`hx-(action|get|post|put|patch|delete)="([^"]+)"(?: hx-method="(\w+)")?`)

// TestButtonsThatAreAllowed opens every page for somebody who may only read. What is
// left on it must work for this caller. For the owner, every button leads to a route.
func TestButtonsThatAreAllowed(t *testing.T) {
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry})
	engine.Register("test", &jobtest.Kind{})
	for range 2 {
		if _, err := engine.Queue(t.Context(), job.Spec{Kind: "test", Automatic: true}); err != nil {
			t.Fatal(err)
		}
	}
	real := Routes(log, withTapes(t, app.New(log, st, registry, engine, app.Versions{}), st, bus), bus, &simulator.Simulator{})
	for mode, mux := range map[string]*Mux{"development": real, "demo": demoRoutes()} {
		for _, b := range pages() {
			if b.method != http.MethodGet || strings.HasPrefix(b.url, routes.DevDrive()) { // the simulator is empty
				continue
			}
			for _, scope := range access.Scopes {
				buttons(t, mode, mux, scope, b.url)
			}
		}
	}
	if n := buttons(t, "development", real, access.Queue, routes.Jobs()); n != 6 {
		t.Errorf("for somebody who may queue jobs, the page Jobs has %d buttons, want 3 for each of 2 jobs", n)
	}
	if n := buttons(t, "development", real, access.Admin, routes.DevUI()); n < 10 {
		t.Errorf("for an administrator, the catalogue has only %d buttons", n)
	}
}

// buttons checks the buttons that a caller sees on a page, and returns their number.
func buttons(t *testing.T, mode string, mux *Mux, scope access.Scope, url string) (found int) {
	t.Helper()
	rec := askAs(access.Caller{Scope: scope}, mux, http.MethodGet, url)
	for _, m := range action.FindAllStringSubmatch(rec.Body.String(), -1) {
		method := strings.ToUpper(m[1])
		if m[1] == "action" {
			method = strings.ToUpper(m[3])
		}
		if method == http.MethodGet {
			continue
		}
		found++
		_, pattern := mux.Handler(httptest.NewRequest(method, html.UnescapeString(m[2]), nil))
		if pattern == "" {
			t.Errorf("%s: %s: %s %s is no route. Register its handler, or announce it with Later", mode, url, method, m[2])
		} else if needed := mux.scopes[pattern]; !scope.Includes(needed) {
			t.Errorf("%s: %s: a caller with the scope %s sees a button for %s, which needs %s", mode, url, scope, pattern, needed)
		}
	}
	return found
}

// TestLater has a page with a button whose action does not exist yet.
func TestLater(t *testing.T) {
	const pattern = "POST /tapes/{id}/melt"
	page := func(mux *Mux) string {
		mux.Later(pattern, access.Manage)
		mux.HandleFunc("GET /melting", access.Read, func(w http.ResponseWriter, r *http.Request) {
			ui.ActionBtn(ui.Action{Label: "Melt", URL: "/tapes/T001/melt", Target: "#tapes-list"}).Render(r.Context(), w)
		})
		return ask(mux, "GET", "/melting").Body.String()
	}
	real, demo := usersRoutes(t), demoRoutes()
	if body := page(real); body != "" {
		t.Errorf("the page has the button %s", body)
	}
	if rec := ask(real, "POST", "/tapes/T001/melt"); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("the action answers %d", rec.Code)
	}
	if body := page(demo); !strings.Contains(body, "Melt") {
		t.Error("in demo mode, the page has no button")
	}
	if rec := ask(demo, "POST", "/tapes/T001/melt"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), fixture.Refused().Error()) {
		t.Errorf("in demo mode, the action answers %d %s", rec.Code, rec.Body)
	}
	if rec := askAs(access.Caller{Scope: access.Read}, demo, "POST", "/tapes/T001/melt"); rec.Code != http.StatusForbidden {
		t.Errorf("in demo mode, somebody who may only read gets %d", rec.Code)
	}
}

// TestPagesThatWait looks at the pages that have a placeholder because app.App lacks a
// method. A method that exists with another signature would keep the page away for ever,
// and nobody would notice.
func TestPagesThatWait(t *testing.T) {
	for _, page := range usersRoutes(t).waiting {
		for _, problem := range mismatches(page, reflect.TypeFor[*app.App]()) {
			t.Error(problem)
		}
	}
	if waiting := demoRoutes().waiting; len(waiting) != 0 {
		t.Errorf("the sample data lacks methods of %v", waiting)
	}

	// A page that waits for a method of app.App which only the sample data has.
	type later interface {
		MeltTapes(ctx context.Context) error
	}
	for _, tt := range []struct {
		app  App
		want bool
	}{{(*app.App)(nil), false}, {demoOnly{fixture.Open(fixture.Everyday)}, true}} {
		s := &site{app: tt.app, mux: newMux(render.New(slog.New(slog.DiscardHandler)))}
		if _, ok := appFor[later](s); ok != tt.want || ok == (len(s.mux.waiting) == 1) {
			t.Errorf("%T has the page: %t, and waiting are %v", tt.app, ok, s.mux.waiting)
		}
	}

	type wrong interface {
		Drive(serial int) error
		MeltTape(id string) error
	}
	if got := mismatches(reflect.TypeFor[wrong](), reflect.TypeFor[*app.App]()); len(got) != 1 || !strings.Contains(got[0], "Drive") {
		t.Errorf("found %q, want only the method Drive", got)
	}
}

// demoOnly is sample data with a method that app.App does not have.
type demoOnly struct{ *fixture.App }

func (demoOnly) MeltTapes(context.Context) error { return nil }

func mismatches(page, application reflect.Type) (problems []string) {
	for i := range page.NumMethod() {
		want := page.Method(i)
		got, exists := application.MethodByName(want.Name)
		if !exists {
			continue
		}
		in := []reflect.Type{application}
		for j := range want.Type.NumIn() {
			in = append(in, want.Type.In(j))
		}
		var out []reflect.Type
		for j := range want.Type.NumOut() {
			out = append(out, want.Type.Out(j))
		}
		if needed := reflect.FuncOf(in, out, want.Type.IsVariadic()); got.Type != needed {
			problems = append(problems, fmt.Sprintf("%v wants %s as %v, but app.App has it as %v", page, want.Name, needed, got.Type))
		}
	}
	return problems
}

// Generated code calls the templ runtime, so both must have the same version.
func TestTemplVersions(t *testing.T) {
	version := regexp.MustCompile(`github\.com/a-h/templ (v\S+)`)
	var found []string
	for _, file := range []string{"../../go.mod", "../../tools/templ/go.mod"} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := version.FindSubmatch(content)
		if m == nil {
			t.Fatalf("%s does not require templ", file)
		}
		found = append(found, string(m[1]))
	}
	if found[0] != found[1] {
		t.Errorf("go.mod has templ %s, but tools/templ/go.mod has %s; use the same", found[0], found[1])
	}
}
