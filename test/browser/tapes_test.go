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

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/tapes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// changingTapes is the sample data with tapes that can change.
type changingTapes struct {
	*fixture.App
	bus   *events.Bus
	mu    sync.Mutex
	set   library.Changes // of T007
	fails error           // for the next SetBlankTapes
	did   int64           // its version

	blank int
	many  bool // 200 tapes
}

func (a *changingTapes) BlankShelf(context.Context) (library.Blank, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return library.Blank{Count: new(a.blank)}, nil
}

func (a *changingTapes) Overview(ctx context.Context) (app.Overview, error) {
	o, err := a.App.Overview(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	o.Blank = a.blank
	return o, err
}

func (a *changingTapes) SetBlankTapes(_ context.Context, n int) (int, error) {
	a.mu.Lock()
	fails := a.fails
	if a.fails = nil; fails == nil {
		a.blank = n
	}
	a.mu.Unlock()
	if fails != nil {
		return 0, fails
	}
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
func tapesSite(t *testing.T, around ...func(http.Handler) http.Handler) (string, *changingTapes) {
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
	var site http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Tapeshelf", "1") // without it, app.js takes this for a proxy
		mux.ServeHTTP(w, r)
	})
	for _, wrap := range around {
		site = wrap(site)
	}
	return serve(t, behindGate(t, site)), a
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
	p.press(kb.Enter)
	p.press(kb.Enter) // this one counts too, whether the first one has its answer or not
	p.waitUntil("the counter says 5", `document.querySelector("#tapes-blank-count").value === "5"`)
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

// TestFastClicksOnPlus: each click of a mouse counts, however fast the next one comes, and whether
// the server is fast or not.
func TestFastClicksOnPlus(t *testing.T) {
	t.Parallel()
	const (
		put         = "PUT /inventory/blank-tapes"
		fewer, more = "#tapes-blank button:first-of-type", "#tapes-blank button:last-of-type"
	)
	says := func(n string) string { return `document.querySelector("#tapes-blank-count").value === "` + n + `"` }
	t.Run("fast server", func(t *testing.T) {
		t.Parallel()
		server, _ := tapesSite(t)
		p := open(t, server+routes.Tapes())
		p.fastClicks(more, 5)
		p.waitUntil("five more", says("8"))
		p.fastClicks(fewer, 3)
		p.waitUntil("three fewer", says("5"))
		p.fastClicks(fewer, 7)
		p.waitUntil("none is left", says("0")+` && !!document.querySelector("#tapes-blank button:first-of-type[aria-disabled=true]")`)
		// The second click of a double click is not for a button that the first one has not hit.
		p.click(more)
		p.waitUntil("one", says("1"))
		x, y := p.center(fewer)
		p.do("click for the second time", chromedp.MouseClickXY(x, y, chromedp.ClickCount(2)))
		p.click(more)
		p.waitUntil("two", says("2"))
		// Somebody types a number and clicks at once.
		p.run(`{ const i = document.querySelector("#tapes-blank-count"); i.focus(); i.select() }`)
		p.press("12")
		p.fastClicks(more, 2)
		p.waitUntil("two more than that", says("14"))
	})
	t.Run("slow server", func(t *testing.T) {
		t.Parallel()
		var h *held
		var sent *recorder
		server, _ := tapesSite(t, func(site http.Handler) http.Handler {
			sent = record(site)
			h = hold(sent, put)
			return h
		})
		p := open(t, server+routes.Tapes())
		p.fastClicks(more, 5)
		h.wait(t)
		close(h.release)
		p.waitUntil("five more", says("8"))
		if n := len(sent.all(put)); n != 5 {
			t.Errorf("there were %d requests, want 5", n)
		}
	})
	t.Run("the first one fails", func(t *testing.T) {
		t.Parallel()
		var h *held
		server, a := tapesSite(t, func(site http.Handler) http.Handler {
			h = hold(site, put)
			return h
		})
		a.fails = fault.New(fault.Conflict, "Not now.")
		p := open(t, server+routes.Tapes())
		p.expect("/inventory/blank-tapes: status 409")
		p.run(`window.answers = 0; document.addEventListener("htmx:finally:request", () => answers++)`)
		p.fastClicks(more, 3)
		h.wait(t)
		close(h.release)
		p.waitUntil("all three are over", `answers === 3`)
		if got := value[string](p, `document.querySelector("#tapes-blank-error").textContent`); got != "Not now." || !value[bool](p, says("3")) {
			t.Errorf("the page says %q, or the number is another one", got)
		}
		p.click(more)
		p.waitUntil("the next click works", says("4")+` && document.querySelector("#tapes-blank-error").textContent === ""`)
	})
}
