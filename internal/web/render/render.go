// Package render writes templ components as HTTP responses. Every handler of a
// page, a fragment or an action answers through a Renderer.
package render

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/requestid"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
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

// The methods for errors. The status and the message are the same as in the API. An
// error that the user cannot act on gets a general message, because its text may
// contain internal details, and goes to the log.

// FailLoad answers with the error of loading the fragment id. The message takes the
// place of the fragment, and a later update can replace it again.
func (rd Renderer) FailLoad(w http.ResponseWriter, r *http.Request, id string, err error) {
	status, message := rd.explain(r, err)
	rd.write(w, r, status, errorFragment(id, message))
}

// LoadFailed returns what FailLoad answers with, for a fragment that is a part of
// something else.
func (rd Renderer) LoadFailed(r *http.Request, id string, err error) templ.Component {
	_, message := rd.explain(r, err)
	return errorFragment(id, message)
}

// FailAction answers with the error of an action that would have changed the
// fragment id. The message comes next to the fragment, into its ui.ActionError, where
// no update replaces it. The fragment itself stays as it is: the event stream keeps
// it current, and what the user has typed must not be lost.
func (rd Renderer) FailAction(w http.ResponseWriter, r *http.Request, id string, err error) {
	status, message := rd.explain(r, err)
	rd.write(w, r, status, Partial(ui.ErrorID(id), ui.ActionError(id, message)))
}

// keepTyped tells app.js that a form which is sent after each change keeps what was typed,
// although the server has refused it.
const keepTyped = "X-Tapeshelf-Typed"

// FailField answers with the error of one field in a form that is only a part of the
// fragment. message is the element with the id, next to the field. Nothing else on the page
// changes, and what the user has typed stays there to be corrected.
func (rd Renderer) FailField(w http.ResponseWriter, r *http.Request, id string, err error, message templ.Component) {
	status, _ := rd.explain(r, err)
	w.Header().Set(keepTyped, "keep")
	rd.write(w, r, status, Partial(id, message))
}

// FailPage answers a request for a whole page. page returns that page with the
// message on it.
func (rd Renderer) FailPage(w http.ResponseWriter, r *http.Request, err error, page func(message string) templ.Component) {
	status, message := rd.explain(r, err)
	rd.write(w, r, status, page(message))
}

// JSON answers a script of a page with a value, or with err in the form of the API.
func (rd Renderer) JSON(w http.ResponseWriter, r *http.Request, value any, err error) {
	status := http.StatusOK
	if err != nil {
		var message string
		status, message = rd.explain(r, err)
		value = map[string]any{"error": map[string]any{"code": app.Explain(err).Code, "message": message}}
	}
	body, err := json.Marshal(value)
	if err != nil {
		panic(err) // the values are our own structs
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(body) // fails only when the browser is gone
}

// Picture answers with a picture. A browser keeps it for ever if the address has its tag as v.
func (rd Renderer) Picture(w http.ResponseWriter, r *http.Request, picture app.PreviewImage) {
	header := w.Header()
	header.Set("ETag", picture.ETag())
	header.Set("Cache-Control", picture.CacheControl(r.URL.Query().Get("v")))
	if picture.Unchanged(r.Header.Values("If-None-Match")) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	header.Set("Content-Type", "image/jpeg")
	header.Set("X-Content-Type-Options", "nosniff")
	w.Write(picture.Content) // fails only when the browser is gone
}

// FailFile answers for a file that a page loads by itself, with a text that only somebody with
// the tools of a browser sees. begun says that a part of the file was sent. Then the
// connection breaks off, because half a file must not look like a whole one.
func (rd Renderer) FailFile(w http.ResponseWriter, r *http.Request, err error, begun bool) {
	status, message := rd.explain(r, err)
	if begun {
		panic(http.ErrAbortHandler)
	}
	http.Error(w, message, status)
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
