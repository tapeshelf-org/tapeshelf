package setup

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"

	"github.com/a-h/templ"
)

func TestMain(m *testing.M) { golden.Main(m) }

func page(s fixture.Scenario) *httptest.ResponseRecorder {
	a, rd := fixture.Open(s), render.New(slog.New(slog.DiscardHandler))
	h := New(rd, sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed)), a)
	rec := httptest.NewRecorder()
	accesstest.As(accesstest.Owner, http.HandlerFunc(h.PlanPage)).ServeHTTP(rec, httptest.NewRequest("GET", "/setup/plan", nil))
	return rec
}

func TestPlanPage(t *testing.T) {
	css, err := os.ReadFile("../../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range fixture.Scenarios {
		rec := page(s)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Count(body, `id="`+planID+`"`) != 1 || strings.Count(body, `role="status"`) != 1 {
			t.Errorf("%s: status %d, want the plan and its status line once", s, rec.Code)
		}
		golden.Check(t, "plan-page-"+string(s), templ.Raw(body))
		// A misspelt class does nothing in a browser.
		for _, m := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(body, -1) {
			for class := range strings.FieldsSeq(m[1]) {
				if !regexp.MustCompile(`\.` + class + `[^\w-]`).Match(css) {
					t.Errorf("app.css has no rule for .%s", class)
				}
			}
		}
	}
}

// Who may only look sees the plan without the ways to change it.
func TestPlanForReaders(t *testing.T) {
	ctx := ui.WithMay(t.Context(), func(string, string) bool { return false })
	var html strings.Builder
	if err := Plan(newPlan(sample(t))).Render(ctx, &html); err != nil {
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
