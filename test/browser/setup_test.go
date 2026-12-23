package browser

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// planned is the sample data with a plan that can be changed.
type planned struct {
	*fixture.App

	mu   sync.Mutex
	plan app.FirstPlan
}

func (a *planned) FirstPlan(context.Context) (app.FirstPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.plan, nil
}

// ChangePlan counts the versions, and refuses an old one.
func (a *planned) ChangePlan(_ context.Context, version string, order []string, _ *[]string) (app.FirstPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if version != a.plan.Version {
		stale := fault.New(fault.Conflict, "The plan was changed in the meantime.")
		stale.Details = map[string]any{"version": a.plan.Version}
		return app.FirstPlan{}, stale
	}
	place := func(r app.FirstPlanRow) int { return slices.Index(order, r.Collection) }
	all := slices.Concat(a.plan.Order, a.plan.Later)
	a.plan.Order, a.plan.Later, a.plan.Suggested = nil, nil, false
	a.plan.Version += "+"
	for _, r := range all {
		if place(r) < 0 {
			a.plan.Later = append(a.plan.Later, r)
		} else {
			a.plan.Order = append(a.plan.Order, r)
		}
	}
	slices.SortFunc(a.plan.Order, func(x, y app.FirstPlanRow) int { return place(x) - place(y) })
	return a.plan, nil
}

func (a *planned) SetBlankTapes(_ context.Context, n int) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.plan.Blank = n
	return n, nil
}

