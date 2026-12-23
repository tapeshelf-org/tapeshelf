package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
)

// exceptions are the routes that do not follow a rule, each with the reason. An
// entry that is not needed any more fails the test, so remove it then.
type exceptions struct {
	// onlyHTML has actions of the user interface that are not in the API. Almost
	// nothing belongs here, because scripts can do everything that a button does.
	onlyHTML map[string]string
	// onlyAPI has actions of the API that no button calls. "The <name> screen is
	// not built yet" is a reason.
	onlyAPI map[string]string
	// withoutApp has endpoints of the API that do not call app.
	withoutApp map[string]string
	// open has routes that answer everybody, without any check of access.
	open map[string]string
}

const simulated = "a person does this with a real drive, so it exists only with TAPESHELF_DEV=1"

const demoOnly = "it belongs to the demo of the component catalogue"

var accepted = exceptions{
	onlyHTML: map[string]string{
		"POST /dev/drive/drives":     simulated,
		"POST /dev/drive/tapes":      simulated,
		"POST /dev/drive/insert":     simulated,
		"POST /dev/drive/take-out":   simulated,
		"POST /dev/drive/fail-drive": simulated,
		"POST /dev/drive/fail-tape":  simulated,
		"POST /dev/drive/eject":      "the endpoint for every drive is POST /api/v1/drives/{id}/eject",
		"POST /dev/drive/test":       "the endpoint for every drive is POST /api/v1/drives/{id}/test",

		"POST /collections/{id}/items": "it changes nothing: the page Choose items sends what is ticked and gets its numbers, as from ?dry_run=true of the choice",

		"POST /collections/folders/chosen": "it changes nothing: the dialog that chooses folders sends what is ticked and gets the sum, and a GET has no room for many folders",

		"POST /tapes/{id}/give-up": "it is POST /api/v1/tapes/{id}/retire with discard, with the same rules: it answers the question of the page, so it always needs the version and the number",

		"POST /collections/{id}/snapshot/copy": "it is POST /api/v1/jobs with the kind snapshot_copy",

		"POST /dev/ui/{id}/{verb}": demoOnly,
		"DELETE /dev/ui/{id}":      demoOnly,
		"PUT /dev/ui/queue":        demoOnly,
	},
	// One group for each area, so that tasks for different screens do not meet.
	onlyAPI: map[string]string{
		"POST /api/v1/collections/{id}/folders": "the dialog adds one folder as it adds many, with POST /collections/{id}/folders/batch",

		"POST /api/v1/migration/plan": "it changes nothing, and the page Moving to new tapes shows its answer for the choices in its address",
		"POST /api/v1/labels/sheet":   "it changes nothing, and the page Print labels shows its answer for the choice in its address",
	},
	withoutApp: map[string]string{
		"GET /healthz":             "it says only that the server answers",
		"GET /api/v1/openapi.yaml": "the document is a part of the API itself",
		"GET /api/v1/events":       "each event loads its resource with a method of app",
	},
	open: map[string]string{
		"GET /healthz":                    "Docker asks without a token, and the answer says nothing about the installation",
		"GET /static/{version}/{path...}": "the page that refuses a request needs them, and they are the same in every installation",

		"GET /collections/{id}/summary/view/{key}/{path...}": "the browser sends no cookie from a frame in a sandbox; the key in the address is a secret that only the page Summary has",
	},
}

// walk is the method Walk of web.Mux and api.API.
type walk func(visit func(pattern string, scope access.Scope, handlers ...any))

// TestRoutes also looks at the pages that only demo mode has, because the application
// cannot do everything yet that they need. Their buttons must fit to the API before the
// page gets its real data.
func TestRoutes(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.DiscardHandler)
	real := web.Routes(log, nil, nil, &simulator.Simulator{})
	demo := web.DemoRoutes(log, web.Demo{App: fixture.Open(fixture.Everyday), Now: time.Now, Refusal: fixture.Refused()})
	for _, problem := range routeProblems(union(real.Walk, demo.Walk), api.New(log, nil, nil).Walk, accepted) {
		t.Error(problem)
	}
}

// TestOpenDuringTheSetup finds an entry that is left over in the list of what works before the
// setup has ended, or that has a typing error.
func TestOpenDuringTheSetup(t *testing.T) {
	t.Parallel()
	log, known := slog.New(slog.DiscardHandler), map[string]bool{}
	note := func(pattern string, _ access.Scope, _ ...any) {
		known[strings.Replace(pattern, " /api/v1/", " /", 1)] = true
	}
	web.Routes(log, nil, nil, &simulator.Simulator{}).Walk(note)
	web.DemoRoutes(log, web.Demo{App: fixture.Open(fixture.Everyday), Now: time.Now, Refusal: fixture.Refused(), Catalogue: true}).Walk(note)
	api.New(log, nil, nil).Walk(note)
	for _, pattern := range app.DuringSetup() {
		if !known[pattern] {
			t.Errorf("internal/app/setup_gate.go has %q, which is no route", pattern)
		}
	}
}

