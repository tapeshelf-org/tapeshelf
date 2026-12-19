package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// A button is on the page only for somebody who may use its route.
func TestMayFollowsTheScopeOfTheRoute(t *testing.T) {
	mux := newMux(render.New(slog.New(slog.DiscardHandler)))
	var got []bool
	mux.HandleFunc("GET /page", access.Read, func(_ http.ResponseWriter, r *http.Request) {
		ctx := access.WithoutCaller(r.Context()) // as for a fragment
		got = []bool{ui.May(ctx, "POST", "/jobs/57/pause"), ui.May(ctx, "DELETE", "/settings"), ui.May(ctx, "POST", "/nowhere")}
	})
	mux.HandleFunc("POST /jobs/{id}/pause", access.Queue, nil)
	mux.HandleFunc("DELETE /settings", access.Admin, nil)
	for scope, want := range map[access.Scope][]bool{
		access.Read:  {false, false, true},
		access.Queue: {true, false, true},
		access.Admin: {true, true, true},
	} {
		accesstest.As(access.Caller{Scope: scope}, mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/page", nil))
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", scope, got, want)
		}
	}
}

func TestScopesOfRoutes(t *testing.T) {
	var ran []string
	mux := newMux(render.New(slog.New(slog.DiscardHandler)))
	mux.failPage = func(w http.ResponseWriter, _ *http.Request, err error) {
		w.WriteHeader(app.Explain(err).Code.Status())
	}
	for pattern, scope := range map[string]access.Scope{
		"GET /page": access.Read, "POST /action": access.Queue, "GET /open": access.None, "POST /undeclared": "",
	} {
		mux.HandleFunc(pattern, scope, func(w http.ResponseWriter, _ *http.Request) { ran = append(ran, pattern) })
	}
	nobody := http.Handler(mux)
	as := func(scope access.Scope) http.Handler { return accesstest.As(access.Caller{Scope: scope}, mux) }
	for _, tt := range []struct {
		name         string
		h            http.Handler
		method, path string
		status       int
	}{
		{"page", as(access.Read), "GET", "/page", 200},
		{"action", as(access.Queue), "POST", "/action", 200},
		{"scope too small", as(access.Read), "POST", "/action", 403},
		{"route without a scope", as(access.Admin), "POST", "/undeclared", 500},
		{"unknown page", as(access.Read), "GET", "/no-such-page", 404},
		{"open route", nobody, "GET", "/open", 200},
		{"page for nobody", nobody, "GET", "/page", 401},
		{"action for nobody", nobody, "POST", "/action", 401},
		{"unknown page for nobody", nobody, "GET", "/no-such-page", 401},
		{"wrong method for nobody", nobody, "DELETE", "/page", 401},
	} {
		ran = nil
		for _, htmx := range []bool{false, true} {
			r := httptest.NewRequest(tt.method, tt.path, nil)
			if htmx {
				r.Header.Set("HX-Request", "true")
				r.Header.Set("HX-Target", `div#jobs-card`)
			}
			rec := httptest.NewRecorder()
			tt.h.ServeHTTP(rec, r)
			if rec.Code != tt.status {
				t.Errorf("%s: status = %d, want %d", tt.name, rec.Code, tt.status)
			}
			if challenge := rec.Header().Get("WWW-Authenticate") == "Bearer"; challenge != (rec.Code == 401) {
				t.Errorf("%s: the header WWW-Authenticate is %q with the status %d", tt.name, rec.Header().Get("WWW-Authenticate"), rec.Code)
			}
			if rec.Code < 400 || rec.Code == 404 {
				continue
			}
			body := rec.Body.String()
			want := `<div id="jobs-card" class="error" role="alert">`
			if tt.method != "GET" {
				want = `<hx-partial hx-target="#jobs-card-error" `
			}
			if htmx && !strings.HasPrefix(body, want) {
				t.Errorf("%s: htmx gets %s, want it to begin with %s", tt.name, body, want)
			}
			if !htmx && (!strings.HasPrefix(body, "<!doctype html>") || !strings.Contains(body, "<h1>No access</h1>") || strings.Contains(body, "sidebar")) {
				t.Errorf("%s: the browser gets %s, want a page without the menu", tt.name, body)
			}
		}
		if want := tt.status == 200; slices.Contains(ran, tt.method+" "+tt.path) != want {
			t.Errorf("%s: the handlers of %v ran", tt.name, ran)
		}
	}
}
