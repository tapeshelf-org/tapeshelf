package render

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func TestErrorFragment(t *testing.T) {
	golden.Check(t, "error", errorFragment("jobs-running-card", `Tape "T004" isn't <blank>.`))
}

// answer returns the response of one call of a Renderer and what it logged.
func answer(call func(Renderer, http.ResponseWriter, *http.Request)) (*httptest.ResponseRecorder, string) {
	var log strings.Builder
	rec := httptest.NewRecorder()
	rd := New(slog.New(slog.NewTextHandler(&log, nil)))
	call(rd, rec, httptest.NewRequest(http.MethodPost, "/jobs/57/pause", nil))
	return rec, log.String()
}

func wantResponse(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d", rec.Code, status)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want HTML", got)
	}
	if got := rec.Body.String(); got != body {
		t.Errorf("body = %q, want %q", got, body)
	}
}

func TestOK(t *testing.T) {
	rec, log := answer(func(rd Renderer, w http.ResponseWriter, r *http.Request) {
		rd.OK(w, r, templ.Raw("<p>hello</p>"))
	})
	wantResponse(t, rec, http.StatusOK, "<p>hello</p>")
	if log != "" {
		t.Errorf("logged %q", log)
	}
}

func TestProblemTakesThePlaceOfTheFragment(t *testing.T) {
	rec, log := answer(func(rd Renderer, w http.ResponseWriter, r *http.Request) {
		rd.Problem(w, r, http.StatusConflict, "jobs-running-card", "The job is finished.")
	})
	wantResponse(t, rec, http.StatusConflict, `<div id="jobs-running-card" class="error" role="alert">The job is finished.</div>`)
	if log != "" {
		t.Errorf("logged %q", log)
	}
}

func TestFailLogsTheErrorAndHidesIt(t *testing.T) {
	rec, log := answer(func(rd Renderer, w http.ResponseWriter, r *http.Request) {
		rd.Fail(w, r, "jobs-running-card", errors.New("disk I/O error"))
	})
	wantResponse(t, rec, http.StatusInternalServerError,
		`<div id="jobs-running-card" class="error" role="alert">`+copy.UnexpectedError+`</div>`)
	for _, part := range []string{"level=ERROR", "disk I/O error", "path=/jobs/57/pause"} {
		if !strings.Contains(log, part) {
			t.Errorf("the log does not contain %q: %s", part, log)
		}
	}
}

func halfway(err error) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		io.WriteString(w, "<div>half")
		return err
	})
}

func TestComponentThatFailsHalfwaySendsNoHTML(t *testing.T) {
	rec, log := answer(func(rd Renderer, w http.ResponseWriter, r *http.Request) {
		rd.OK(w, r, halfway(errors.New("broken template")))
	})
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "half") {
		t.Errorf("got %d %q, want 500 without the HTML", rec.Code, rec.Body)
	}
	if !strings.Contains(log, "broken template") {
		t.Errorf("the log does not contain the error: %s", log)
	}
}

func TestNoErrorIsLoggedWhenTheBrowserIsGone(t *testing.T) {
	_, log := answer(func(rd Renderer, w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		rd.OK(w, r.WithContext(ctx), halfway(context.Canceled))
	})
	if log != "" {
		t.Errorf("logged %q", log)
	}
}
