package browser

import (
	"log/slog"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestMigrationFollowsTheChoices goes from the new drive to the new tapes. Every choice
// changes the page and its address, but loads nothing again and keeps the focus. What was
// chosen on the first page is still there on the second one.
func TestMigrationFollowsTheChoices(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.Migration, routes.Migration()))
	p.run(`window.same = true`)

	p.run(`document.querySelector("#migration-choice-ps5").focus()`)
	p.do("choose with the keyboard", chromedp.KeyEvent("C")) // "Close Vol. 3 now, …"
	p.waitUntil("the address has the choice of PS5", `new URLSearchParams(location.search).get("choice-ps5") === "close_open"`)
	p.waitUntil("the field still has it", `document.querySelector("#migration-choice-ps5").value === "close_open"`)
	if !value[bool](p, `window.same === true && document.activeElement.id === "migration-choice-ps5"`) {
		t.Error("the page was loaded again, or the focus is lost")
	}

	p.click(`input[name="drives"][value="replace"]`)
	p.waitUntil("PS5 has no choice any more", `!document.querySelector("#migration-choice-ps5")`)
	p.waitUntil("the address has the drives", `new URLSearchParams(location.search).get("drives") === "replace"`)
	p.click(`input[name="old"][value="merge"]`)
	p.waitUntil("the footer says what is needed", shows("#migration-footer", "Needs 6 blank LTO-7 tapes by the next snapshot"))
	p.waitUntil("the address has the old tapes", `new URLSearchParams(location.search).get("old") === "merge"`)
	if !value[bool](p, `document.activeElement.value === "merge"`) {
		t.Error("the focus is lost")
	}

	p.expect("/demo/migration/migration/apply: status 409")
	p.click("#migration-footer .btn--primary")
	p.waitUntil("the error is next to the button", shows("#migration-changed-error", "This is demo data, so nothing happens."))

	p.do("go to the new tapes", chromedp.Click(chromedp.CSS(`#migration-drive a[href*="/migration/collections?"]`)))
	p.do("wait for the page", chromedp.WaitVisible(chromedp.CSS("#migration-tapes")))
	p.waitUntil("one tape after the other, because the old drive goes", `document.querySelector("#migration-from").value === "staging"`)

	p.click(`input[value="retro-games"]`)
	p.waitUntil("the design has one tape less", shows("#migration-tapes", "7 LTO-5 tapes → 3 LTO-7"))
	p.waitUntil("so has the footer", shows("#migration-footer", "Needs 3 blank LTO-7 tapes"))
	p.run(`document.querySelector('input[value="photos"]').focus()`)
	p.do("take Photos out with the keyboard", chromedp.KeyEvent(" "))
	p.waitUntil("two tapes are left", shows("#migration-footer", "Needs 2 blank LTO-7 tapes"))
	p.waitUntil("the address has the rest", `new URLSearchParams(location.search).getAll("move").join() === "ps5,ps4"`)
	if got := value[string](p, `location.search`); !value[bool](p, `new URLSearchParams(location.search).get("old") === "merge"`) {
		t.Errorf("the choices of the first page are gone: %s", got)
	}
	// The stream only says that something has changed, and the form asks for the rest. The
	// choices are in its request.
	const asked = `performance.getEntriesByType("resource").filter(e => e.name.includes("/migration/collections?")).length`
	p.run(`window.before = ` + asked + `; document.querySelector("#migration-tapes h3").textContent = "old"`)
	p.swap(`<hx-partial hx-target="#migration-changed" hx-swap="outerMorph"><div id="migration-changed" hidden></div></hx-partial>`)
	p.waitUntil("the page asks again", asked+` === window.before + 1`)
	p.waitUntil("the tapes are current", shows("#migration-tapes h3", "PS5 Vol. 1–3"))
	p.waitUntil("the choice stays", shows("#migration-footer", "Needs 2 blank LTO-7 tapes"))
}

// TestThePlanOnAPhone has every choice in sight, without moving anything to the side.
func TestThePlanOnAPhone(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, server+demo.URL(fixture.Migration, routes.Migration()), 390, 844)
	if cut := value[int](p, `[...document.querySelectorAll("#migration-drive select, #migration-drive input[type=radio], #migration-footer .btn")].filter(one => {
		const at = one.getBoundingClientRect();
		return at.width < (one.matches("select") && one.id.startsWith("migration-choice") ? 250 : 1) || at.left < 0 || at.right > innerWidth;
	}).length`); cut > 0 {
		t.Errorf("%d choices are not in sight", cut)
	}
}
