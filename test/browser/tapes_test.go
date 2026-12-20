package browser

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/setup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/tapes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/render"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/sse"
)

// changingTapes is the sample data with tapes that can change.
type changingTapes struct {
	*fixture.App
	bus *events.Bus
	mu  sync.Mutex
	set library.Changes // of T007
	did int64           // its version

	blank int
	many  bool // 200 tapes
}

func (a *changingTapes) BlankShelf(context.Context) (library.Blank, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return library.Blank{Count: new(a.blank)}, nil
}

func (a *changingTapes) SetBlankTapes(_ context.Context, n int) (int, error) {
	a.mu.Lock()
	a.blank = n
	a.mu.Unlock()
	a.bus.Publish(events.BlankTapesChanged{})
	return n, nil
}

func (a *changingTapes) Tapes(ctx context.Context) ([]library.Tape, error) {
	all, err := a.App.Tapes(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range all {
		if all[i].ID != "T007" {
			continue
		}
		all[i].Version += a.did
		if a.set.Place != nil {
			all[i].Place = *a.set.Place
		}
		if a.set.Note != nil {
			all[i].Note = *a.set.Note
		}
	}
	for n := len(all); a.many && n < 200; n++ {
		one := all[0]
		one.ID, one.Volume = fmt.Sprintf("T%03d", 200+n), n
		all = append(all, one)
	}
	return all, err
}

func (a *changingTapes) Tape(ctx context.Context, id string) (library.Tape, error) {
	all, err := a.Tapes(ctx)
	for _, t := range all {
		if t.ID == id {
			return t, err
		}
	}
	return a.App.Tape(ctx, id)
}

func (a *changingTapes) EditTape(ctx context.Context, id string, version int64, set library.Changes) (library.Tape, error) {
	a.mu.Lock()
	a.set, a.did = set, a.did+1
	a.mu.Unlock()
	a.bus.Publish(events.TapeUpdated{Tape: id})
	return a.Tape(ctx, id)
}

// tapesSite serves the page with changingTapes, and everything else with the sample data.
func tapesSite(t *testing.T) (string, *changingTapes) {
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	a := &changingTapes{App: fixture.Open(fixture.Everyday), bus: events.New(), blank: 3}
	now := func() time.Time { return fixture.Now }
	rd := render.New(log)
	live := sse.New(rd, a, eventstream.New(a.bus, a.StillAllowed))
	h := tapes.New(rd, live, a, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /tapes", h.Page)
	mux.HandleFunc("PATCH /tapes/{id}", h.Edit)
	mux.HandleFunc("PUT /inventory/blank-tapes", setup.New(rd, live, a, now).SetBlankTapes)
	mux.HandleFunc("GET /events", live.Events)
	mux.Handle("/", web.DemoRoutes(log, web.Demo{App: a.App, Now: now, Refusal: fixture.Refused()}))
	return serve(t, behindGate(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tapeshelf", "1") // without it, app.js takes this for a proxy
		mux.ServeHTTP(w, r)
	}))), a
}

const (
	rowsShown = `[...document.querySelectorAll(".tapes-row th")].map(e => e.textContent.trim()).join(" ")`
	ofTheTape = `document.querySelector(".tapes-one .tapes-head code")?.textContent`
)

// TestTapesStayChosen: the filter and the tape survive a live update and "back", and a
// live update does not touch the form that the user fills in.
func TestTapesStayChosen(t *testing.T) {
	t.Parallel()
	server, a := tapesSite(t)
	p := open(t, server+routes.Tapes())
	p.run(`document.querySelector(".tapes-filter [name=collection]").value = "retro-games"`)
	p.run(`document.querySelector(".tapes-filter [name=q]").focus()`)
	p.press("vol" + kb.Enter)
	p.do("wait for the filter", chromedp.WaitVisible(chromedp.CSS(".tapes-found")))
	p.waitUntil("the filter leaves one tape", rowsShown+` === "T007"`)

	p.click(".tapes-row td:last-child") // not on the link
	p.do("wait for the details", chromedp.WaitVisible(chromedp.CSS(".tapes-one .tapes-head")))
	if got := value[string](p, `location.search`); got != "?collection=retro-games&q=vol&tape=T007" {
		t.Errorf("the address is %s", got)
	}

	p.click(".tapes-edit summary")
	p.run(`document.querySelector(".tapes-form [name=note]").focus()`)
	p.press("half written")
	if _, err := a.EditTape(t.Context(), "T007", 1, library.Changes{Place: new("family-house")}); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the list and the details show the new place",
		`document.querySelector(".tapes-row").cells[4].textContent === "Family house" && document.querySelector(".tapes-one [role=status]").textContent.includes("Family house")`)
	if got := value[string](p, rowsShown+` + " " + `+ofTheTape+` + " " + document.querySelector(".tapes-form [name=note]").value`); got != "T007 T007 half written" {
		t.Errorf("after the update, the page has %s", got)
	}

	p.run(`document.querySelector(".tapes-form [name=place]").value = "home"`)
	p.click(".tapes-form button")
	p.waitUntil("the note is saved", `document.querySelector(".tapes-one").textContent.includes("half written") && document.querySelector(".tapes-row").cells[4].textContent === "Home"`)
	p.waitUntil("the form has the new version", `document.querySelector(".tapes-form [name=version]").value === "3"`)

	p.run(`document.querySelector(".tapes-one dd a").click()`)
	p.do("wait for another page", chromedp.WaitNotPresent(chromedp.CSS(".tapes")))
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the same tapes are back", rowsShown+` === "T007" && `+ofTheTape+` === "T007" && document.querySelector(".tapes-filter [name=q]").value === "vol"`)
}

