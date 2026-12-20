package summaries

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// changed is the sample data after a change.
type changed struct {
	*fixture.App
	summary func(*describing.Summary)
	file    func(key, name string) (*app.SummaryFile, error)
	broken  bool
	asked   []string // the paths of entries
}

func (a *changed) Summary(ctx context.Context, id string) (*describing.Summary, error) {
	s, err := a.App.Summary(ctx, id)
	if err == nil && a.summary != nil {
		a.summary(s)
	}
	return s, err
}

func (a *changed) SummaryFile(ctx context.Context, id, key, name string) (*app.SummaryFile, error) {
	if a.file != nil {
		return a.file(key, name)
	}
	return a.App.SummaryFile(ctx, id, key, name)
}

func (a *changed) SummaryEntry(ctx context.Context, id, path string) (*catalog.SummaryEntry, error) {
	if a.broken {
		return nil, errors.New("disk I/O error")
	}
	a.asked = append(a.asked, path)
	return a.App.SummaryEntry(ctx, id, path)
}

func everyday() *changed { return &changed{App: fixture.Open(fixture.Everyday)} }

func site(a *changed) http.Handler {
	rd := render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a, func() time.Time { return golden.Now })
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/summary", h.Page)
	mux.HandleFunc("GET /collections/{id}/summary/entry", h.Entry)
	mux.HandleFunc("GET /collections/{id}/summary/view/{key}/{path...}", h.File)
	return accesstest.As(accesstest.Owner, mux)
}

func get(a *changed, address string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	site(a).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, address, nil))
	return rec
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

func TestPage(t *testing.T) {
	failure := &catalog.SummaryFailure{At: golden.Now, Reason: summary.ForWrite, Took: time.Minute, Message: "No summary from the exporter romm: the exporter answered 500 <b>Error</b>."}
	for name, c := range map[string]struct {
		scenario   fixture.Scenario
		collection string
		change     func(*describing.Summary)
	}{
		"grid":     {fixture.Everyday, "retro-games", nil},
		"list":     {fixture.Everyday, "family-archive", nil},
		"failed":   {fixture.Migration, "retro-games", nil},
		"none":     {fixture.Everyday, "ps4", nil},
		"snapshot": {fixture.Everyday, "projects-docs", nil},
		"running":  {fixture.Migration, "retro-games", func(s *describing.Summary) { s.Running = &describing.Running{Since: golden.Now} }},
		"pictures": {fixture.Everyday, "retro-games", func(s *describing.Summary) { s.Pictures = &describing.PictureState{Waiting: 1200} }},
		"removed": {fixture.Everyday, "retro-games", func(s *describing.Summary) {
			s.Exporter, s.Last.Entries, s.Last.Kept, s.Last.ItemsWithout = nil, 0, 12, 0
		}},
		"first-never":  {fixture.Everyday, "ps4", func(s *describing.Summary) { s.Exporter = exporter() }},
		"first-failed": {fixture.Everyday, "ps4", func(s *describing.Summary) { s.Exporter, s.Last = exporter(), &catalog.Summary{Failure: failure} }},
	} {
		rec := get(&changed{App: fixture.Open(c.scenario), summary: c.change}, routes.CollectionSummary(c.collection))
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != "frame-src 'self'" {
			t.Errorf("%s: status %d, %v", name, rec.Code, rec.Header())
		}
		_, inside, _ := strings.Cut(dropStream.ReplaceAllString(rec.Body.String(), ""), "<main")
		inside, _, _ = strings.Cut(inside, "</main>")
		golden.Check(t, name, templ.Raw("<main"+inside+"</main>"))
	}
	if rec := get(everyday(), routes.CollectionSummary("none")); rec.Code != http.StatusNotFound {
		t.Errorf("a collection that does not exist: status %d", rec.Code)
	}
}

// The page reads the summary and its view one after the other, and the first summary can come
// in between.
func TestTheFirstSummaryComesMeanwhile(t *testing.T) {
	rec := get(&changed{App: fixture.Open(fixture.Everyday), summary: func(s *describing.Summary) { s.Last = nil }}, routes.CollectionSummary("retro-games"))
	if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, "<iframe") || !strings.Contains(body, "There is no summary yet") {
		t.Errorf("status %d, %s", rec.Code, body)
	}
}

