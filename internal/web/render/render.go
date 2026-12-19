// Package render writes templ components as HTTP responses. Every handler of a
// page, a fragment or an action answers through a Renderer.
package render

import (
	"bytes"
	"log/slog"
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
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

// Fail answers with an error of app instead of a fragment. id is the element id of
// that fragment: the message takes its place on the page, and a later update can
// replace it again.
//
// The status and the message are the same as in the API. An error that the user
// cannot act on gets a general message, because its text may contain internal
// details, and goes to the log.
func (rd Renderer) Fail(w http.ResponseWriter, r *http.Request, id string, err error) {
	status, message := rd.explain(r, err)
	rd.Problem(w, r, status, id, message)
}

// Failed returns what Fail answers with, for a fragment that is a part of something
// else.
func (rd Renderer) Failed(r *http.Request, id string, err error) templ.Component {
	_, message := rd.explain(r, err)
	return errorFragment(id, message)
}

// FailPage is Fail for a form that loads a whole page. page returns that page with
// the message on it.
func (rd Renderer) FailPage(w http.ResponseWriter, r *http.Request, err error, page func(message string) templ.Component) {
	status, message := rd.explain(r, err)
	rd.write(w, r, status, page(message))
}

// explain returns what the user may know about an error, and logs the rest.
func (rd Renderer) explain(r *http.Request, err error) (status int, message string) {
	f := app.Explain(err)
	message = f.Message
	requestID := requestid.From(r.Context())
	level := slog.LevelWarn
	if f.Code == fault.Internal {
		level = slog.LevelError
		message = copy.UnexpectedError(requestID)
	}
	if f.Cause != nil && r.Context().Err() == nil {
		rd.log.Log(r.Context(), level, "request failed", "request_id", requestID, "method", r.Method, "path", r.URL.Path, "code", f.Code, "err", f.Cause)
	}
	return f.Code.Status(), message
}

// Problem is Fail for a message that only the user interface has.
func (rd Renderer) Problem(w http.ResponseWriter, r *http.Request, status int, id, message string) {
	rd.write(w, r, status, errorFragment(id, message))
}

func (rd Renderer) write(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	// The status is sent before the body, so a component that fails halfway must
	// not have written anything yet.
	var body bytes.Buffer
	if err := c.Render(r.Context(), &body); err != nil {
		if r.Context().Err() != nil {
			return // the browser is gone
		}
		requestID := requestid.From(r.Context())
		rd.log.ErrorContext(r.Context(), "render failed", "request_id", requestID, "method", r.Method, "path", r.URL.Path, "err", err)
		http.Error(w, copy.UnexpectedError(requestID), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(body.Bytes()) // fails only when the browser is gone
}
