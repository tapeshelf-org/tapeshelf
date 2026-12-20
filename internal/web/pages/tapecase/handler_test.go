package tapecase

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// recorder is the sample data with an action that is written down.
type recorder struct {
	*fixture.App
	did    []string
	err    error // what the action returns
	broken error // what loading returns
}

func (a *recorder) TapeCase(ctx context.Context, number string) (library.Case, error) {
	if a.broken != nil {
		return library.Case{}, a.broken
	}
	return a.App.TapeCase(ctx, number)
}

func (a *recorder) ArriveTape(_ context.Context, tape, place string) (library.Tape, error) {
	a.did = append(a.did, tape+" at "+place)
	return library.Tape{}, a.err
}

func server(a App) http.Handler {
	h := New(render.New(slog.New(slog.DiscardHandler)), a, func() time.Time { return fixture.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tapes/{id}", h.Page)
	mux.HandleFunc("POST /tapes/{id}/arrive", h.Arrive)
	return accesstest.As(accesstest.Owner, mux)
}

func ask(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestPageChangesNothing(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday)}
	h := server(a)
	rec := ask(h, "GET", "/tapes/T101", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	golden.Check(t, "page", templ.Raw(rec.Body.String()))
	// There must be no script that a bad connection could keep away.
	if strings.Contains(rec.Body.String(), "<script") {
		t.Error("the page has a script")
	}
	for target, status := range map[string]int{"/tapes/T001?place=home": 200, "/tapes/T106": 200, "/tapes/T999": 404, "/tapes/a%20b%2F": 404} {
		if rec := ask(h, "GET", target, ""); rec.Code != status {
			t.Errorf("%s: status %d, want %d", target, rec.Code, status)
		}
	}
	if len(a.did) != 0 {
		t.Errorf("a GET did %q", a.did)
	}
}

// Whoever has the case in hand can see what is on the tape, if an exporter knows something.
func TestLinkToTheSummary(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday)}
	for tape, want := range map[string]bool{"T007": true, "T001": false, "T009": false, "T106": false} {
		body := ask(server(a), "GET", "/tapes/"+tape, "").Body.String()
		if strings.Contains(body, `href="/collections/retro-games/summary?tape=`+tape+`"`) != want || strings.Contains(body, "Summary") != want {
			t.Errorf("%s: %s", tape, body)
		}
	}
}

func TestArrive(t *testing.T) {
	a := &recorder{App: fixture.Open(fixture.Everyday)}
	h := server(a)
	form := url.Values{"place": {"family-house"}}.Encode()
	rec := ask(h, "POST", "/tapes/T101/arrive", form)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/tapes/T101" || strings.Join(a.did, ",") != "T101 at family-house" {
		t.Errorf("status %d to %q, did %q", rec.Code, rec.Header().Get("Location"), a.did)
	}

	a.err = fault.New(fault.Conflict, "T101 is in the drive. Eject it first.")
	rec = ask(h, "POST", "/tapes/T101/arrive", form)
	if body := rec.Body.String(); rec.Code != http.StatusConflict || !strings.Contains(body, `role="alert">T101 is in the drive`) || !strings.Contains(body, "It is here now") {
		t.Errorf("a refusal answers %d %s", rec.Code, rec.Body)
	}
	a.err, a.broken = fault.New(fault.Conflict, "No."), errors.New("secret")
	if rec = ask(h, "POST", "/tapes/T101/arrive", form); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "No.") {
		t.Errorf("without the page, a refusal answers %d %s", rec.Code, rec.Body)
	}
	if rec = ask(h, "GET", "/tapes/T101", ""); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("a broken catalog answers %d %s", rec.Code, rec.Body)
	}
}