// Whatever a view sends as a path, the page shows a path that the catalog has, or nothing.
func TestTheLineAboutAnEntry(t *testing.T) {
	const path = "games/retro/psx/Tomba! (USA)"
	ask := func(a *changed, path string) *httptest.ResponseRecorder {
		return get(a, routes.CollectionSummaryEntry("retro-games")+"?path="+url.QueryEscape(path))
	}
	rec := ask(everyday(), path)
	golden.Check(t, "chosen", templ.Raw(rec.Body.String()))
	nothing := ask(everyday(), "").Body.String()
	if strings.Contains(nothing, "<a") || strings.Contains(nothing, "<code") {
		t.Errorf("without a path, the line is %s", nothing)
	}
	for _, path := range []string{"games/retro/psx/Tomba!", "../" + path, "/" + path, "<img src=x onerror=alert(1)>", `"><script>alert(1)</script>`, "\x00", path + "\x00", "\xff",
		strings.Repeat("a", maxPath+1), strings.Repeat("ż", maxPath/2+1)} {
		a := everyday()
		if rec := ask(a, path); rec.Code != http.StatusOK || rec.Body.String() != nothing {
			t.Errorf("%.40q: status %d, %s", path, rec.Code, rec.Body)
		}
		if len(path) > maxPath && len(a.asked) > 0 {
			t.Errorf("the catalog was asked for %d bytes", len(path))
		}
	}
	a := everyday()
	ask(a, strings.Repeat("a", maxPath))
	if len(a.asked) != 1 {
		t.Error("the catalog was not asked for the longest path")
	}
	a.broken = true
	if rec := ask(a, path); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "I/O") {
		t.Errorf("with a broken catalog: %d %s", rec.Code, rec.Body)
	}
}

// The frame gets its files with the policy that takes everything away from it.
func TestFilesOfTheFrame(t *testing.T) {
	view := strings.TrimSuffix(routes.CollectionSummaryView("retro-games", "demo"), "index.html")
	for name, want := range map[string]string{
		"": "text/html; charset=utf-8", "index.html": "text/html; charset=utf-8", "summaryview.js": "text/javascript; charset=utf-8",
		"summaryview.css": "text/css; charset=utf-8", "data.js": "text/javascript; charset=utf-8", "pictures-001.js": "text/javascript; charset=utf-8",
	} {
		rec := get(everyday(), view+name)
		h := rec.Header()
		if rec.Code != http.StatusOK || h.Get("Content-Type") != want || rec.Body.Len() == 0 {
			t.Errorf("%q: status %d, %s", name, rec.Code, h.Get("Content-Type"))
		}
		if h.Get("Content-Security-Policy") != summary.ViewPolicy || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("X-Frame-Options") != "SAMEORIGIN" ||
			h.Get("Cache-Control") != "no-store" || h.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("%q has the headers %v", name, h)
		}
	}
	for _, address := range []string{view + "none.js", view + "pictures-999.js", strings.Replace(view, "demo", "old", 1) + "data.js", strings.Replace(view, "retro-games", "ps4", 1) + "index.html",
		strings.Replace(view, "retro-games", "none", 1) + "index.html"} {
		rec := get(everyday(), address)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" || rec.Header().Get("Content-Security-Policy") != summary.ViewPolicy {
			t.Errorf("%s: status %d, %v", address, rec.Code, rec.Header())
		}
	}

	// What the exporter has brought is sent as it is, and the name says what it is.
	a := everyday()
	var names []string
	a.file = func(_, name string) (*app.SummaryFile, error) {
		names = append(names, name)
		return &app.SummaryFile{Content: []byte("<html>")}, nil
	}
	if rec := get(a, view+"font.woff2"); rec.Header().Get("Content-Type") != "application/octet-stream" || rec.Body.String() != "<html>" {
		t.Errorf("a file of the exporter: %v %s", rec.Header(), rec.Body)
	}
	// The router takes what is encoded for a part of the name, and never for a way out.
	for _, path := range []string{"..%2f..%2fx", "%2e%2e%2fx", "a%5c..%5cx", "..%5cx", "%2fetc"} {
		names = nil
		get(a, view+path)
		if want, _ := url.PathUnescape(path); len(names) != 1 || names[0] != want {
			t.Errorf("%s asks for %q", path, names)
		}
	}

	// In a tab of its own, the page could pass for tapeshelf.
	r := httptest.NewRequest(http.MethodGet, view+"index.html", nil)
	r.Header.Set("Sec-Fetch-Dest", "document")
	rec := httptest.NewRecorder()
	site(everyday()).ServeHTTP(rec, r)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != routes.CollectionSummary("retro-games") {
		t.Errorf("as a page: status %d, %v", rec.Code, rec.Header())
	}
}

// Half a file never looks like a whole one.
func TestAFileOfTheFrameThatBreaks(t *testing.T) {
	a := everyday()
	written := ""
	a.file = func(string, string) (*app.SummaryFile, error) {
		return &app.SummaryFile{Write: func(w io.Writer) error {
			if written != "" {
				io.WriteString(w, written)
			}
			return describing.ErrNoView
		}}, nil
	}
	view := routes.CollectionSummaryView("retro-games", "demo")
	if rec := get(a, view); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not the current summary") {
		t.Errorf("before anything is sent: %d %s", rec.Code, rec.Body)
	}
	written = "half"
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Error("the connection stays")
		}
	}()
	get(a, view)
}

func exporter() *collection.ExporterSettings {
	return &collection.ExporterSettings{Address: "http://films:8080", TimeLimit: 10}
}