// TestSetupPlan changes the order with the arrows and with the mouse, keeps a collection
// for later and counts the blank tapes.
func TestSetupPlan(t *testing.T) {
	t.Parallel()
	a := &planned{App: fixture.Open(fixture.FreshInstall)}
	a.plan, _ = a.App.FirstPlan(t.Context())
	app := record(web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()}))
	p := open(t, serve(t, behindGate(t, app))+routes.SetupPlan())

	const order = `[...document.querySelectorAll("#setup-plan-order ol > li:not(.sortable-fallback)")].map(e => e.id.replace("setup-plan-", "")).join(" ")`
	tapes := func(id string) string {
		return fmt.Sprintf(`document.querySelector("#setup-plan-%s code")?.textContent`, id)
	}
	// What a screen reader has read out: the sentences that have changed.
	p.run(`window.read = []; new MutationObserver(all => all.forEach(m => read.push((m.target.data ?? [...m.addedNodes].map(n => n.textContent).join()).trim())))
		.observe(document.querySelector("#setup-plan [role=status]"), {childList: true, characterData: true, subtree: true})`)

	p.run(`document.querySelector("#setup-plan-photos [aria-label^='Move up']").focus()`)
	p.press(kb.Enter)
	p.waitUntil("Photos has moved", order+` === "projects-docs photos family-archive ps5 ps4 retro-games" && `+tapes("photos")+` === "tapes 2–3"`)
	if got := value[string](p, `read.filter(Boolean).join(" ")`); got != "2nd: Photos, tapes 2–3. 3rd: Family archive, tape 4." {
		t.Errorf("a screen reader reads out %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("Photos is the first", order+` === "photos projects-docs family-archive ps5 ps4 retro-games"`)
	p.press(kb.Enter) // does nothing at the top
	const focused = `document.activeElement.ariaLabel + " " + document.activeElement.ariaDisabled`
	if got := value[string](p, focused); got != "Move up, Photos true" {
		t.Errorf("the focus is on %q", got)
	}

	// The mouse takes it back to the third place.
	drop := p.drag("#setup-plan-photos .sortable-handle", "#setup-plan-family-archive .sortable-handle")
	p.waitUntil("the list shows the new order", order+` === "projects-docs family-archive photos ps5 ps4 retro-games"`)
	drop()
	p.waitUntil("Photos is where it was", order+` === "projects-docs family-archive photos ps5 ps4 retro-games" && `+tapes("photos")+` === "tapes 3–4"`)

	// Later takes PS5 out of the numbers, and the focus goes with it.
	needed := func(n string) string { return shows("#setup-plan .tiles", n+" × LTO-5") }
	p.run(`document.querySelector("#setup-plan-ps5-later").focus()`)
	p.press(" ")
	p.waitUntil("PS5 is for later", order+` === "projects-docs family-archive photos ps4 retro-games" && `+needed("8")+" && "+shows("#setup-plan .tiles", "Buy 3 more")+" && "+shows(".setup-order--later", "PS5"))
	if got := value[string](p, `document.activeElement.id + " " + document.activeElement.checked`); got != "setup-plan-ps5-later true" {
		t.Errorf("the focus is on %q", got)
	}
	// The next move does not bring it back.
	p.click("#setup-plan-retro-games [aria-label^='Move up']")
	p.waitUntil("Retro Games has moved", order+` === "projects-docs family-archive photos retro-games ps4" && `+shows(".setup-order--later", "PS5"))
	p.click("#setup-plan-ps5-later")
	p.waitUntil("PS5 is at the end", order+` === "projects-docs family-archive photos retro-games ps4 ps5" && `+needed("11")+` && !document.querySelector(".setup-order--later")`)

	p.run(`document.querySelector("#setup-plan [name=count]").select()`)
	p.press("20" + kb.Enter)
	p.waitUntil("there are enough", shows("#setup-plan-blank-notes", "Enough for the whole plan. 9 to spare."))
	if n := len(app.all("PUT " + routes.Plan())); n != 6 {
		t.Errorf("there were %d changes of the plan, want 6", n)
	}
}

// drag takes an element of a list by its handle to the place of another one. The returned
// function lets it go.
func (p *page) drag(handle, to string) (drop func()) {
	p.t.Helper()
	p.center(handle)
	_, end := p.center(to) // which can scroll the page
	x, y := p.center(handle)
	end += 10
	passed := "FOLLOWING" // how the place of the dragged element follows from the other one
	if end < y {
		end -= 20
		passed = "PRECEDING"
	}
	mouse := func(typ input.DispatchMouseEventType, y float64) {
		p.t.Helper()
		p.do("move the mouse", chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	}
	mouse(chromedp.MousePressed, y)
	for i := range 10 {
		mouse(chromedp.MouseMoved, y+(end-y)*float64(i+1)/10)
	}
	// Sortable looks where the mouse is only some times in a second.
	p.waitUntil("the element has its new place", fmt.Sprintf(`(() => {
		const entry = [...document.querySelectorAll(%q)].find(e => !e.closest(".sortable-fallback")).closest("li");
		return !!(document.querySelector(%q).closest("li").compareDocumentPosition(entry) & Node.DOCUMENT_POSITION_%s);
	})()`, handle, to, passed))
	return func() { mouse(chromedp.MouseReleased, end) }
}

const (
	planOrder = `[...document.querySelectorAll("#setup-plan-order ol > li:not(.sortable-fallback)")].map(e => e.id.replace("setup-plan-", "")).join(" ")`
	planError = `document.querySelector("#setup-plan-error").textContent`
)

// heldPlan is the plan of the sample data, whose changes get their answers when the test says so.
// The page has no news of a change by somebody else.
func heldPlan(t *testing.T) (p *page, a *planned, h *held, sent *recorder) {
	t.Helper()
	a = &planned{App: fixture.Open(fixture.FreshInstall)}
	a.plan, _ = a.App.FirstPlan(t.Context())
	sent = record(web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()}))
	h = hold(sent, "PUT "+routes.Plan())
	p = open(t, serve(t, behindGate(t, h))+routes.SetupPlan())
	p.waitUntil("the plan is there", planOrder+` === "projects-docs family-archive photos ps5 ps4 retro-games"`)
	p.do("make room for the whole list", chromedp.EmulateViewport(1280, 1400))
	p.run(`window.answers = 0; document.addEventListener("htmx:finally:request", () => answers++)`)
	return p, a, h, sent
}

func (a *planned) order() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var order []string
	for _, r := range a.plan.Order {
		order = append(order, r.Collection)
	}
	return strings.Join(order, " ")
}

func planHandle(id string) string { return "#setup-plan-" + id + " .sortable-handle" }

