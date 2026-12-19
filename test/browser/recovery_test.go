package browser

import (
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// safeNow is what the boxes above the two columns of a page about a tape say.
const safeNow = `[...document.querySelectorAll("section > .box h2")].map(e => e.textContent).join(" | ")`

// TestLostAndFound marks a tape of the real application as lost and finds it again. The
// page of the other tape, in a second tab, says each time what is only there.
func TestLostAndFound(t *testing.T) {
	t.Parallel()
	s := newShelf(t, nil)
	log, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), events.New()
	folders := storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})
	s.app.UseStorage(folders, nil)
	s.app.UseCollections(collection.New(s.store, bus, folders))
	made, c := catalogtest.Fill(t, s.store, 40), catalog.New(s.store)
	for _, id := range made.Tapes {
		catalogtest.WrittenAt(t, s.store, id, catalogtest.Now)
	}
	// Three files are deleted on the NAS.
	files, err := c.ItemFiles(t.Context(), 1, paging.Request{Limit: 3})
	if err != nil || len(files.Items) != 3 {
		t.Fatal(files, err)
	}
	scan, err := c.StartScan(t.Context(), catalogtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: made.Collection, Gone: []int64{files.Items[0].ID, files.Items[1].ID, files.Items[2].ID}}); err != nil {
		t.Fatal(err)
	}
	is := func(want library.Condition) {
		t.Helper()
		if one, err := s.tapes.Tape(t.Context(), "T001"); err != nil || one.Condition != want {
			t.Errorf("T001 is %s, %v", one.Condition, err)
		}
	}

	site := serve(t, behindGate(t, s.pages))
	other := open(t, site+routes.TapeLost("T002"))
	p := open(t, site+routes.TapeLost("T001"))
	const safe, alone = "Without T002, you still have everything that is on it: 40 files.", "3 of the 40 files on T002 exist nowhere else."
	if got := value[string](other, safeNow); got != safe {
		t.Errorf("at first, the page of T002 says %q", got)
	}
	// The application cannot rebuild a tape yet, so nothing offers it.
	if got := value[string](p, `[...document.querySelectorAll("#recovery-lost-T001 button")].filter(b => b.checkVisibility()).map(b => b.textContent.trim()).join()`); got != "Mark as lost" {
		t.Errorf("the buttons are %q", got)
	}
	p.click(".recovery-for-lost .btn--primary")
	p.waitUntil("the page says that the tape is lost", safeNow+`.startsWith("T001 is marked as lost")`)
	is(library.Lost)
	other.waitUntil("the files that are only on T002 are named", safeNow+` === "`+alone+`"`)

	p.click(".recovery-notice .btn")
	p.waitUntil("the tape counts again", `!`+safeNow+`.includes("marked as lost")`)
	is(library.OK)
	other.waitUntil("nothing is only on T002", safeNow+` === "`+safe+`"`)
	if got := value[string](other, `fetch(location.pathname + "/files").then(r => r.text())`); got != "" {
		t.Errorf("the list of T002 is %q", got)
	}
}

// TestWhatHappened chooses with the keyboard. The steps and the buttons are those of the
// reason, and what cannot be undone asks first.
func TestWhatHappened(t *testing.T) {
	t.Parallel()
	pages := record(behindGate(t, demo.New(slog.New(slog.NewTextHandler(t.Output(), nil)), false)))
	p := open(t, serve(t, pages)+demo.URL(fixture.Everyday, routes.TapeLost("T005")))
	var asked atomic.Value
	p.tab.OnDialog(func(question string) bool { asked.Store(question); return false })
	p.run(`document.querySelector('[value="lost"]').focus()`)
	p.press(kb.ArrowDown + kb.ArrowDown)
	const shown = `[...document.querySelectorAll(".recovery-do")].filter(e => e.checkVisibility())`
	p.waitUntil("only the steps for a destroyed tape are there", shown+`.length === 1 && `+shown+`[0].textContent.includes("as destroyed")`)
	p.press(kb.Tab) // "See the 109 files" comes before the buttons
	p.press(kb.Tab)
	if got := value[string](p, `document.activeElement.textContent.trim()`); got != "Mark destroyed and rebuild" {
		t.Errorf("after Tab, the focus is on %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("the question was answered", `!document.querySelector(".htmx-request")`)
	if got, _ := asked.Load().(string); !strings.Contains(got, "Nothing can undo this.") {
		t.Errorf("the question is %q", got)
	}
	if n := len(pages.all("POST " + demo.URL(fixture.Everyday, routes.TapeLost("T005")))); n != 0 {
		t.Errorf("there were %d requests after the answer no", n)
	}
}

func TestRecoveryOnAPhone(t *testing.T) {
	t.Parallel()
	site := serve(t, behindGate(t, demo.New(slog.New(slog.NewTextHandler(t.Output(), nil)), false)))
	p := openSized(t, site+demo.URL(fixture.Everyday, routes.Recovery()), 390, 844)
	fits := func() {
		t.Helper()
		if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
			t.Errorf("%s is %d px wide", value[string](p, `location.pathname`), wide)
		}
	}
	fits()
	// Nobody starts with an empty catalog by accident.
	if value[bool](p, `document.querySelector("#recovery-finish-word").checkVisibility()`) {
		t.Error("the form for an empty catalog is open")
	}
	p.click(".recovery-fresh > summary")
	p.waitUntil("the form is open", `document.querySelector("#recovery-finish-word").checkVisibility()`)
	p.click("#recovery-finish-word")
	p.press("no")
	if value[bool](p, `document.querySelector("#recovery-finish-word-form").checkValidity()`) {
		t.Error("another word than FRESH is enough")
	}
	for _, page := range []string{routes.TapeLost("T005"), routes.TapeRebuild("T001")} {
		p = openSized(t, site+demo.URL(fixture.Everyday, page), 390, 844)
		fits()
	}
}
