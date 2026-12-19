package web

import "net/http"

// Mux is an http.ServeMux that remembers its routes.
type Mux struct {
	*http.ServeMux
	patterns []string
	handlers []http.HandlerFunc
}

func newMux() *Mux { return &Mux{ServeMux: http.NewServeMux()} }

// HandleFunc registers a handler for a pattern, as in http.ServeMux.
func (m *Mux) HandleFunc(pattern string, handler http.HandlerFunc) {
	m.ServeMux.HandleFunc(pattern, handler)
	m.patterns = append(m.patterns, pattern)
	m.handlers = append(m.handlers, handler)
}

// Handle is HandleFunc for other handlers.
func (m *Mux) Handle(pattern string, handler http.Handler) {
	m.HandleFunc(pattern, handler.ServeHTTP)
}

// Walk calls visit for every route with its pattern and its handler. Tests use
// it to check rules for all routes.
func (m *Mux) Walk(visit func(pattern string, handlers ...any)) {
	for i, pattern := range m.patterns {
		visit(pattern, m.handlers[i])
	}
}