// TestFastChangesOfThePlan makes the next change while the request of the last one still runs, or
// before its answer is on the page. All of them hold, in their order, and nobody is told that
// somebody else has changed the plan.
func TestFastChangesOfThePlan(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do      func(p *page, next func()) // next lets one answer go and waits until it is on the page
		answers int                        // that are left for the end
		want    string
	}{
		"two drags": {func(p *page, _ func()) {
			p.drag(planHandle("projects-docs"), planHandle("photos"))()
			p.drag(planHandle("retro-games"), planHandle("ps5"))()
		}, 2, "family-archive photos projects-docs retro-games ps5 ps4"},
		"the same entry twice": {func(p *page, _ func()) {
			p.drag(planHandle("projects-docs"), planHandle("photos"))()
			p.drag(planHandle("projects-docs"), planHandle("family-archive"))()
		}, 2, "projects-docs family-archive photos ps5 ps4 retro-games"},
		"an answer during the next drag": {func(p *page, next func()) {
			p.drag(planHandle("projects-docs"), planHandle("photos"))()
			drop := p.drag(planHandle("ps5"), planHandle("retro-games"))
			next()
			drop()
		}, 1, "family-archive photos projects-docs ps4 retro-games ps5"},
		"arrows, then a drag": {func(p *page, _ func()) {
			p.run(`document.querySelector("#setup-plan-photos [aria-label^='Move up']").focus()`)
			p.press(kb.Enter)
			p.press(kb.Enter)
			p.drag(planHandle("ps5"), planHandle("retro-games"))()
		}, 3, "photos projects-docs family-archive ps4 retro-games ps5"},
		"the turn of an arrow during a drag": {func(p *page, next func()) {
			p.run(`document.querySelector("#setup-plan-photos [aria-label^='Move up']").focus()`)
			p.press(kb.Enter)
			p.press(kb.Enter)
			drop := p.drag(planHandle("ps5"), planHandle("retro-games"))
			next()
			next()
			drop()
		}, 1, "photos projects-docs family-archive ps4 retro-games ps5"},
		"a drag, then an arrow and a tick": {func(p *page, _ func()) {
			p.drag(planHandle("projects-docs"), planHandle("photos"))()
			p.click("#setup-plan-ps4 [aria-label^='Move up']")
			p.click("#setup-plan-retro-games-later")
		}, 3, "family-archive photos projects-docs ps4 ps5"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, a, h, sent := heldPlan(t)
			answered := 0
			next := func() {
				t.Helper()
				h.wait(t)
				h.letOne(t)
				answered++
				p.waitUntil("the answer is on the page", fmt.Sprintf("answers === %d", answered))
			}
			tt.do(p, next)
			// What the page shows from now on, as often as the browser paints it.
			p.run(`window.seen = []; (function look() { const now = ` + planOrder + `; if (seen.at(-1) !== now) seen.push(now); requestAnimationFrame(look) })()`)
			for range tt.answers {
				next()
			}
			p.waitUntil("the order of the server is there", planOrder+fmt.Sprintf(" === %q", tt.want))
			if got := a.order(); got != tt.want {
				t.Errorf("the server has %q, want %q", got, tt.want)
			}
			if got := value[string](p, planError); got != "" {
				t.Errorf("the page says %q", got)
			}
			if n := len(sent.all("PUT " + routes.Plan())); n != answered {
				t.Errorf("there were %d changes, want %d", n, answered)
			}
			if name != "two drags" && name != "the same entry twice" {
				return // an arrow and a tick show nothing before their answer
			}
			if got := value[string](p, `seen.join(" | ")`); got != tt.want {
				t.Errorf("the page showed %q, want only the last order", got)
			}
		})
	}
}

