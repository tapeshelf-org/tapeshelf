// Package render writes templ components as HTTP responses. Every handler of a
// page, a fragment or an action answers through a Renderer.
package render

import (
	"bytes"
	"log/slog"
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
)

// Renderer writes responses. Handlers get theirs from web.Routes.
type Renderer struct {
	log *slog.Logger
}

func New(log *slog.Logger) Renderer { return Renderer{log: log} }

// OK answers with a page or a fragment.
func (rd Renderer) OK(w http.ResponseWriter, r *http.Request, c templ.Component) {
	rd.write(w, r, http.StatusOK, c)
}

// Problem answers with a message for the user instead of a fragment, for example
// when an action is not possible. id is the element id of that fragment: the
// message takes its place on the page, and a later update can replace it again.
func (rd Renderer) Problem(w http.ResponseWriter, r *http.Request, status int, id, message string) {
	rd.write(w, r, status, errorFragment(id, message))
}

// Fail is Problem for an error that the user cannot act on. It logs the error
// and shows a general message, because err may contain internal details.
func (rd Renderer) Fail(w http.ResponseWriter, r *http.Request, id string, err error) {
	rd.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	rd.Problem(w, r, http.StatusInternalServerError, id, copy.UnexpectedError)
}

func (rd Renderer) write(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	// The status is sent before the body, so a component that fails halfway must
	// not have written anything yet.
	var body bytes.Buffer
	if err := c.Render(r.Context(), &body); err != nil {
		if r.Context().Err() != nil {
			return // the browser is gone
		}
		rd.log.ErrorContext(r.Context(), "render failed", "method", r.Method, "path", r.URL.Path, "err", err)
		http.Error(w, copy.UnexpectedError, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body.Bytes()) // fails only when the browser is gone
}
