package browser

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestSnapshots uses the page with the keyboard: a snapshot from the table, a folder, and
// on to the page Restore. In between, something changes on the server.
func TestSnapshots(t *testing.T) {
	t.Parallel()
	pages := demo.New(slog.New(slog.DiscardHandler), false)
	p := openSized(t, serve(t, behindGate(t, pages))+demo.URL(fixture.Everyday, routes.Snapshots("projects-docs")), 390, 844)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}

	p.run(`document.querySelector("#snapshots-row-1 a").focus()`)
	p.press(kb.Enter)
	p.waitUntil("the snapshot is chosen", `document.querySelector("#snapshots-restore select")?.value === "2026-03-31T01:00:00Z" && location.hash === "#snapshots-restore"`)

	p.run(`document.querySelector("#snapshots-restore-path").select()`)
	p.press("/storage/docs/contracts/")
	// What the event stream sends after any change.
	p.run(`document.querySelector("#snapshots-T009 h2").textContent = "old"`)
	p.swap(`<hx-partial hx-target="#snapshots-changed" hx-swap="outerMorph"><div id="snapshots-changed" hidden></div></hx-partial>`)
	p.waitUntil("the page has loaded itself again", `document.querySelector("#snapshots-T009 h2").textContent === "Projects & docs Vol. 1"`)
	if typed := value[string](p, `document.activeElement.value`); typed != "/storage/docs/contracts/" {
		t.Errorf("the field has %q", typed)
	}

	p.press(kb.Enter)
	p.do("wait for the page Restore", chromedp.WaitNotPresent(chromedp.CSS("#snapshots-restore")))
	got := value[string](p, `decodeURIComponent(location.pathname + location.search)`)
	if want := "/demo/everyday/restore?collection=projects-docs&as_of=2026-03-31T01:00:00Z&path=/storage/docs/contracts/&to=/storage/restore/"; !strings.HasPrefix(got, want) {
		t.Errorf("the form leads to %s, want %s", got, want)
	}
}