// TestADragThatFails refuses the first one of two fast changes, because somebody else has changed
// the plan. What was done on top of it does not happen either, and the reason stays on the page.
func TestADragThatFails(t *testing.T) {
	t.Parallel()
	for name, second := range map[string]func(*page){
		"then a drag":   func(p *page) { p.drag(planHandle("retro-games"), planHandle("ps5"))() },
		"then an arrow": func(p *page) { p.click("#setup-plan-ps4 [aria-label^='Move up']") },
		"during a drag": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, a, h, sent := heldPlan(t)
			p.expect("/plan: status 409")
			if _, err := a.ChangePlan(t.Context(), a.plan.Version, []string{"photos", "ps5", "projects-docs", "ps4", "retro-games"}, nil); err != nil {
				t.Fatal(err)
			}
			const theirs = "photos ps5 projects-docs ps4 retro-games"
			p.drag(planHandle("projects-docs"), planHandle("photos"))()
			requests, drop := 1, func() {}
			if second != nil {
				second(p)
			} else {
				p.expect("/plan: status 409")
				requests, drop = 2, p.drag(planHandle("ps5"), planHandle("retro-games"))
			}
			h.wait(t)
			h.letOne(t)
			p.waitUntil("the page says why", planError+`.includes("Somebody else has changed the plan")`)
			close(h.release)
			drop()
			p.waitUntil("the page has the plan of the other one", planOrder+fmt.Sprintf(" === %q && !document.querySelector('#setup-plan .htmx-request') && answers >= 2", theirs))
			if got := value[string](p, planError); got == "" {
				t.Error("the reason is gone")
			}
			if got, n := a.order(), len(sent.all("PUT "+routes.Plan())); got != theirs || n != requests {
				t.Errorf("the server has %q after %d changes, want %q after %d", got, n, theirs, requests)
			}
			// The next one goes on from there.
			p.click("#setup-plan-ps5 [aria-label^='Move up']")
			p.waitUntil("the next change works", planOrder+` === "ps5 photos projects-docs ps4 retro-games" && `+planError+` === ""`)
		})
	}
}

// TestATickBehindADragThatFails: a tick does not depend on the order, so it counts. But its success
// does not take away the reason why the drag has failed.
func TestATickBehindADragThatFails(t *testing.T) {
	t.Parallel()
	p, a, h, _ := heldPlan(t)
	p.expect("/plan: status 409")
	if _, err := a.ChangePlan(t.Context(), a.plan.Version, []string{"photos", "ps5", "projects-docs", "ps4", "retro-games"}, nil); err != nil {
		t.Fatal(err)
	}
	p.drag(planHandle("projects-docs"), planHandle("photos"))()
	p.click("#setup-plan-ps4-later")
	h.wait(t)
	close(h.release)
	const want = "photos ps5 projects-docs retro-games"
	p.waitUntil("both have their answers", "answers === 2 && "+planOrder+fmt.Sprintf(" === %q", want))
	if got := a.order(); got != want {
		t.Errorf("the server has %q, want %q", got, want)
	}
	if got := value[string](p, planError); !strings.Contains(got, "Somebody else has changed the plan") {
		t.Errorf("the page says %q", got)
	}
}

