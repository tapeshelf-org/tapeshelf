package web

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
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
	return Routes(log, app.New(log, st, registry, jobs, app.Versions{}), bus, sim)
}

func ask(h http.Handler, method, path string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(&hangUp{rec, cancel}, httptest.NewRequestWithContext(ctx, method, path, nil))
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
		{http.MethodPost, "/jobs", http.StatusMethodNotAllowed},
	}
	mux := usersRoutes(t)
	for _, tt := range tests {
		if got := ask(mux, tt.method, tt.path).Code; got != tt.want {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.path, got, tt.want)
		}
	}
}

// builders has a line for every function in the package routes: the request for
// an example URL and the pattern in routes.go that must answer it. Use arguments
// that need escaping.
var builders = map[string]struct{ method, url, pattern string }{
	"Overview":    {"GET", routes.Overview(), "GET /{$}"},
	"Collections": {"GET", routes.Collections(), "GET /collections"},
	"Tapes":       {"GET", routes.Tapes(), "GET /tapes"},
	"Files":       {"GET", routes.Files(), "GET /files"},
	"Jobs":        {"GET", routes.Jobs(), "GET /jobs"},
	"Settings":    {"GET", routes.Settings(), "GET /settings"},
	"Setup":       {"GET", routes.Setup(), "GET /setup"},
	"Events":      {"GET", routes.Events("shell-job-badge", "jobs-queue"), "GET /events"},
	"Fragment":    {"GET", routes.Fragment("shell-job-badge"), "GET /shell/frag/{name}"},
	"DevUI":       {"GET", routes.DevUI(), "GET /dev/ui"},

	"DevUIQueue":  {"PUT", routes.DevUIQueue(), "PUT /dev/ui/queue"},
	"DevUIEntry":  {"DELETE", routes.DevUIEntry("5/8"), "DELETE /dev/ui/{id}"},
	"DevUIAction": {"POST", routes.DevUIAction("5/8", "step"), "POST /dev/ui/{id}/{verb}"},

	"DevDrive":          {"GET", routes.DevDrive(), "GET /dev/drive"},
	"DevDriveTapes":     {"POST", routes.DevDriveTapes(), "POST /dev/drive/tapes"},
	"DevDriveInsert":    {"POST", routes.DevDriveInsert(), "POST /dev/drive/insert"},
	"DevDriveTakeOut":   {"POST", routes.DevDriveTakeOut(), "POST /dev/drive/take-out"},
	"DevDriveEject":     {"POST", routes.DevDriveEject(), "POST /dev/drive/eject"},
	"DevDriveFailDrive": {"POST", routes.DevDriveFailDrive(), "POST /dev/drive/fail-drive"},
	"DevDriveFailTape":  {"POST", routes.DevDriveFailTape(), "POST /dev/drive/fail-tape"},

	"Static": {"GET", routes.Static("a b?c/d.css"), "GET /static/{version}/{path...}"},
}

func TestEveryURLBuilderResolvesToItsRoute(t *testing.T) {
	mux := developerRoutes(t)
	for name, b := range builders {
		if _, pattern := mux.Handler(httptest.NewRequest(b.method, b.url, nil)); pattern != b.pattern {
			t.Errorf("routes.%s builds %s, which the route %q answers, want %q", name, b.url, pattern, b.pattern)
		}
	}
}

// The routes for developers are the ones under /dev/.
func TestDevRoutes(t *testing.T) {
	mux, users := developerRoutes(t), usersRoutes(t)
	found := 0
	for name, b := range builders {
		if !strings.HasPrefix(b.url, "/dev/") {
			continue
		}
		found++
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

var streamURL = regexp.MustCompile(`hx-sse:connect="([^"]*)"`)

// TestPagesStayCurrent opens every page with the menu. Each has one event stream,
// the number next to Jobs, and only fragments that GET returns in the same form.
func TestPagesStayCurrent(t *testing.T) {
	mux := developerRoutes(t)
	found := 0
	for name, b := range builders {
		if b.method != http.MethodGet {
			continue
		}
		rec := ask(mux, b.method, b.url)
		page := rec.Body.String()
		if !strings.Contains(page, `<nav class="sidebar"`) {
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
