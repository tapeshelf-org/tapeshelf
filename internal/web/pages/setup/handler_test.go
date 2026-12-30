package setup

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/collections"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/elsewhere"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"

	"github.com/a-h/templ"
)

func TestMain(m *testing.M) { golden.Main(m) }

// newLive returns what every step needs.
func newLive(a *fixture.App) (render.Renderer, *sse.Live) {
	rd := render.New(slog.New(slog.DiscardHandler))
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	AddRecovery(live, a)
	elsewhere.NewKnocks(live, a, func() time.Time { return now })
	collections.AddScan(live, a, func() time.Time { return now })
	return rd, live
}

func ask(h http.HandlerFunc, method, url string) *httptest.ResponseRecorder {
	return askWith(h, method, url, "", "")
}

// askWith is ask for a route with a wildcard.
func askWith(h http.HandlerFunc, method, url, wildcard, value string) *httptest.ResponseRecorder {
	rec, r := httptest.NewRecorder(), httptest.NewRequest(method, url, nil)
	if wildcard != "" {
		r.SetPathValue(wildcard, value)
	}
	accesstest.As(accesstest.Owner, h).ServeHTTP(rec, r)
	return rec
}

// buttons returns the buttons of a page with their texts.
func buttons(html string) []string {
	return regexp.MustCompile(`(?s)<button.*?</button>`).FindAllString(html, -1)
}

// checkPage compares a whole page with its golden file, and looks for mistakes that no
// browser reports.
func checkPage(t *testing.T, name string, rec *httptest.ResponseRecorder, fragments ...string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Errorf("%s: status %d", name, rec.Code)
	}
	for _, id := range fragments {
		if strings.Count(body, ` id="`+id+`"`) != 1 {
			t.Errorf("%s: want the fragment %s once", name, id)
		}
	}
	golden.Check(t, name, templ.Raw(dropStream.ReplaceAllString(body, "")))
	checkClasses(t, body)
}

// dropStream removes the id of the last event, which is different every time.
var dropStream = regexp.MustCompile(` hx-config="[^"]*Last-Event-ID[^"]*"`)

// checkClasses looks for a misspelt class, which does nothing in a browser.
func checkClasses(t *testing.T, html string) {
	t.Helper()
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(html, -1) {
		for class := range strings.FieldsSeq(m[1]) {
			if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
				t.Errorf("app.css has no rule for .%s", class)
			}
		}
	}
}

// check compares a fragment with its golden file.
func check(t *testing.T, name string, c templ.Component) string {
	t.Helper()
	var html strings.Builder
	if err := c.Render(t.Context(), &html); err != nil {
		t.Fatal(err)
	}
	golden.Check(t, name, c)
	checkClasses(t, html.String())
	return html.String()
}

func TestPlanPage(t *testing.T) {
	for _, s := range fixture.Scenarios {
		a := fixture.Open(s)
		rd, live := newLive(a)
		rec := ask(New(rd, live, a, func() time.Time { return now }).PlanPage, "GET", "/setup/plan")
		checkPage(t, "plan-page-"+string(s), rec, planID)
		if strings.Count(rec.Body.String(), `class="visually-hidden" role="status"`) != 2 {
			t.Errorf("%s: want one status line for the plan and one for the scan", s)
		}
	}
}

// On ntfy.sh the topic works as a password, so the plan has it only for whoever may change the
// settings, as the API does.
func TestPlanHasTheTopicOnlyForAdministrators(t *testing.T) {
	a := fixture.Open(fixture.FreshInstall)
	rd, live := newLive(a)
	h := New(rd, live, a, func() time.Time { return now })
	for mayChange, want := range map[bool]string{true: "ntfy.example.org/ts-7f3a", false: "ntfy.example.org/…"} {
		rec := ask(func(w http.ResponseWriter, r *http.Request) {
			h.PlanPage(w, r.WithContext(ui.WithMay(r.Context(), func(method, url string) bool {
				return mayChange || method != http.MethodPatch || url != routes.SettingsChange()
			})))
		}, "GET", "/setup/plan")
		if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, want) || !mayChange && strings.Contains(body, "ts-7f3a") {
			t.Errorf("may change the settings %t: %d, want %s in %s", mayChange, rec.Code, want, body)
		}
	}
}

// Who may only look sees the plan without the ways to change it.
func TestPlanForReaders(t *testing.T) {
	ctx := ui.WithMay(t.Context(), func(string, string) bool { return false })
	var html strings.Builder
	p, all, current := sample(t)
	if err := Plan(newPlan(p, all, current, false)).Render(ctx, &html); err != nil {
		t.Fatal(err)
	}
	for _, control := range []string{"<button", "<form", `type="checkbox"`, `type="number"`, "data-sortable", "hx-"} {
		if strings.Contains(html.String(), control) {
			t.Errorf("the plan has %s", control)
		}
	}
	for _, fact := range []string{"Retro Games", "tapes 10–11", "Enough for tapes 1–6"} {
		if !strings.Contains(html.String(), fact) {
			t.Errorf("the plan lacks %q", fact)
		}
	}
}
