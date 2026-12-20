package web

import (
	"cmp"
	"context"
	"net/http"
	"reflect"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/refused"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// Mux is an http.ServeMux that checks the scope of every route and remembers its
// routes.
type Mux struct {
	mux    *http.ServeMux
	render render.Renderer
	routes []route
	scopes map[string]access.Scope // by pattern
	// ready returns a fault.SetupIncomplete for the pattern of a route that has to wait until the
	// setup has ended.
	ready func(ctx context.Context, pattern string) error
	// failPage answers a request for a page that does not exist.
	failPage func(w http.ResponseWriter, r *http.Request, err error)
	// later has the actions of Later, in an http.ServeMux only to match them.
	later *http.ServeMux
	// refusal answers the actions of Later. Only demo mode has one.
	refusal error
	// waiting are the interfaces of pages that the application does not satisfy yet.
	waiting []reflect.Type
}

type route struct {
	pattern string
	scope   access.Scope
	handler http.HandlerFunc
}

func newMux(rd render.Renderer) *Mux {
	return &Mux{mux: http.NewServeMux(), later: http.NewServeMux(), render: rd, scopes: map[string]access.Scope{},
		ready: func(context.Context, string) error { return nil }}
}

// HandleFunc registers a handler for a pattern, as in http.ServeMux. scope is what
// the caller needs: access.Read for a page, and for an action the scope of its
// twin in the API.
func (m *Mux) HandleFunc(pattern string, scope access.Scope, handler http.HandlerFunc) {
	m.routes = append(m.routes, route{pattern: pattern, scope: scope, handler: handler})
	m.handle(pattern, scope, handler)
}

func (m *Mux) handle(pattern string, scope access.Scope, handler http.HandlerFunc) {
	m.scopes[pattern] = scope
	m.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := access.Check(r.Context(), scope); err != nil {
			m.refuse(w, r, err)
			return
		}
		if err := m.ready(r.Context(), pattern); err != nil {
			m.toSetup(w, r, err)
			return
		}
		handler(w, r.WithContext(ui.WithMay(r.Context(), m.mayOf(r.Context()))))
	})
}

// Later announces an action that the application cannot do yet. Its button is not on
// the page, except in demo mode, where it says that nothing happens. An action whose
// endpoint exists in the API needs HandleFunc instead, which TestRoutes checks.
func (m *Mux) Later(pattern string, scope access.Scope) {
	m.routes = append(m.routes, route{pattern: pattern, scope: scope})
	if m.refusal == nil {
		m.later.HandleFunc(pattern, http.NotFound)
		return
	}
	m.handle(pattern, scope, func(w http.ResponseWriter, r *http.Request) { m.refuse(w, r, m.refusal) })
}

// mayOf returns what ui.May answers for the caller of ctx: a button is on the page only
// if the scope of its own route allows it.
func (m *Mux) mayOf(ctx context.Context) func(method, url string) bool {
	return func(method, url string) bool {
		r, err := http.NewRequest(method, url, nil)
		if err != nil {
			return false
		}
		_, pattern := m.mux.Handler(r)
		if pattern == "" {
			// A button that leads nowhere is a defect, which nobody would see without it.
			_, announced := m.later.Handler(r)
			return announced == ""
		}
		return access.Check(ctx, m.scopes[pattern]) == nil
	}
}

// Handle is HandleFunc for other handlers.
func (m *Mux) Handle(pattern string, scope access.Scope, handler http.Handler) {
	m.HandleFunc(pattern, scope, handler.ServeHTTP)
}

// Handler returns the handler for a request and its pattern, as in http.ServeMux.
func (m *Mux) Handler(r *http.Request) (http.Handler, string) { return m.mux.Handler(r) }

// fromTapeshelf is in every answer of the user interface. app.js believes nothing
// without it, because a proxy can answer too, with its login page or an error.
const fromTapeshelf = "X-Tapeshelf"

func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(fromTapeshelf, "1")
	if _, pattern := m.mux.Handler(r); pattern == "" {
		// Only somebody who has signed in may know that there is no such page.
		if err := access.Check(r.Context(), access.Read); err != nil {
			m.refuse(w, r, err)
			return
		}
		m.unmatched(w, r)
		return
	}
	m.mux.ServeHTTP(w, r)
}

// unmatched says that there is no route for the request. http.ServeMux knows whether
// the method is wrong and which ones are right, but says it without our page.
func (m *Mux) unmatched(w http.ResponseWriter, r *http.Request) {
	answer := headOnly{header: http.Header{}}
	m.mux.ServeHTTP(&answer, r)
	err := fault.New(fault.NotFound, "%s", copy.NoPage(r.URL.Path))
	if answer.status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", answer.header.Get("Allow"))
		err = fault.New(fault.MethodNotAllowed, "%s", copy.NoMethod(r.Method, r.URL.Path))
	}
	if forFragment(r) {
		m.refuse(w, r, err)
		return
	}
	m.failPage(w, r, err)
}

// headOnly keeps the status and the headers of an answer.
type headOnly struct {
	header http.Header
	status int
}

func (h *headOnly) Header() http.Header         { return h.header }
func (h *headOnly) WriteHeader(status int)      { h.status = status }
func (h *headOnly) Write(p []byte) (int, error) { return len(p), nil }

// refuse answers a request of htmx with a message for the fragment that it wants to
// change, and every other one with a page.
func (m *Mux) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if app.Explain(err).Code.Status() == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if forFragment(r) {
		// Such as "div#jobs-running-card".
		_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
		if r.Method == http.MethodGet {
			m.render.FailLoad(w, r, target, err)
		} else {
			m.render.FailAction(w, r, target, err)
		}
		return
	}
	m.render.FailPage(w, r, err, refused.Page)
}

// setupPages has the page of each step.
var setupPages = map[setup.Step]string{
	setup.StepDrive: routes.Setup(), setup.StepStorage: routes.SetupStorage(), setup.StepData: routes.SetupData(),
	setup.StepPlan: routes.SetupPlan(), setup.StepFirstTape: routes.SetupFirstTape(), setup.StepRecovery: routes.Recovery(),
}

// toSetup leads to the step with which the setup goes on, in place of a page or an action that
// needs a finished setup. A page that htmx loads, or a button of a page that somebody has left
// open, needs a header for that: the browser would follow a redirect without telling htmx, and
// the wizard would appear inside the other page.
func (m *Mux) toSetup(w http.ResponseWriter, r *http.Request, err error) {
	f := app.Explain(err)
	if f.Code != fault.SetupIncomplete {
		m.refuse(w, r, err)
		return
	}
	page := cmp.Or(setupPages[app.StepOf(f)], routes.Setup())
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", page)
		return
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}

// forFragment reports whether htmx wants a fragment. It also loads whole pages, when
// the event stream says that a page is stale.
func forFragment(r *http.Request) bool {
	return r.Header.Get("HX-Request") != "" && r.Header.Get("HX-Request-Type") != "full"
}

// Walk calls visit for every route with its pattern, its scope and its handler. An
// action of Later has no handler. Tests use it to check rules for all routes.
func (m *Mux) Walk(visit func(pattern string, scope access.Scope, handlers ...any)) {
	for _, rt := range m.routes {
		if rt.handler == nil {
			visit(rt.pattern, rt.scope)
			continue
		}
		visit(rt.pattern, rt.scope, rt.handler)
	}
}