// TestManyTapes: a click far down in a long list leaves the row where the user can see
// it, next to the details.
func TestManyTapes(t *testing.T) {
	t.Parallel()
	server, a := tapesSite(t)
	a.many = true
	p := open(t, server+routes.Tapes())
	p.click("#tapes-list-row-T350 td:last-child")
	p.do("wait for the details", chromedp.WaitVisible(chromedp.CSS(".tapes-one .tapes-head")))
	p.waitUntil("the row and the details are in the window", ofTheTape+` === "T350" &&
		[document.querySelector("#tapes-list-row-T350"), document.querySelector(".tapes-one .tapes-head")].every(e => {
			const r = e.getBoundingClientRect();
			return r.top >= 0 && r.bottom <= innerHeight;
		})`)
}

// TestTapesOnAPhone: the tape takes the place of the list.
func TestTapesOnAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	page := func(v routes.TapesView) string { return server + demo.URL(fixture.Everyday, routes.TapesWith(v)) }
	p := openSized(t, page(routes.TapesView{Place: "home"}), 390, 800)
	shown := func(selector string) bool {
		return value[bool](p, `document.querySelector("`+selector+`").checkVisibility()`)
	}
	if !shown(".tapes-all") || shown(".tapes-one") {
		t.Error("without a tape, the list is not alone")
	}
	p.run(`document.querySelector(".tapes-row a").click()`)
	p.do("wait for the details", chromedp.WaitVisible(chromedp.CSS(".tapes-back")))
	if shown(".tapes-all") {
		t.Error("the list is still there")
	}
	p.click(".tapes-back")
	p.do("wait for the list", chromedp.WaitNotPresent(chromedp.CSS(".tapes-back")))
	p.waitUntil("the list is back with its filter", `document.querySelector(".tapes-all").checkVisibility() && location.search === "?place=home"`)
}

// TestBlankTapes: the answer of the counter leaves the focus on the button, for another
// press.
func TestBlankTapes(t *testing.T) {
	t.Parallel()
	server, a := tapesSite(t)
	p := open(t, server+routes.Tapes())
	p.run(`document.querySelector("#tapes-blank button:last-of-type").focus()`)
	p.run(`window.answers = 0; document.addEventListener("htmx:finally:request", (e) => { if (e.detail.ctx.request.method !== "GET") window.answers++ })`)
	for i, want := range []string{"4", "5"} {
		p.press(kb.Enter)
		// The button does nothing until its request has ended. The event can be faster than
		// the answer, and then it has changed the number, and the class htmx-request is gone.
		p.waitUntil("the counter says "+want, `document.querySelector("#tapes-blank-count").value === "`+want+`"`+fmt.Sprintf(" && window.answers === %d", i+1))
	}
	if !value[bool](p, `document.activeElement === document.querySelector("#tapes-blank button:last-of-type")`) {
		t.Error("the button lost the focus")
	}

	// A job has formatted one.
	if _, err := a.SetBlankTapes(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the counter follows", `document.querySelector("#tapes-blank-count").value === "4"`)

	// Somebody types the number, and a button goes on from there.
	p.run(`{ const i = document.querySelector("#tapes-blank-count"); i.focus(); i.select() }`)
	p.press("12" + kb.Tab)
	p.waitUntil("the number is saved", `document.querySelector("#tapes-blank button:last-of-type").getAttribute("hx-vals").includes("13")`)
	p.run(`document.querySelector("#tapes-blank button").click()`)
	p.waitUntil("the button goes on from it", `document.querySelector("#tapes-blank-count").value === "11"`)
}
