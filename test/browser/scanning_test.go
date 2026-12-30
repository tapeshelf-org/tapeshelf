package browser

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

const scanBox = "#collections-scan"

// TestARunningScan watches the first scan of a collection on every page that has its numbers. None says
// that there is nothing, and all fill in by themselves when it ends.
func TestARunningScan(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	n.put("work/a/film.mkv", "work/b/film.mkv")
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	site := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	list, settings, plan, data := open(t, site+routes.Collections()), open(t, site+routes.CollectionSettings("films")), open(t, site+routes.SetupPlan()), open(t, site+routes.SetupData())
	pages := map[string]*page{"Collections": list, "the settings": settings, "Plan": plan, "Your data": data}
	for name, p := range pages {
		p.waitUntil("the stream of "+name+" is open", `document.body._htmx?.sse?.status === 200`)
		p.run(`window.same = true`)
	}
	const card = "#collections-list-films"
	list.waitUntil("nobody has scanned it", shows(card, "Not scanned yet"))

	release := n.reads.hold("work/b")
	list.click(scanBox + " button")
	list.waitUntil("the card says that a scan runs", shows(card, "Being scanned"))
	for _, p := range []*page{list, settings, plan} {
		p.waitUntil("the box has the folder", shows(scanBox, "work/b"))
		p.waitUntil("the box has the number", shows(scanBox, "1 file · "))
	}
	data.waitUntil("the box of the setup has the folder", shows("#setup-data-scan", "work/b")+" && "+shows("#setup-data-scan", "1 file · "))
	settings.waitUntil("the folder is being scanned", shows("main", "being scanned"))
	plan.waitUntil("the plan counts", shows("#setup-plan-films", "being scanned"))
	if text := value[string](plan, `document.querySelector("#setup-plan .tiles").innerText`); strings.Contains(text, "0 B") || strings.Contains(text, "None") || strings.Contains(text, "Nothing") {
		t.Errorf("before the scan has ended, the plan says %q", text)
	}
	if value[bool](list, shows(card, "Nothing new")) {
		t.Error("the card says that nothing is new")
	}

	release()
	for name, p := range pages {
		if p != data {
			p.waitUntil("the box is gone on "+name, `!document.querySelector("`+scanBox+` .meter")`)
		}
	}
	list.waitUntil("the card has its numbers", shows(card, "2 items")+` && !`+shows(card, "so far"))
	settings.waitUntil("the folder has its size", `!`+shows("main", "being scanned"))
	plan.waitUntil("the plan has its numbers", shows("#setup-plan-films", "2 items")+` && !`+shows("#setup-plan .tiles", "so far"))
	data.waitUntil("the box says what was found", shows("#setup-data-scan", "2 files"))
	for name, p := range pages {
		if !value[bool](p, `window.same === true`) {
			t.Errorf("%s was loaded again", name)
		}
	}
}

// The demo shows a scan that runs, also on a phone.
func TestARunningScanInTheDemo(t *testing.T) {
	t.Parallel()
	site := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), true)))
	for _, path := range []string{routes.Collections(), routes.SetupPlan(), routes.CollectionSettings("retro-games")} {
		p := openSized(t, site+demo.URL(fixture.UsedTape, path), 390, 844)
		p.waitUntil("the box is there", shows(scanBox, "318,204 of about 538,204 files")+" && "+shows(scanBox, "/storage/games/arcade/mame"))
		if wide := value[string](p, tooWide); wide != "" {
			t.Errorf("%s: %s", path, wide)
		}
		if path == routes.Collections() {
			p.waitUntil("a job that asks keeps its words", shows("#collections-list-projects-docs", "Waiting for your decision")+" && "+shows("#collections-list-ps5", "Being scanned"))
		}
	}
}