// TestPlanInTwoTabs changes the plan of the real application in one tab. Another one follows
// by itself. A third one, whose stream is silent, still shows the old plan: its change is
// refused, and it gets the new plan without being loaded again.
func TestPlanInTwoTabs(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	for _, name := range []string{"Films", "Music", "Photos"} {
		n.put(name + "/a")
		if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: new(collection.Archive)}, []collection.NewFolder{{Path: filepath.Join(n.root, name), IncludeSubfolders: true}}); err != nil {
			t.Fatal(err)
		}
	}
	pages := behindGate(t, web.Routes(n.log, n.app, n.bus, nil))
	url := serve(t, pages) + routes.SetupPlan()
	silent := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		pages.ServeHTTP(w, r)
	})) + routes.SetupPlan()
	first, second, third := open(t, url), open(t, url), open(t, silent)
	order := func(want string) string {
		return `[...document.querySelectorAll("#setup-plan-order ol > li:not(.sortable-fallback)")].map(e => e.id.replace("setup-plan-", "")).join(" ") === "` + want + `"`
	}
	free := ` && !document.querySelector("#setup-plan .htmx-request")`

	// Nobody has counted the files yet. The button is on the page.
	first.waitUntil("the plan is there", order("films music photos")+" && "+shows("#setup-plan .box--info", "Films, Music and Photos"))
	second.run(`document.querySelector("#setup-plan [name=count]").select()`)
	second.press("1")
	first.click("#setup-plan .box--info button")
	const scanned = `!document.querySelector("#setup-plan .box--info") && document.querySelector("#setup-plan-films .hint").textContent.startsWith("7 B")`
	first.waitUntil("the files are counted", scanned)
	second.waitUntil("the second tab has the numbers too", scanned)
	if got := value[string](second, `document.activeElement.name + document.activeElement.value`); got != "count1" {
		t.Errorf("the number that somebody types is %q after a scan", got)
	}

	// The second tab changes the plan while somebody drags in the first one. That one has not
	// seen it, so it is told.
	first.expect("/plan: status 409")
	drop := first.drag("#setup-plan-music .sortable-handle", "#setup-plan-photos .sortable-handle")
	second.click("#setup-plan-photos [aria-label^='Move up']")
	second.waitUntil("Photos has moved", order("films photos music"))
	second.click("#setup-plan-photos [aria-label^='Move up']")
	second.waitUntil("Photos is the first", order("photos films music"))
	second.run(`[...document.querySelectorAll("#setup-plan button")].find(b => b.textContent.includes("Reset to our order")).click()`)
	second.waitUntil("everything is as suggested", order("films music photos"))
	second.click("#setup-plan-music [aria-label^='Move up']")
	second.waitUntil("Music is the first", order("music films photos"))
	first.waitUntil("the first tab has heard of it", `document.querySelector("#setup-plan [role=status]").textContent.includes("1st: Music")`)
	drop()
	first.waitUntil("it gets the new plan, and the reason", order("music films photos")+" && "+shows("#setup-plan-error", "Somebody else has changed the plan in the meantime")+free)
	second.run(`[...document.querySelectorAll("#setup-plan button")].find(b => b.textContent.includes("Reset to our order")).click()`)
	first.waitUntil("everything is as suggested again", order("films music photos")+free)

	drop = first.drag("#setup-plan-music .sortable-handle", "#setup-plan-photos .sortable-handle")
	first.waitUntil("the list shows the new order", order("films photos music"))
	drop()
	first.waitUntil("Music has moved", order("films photos music")+` && document.querySelector("#setup-plan-music .setup-place").textContent === "3"`+free)
	first.click("#setup-plan-films-later")
	first.waitUntil("Films is for later", order("photos music")+" && "+shows(".setup-order--later", "Films")+free)
	second.waitUntil("the second tab follows", order("photos music")+" && "+shows(".setup-order--later", "Films"))

	third.expect("/plan: status 409")
	third.waitUntil("the third tab knows nothing of it", order("films music photos"))
	third.click("#setup-plan-music [aria-label^='Move up']")
	third.waitUntil("it gets the new plan, and the reason", order("photos music")+" && "+shows("#setup-plan-error", "Somebody else has changed the plan in the meantime")+free)
	third.click("#setup-plan-music [aria-label^='Move up']")
	third.waitUntil("now it can change it", order("music photos")+` && document.querySelector("#setup-plan-error").textContent === ""`+free)
	third.do("load the page again", chromedp.Reload())
	third.waitUntil("the order is stored", order("music photos")+" && "+shows(".setup-order--later", "Films"))

	second.run(`[...document.querySelectorAll("#setup-plan button")].find(b => b.textContent.includes("Reset to our order")).click()`)
	second.waitUntil("everything is as suggested", order("films music photos")+` && !document.querySelector(".setup-order--later")`)
	if c, err := n.app.Collection(t.Context(), "films"); err != nil || c.State != collection.Active {
		t.Errorf("Films is %+v, %v", c, err)
	}
}

// TestSetupPlanInDemoMode does what demo mode refuses. The page must not show a plan that
// nobody has.
func TestSetupPlanInDemoMode(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.FreshInstall, routes.SetupPlan()))
	p.expect("/plan: status 409")
	p.expect("/inventory/blank-tapes: status 409")

	p.click("#setup-plan-ps4-later")
	p.waitUntil("the tick is gone, with the reason", shows("#setup-plan-error", "nothing happens")+` && !document.querySelector("#setup-plan-ps4-later").checked`)
	p.run(`document.querySelector("#setup-plan [name=count]").select()`)
	p.press("20" + kb.Enter)
	p.waitUntil("the number is the old one", `document.querySelector("#setup-plan [name=count]").value === "6"`)
}

// setupSite is the real application with a storage folder that has a small file, and with
// the simulated drive, which is connected when find is called.
func setupSite(t *testing.T) (site string, a *app.App, sim *simulator.Simulator, find func()) {
	t.Helper()
	return setupSiteOf(t, nil)
}

