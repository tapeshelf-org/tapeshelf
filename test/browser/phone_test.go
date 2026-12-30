package browser

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/browser/screenshots"
)

// resize gives the window another width and a touch screen. It returns when the page has
// that width, and when our own scripts have seen it.
func (p *page) resize(width int) {
	p.t.Helper()
	p.do("change the width of the window", chromedp.EmulateViewport(int64(width), 844, chromedp.EmulateTouch))
	p.waitUntil("the page is "+strconv.Itoa(width)+" px wide", `innerWidth === `+strconv.Itoa(width))
	p.run(`new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))`)
}

// widen gives the window another width, without a touch screen.
func (p *page) widen(width int) {
	p.t.Helper()
	p.do("change the width of the window", chromedp.EmulateViewport(int64(width), 844))
	p.waitUntil("the page is "+strconv.Itoa(width)+" px wide", `innerWidth === `+strconv.Itoa(width))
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

// tooSmall lists the controls of the page that a thumb misses: what reacts is less than
// 44 px high, or less than 44 px wide if it is not a link with a short text. It asks the
// browser what is at the points around the middle of the control, so the empty space around
// a checkbox counts, and what another control covers does not.
//
// A link inside running text is the only exception. It has the height of its line, and the
// next line can have a link too.
const tooSmall = `(() => {
	const thumb = 44, small = [], dialog = document.querySelector("dialog:modal");
	const controls = "a[href], button, summary, select, textarea, input:not([type=hidden]), .tree-row";
	const inText = e => {
		let block = e.parentElement;
		while (getComputedStyle(block).display === "inline") block = block.parentElement;
		return e.matches("a:not(.btn)") && getComputedStyle(e).display === "inline" && /\p{L}/u.test(block.textContent.replace(e.textContent, ""));
	};
	for (const e of (dialog ?? document.querySelector("main")).querySelectorAll(controls)) {
		// What unfolds may cover the controls next to it, so only what leads to this one is open.
		for (const d of document.querySelectorAll("details")) d.open = d.contains(e);
		if (!e.checkVisibility({visibilityProperty: true}) || e.closest("[aria-hidden=true]") || inText(e)) continue;
		e.scrollIntoView({block: "center", inline: "center"});
		const box = e.getClientRects()[0], x = box.x + box.width / 2, y = box.y + box.height / 2;
		const labels = /^(checkbox|radio)$/.test(e.type) ? [...e.labels] : [];
		const reacts = at => at && (e.contains(at) || labels.some(l => l.contains(at)) && !at.closest(controls));
		const reach = (dx, dy) => {
			let n = 0;
			while (n < thumb && reacts(document.elementFromPoint(x + dx * n, y + dy * n))) n++;
			return n;
		};
		const width = reach(-1, 0) + reach(1, 0), height = reach(0, -1) + reach(0, 1);
		if (height < thumb || width < thumb && !e.matches("a:not(.btn)"))
			small.push(e.tagName.toLowerCase() + [...e.classList].map(c => "." + c).join("") + " " + JSON.stringify((e.ariaLabel || e.name || e.textContent).trim()) + " is " + width + " x " + height + " px");
	}
	return small.join("\n");
})()`

// cutLists says which lists are wider than their box, so that somebody has to scroll sideways to see the
// end of a row, or "" if none is.
const cutLists = `[...document.querySelectorAll(".table-scroll")].filter(e => e.scrollWidth > e.clientWidth)
	.map(e => [...e.querySelectorAll("thead th")].map(h => h.textContent.trim()).join(" ") + ": " + (e.scrollWidth - e.clientWidth) + " px too wide").join(", ")`

// TestListsAreWhole looks at the lists with a status or a button at the end of each row, in the windows
// between a phone and a large screen. TestEveryPageFitsAPhone looks at all lists at 1300 px.
func TestListsAreWhole(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	for _, page := range []string{
		routes.Tapes(), routes.TapesWith(routes.TapesView{Tape: "T101"}), routes.Drives(), routes.SettingsCatalog(), routes.CollectionFiles("ps5"), routes.Snapshots("projects-docs"),
	} {
		p := openSized(t, server+demo.URL(fixture.Everyday, page), 1440, 844)
		// On both sides of the widths where the layout changes, and where a list has the least room.
		for _, width := range []int{1440, 1361, 1360, 1300, 1270, 1262, 1242, 1101, 1100, 1000, 901} {
			p.widen(width)
			if got := value[string](p, `document.querySelector(".table-scroll") ? `+cutLists+` : "no list"`); got != "" {
				t.Errorf("%s in a window of %d px has %s", page, width, got)
			}
		}
	}
}

// TestEveryPageFitsAPhone opens every screen of the list for make screenshots on two phones
// and a tablet, also with everything that can be unfolded. A new screen is in that list, so
// it needs no test of its own for this.
func TestEveryPageFitsAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))
	const tabs = 4
	for part := range slices.Chunk(screenshots.Screens, (len(screenshots.Screens)+tabs-1)/tabs) {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			p := openSized(t, server+part[0].URL, 390, 844)
			for _, screen := range part {
				// The first page comes again too, because it has to be a touch screen from its
				// beginning: the grid of photos looks at that only once.
				p.resize(390)
				if err := p.tab.Open(server + screen.URL); err != nil {
					t.Fatal(err)
				}
				p.waitUntil("everything is there", there)
				for _, width := range []int{390, 320, 1024} { // the tablet has the layout of a desktop
					if width != 390 {
						p.resize(width)
					}
					p.run(`for (const d of document.querySelectorAll("details")) d.open = true`)
					if got := value[string](p, tooWide); got != "" {
						t.Errorf("%s in a window of %d px is %s", screen.URL, width, got)
					}
					if got := value[string](p, tooSmall); got != "" {
						t.Errorf("%s in a window of %d px is hard to touch:\n%s", screen.URL, width, got)
					}
				}
				p.widen(1300) // beside the details, a list has the least room here
				if got := value[string](p, cutLists); got != "" {
					t.Errorf("%s in a window of 1300 px has %s", screen.URL, got)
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
			// The links to the scenarios are a row that scrolls sideways.
			a.scrollIntoView({block: "nearest", inline: "nearest"});
			const r = a.getBoundingClientRect();
			if (r.height < 44 || !a.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2))) wrong.push("a thumb misses " + a.textContent);
		}
		document.querySelector(".demo-links").scrollLeft = 0;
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