// union visits every pattern once.
func union(walks ...walk) walk {
	return func(visit func(pattern string, scope access.Scope, handlers ...any)) {
		seen := map[string]bool{}
		for _, w := range walks {
			w(func(pattern string, scope access.Scope, handlers ...any) {
				if !seen[pattern] {
					seen[pattern] = true
					visit(pattern, scope, handlers...)
				}
			})
		}
	}
}

// routeProblems checks that the user interface and the API do the same: every
// action of one is in the other, both call the same method of app, and both need
// the same scope. An action is a route with any method except GET.
func routeProblems(ui, api walk, except exceptions) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	needed := map[string]bool{} // the exceptions that are
	excuse := func(list map[string]string, pattern string) bool {
		needed[pattern] = true
		return list[pattern] != ""
	}

	checkScope := func(pattern string, scope access.Scope) {
		switch {
		case scope.Exists():
		case scope != access.None:
			report("%s has the scope %q, which does not exist, so it refuses everybody", pattern, scope)
		case !excuse(except.open, pattern):
			report("%s is open to everybody. Give it a scope", pattern)
		}
	}

	endpoints := map[string]string{} // what each one calls, by the pattern of its HTML twin
	scopes := map[string]access.Scope{}
	api(func(pattern string, scope access.Scope, handlers ...any) {
		checkScope(pattern, scope)
		endpoint := strings.Replace(pattern, " /api/v1/", " /", 1)
		endpoints[endpoint] = ""
		scopes[endpoint] = scope
		for i, handler := range handlers {
			calls, err := appCalls(handler)
			if err != nil {
				report("%s: %v", pattern, err)
			} else if len(calls) != 1 && !excuse(except.withoutApp, pattern) {
				report("%s calls the methods %q of app. A handler calls exactly one; everything else belongs into that method", pattern, calls)
			} else if i == 0 && len(calls) == 1 {
				endpoints[endpoint] = calls[0]
			}
		}
	})

	actions := map[string]bool{}
	ui(func(pattern string, scope access.Scope, handlers ...any) {
		checkScope(pattern, scope)
		method, path, hasMethod := strings.Cut(pattern, " ")
		if !hasMethod {
			report("%s has no method, so it would accept every one", pattern)
			return
		}
		if method == http.MethodGet {
			return
		}
		actions[pattern] = true
		inAPI, exists := endpoints[pattern]
		if len(handlers) == 0 { // announced with Mux.Later
			if exists {
				report("%s is announced with Later, but the API has it already. Register its handler with HandleFunc", pattern)
			}
			return
		}
		if !exists {
			if !excuse(except.onlyHTML, pattern) {
				report("%s is not in the API. Add %s /api/v1%s, or a reason to onlyHTML", pattern, method, path)
			}
			return
		}
		if scope != scopes[pattern] {
			report("%s needs the scope %q, but its twin in the API needs %q", pattern, scope, scopes[pattern])
		}
		calls, err := appCalls(handlers[0])
		if err != nil {
			report("%s: %v", pattern, err)
		} else if !slices.Equal(calls, []string{inAPI}) {
			report("%s calls the methods %q of app, but its twin in the API calls %q", pattern, calls, inAPI)
		}
	})
	api(func(pattern string, _ access.Scope, _ ...any) {
		method, path, _ := strings.Cut(pattern, " /api/v1/")
		if method != http.MethodGet && strings.Contains(pattern, "/api/v1/") && !actions[method+" /"+path] && !excuse(except.onlyAPI, pattern) {
			report("%s has no button: there is no route %s /%s. Add it to web, or a reason to onlyAPI", pattern, method, path)
		}
	})

	for _, list := range []map[string]string{except.onlyHTML, except.onlyAPI, except.withoutApp, except.open} {
		for pattern := range list {
			if !needed[pattern] {
				report("%s is not an exception any more. Remove it from the list", pattern)
			}
		}
	}
	return problems
}

// methodValue matches the name that the runtime gives to a method used as a
// function, such as ".../web/pages/jobs.(*Handler).Pause-fm".
var methodValue = regexp.MustCompile(`^(.+?)\.\(?\*?(\w+)\)?\.(\w+)-fm$`)

