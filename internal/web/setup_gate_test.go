package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

var wildcard = regexp.MustCompile(`\{[^}]*\}`)

// askHTMX is ask for a request of htmx, whose answer the browser does not show by itself.
func askHTMX(h http.Handler, method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, r)
	return rec
}

// TestRoutesDuringTheSetup asks for every route of a fresh installation. Those that
// app.DuringSetup does not have lead to the setup, so a new route that nobody has thought of
// is closed until the setup has ended. The others are never sent there.
func TestRoutesDuringTheSetup(t *testing.T) {
	mux := routesInSetup(t)
	opened, closed := 0, 0
	mux.Walk(func(pattern string, _ access.Scope, handlers ...any) {
		if len(handlers) == 0 {
			return // Later has announced it, so it does nothing at any time
		}
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.Replace(wildcard.ReplaceAllString(path, "x"), "/x/x", "/x/app.css", 1) // of the static files
		if pattern == "GET /{$}" {
			path = "/"
		}
		if slices.Contains(app.DuringSetup(), pattern) {
			opened++
			if pattern == "POST "+routes.SetupComplete() {
				return // it would open everything
			}
			if rec := ask(mux, method, path); strings.HasPrefix(rec.Header().Get("Location")+rec.Header().Get("HX-Redirect"), "/setup") {
				t.Errorf("%s should work during the setup: %d %v", pattern, rec.Code, rec.Header())
			}
			return
		}
		closed++
		if rec := ask(mux, method, path); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != routes.Setup() {
			t.Errorf("%s does not lead to the setup: %d %v", pattern, rec.Code, rec.Header())
		}
		if rec := askHTMX(mux, method, path); rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != routes.Setup() || rec.Body.Len() != 0 {
			t.Errorf("%s does not lead htmx to the setup: %d %v", pattern, rec.Code, rec.Header())
		}
	})
	if opened < 50 || closed < 20 {
		t.Errorf("%d routes are open and %d are closed", opened, closed)
	}

	if rec := ask(mux, "GET", "/no-such-page"); rec.Code != http.StatusNotFound {
		t.Errorf("a page that does not exist: %d", rec.Code)
	}
	// Somebody who may not do it learns nothing else.
	if rec := askAs(access.Caller{Scope: access.Read}, mux, "POST", "/trips/x/pack"); rec.Code != http.StatusForbidden {
		t.Errorf("without the scope: %d %v", rec.Code, rec.Header())
	}

	if rec := askHTMX(mux, "POST", routes.SetupComplete()); rec.Header().Get("HX-Redirect") != routes.Overview() {
		t.Errorf("the end of the setup: %d %v", rec.Code, rec.Header())
	}
	for _, page := range []string{routes.Overview(), routes.Tapes(), routes.Setup(), routes.SetupFirstTape()} {
		if rec := ask(mux, "GET", page); rec.Code != http.StatusOK {
			t.Errorf("after the setup, %s has the status %d", page, rec.Code)
		}
	}
}

// leadBack has the buttons outside of the setup that lead back to it, each with the reason.
var leadBack = map[string]string{
	"POST /collections/{id}/archive":  onlyAfterSetup,
	"POST /collections/{id}/snapshot": onlyAfterSetup,
	"POST /tapes/{id}/check":          noTapes,
	"POST /tapes/{id}/copy":           noTapes,
	"PATCH /trips/{id}":               noTapes,
	"POST /trips/{id}/pack":           noTapes,
	"POST /trips/{id}/arrive":         noTapes,
	"POST /jobs/{id}/replace":         noTapes,
}

const onlyAfterSetup = "nothing is written before the setup ends, and only CompleteSetup begins the first tape"

const noTapes = "it is about tapes, and there are none yet"

// TestNothingInTheSetupIsClosed follows what the pages of the setup offer. They have the sample
// data, because it has everything that can be on them.
func TestNothingInTheSetupIsClosed(t *testing.T) {
	mux, works := demoRoutes(), app.DuringSetup()
	link := regexp.MustCompile(`(?:href|src)="(/[^"]*)"`)
	check := func(page, method, url string) {
		t.Helper()
		if _, pattern := mux.Handler(httptest.NewRequest(method, html.UnescapeString(url), nil)); pattern != "" && !slices.Contains(works, pattern) && leadBack[pattern] == "" {
			t.Errorf("%s: %s does not work before the setup has ended. Add it to duringSetup in internal/app/setup_gate.go", page, pattern)
		}
	}
	found := 0
	for _, b := range pages() {
		if b.method != http.MethodGet {
			continue
		}
		_, pattern := mux.Handler(httptest.NewRequest("GET", b.url, nil))
		if !slices.Contains(works, pattern) {
			continue
		}
		page := ask(mux, "GET", b.url).Body.String()
		// Whoever looks at a page outside of the setup can press all its buttons, but its menu
		// leads to places that come later.
		for _, m := range action.FindAllStringSubmatch(page, -1) {
			method := strings.ToUpper(m[1])
			if m[1] == "action" {
				method = strings.ToUpper(m[3])
			}
			check(b.url, method, m[2])
			found++
		}
		if !strings.HasPrefix(b.url, "/setup") {
			continue
		}
		for _, m := range link.FindAllStringSubmatch(page, -1) {
			check(b.url, "GET", m[1])
			found++
		}
	}
	if found < 100 {
		t.Errorf("the pages have only %d links and buttons", found)
	}
}