// setupSiteOf is setupSite. With a hub, it has the drives of other computers only.
func setupSiteOf(t *testing.T, hub *remote.Hub) (site string, a *app.App, sim *simulator.Simulator, find func()) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	sim, err := simulator.Open(t.TempDir())
	must(err)
	source := sim.Find
	if hub != nil {
		hub.Tell(func() { bus.Publish(events.DriveUpdated{}) })
		source = hub.Drives
	}
	registry, err := drives.Open(t.Context(), log, st, bus, source)
	must(err)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(t.Context(), cfg, st)
	must(err)
	engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	tapes := library.New(st, bus, current)
	engine.Register(selftest.Name, selftest.New(registry, blanktape.New(st, tapes, registry)))
	must(engine.Start(t.Context()))
	t.Cleanup(engine.Stop)
	root := t.TempDir()
	must(os.WriteFile(filepath.Join(root, "readme.txt"), []byte("hello"), 0o644))
	folders := storage.New(storage.Config{Root: root, Data: cfg.DataDir.Value, Staging: root + "-none", Log: log, Bus: bus})
	a = app.New(log, st, registry, engine, app.Versions{})
	if hub != nil {
		a.UseDriveAgents(hub)
	}
	a.UseSettings(current)
	a.UseLibrary(tapes)
	a.UseStorage(folders, current.Get)
	a.UseFlows(buffer.New(log, st, bus, nil))
	a.UseSetup(setuptest.Done(t, st, bus))
	ctx, stop := context.WithCancel(t.Context())
	var running sync.WaitGroup
	running.Go(func() { folders.Run(ctx) })
	t.Cleanup(func() { stop(); waitForEnd(t, "the folders and the drives", &running) })
	return serve(t, behindGate(t, web.Routes(log, a, bus, sim))), a, sim, func() { running.Go(func() { registry.Run(ctx) }) }
}