// appCalls returns the methods that a handler calls on its field app. It reads
// the source, so the calls must be in the handler itself.
func appCalls(handler any) ([]string, error) {
	name := runtime.FuncForPC(reflect.ValueOf(handler).Pointer()).Name()
	// Package paths have dots too, so look at the part after the last slash.
	slash := strings.LastIndex(name, "/") + 1
	m := methodValue.FindStringSubmatch(name[slash:])
	if m == nil {
		return nil, fmt.Errorf("the handler is %s, but it must be a method of a type, so that this test can read it", name)
	}
	dir := "."
	if path, inModule := strings.CutPrefix(name[:slash]+m[1], "github.com/tapeshelf-org/tapeshelf/"); inModule {
		dir = filepath.Join("../..", path)
	}
	body, err := methodBody(dir, m[2], m[3])
	if err != nil {
		return nil, err
	}
	var calls []string
	ast.Inspect(body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if method, ok := call.Fun.(*ast.SelectorExpr); ok {
				if field, ok := method.X.(*ast.SelectorExpr); ok && field.Sel.Name == "app" {
					calls = append(calls, method.Sel.Name)
				}
			}
		}
		return true
	})
	return calls, nil
}

func methodBody(dir, receiver, method string) (*ast.BlockStmt, error) {
	var body *ast.BlockStmt
	files, err := parsed(dir)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		for _, decl := range file.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok || f.Recv == nil || f.Name.Name != method {
				continue
			}
			of := f.Recv.List[0].Type
			if pointer, ok := of.(*ast.StarExpr); ok {
				of = pointer.X
			}
			if id, ok := of.(*ast.Ident); ok && id.Name == receiver {
				body = f.Body
			}
		}
	}
	if body == nil {
		return nil, fmt.Errorf("%s.%s is not in %s: %w", receiver, method, dir, fs.ErrNotExist)
	}
	return body, nil
}

// folders has the files of the packages that were parsed already, by the folder. Dozens of
// handlers are in one package.
var folders = struct {
	sync.Mutex
	files map[string][]*ast.File
}{files: map[string][]*ast.File{}}

