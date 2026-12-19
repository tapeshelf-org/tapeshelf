package web

import (
	"net/http"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/refused"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
)

// Mux is an http.ServeMux that checks the scope of every route and remembers its
// routes.
type Mux struct {
	mux    *http.ServeMux
	render render.Renderer
	routes []route
}

type route struct {
	pattern string
	scope   access.Scope
	handler http.HandlerFunc
}

func newMux(rd render.Renderer) *Mux { return &Mux{mux: http.NewServeMux(), render: rd} }

// HandleFunc registers a handler for a pattern, as in http.ServeMux. scope is what
// the caller needs: access.Read for a page, and for an action the scope of its
// twin in the API.
func (m *Mux) HandleFunc(pattern string, scope access.Scope, handler http.HandlerFunc) {
	m.routes = append(m.routes, route{pattern, scope, handler})
	m.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := access.Check(r.Context(), scope); err != nil {
			m.refuse(w, r, err)
			return
		}
		handler(w, r)
	})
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
	}
	m.mux.ServeHTTP(w, r)
}

// refuse answers a request of htmx with a fragment in the place that it wants to
// change, and every other one with a page.
func (m *Mux) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if app.Explain(err).Code.Status() == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if r.Header.Get("HX-Request") != "" {
		// Such as "div#jobs-running-card".
		_, target, _ := strings.Cut(r.Header.Get("HX-Target"), "#")
		m.render.Fail(w, r, target, err)
		return
	}
	m.render.FailPage(w, r, err, refused.Page)
}

// Walk calls visit for every route with its pattern, its scope and its handler.
// Tests use it to check rules for all routes.
func (m *Mux) Walk(visit func(pattern string, scope access.Scope, handlers ...any)) {
	for _, rt := range m.routes {
		visit(rt.pattern, rt.scope, rt.handler)
	}
}