// TestSetupDrive opens the page without a drive. Everything after that changes by itself
// while it is open: the drive appears, its test asks for a blank tape, asks about one
// with data, and is cancelled.
func TestSetupDrive(t *testing.T) {
	t.Parallel()
	site, _, sim, find := setupSite(t)
	p := open(t, site+routes.Setup())
	p.waitUntil("there is help", shows("#setup-drive-checks", "No tape drive found")+` && !document.querySelector("#setup-drive-tests button")`)

	find()
	p.waitUntil("the drive is there", shows("#setup-drive-summary", "found one drive")+" && "+shows("#setup-drive-checks", "SIMULATOR")+` && !document.querySelector("#setup-drive-checks ol")`)
	p.run(`document.querySelector("#setup-drive-tests button").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the test asks for a tape", shows("#setup-drive-tests", "Insert a blank LTO-5 tape."))

	// The wrong tape, in the panel of the simulated drive.
	panel := open(t, site+routes.DevDrive())
	panel.run(`document.querySelector("[name=kind]").value = "volume"`)
	panel.click(`form[action="` + routes.DevDriveTapes() + `"] button`)
	panel.waitUntil("the tape is there", shows("tbody", "tape-1"))
	panel.click(`form[action="` + routes.DevDriveInsert() + `"] button`)
	p.waitUntil("the test asks about the tape", shows("#setup-drive-tests", "is not blank. It is not in the catalog. Type ERASE to erase it")+
		` && document.querySelector("#setup-drive-tests a[href$='/insert-tape']")`)
	link := value[string](p, `document.querySelector("#setup-drive-tests a[href$='/insert-tape']").getAttribute("href")`)
	insert := open(t, site+link)
	insert.waitUntil("the page about the tape says what is wrong, and names the tape", shows(".insert-wrong", "not in your catalog")+" && "+shows(".insert-erase", "To erase the tape “BACKUP”")+" && "+shows(".insert-erase button", "Erase “BACKUP” and use it"))
	if tapes := sim.State().Tapes; len(tapes) != 1 || tapes[0].Content != tape.ContentVolume {
		t.Errorf("the tape is %+v", tapes)
	}

	// Nothing was written, so there is nothing to ask about.
	p.run(`[...document.querySelectorAll("#setup-drive-tests button")].find(b => b.textContent.includes("Cancel test")).click()`)
	p.waitUntil("the test is cancelled", shows("#setup-drive-tests", "Cancelled")+" && "+shows("#setup-drive-tests", "Run again"))
}

// TestSetupDriveInAnotherComputer has the first step open while the computer with the drive connects
// without one, gets its drive, and is switched off. Nobody loads the page again.
func TestSetupDriveInAnotherComputer(t *testing.T) {
	t.Parallel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hub := remote.NewHub(remote.HubOptions{Log: slog.New(slog.NewTextHandler(t.Output(), nil)), Valid: func(context.Context, string) error { return nil }})
	t.Cleanup(hub.Close)
	site, _, _, find := setupSiteOf(t, hub)
	find()
	wide, phone := open(t, site+routes.Setup()), openSized(t, site+routes.Setup(), 390, 844)
	both := func(what, expression string) {
		t.Helper()
		for _, p := range []*page{wide, phone} {
			p.waitUntil(what, expression)
		}
		phone.run(`for (const d of document.querySelectorAll("details")) d.open = true`)
		if got := value[string](phone, tooWide) + value[string](phone, tooSmall); got != "" {
			t.Errorf("when %s, on a phone: %s", what, got)
		}
	}
	const (
		checks = "#setup-drive-checks"
		row    = "#setup-drive-checks-computer-1"
	)
	both("both ways are there", shows(checks, "No tape drive found")+` && document.querySelectorAll(".setup-way > summary").length === 2 && !document.querySelector("`+row+`")`)
	wide.click("#setup-drive-elsewhere > summary")
	wide.waitUntil("the way to the token is open", `document.querySelector("#setup-drive-elsewhere a[href='`+routes.SettingsAccess()+`']").checkVisibility()`)

	shelf, err := fake.Open(t.TempDir())
	must(err)
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: fake.Instant})
	must(err)
	var cabled atomic.Bool
	agent := remote.NewAgent(remote.AgentOptions{
		Log: slog.New(slog.DiscardHandler), Computer: remote.Computer{Name: "workshop", LTFS: "2.4.9.0"},
		Drives: func(context.Context) ([]tape.Drive, error) {
			if !cabled.Load() {
				return nil, nil
			}
			return []tape.Drive{drive}, nil
		},
	})
	t.Cleanup(func() { agent.Shutdown(context.Background()) })
	main, other := net.Pipe()
	go func() { _ = agent.Serve(other) }()
	must(hub.Accept(t.Context(), remote.Arrival{Token: "1", Name: "Workshop drive", Upgrade: remote.Upgrade}, func() (net.Conn, error) { return main, nil }))
	both("the computer is there, without a drive", shows(row, "workshop is connected")+" && "+shows(checks, "workshop is connected, but has no tape drive yet")+
		" && !"+shows(checks, "No tape drive found")+" && "+shows("#setup-drive-summary", "workshop is connected"))

	cabled.Store(true)
	both("its drive is there", shows(row, "Its tape drive is")+" && "+shows("#setup-drive-summary", "found one drive")+` && !document.querySelector(".setup-way")`)

	agent.Shutdown(t.Context())
	both("the computer is off", shows(row, "workshop is not connected")+" && "+shows(checks, "The drive is in workshop, which is not connected."))
}

// TestSetupStorage has a check that somebody else has started, whose result comes with the
// events, and one of its own.
func TestSetupStorage(t *testing.T) {
	t.Parallel()
	site, a, _, _ := setupSite(t)
	p := open(t, site+routes.SetupStorage())
	p.waitUntil("nothing is measured yet", shows("#setup-storage-mounts td:nth-of-type(4)", "not measured")+" && "+shows("#setup-storage-notes", "does not exist"))
	if _, err := a.CheckStorage(t.Context()); err != nil {
		t.Fatal(err)
	}
	const answered = `document.querySelector("#setup-storage-mounts").dataset.old === undefined`
	over := shows("#setup-storage-mounts td:nth-of-type(4)", "too little data to tell") + " && " + shows("#setup-storage-mounts button", "Check again")
	p.waitUntil("the check is over", over)
	p.run(`document.querySelector("#setup-storage-mounts").dataset.old = "yes"`) // the answer takes it away
	p.click("#setup-storage-mounts button")
	p.waitUntil("the second check is over", answered+" && "+over)

	p.run(`window.copied = []; navigator.clipboard.writeText = async text => { copied.push(text) }`)
	p.click("[data-copy]")
	p.waitUntil("the example is copied", `copied.length === 1 && copied[0] === document.querySelector(".settings-copy pre").textContent && copied[0].startsWith("services:")`)
}
