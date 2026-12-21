package browser

import (
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestNoPageHasAProblemOnLoad opens a page of every route of every scenario of demo mode,
// at the width of a desktop. None may log a console error, throw an exception or have a
// request that fails. TestEveryPageFitsAPhone does the same for the screens of `make
// screenshots`, which are the states that the mockups show, on a phone.
func TestNoPageHasAProblemOnLoad(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))
	var pages []string
	for _, s := range fixture.Scenarios {
		pages = append(pages, onePerRoute(t, s)...)
	}
	const tabs = 4
	for part := range slices.Chunk(pages, (len(pages)+tabs-1)/tabs) {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			tab, err := browser().OpenTab(1440, 800)
			if err != nil {
				t.Fatal(err)
			}
			defer tab.Close()
			for _, url := range part {
				before := len(tab.Problems())
				if err := tab.Open(server + url); err != nil {
					t.Fatal(err)
				}
				for _, problem := range tab.Problems()[before:] {
					t.Errorf("%s: %s", url, problem)
				}
			}
		})
	}
}

var href = regexp.MustCompile(`href="(/demo/[^"]+)"`)

// onePerRoute follows the links of a scenario from Overview, the setup and every page
// with a fixed address, and returns the first page that it finds of each route. It asks
// the server only for those.
func onePerRoute(t *testing.T, s fixture.Scenario) []string {
	t.Helper()
	pages := accesstest.As(accesstest.Owner, demo.New(slog.New(slog.DiscardHandler), true))
	mux, prefix := web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: fixture.Open(s), Catalogue: true}), demo.URL(s, "")
	starts := []string{routes.Overview(), routes.Setup()}
	mux.Walk(func(pattern string, _ access.Scope, _ ...any) {
		if path, isPage := strings.CutPrefix(pattern, "GET "); isPage && !strings.Contains(path, "{") {
			starts = append(starts, path)
		}
	})
	var found []string
	seen := map[string]bool{}
	for len(starts) > 0 {
		page := starts[0]
		starts = starts[1:]
		_, pattern := mux.Handler(httptest.NewRequest("GET", page, nil))
		if seen[pattern] || pattern == "" || pattern == "GET /events" { // a stream never ends
			continue
		}
		seen[pattern] = true
		rec := httptest.NewRecorder()
		pages.ServeHTTP(rec, httptest.NewRequest("GET", prefix+page, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(body, "<html") {
			continue // a download, a picture or a fragment
		}
		found = append(found, prefix+page)
		for _, m := range href.FindAllStringSubmatch(body, -1) {
			if link, ok := strings.CutPrefix(html.UnescapeString(m[1]), prefix); ok {
				starts = append(starts, link)
			}
		}
	}
	if len(found) < 20 {
		t.Errorf("%s has only %d pages: %v", s, len(found), found)
	}
	return found
}
