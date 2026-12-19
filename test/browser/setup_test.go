package browser

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// planned is the sample data with a plan that can be changed, as the application will do
// it. The actions do not exist yet, so ServeHTTP answers them in their place.
type planned struct {
	*fixture.App
	pages http.Handler

	mu   sync.Mutex
	plan app.FirstPlan
}

func (a *planned) FirstPlan(context.Context) (app.FirstPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.plan, nil
}

func (a *planned) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPut && r.URL.Path == routes.Plan():
		r.ParseForm()
		a.change(r.PostForm["item"], r.PostForm["later"], r.PostForm.Get("move"))
	case r.Method == http.MethodPut && r.URL.Path == routes.BlankTapes():
		a.mu.Lock()
		a.plan.Blank, _ = strconv.Atoi(r.PostFormValue("count"))
		a.mu.Unlock()
	default:
		a.pages.ServeHTTP(w, r)
		return
	}
	answer := r.Clone(r.Context())
	answer.Method, answer.URL.Path = http.MethodGet, routes.Fragment("setup-plan")
	a.pages.ServeHTTP(w, answer)
}

// change takes the fields of the form: what is ticked or missing is for later.
func (a *planned) change(items, later []string, move string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items = slices.DeleteFunc(items, func(id string) bool { return slices.Contains(later, id) })
	if to, id, ok := strings.Cut(move, ":"); ok {
		i := slices.Index(items, id)
		j := i + map[string]int{"up": -1, "down": 1}[to]
		items[i], items[j] = items[j], items[i]
	}
	place := func(r app.FirstPlanRow) int { return slices.Index(items, r.Collection) }
	all := slices.Concat(a.plan.Order, a.plan.Later)
	a.plan.Order, a.plan.Later, a.plan.Suggested = nil, nil, false
	for _, r := range all {
		if place(r) < 0 {
			a.plan.Later = append(a.plan.Later, r)
		} else {
			a.plan.Order = append(a.plan.Order, r)
		}
	}
	slices.SortFunc(a.plan.Order, func(x, y app.FirstPlanRow) int { return place(x) - place(y) })
}

// TestSetupPlan changes the order with the arrows and with the mouse, keeps a collection
// for later and counts the blank tapes.
func TestSetupPlan(t *testing.T) {
	t.Parallel()
	a := &planned{App: fixture.Open(fixture.FreshInstall)}
	a.plan, _ = a.App.FirstPlan(t.Context())
	a.pages = web.DemoRoutes(slog.New(slog.DiscardHandler), web.Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()})
	app := record(a)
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
	x, y := p.center("#setup-plan-photos .sortable-handle")
	_, down := p.center("#setup-plan-family-archive .sortable-handle")
	mouse := func(typ input.DispatchMouseEventType, y float64) {
		t.Helper()
		p.do("move the mouse", chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
	}
	mouse(chromedp.MousePressed, y)
	for i := range 10 {
		mouse(chromedp.MouseMoved, y+(down-y+10)*float64(i+1)/10)
	}
	p.waitUntil("the list shows the new order", order+` === "projects-docs family-archive photos ps5 ps4 retro-games"`)
	mouse(chromedp.MouseReleased, down+10)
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
	p.waitUntil("there are enough", shows("#setup-plan-blank-note", "Enough for the whole plan. 9 to spare."))
	if n := len(app.all("PUT " + routes.Plan())); n != 6 {
		t.Errorf("there were %d changes of the plan, want 6", n)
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

// TestThePlanFitsAPhone looks for anything that is wider than the window.
func TestThePlanFitsAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	for _, url := range []string{routes.SetupPlan(), routes.Overview()} {
		p := openSized(t, server+demo.URL(fixture.FreshInstall, url), 390, 844)
		if got := value[int](p, `document.documentElement.scrollWidth`); got > 390 {
			t.Errorf("%s is %d px wide", url, got)
		}
	}
}
