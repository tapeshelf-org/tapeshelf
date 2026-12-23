// Package demo is tapeshelf with the sample data of internal/app/fixture, for
// TAPESHELF_DEMO=1 and for `make screenshots`. It has the real pages, but nothing
// behind them: no catalog, no drive, no scan, no job and no notification.
//
// Every scenario is a user interface of its own below /demo/<scenario>. The server
// remembers nothing about a browser, so tabs can show different scenarios, and a link
// leads to the same page for everybody. The pages do not know that they are not at the
// root: rewrite.go adds the prefix to their URLs.
package demo

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/requestid"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
)

// root is what all URLs of demo mode begin with.
const root = "/demo/"

// URL returns the address of a page in a scenario, such as routes.Jobs().
func URL(s fixture.Scenario, page string) string { return root + string(s) + page }

// New returns the whole server of demo mode. It must be behind an access.Gate, as the
// real one. catalogue adds /dev/ui and /dev/screens to every scenario.
func New(log *slog.Logger, catalogue bool) http.Handler {
	return handler(log, catalogue, inScenario)
}

// NewForSite is New with the catalogue and without the notice "Demo data", for pictures of
// what somebody with a library of their own sees. The site says that the data are samples.
func NewForSite(log *slog.Logger) http.Handler {
	return handler(log, true, withPrefix)
}

func handler(log *slog.Logger, catalogue bool, wrap func(fixture.Scenario, http.Handler) http.Handler) http.Handler {
	mux, screens := http.NewServeMux(), screenList()
	for _, s := range fixture.Scenarios {
		pages := web.DemoRoutes(log, web.Demo{
			App: fixture.Open(s), Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused(),
			Catalogue: catalogue, Screens: screens, Still: !catalogue,
		})
		prefix := URL(s, "")
		mux.Handle(prefix+"/", http.StripPrefix(prefix, wrap(s, pages)))
	}
	mux.HandleFunc("/", toEveryday)
	mux.HandleFunc("/api/", noAPI)
	mux.HandleFunc("/healthz", healthz)
	return compressed(mux)
}

// inScenario tells the pages that they show demo data, and keeps their links in the
// scenario.
func inScenario(s fixture.Scenario, pages http.Handler) http.Handler {
	pages = withPrefix(s, pages)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d layout.Demo
		for _, other := range fixture.Scenarios {
			d.Scenarios = append(d.Scenarios, layout.DemoLink{
				Label: copy.DemoScenario(string(other)), URL: URL(other, areaOf(r.URL.Path)), Current: other == s,
			})
		}
		pages.ServeHTTP(w, r.WithContext(layout.WithDemo(r.Context(), d)))
	})
}

// withPrefix keeps the links of the pages in the scenario.
func withPrefix(s fixture.Scenario, pages http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.ServeHTTP(&rewriter{ResponseWriter: w, prefix: URL(s, "")}, r)
	})
}

// areaOf returns the first page of the area of a page: /tapes for /tapes/T101. The
// other scenarios may not have that tape.
func areaOf(page string) string {
	area, _, _ := strings.Cut(strings.TrimPrefix(page, "/"), "/")
	if area == "dev" {
		return page
	}
	return "/" + area
}

// toEveryday is for the address of the server, and for a link of a real instance.
func toEveryday(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, fixture.Refused().Error(), http.StatusConflict)
		return
	}
	http.Redirect(w, r, URL(fixture.Everyday, r.URL.RequestURI()), http.StatusFound)
}

// noAPI answers a script. A wrong answer would be worse for it than none: it could
// take made-up tapes for real ones.
func noAPI(w http.ResponseWriter, r *http.Request) {
	err := access.Check(r.Context(), access.Read)
	if err == nil {
		err = fault.New(fault.NotFound, "%s", copy.DemoNoAPI)
	}
	f := app.Explain(err)
	if f.Code == fault.Unauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	answer(w, f.Code.Status(), map[string]any{"error": map[string]any{
		"code": f.Code, "message": f.Message, "details": map[string]any{}, "request_id": requestid.From(r.Context()),
	}})
}

// healthz is the liveness check of Docker, as in the real application.
func healthz(w http.ResponseWriter, _ *http.Request) {
	answer(w, http.StatusOK, map[string]any{"ok": true})
}

func answer(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body) // fails only when the client is gone
}