func parsed(dir string) ([]*ast.File, error) {
	folders.Lock()
	defer folders.Unlock()
	if files, ok := folders.files[dir]; ok {
		return files, nil
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	folders.files[dir] = files
	return files, nil
}

// imaginary has handlers as a page or the API would have them.
type imaginary struct {
	app interface {
		PauseJob()
		ResumeJob()
	}
}

func (h *imaginary) pause(http.ResponseWriter, *http.Request) { h.app.PauseJob() }
func (h imaginary) pauseInAPI()                               { h.app.PauseJob() }
func (h *imaginary) resume()                                  { h.app.ResumeJob() }
func (h *imaginary) both()                                    { h.app.PauseJob(); h.app.ResumeJob() }
func (h *imaginary) nothing()                                 {}

type imaginaryRoute struct {
	pattern  string
	scope    access.Scope
	handlers []any
}

func walkOver(routes ...imaginaryRoute) walk {
	return func(visit func(string, access.Scope, ...any)) {
		for _, r := range routes {
			visit(r.pattern, r.scope, r.handlers...)
		}
	}
}

func TestDeliberateViolationsAreFound(t *testing.T) {
	h := &imaginary{}
	with := func(scope access.Scope, pattern string, handlers ...any) imaginaryRoute {
		return imaginaryRoute{pattern, scope, handlers}
	}
	on := func(pattern string, handlers ...any) imaginaryRoute { return with(access.Queue, pattern, handlers...) }
	const button, endpoint = "POST /jobs/{id}/pause", "POST /api/v1/jobs/{id}/pause"
	reason := func(pattern string) map[string]string { return map[string]string{pattern: "a reason"} }
	tests := []struct {
		name    string
		ui, api walk
		except  exceptions
		want    string
	}{
		{name: "twins", ui: walkOver(on(button, http.HandlerFunc(h.pause)), on("GET /jobs", h.nothing)),
			api: walkOver(on(endpoint, h.pauseInAPI), on("GET /api/v1/jobs", h.resume))},
		{name: "button that is not in the API", ui: walkOver(on(button, h.pause)), api: walkOver(),
			want: "Add POST /api/v1/jobs/{id}/pause"},
		{name: "the same with a reason", ui: walkOver(on(button, h.pause)), api: walkOver(),
			except: exceptions{onlyHTML: reason(button)}},
		{name: "another method in the API", ui: walkOver(on(button, h.pause)), api: walkOver(on("PUT /api/v1/jobs/{id}/pause", h.pauseInAPI)),
			want: "Add POST /api/v1/jobs/{id}/pause"},
		{name: "endpoint without a button", ui: walkOver(), api: walkOver(on(endpoint, h.pauseInAPI)),
			want: "there is no route " + button},
		{name: "the same with a reason", ui: walkOver(), api: walkOver(on(endpoint, h.pauseInAPI)),
			except: exceptions{onlyAPI: reason(endpoint)}},
		{name: "an empty reason", ui: walkOver(), api: walkOver(on(endpoint, h.pauseInAPI)),
			except: exceptions{onlyAPI: map[string]string{endpoint: ""}}, want: "there is no route " + button},
		{name: "a reason that is not needed", ui: walkOver(on(button, h.pause)), api: walkOver(on(endpoint, h.pauseInAPI)),
			except: exceptions{onlyAPI: reason(endpoint)}, want: "not an exception any more"},
		{name: "twins that do different things", ui: walkOver(on(button, h.resume)), api: walkOver(on(endpoint, h.pauseInAPI)),
			want: `its twin in the API calls "PauseJob"`},
		{name: "logic in the button", ui: walkOver(on(button, h.both)), api: walkOver(on(endpoint, h.pauseInAPI)),
			want: `["PauseJob" "ResumeJob"]`},
		{name: "logic in the endpoint", ui: walkOver(), api: walkOver(on("GET /api/v1/jobs", h.both)), want: "exactly one"},
		{name: "logic in the dry run", ui: walkOver(), api: walkOver(on("GET /api/v1/jobs", h.resume, h.nothing)), want: "exactly one"},
		{name: "endpoint without app", ui: walkOver(), api: walkOver(on("GET /healthz", h.nothing)), want: "exactly one"},
		{name: "the same with a reason", ui: walkOver(), api: walkOver(on("GET /healthz", h.nothing)),
			except: exceptions{withoutApp: reason("GET /healthz")}},
		{name: "button for every method", ui: walkOver(on("/jobs/{id}/pause", h.pause)), api: walkOver(), want: "no method"},
		{name: "button without a scope", ui: walkOver(with("", "GET /jobs", h.nothing)), api: walkOver(), want: "refuses everybody"},
		{name: "endpoint without a scope", ui: walkOver(), api: walkOver(with("", "GET /api/v1/jobs", h.resume)), want: "refuses everybody"},
		{name: "scope that does not exist", ui: walkOver(), api: walkOver(with("root", "GET /api/v1/jobs", h.resume)), want: "refuses everybody"},
		{name: "open page", ui: walkOver(with(access.None, "GET /jobs", h.nothing)), api: walkOver(), want: "open to everybody"},
		{name: "the same with a reason", ui: walkOver(with(access.None, "GET /jobs", h.nothing)), api: walkOver(),
			except: exceptions{open: reason("GET /jobs")}},
		{name: "twins with different scopes", ui: walkOver(with(access.Read, button, h.pause)), api: walkOver(on(endpoint, h.pauseInAPI)),
			want: `its twin in the API needs "queue"`},
		{name: "button for later", ui: walkOver(on(button)), api: walkOver()},
		{name: "button for later whose twin exists", ui: walkOver(on(button)), api: walkOver(on(endpoint, h.pauseInAPI)),
			want: "but the API has it already"},
		{name: "handler without a name", ui: walkOver(), api: walkOver(on("GET /api/v1/jobs", func() {})), want: "must be a method"},
	}
	for _, tt := range tests {
		problems := strings.Join(routeProblems(tt.ui, tt.api, tt.except), "\n")
		if tt.want == "" && problems != "" || !strings.Contains(problems, tt.want) {
			t.Errorf("%s: found %q, want %q", tt.name, problems, tt.want)
		}
	}
}

func TestHandler(t *testing.T) {
	h := newInstance(t).handler
	for _, tt := range []struct {
		path        string
		status      int
		contentType string
	}{
		{"/", 200, "text/html; charset=utf-8"},
		{"/no-such-page", 404, "text/html; charset=utf-8"},
		{"/healthz", 200, "application/json"},
		{"/api/v1/version", 200, "application/json"},
		{"/api/v1/openapi.yaml", 200, "application/yaml"},
		{"/api/v1/no-such-thing", 404, "application/json"},
		{"/api/v1", 404, "application/json"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://nas.lan:8420"+tt.path, nil))
		if got := rec.Header().Get("Content-Type"); rec.Code != tt.status || got != tt.contentType {
			t.Errorf("GET %s = %d %s, want %d %s", tt.path, rec.Code, got, tt.status, tt.contentType)
		}
		if rec.Header().Get(requestid.Header) == "" {
			t.Errorf("GET %s: the response has no request id", tt.path)
		}
	}
}
