package browser

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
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

// TestTheFirstTapeOnOverview looks at the page while a real job writes the first tape. The
// percentage moves, the end of the job ends the first day, and whoever types meanwhile notices
// nothing.
func TestTheFirstTapeOnOverview(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	// Only writing takes time: the whole tape would take about ten seconds.
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 1_000_000})
	must(err)
	drive.SlowWrites(1000)
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 40_000_000})
	must(err)
	must(drive.Insert(blank))

	n := newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil })
	folders := []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}
	_, err = n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive)}, folders)
	must(err)
	must(os.WriteFile(filepath.Join(n.root, "work", "film.mkv"), make([]byte, 20_000_000), 0o600))
	n.write()

	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.Overview())
	const row, search = "#overview-collections-films", `document.querySelector("main [type=search]")`
	p.waitUntil("the scan has found the film, and the drive its tape",
		shows(row, "begins by itself when")+" && "+shows("#overview-drives", "Blank tape")+" && "+shows("#overview-first-day", "Start tape 1"))
	p.run(`window.before = true; ` + search + `.focus()`)
	p.press("holi")

	_, err = n.app.ArchiveCollection(access.With(t.Context(), accesstest.Owner), "films", true)
	must(err)
	n.work()
	percent := `Number(document.querySelector("` + row + `")?.textContent.match(/Writing now · (\d+)%/)?.[1] ?? -1)`
	p.waitUntil("the row says how far the job is", percent+" > 0")
	first := value[int](p, percent)
	p.waitUntil("the percentage moves", percent+" > "+format.Count(first))
	p.press("day")
	drive.SlowWrites(1)
	p.waitUntil("the everyday page is there", `!document.querySelector("#overview-first-day .box") && `+shows("#overview-tiles", "Only one copy")+" && "+
		shows("#overview-tiles", "20 MB")+" && "+shows("#overview-status", "1 tape"))
	p.waitUntil("the job has ended", shows(row, "Nothing to add")+" && "+shows(row, "T001")+" && "+shows("#overview-drives", "Idle"))
	if got := value[string](p, `[window.before, document.activeElement === `+search+`, `+search+`.value].join()`); got != "true,true,holiday" {
		t.Errorf("same page, focus and text: %s", got)
	}
}