// The compact search puts its first hit in sight; without scripts it still has a submit button.
func TestFindAndRestoreOnAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	address := server + demo.URL(fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomb"}))
	p := openSized(t, address, 390, 844)
	for _, width := range []int{390, 320} {
		p.resize(width)
		if value[bool](p, `document.querySelector(".header-text p").checkVisibility()`) {
			t.Errorf("at %d px the introduction is visible", width)
		}
		if !value[bool](p, `(() => {
			const collection = document.querySelector('.restore-search [name="collection"]').getBoundingClientRect();
			const include = document.querySelector('.restore-search [name="include"]').getBoundingClientRect();
			return Math.abs(collection.top - include.top) < 1 && collection.right <= include.left && collection.width > 0 && include.width > 0;
		})()`) {
			t.Errorf("at %d px the two menus are not side by side", width)
		}
		if !value[bool](p, `(() => {
			const hit = document.querySelector(".found-card"), r = hit.getBoundingClientRect();
			return scrollY === 0 && r.top >= 0 && r.bottom <= innerHeight && hit.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
		})()`) {
			t.Errorf("at %d px the first hit is not in sight without scrolling", width)
		}
		if value[bool](p, `document.querySelector(".restore-search-button button").checkVisibility()`) {
			t.Errorf("at %d px Search is visible with scripts", width)
		}
	}
	// Disable page scripts before navigating. DevTools can still inspect the rendered page.
	p.do("disable scripts", chromedp.Func(func(ctx context.Context, target *chromedp.Target) error {
		_, err := cdp.Call(ctx, target, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: true})
		return err
	}))
	if err := p.tab.Open(address); err != nil {
		t.Fatal(err)
	}
	if !value[bool](p, `document.querySelector('.restore-search-button button[type="submit"]').checkVisibility()`) {
		t.Error("without scripts a phone has no Search button to submit the form")
	}
}
