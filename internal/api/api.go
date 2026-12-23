// Package api serves /api/v1 for scripts. docs/api.md describes it, openapi.yaml
// is the contract, and "Add an endpoint" in AGENTS.md is the recipe.
//
// A handler reads the request, calls one method of app and converts the result.
// Everything that all endpoints have in common happens in this file: scopes,
// errors, request ids, Idempotency-Key and ?dry_run=true.
package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/idempotency"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
)

// maxBody is the size of the largest request. Files never go through the API.
const maxBody = 1 << 20

// API answers the requests of its routes, and all others with an error in JSON.
type API struct {
	log     *slog.Logger
	app     *app.App
	streams *eventstream.Streams
	routes  []route
	mux     *http.ServeMux
}

// A handler answers one request. The answer comes from a function in response.go,
// such as ok. Any error becomes the right error response, so return it as it is.
type handler func(*http.Request) (*response, error)

// route is an endpoint. Its entry in openapi.yaml has the same method and path.
type route struct {
	on string // the pattern for http.ServeMux
	// scope is what the caller needs. A route without one refuses every request.
	scope access.Scope
	do    handler
	// dryRun answers instead of do when the request has ?dry_run=true. It changes
	// nothing. Without it, such a request is refused.
	dryRun handler
	// stream answers instead of do when the answer stays open. The route is a GET.
	// Only the scope is checked before.
	stream http.HandlerFunc
	// refused is told when a stream is refused because of the caller, and returns what to answer. It may
	// be nil.
	refused func(*http.Request, error) error
}

// New returns the API of app. bus is the one on which everything publishes its
// changes.
func New(log *slog.Logger, app *app.App, bus *events.Bus) *API {
	a := &API{log: log, app: app, streams: eventstream.New(bus, app.StillAllowed)}
	a.register(a.table())
	return a
}

func (a *API) register(routes []route) {
	a.routes = routes
	a.mux = http.NewServeMux()
	for _, rt := range routes {
		a.mux.HandleFunc(rt.on, func(w http.ResponseWriter, r *http.Request) {
			if rt.stream == nil {
				write(w, a.answer(w, r, rt))
			} else if err := access.Check(r.Context(), rt.scope); err != nil {
				if rt.refused != nil {
					err = rt.refused(r, err)
				}
				write(w, a.fail(r, err))
			} else {
				rt.stream(w, r)
			}
		})
	}
}

// Walk calls visit for every route with its pattern, its scope and its handlers.
// The first one is for the request itself. Tests use it to check rules for all
// routes.
func (a *API) Walk(visit func(pattern string, scope access.Scope, handlers ...any)) {
	for _, rt := range a.routes {
		switch {
		case rt.stream != nil && rt.refused != nil:
			visit(rt.on, rt.scope, rt.stream, rt.refused)
		case rt.stream != nil:
			visit(rt.on, rt.scope, rt.stream)
		case rt.dryRun != nil:
			visit(rt.on, rt.scope, rt.do, rt.dryRun)
		default:
			visit(rt.on, rt.scope, rt.do)
		}
	}
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, pattern := a.mux.Handler(r)
	if pattern != "" {
		a.mux.ServeHTTP(w, r)
		return
	}
	// No route matches. Only somebody who has signed in may know that.
	if err := access.Check(r.Context(), access.Read); err != nil {
		write(w, a.fail(r, err))
		return
	}
	// net/http knows whether another method would, and would
	// answer in plain text.
	plain := discard{header: http.Header{}}
	h.ServeHTTP(&plain, r)
	err := fault.New(fault.NotFound, "There is no %s.", r.URL.Path)
	if plain.status == http.StatusMethodNotAllowed {
		allowed := plain.header.Get("Allow")
		w.Header().Set("Allow", allowed)
		err = fault.New(fault.MethodNotAllowed, "%s does not accept %s, only %s.", r.URL.Path, r.Method, allowed)
	}
	write(w, a.fail(r, err))
}

// discard is a response that nobody gets.
type discard struct {
	header http.Header
	status int
}

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) WriteHeader(status int)      { d.status = status }
func (d *discard) Write(p []byte) (int, error) { return len(p), nil }

