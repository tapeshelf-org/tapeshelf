package browser

import (
	"log/slog"
	"slices"
	"strconv"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/screenshots"
)

// resize gives the window another width. It returns when the page has that width, and
// when our own scripts have seen it.
func (p *page) resize(width int) {
	p.t.Helper()
	p.do("change the width of the window", chromedp.EmulateViewport(int64(width), 844))
	p.waitUntil("the page is "+strconv.Itoa(width)+" px wide", `innerWidth === `+strconv.Itoa(width))
	p.run(`new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))`)
}

// tooWide says how wide the page is and which elements are the cause, or "" if it fits into
// the window. What is in a box that scrolls by itself is fine.
const tooWide = `(() => {
	if (document.documentElement.scrollWidth <= innerWidth) return "";
	const cut = e => e && (getComputedStyle(e).overflowX !== "visible" || cut(e.parentElement));
	return document.documentElement.scrollWidth + " px: " + [...document.body.querySelectorAll("*")]
		.filter(e => e.getBoundingClientRect().right > innerWidth && !cut(e.parentElement))
		.map(e => e.tagName.toLowerCase() + (e.id && "#" + e.id) + [...e.classList].map(c => "." + c).join("")).slice(0, 8).join(", ");
})()`

// TestEveryPageFitsAPhone opens every screen of the list for make screenshots, also with
// everything that can be unfolded. A new screen is in that list, so it needs no test of its
// own for this.
func TestEveryPageFitsAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))
	const tabs = 4
	for part := range slices.Chunk(screenshots.Screens, (len(screenshots.Screens)+tabs-1)/tabs) {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			p := openSized(t, server+part[0].URL, 390, 844)
			for i, screen := range part {
				if i > 0 {
					p.resize(390)
					if err := p.tab.Open(server + screen.URL); err != nil {
						t.Fatal(err)
					}
				}
				p.run(`for (const d of document.querySelectorAll("details")) d.open = true`)
				for _, width := range []int{390, 320} {
					if width != 390 {
						p.resize(width)
					}
					if got := value[string](p, tooWide); got != "" {
						t.Errorf("%s in a window of %d px is %s", screen.URL, width, got)
					}
				}
			}
		})
	}
}

// TestTheMenuOnAPhone looks at the menu on both sides of the width where it changes its
// place.
func TestTheMenuOnAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, server+demo.URL(fixture.Everyday, routes.Jobs()), 390, 844)

	// What is wrong with the menu above the page.
	const above = `(() => {
		const at = s => document.querySelector(s).getBoundingClientRect(), wrong = [];
		if (at(".sidebar").width !== innerWidth) wrong.push("it is " + at(".sidebar").width + " px wide");
		if (at(".sidebar .demo").top > 160) wrong.push("its links end at " + at(".sidebar .demo").top + " px");
		if (at("h1").top > 300) wrong.push("the page begins at " + at("h1").top + " px");
		for (const a of document.querySelectorAll(".sidebar a")) {
			const r = a.getBoundingClientRect();
			if (r.height < 44 || !a.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2))) wrong.push("a thumb misses " + a.textContent);
		}
		return wrong.join(", ");
	})()`
	for _, width := range []int{320, 390, 400, 600, 779} {
		p.resize(width)
		if got := value[string](p, above); got != "" {
			t.Errorf("the menu in a window of %d px: %s", width, got)
		}
	}
	if got := value[string](p, `document.querySelector(".sidebar [aria-current=page]").textContent`); got != "Jobs 1" {
		t.Errorf("the current entry is %q", got)
	}
	p.resize(780)
	if !value[bool](p, `document.querySelector("main").getBoundingClientRect().left === document.querySelector(".sidebar").getBoundingClientRect().right`) {
		t.Error("in a window of 780 px, the menu is not next to the page")
	}
	if got := value[string](p, tooWide); got != "" {
		t.Errorf("in a window of 780 px, the page is %s", got)
	}

	// The menu needs no script, only the order of its links.
	p.resize(390)
	p.run(`document.querySelector(".sidebar a").focus()`)
	p.press("\t")
	p.press("\r")
	p.waitUntil("the keyboard leads to another page", `location.pathname.endsWith("/collections") && document.querySelector(".sidebar [aria-current=page]").textContent.trim() === "Collections"`)
}
