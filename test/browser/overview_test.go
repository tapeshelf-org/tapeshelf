package browser

import (
	"log/slog"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestOverview uses the page with the keyboard: the search, and a button whose answer
// appears next to it.
func TestOverview(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.Migration, routes.Overview()))
	p.expect("/dismiss: status 409")

	p.run(`document.querySelector("#overview-new-drives button:last-of-type").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the banner says that nothing happens",
		`document.querySelector("#overview-new-drives-error").textContent.includes("This is demo data, so nothing happens.")`)

	p.run(`document.querySelector("main [type=search]").focus()`)
	p.press("halo" + kb.Enter)
	p.do("wait for the search", chromedp.WaitNotPresent(chromedp.CSS("#overview-tiles")))
	if got := value[string](p, `location.pathname + location.search`); got != "/demo/migration/restore?q=halo" {
		t.Errorf("the search leads to %s", got)
	}
}