func (a *API) answer(w http.ResponseWriter, r *http.Request, rt route) *response {
	// Before anything that could say whether the resource exists.
	if err := access.Check(r.Context(), rt.scope); err != nil {
		return a.fail(r, err)
	}
	if err := a.ready(r, rt.on); err != nil {
		return a.fail(r, err)
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return a.fail(r, fault.New(fault.BadRequest, "The body of the request is larger than %d bytes.", maxBody))
	} else if err != nil {
		return a.fail(r, fault.New(fault.BadRequest, "The body of the request did not arrive completely."))
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	if err := checkQuery(r); err != nil {
		return a.fail(r, err)
	}
	dry, err := readBool(r, "dry_run")
	switch {
	case err != nil:
		return a.fail(r, err)
	case dry && rt.dryRun == nil:
		// Ignoring it would carry out what the caller only wanted to see.
		return a.fail(r, fault.Invalid("dry_run", "is not available for this request."))
	case dry:
		return a.run(r, rt.dryRun)
	}
	if keys := r.Header.Values("Idempotency-Key"); r.Method == http.MethodPost && len(keys) > 0 {
		return a.once(r, rt.do, keys, body)
	}
	return a.run(r, rt.do)
}

// ready refuses an action that has to wait for the end of the setup. Reading changes nothing, so
// it is possible at any time.
func (a *API) ready(r *http.Request, pattern string) error {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	return a.app.Ready(r.Context(), strings.Replace(pattern, " /api/v1/", " /", 1))
}

// run calls a handler and turns an error or a panic into a response.
func (a *API) run(r *http.Request, do handler) (res *response) {
	defer func() {
		if p := recover(); p != nil {
			res = a.fail(r, fmt.Errorf("panic: %v\n%s", p, debug.Stack()))
		}
	}()
	res, err := do(r)
	if err == nil && res == nil {
		err = errors.New("the handler returned neither an answer nor an error")
	}
	if err != nil {
		return a.fail(r, err)
	}
	return res
}

// once is run for a request with an Idempotency-Key header.
func (a *API) once(r *http.Request, do handler, keys []string, body []byte) *response {
	key := keys[0]
	if len(keys) > 1 || key == "" || len(key) > 255 {
		return a.fail(r, fault.Invalid("Idempotency-Key", "must be one value with 1 to 255 characters."))
	}
	caller, err := access.From(r.Context())
	if err != nil {
		return a.fail(r, err)
	}
	request := fmt.Appendf(nil, "%s %s\n%s", r.Method, r.URL.RequestURI(), body)
	fingerprint := sha256.Sum256(request)
	req := idempotency.Request{
		Caller:      caller.Key(),
		Key:         key,
		Fingerprint: fingerprint[:],
	}
	res, err := a.app.Once(r.Context(), req, func(ctx context.Context) *response {
		return a.run(r.WithContext(ctx), do)
	})
	if err != nil {
		return a.fail(r, err)
	}
	return res
}

// fail is the only place that makes an error response.
func (a *API) fail(r *http.Request, err error) *response {
	ctx := r.Context()
	id := requestid.From(ctx)
	f := app.Explain(err)
	clientLeft := ctx.Err() != nil && errors.Is(err, ctx.Err())
	if f.Cause != nil && !clientLeft {
		level := slog.LevelWarn
		if f.Code == fault.Internal {
			level = slog.LevelError
		}
		a.log.Log(ctx, level, "request failed", "request_id", id, "method", r.Method, "path", r.URL.Path, "code", f.Code, "err", f.Cause)
	}

	var body errorBody
	body.Error.Code = f.Code
	body.Error.Message = f.Message
	body.Error.Details = f.Details
	if f.Details == nil {
		body.Error.Details = map[string]any{}
	}
	body.Error.RequestID = id
	res, err := asJSON(f.Code.Status(), body)
	if err != nil {
		a.log.ErrorContext(ctx, "the details of an error are not valid JSON", "request_id", id, "err", err)
		body.Error.Details = map[string]any{}
		res, _ = asJSON(f.Code.Status(), body)
	}
	// An error that is a fault has changed nothing. After any other error nobody
	// knows.
	res.Refused = f.Code != fault.Internal
	return res
}

type errorBody struct {
	Error struct {
		Code      fault.Code     `json:"code"`
		Message   string         `json:"message"`
		Details   map[string]any `json:"details"`
		RequestID string         `json:"request_id"`
	} `json:"error"`
}
