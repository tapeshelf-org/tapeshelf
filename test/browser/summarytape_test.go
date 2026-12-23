package browser

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/summaries"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// changingSummary is the sample data, in which T007 can go away and a new summary can come.
type changingSummary struct {
	*fixture.App
	lent, next atomic.Bool
}

func (a *changingSummary) SummaryOfTape(ctx context.Context, id, tape string) (*describing.OfTape, error) {
	of, err := a.App.SummaryOfTape(ctx, id, tape)
	if err == nil && a.lent.Load() {
		of.Tape.Place = "family-house"
	}
	return of, err
}

func (a *changingSummary) SummaryView(ctx context.Context, id, tape string) (*app.SummaryView, error) {
	v, err := a.App.SummaryView(ctx, id, tape)
	if err == nil && a.next.Load() {
		v.Key = "next-" + v.Key
	}
	return v, err
}

func (a *changingSummary) SummaryFile(ctx context.Context, id, key, name string) (*app.SummaryFile, error) {
	return a.App.SummaryFile(ctx, id, strings.TrimPrefix(key, "next-"), name)
}

// Somebody comes from a tape to its summary, and goes on to other ones. The address has the
// choice, and nothing that happens meanwhile takes it away.
func TestTheSummaryOfATape(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	a, bus := &changingSummary{App: fixture.Open(fixture.Everyday)}, events.New()
	now := func() time.Time { return fixture.Now }
	rd := render.New(log)
	live := sse.New(rd, a, eventstream.New(bus, a.StillAllowed))
	h := summaries.New(rd, live, a, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collections/{id}/summary", h.Page)
	mux.HandleFunc("GET /collections/{id}/summary/view/{key}/{path...}", h.File)
	mux.HandleFunc("GET /events", live.Events)
	mux.Handle("/", web.DemoRoutes(log, web.Demo{App: a.App, Now: now, Refusal: fixture.Refused()}))
	server := serve(t, behindGate(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tapeshelf", "1") // without it, app.js takes this for a proxy
		mux.ServeHTTP(w, r)
	})))

	const chosen = `document.querySelector("main select").value`
	p := open(t, server+routes.TapesWith(routes.TapesView{Tape: "T007"}))
	shows := func(when, search, tape, games string) {
		t.Helper()
		p.waitUntil(when+", the page has "+games, `location.pathname === "`+routes.CollectionSummary("retro-games")+`" && location.search === "`+search+`" && `+chosen+` === "`+tape+`" && document.querySelector("iframe") !== null`)
		answer, err := client.Get(strings.Replace(value[string](p, `document.querySelector("iframe").src`), summary.ViewIndex, summary.ViewData, 1))
		if err != nil {
			t.Fatal(err)
		}
		defer answer.Body.Close()
		script, _ := io.ReadAll(answer.Body)
		var data struct {
			Tape    *summary.Named
			Entries []struct{ Title string }
		}
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(string(script), "tapeshelfSummary("), ")\n")), &data); err != nil {
			t.Fatalf("%s: %v, %.200s", when, err, script)
		}
		of := ""
		if data.Tape != nil {
			of = data.Tape.ID
		}
		if of != tape || tape != "" && !strings.Contains(value[string](p, `document.querySelector("main").innerText`), games) {
			t.Errorf("%s: the frame has the entries of %q, want %q with %s", when, of, tape, games)
		}
		if got := len(data.Entries); (got == 1671) != (tape == "T007") || (got == 1790) != (tape == "") {
			t.Errorf("%s: the frame has %d entries", when, got)
		}
	}
	p.run(`[...document.querySelectorAll(".tapes-one a")].find((a) => a.textContent.trim() === "Summary").click()`)
	shows("after the link", "?tape=T007", "T007", "1,671 versions of games")

	// The tape leaves the house while somebody is choosing.
	// The page is complete when the frame has loaded for the first time, which does not count.
	p.waitUntil("the frame is loaded for the first time", `document.readyState === "complete"`)
	p.run(`window.loads = 0; document.querySelector("iframe").addEventListener("load", () => loads++); window.kept = document.querySelector("iframe"); kept.src += ""`)
	p.waitUntil("the frame is loaded", `loads === 1`)
	p.run(chosen + ` = ""`)
	a.lent.Store(true)
	bus.Publish(events.TapeUpdated{Tape: "T007"})
	p.waitUntil("the page says where it is now", `document.querySelector("main").innerText.includes("is at Family house")`)
	bus.Publish(events.JobUpdated{})
	bus.Publish(events.SummaryUpdated{Collection: "retro-games"})
	a.lent.Store(false)
	bus.Publish(events.TapeUpdated{Tape: "T007"})
	p.waitUntil("it is back", `document.querySelector("main").innerText.includes("is at Home")`)
	if got := value[string](p, `[`+chosen+`, kept.isConnected, loads].join()`); got != ",true,1" {
		t.Errorf("after the changes, the choice and the frame are %s", got)
	}
	frame := value[string](p, `kept.src`)

	p.run(`document.querySelector("main form button").focus()`)
	p.press("\r")
	shows("after the menu", "?tape=", "", "1,594 games, 1,790 versions")
	p.run(chosen + ` = "T007"`)
	p.click("main form button")
	shows("after the menu again", "?tape=T007", "T007", "1,671 versions of games")
	p.run(`window.before = true; location.reload()`)
	p.waitUntil("the page is loaded again", `!window.before && document.readyState === "complete"`)
	shows("after a reload", "?tape=T007", "T007", "1,671 versions of games")
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	shows("after Back", "?tape=", "", "1,594 games, 1,790 versions")
	p.run(chosen + ` = "T007"`)
	// chromedp does not find the nodes of a page that comes from the cache of the browser.
	p.run(`document.querySelector("main form button").click()`)
	shows("after the menu once more", "?tape=T007", "T007", "1,671 versions of games")

	// Only a new summary loads the frame again, and it is that of the same tape.
	p.waitUntil("the frame is loaded for the first time", `document.readyState === "complete"`)
	p.run(`window.loads = 0; document.querySelector("iframe").addEventListener("load", () => loads++)`)
	a.next.Store(true)
	bus.Publish(events.SummaryUpdated{Collection: "retro-games"})
	p.waitUntil("the frame has the new summary", `loads === 1 && document.querySelector("iframe").src !== "`+frame+`"`)
	shows("after a new summary", "?tape=T007", "T007", "1,671 versions of games")
}
