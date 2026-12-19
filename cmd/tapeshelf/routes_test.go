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
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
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
}

const simulated = "a person does this with a real drive, so it exists only with TAPESHELF_DEV=1"

var accepted = exceptions{
	onlyHTML: map[string]string{
		"POST /dev/drive/tapes":      simulated,
		"POST /dev/drive/insert":     simulated,
		"POST /dev/drive/take-out":   simulated,
		"POST /dev/drive/fail-drive": simulated,
		"POST /dev/drive/fail-tape":  simulated,
		"POST /dev/drive/eject":      "the endpoint for every drive is POST /api/v1/drives/{id}/eject",
	},
	onlyAPI: map[string]string{},
	withoutApp: map[string]string{
		"GET /healthz":             "it says only that the server answers",
		"GET /api/v1/openapi.yaml": "the document is a part of the API itself",
	},
}

// walk is the method Walk of web.Mux and api.API.
type walk func(visit func(pattern string, handlers ...any))

func TestRoutes(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for _, problem := range routeProblems(web.Routes(log, nil, &simulator.Simulator{}).Walk, api.New(log, nil).Walk, accepted) {
		t.Error(problem)
	}
}

// routeProblems checks that the user interface and the API do the same: every
// action of one is in the other, and both call the same method of app. An action
// is a route with any method except GET.
func routeProblems(ui, api walk, except exceptions) []string {
	var problems []string
	report := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	needed := map[string]bool{} // the exceptions that are
	excuse := func(list map[string]string, pattern string) bool {
		needed[pattern] = true
		return list[pattern] != ""
	}

	endpoints := map[string]string{} // what each one calls, by the pattern of its HTML twin
	api(func(pattern string, handlers ...any) {
		endpoint := strings.Replace(pattern, " /api/v1/", " /", 1)
		endpoints[endpoint] = ""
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
	ui(func(pattern string, handlers ...any) {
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
		if !exists {
			if !excuse(except.onlyHTML, pattern) {
				report("%s is not in the API. Add %s /api/v1%s, or a reason to onlyHTML", pattern, method, path)
			}
			return
		}
		calls, err := appCalls(handlers[0])
		if err != nil {
			report("%s: %v", pattern, err)
		} else if !slices.Equal(calls, []string{inAPI}) {
			report("%s calls the methods %q of app, but its twin in the API calls %q", pattern, calls, inAPI)
		}
	})
	api(func(pattern string, _ ...any) {
		method, path, _ := strings.Cut(pattern, " /api/v1/")
		if method != http.MethodGet && strings.Contains(pattern, "/api/v1/") && !actions[method+" /"+path] && !excuse(except.onlyAPI, pattern) {
			report("%s has no button: there is no route %s /%s. Add it to web, or a reason to onlyAPI", pattern, method, path)
		}
	})

	for _, list := range []map[string]string{except.onlyHTML, except.onlyAPI, except.withoutApp} {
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
	if path, inModule := strings.CutPrefix(name[:slash]+m[1], "github.com/mikolajmikolajczyk/tapeshelf/"); inModule {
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
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	for _, path := range files {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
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
	handlers []any
}

func walkOver(routes ...imaginaryRoute) walk {
	return func(visit func(string, ...any)) {
		for _, r := range routes {
			visit(r.pattern, r.handlers...)
		}
	}
}

func TestDeliberateViolationsAreFound(t *testing.T) {
	h := &imaginary{}
	on := func(pattern string, handlers ...any) imaginaryRoute { return imaginaryRoute{pattern, handlers} }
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
	log := slog.New(slog.DiscardHandler)
	h := handler(web.Routes(log, nil, nil), api.New(log, app.New(log, storetest.New(t), nil, app.Versions{Tapeshelf: "1.2.3"})))
	for _, tt := range []struct {
		path        string
		status      int
		contentType string
	}{
		{"/", 200, "text/html; charset=utf-8"},
		{"/no-such-page", 404, "text/plain; charset=utf-8"},
		{"/healthz", 200, "application/json"},
		{"/api/v1/version", 200, "application/json"},
		{"/api/v1/openapi.yaml", 200, "application/yaml"},
		{"/api/v1/no-such-thing", 404, "application/json"},
		{"/api/v1", 404, "application/json"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
		if got := rec.Header().Get("Content-Type"); rec.Code != tt.status || got != tt.contentType {
			t.Errorf("GET %s = %d %s, want %d %s", tt.path, rec.Code, got, tt.status, tt.contentType)
		}
		if rec.Header().Get(requestid.Header) == "" {
			t.Errorf("GET %s: the response has no request id", tt.path)
		}
	}
}
