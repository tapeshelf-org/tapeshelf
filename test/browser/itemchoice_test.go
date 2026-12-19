package browser

import (
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// filmsSite is the real application with the collection Films: 60 files in the folder "films"
// and 3 in "more", all of 1 kB and all scanned. film-01 is the newest one.
type filmsSite struct {
	http.Handler
	app  *app.App
	work string // the path above the two folders
}

func newFilmsSite(t *testing.T) filmsSite {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	n := newNAS(t)
	var folders []collection.NewFolder
	for folder, count := range map[string]int{"films": 60, "more": 3} {
		at := filepath.Join(n.root, "work", folder)
		must(os.Mkdir(at, 0o755))
		folders = append(folders, collection.NewFolder{Path: at, IncludeSubfolders: true})
		for i := range count {
			file := fmt.Sprintf("%s/film-%02d", at, i+1)
			must(os.WriteFile(file, make([]byte, 1000), 0o644))
			changed := time.Now().AddDate(0, 0, -10-i)
			must(os.Chtimes(file, changed, changed))
		}
	}
	_, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Archive), LabelName: new("Films")}, folders)
	must(err)

	n.write() // only starts the scan
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		c, err := n.app.Collection(t.Context(), "films")
		must(err)
		status, err := n.app.Scan(t.Context())
		must(err)
		if c.Statistics.WaitingItems == 63 && status.State == scan.Idle {
			return filmsSite{behindGate(t, web.DemoRoutes(n.log, web.Demo{App: withUnassigned{n.app}, Now: time.Now})), n.app, n.root + "/work"}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the scan has found %+v", c.Statistics)
		}
	}
}

const (
	film   = `#collections-choose tbody tr:nth-child(%d) input`
	unsent = `document.querySelector(".choose-side").textContent.includes(%q)`
)

// TestChooseItems unticks items with the mouse and the keyboard. Nothing of it is lost on the
// way through the page, and Save changes what waits.
func TestChooseItems(t *testing.T) {
	t.Parallel()
	site := newFilmsSite(t)
	requests := record(site)
	p := open(t, serve(t, requests)+routes.CollectionItemsWith("films", routes.ItemsView{Folder: site.work + "/films"}))
	box := func(row int) string { return fmt.Sprintf(film, row) }
	ticked := func(selector string) string { return fmt.Sprintf(`document.querySelector(%q).checked`, selector) }
	says := func(text string) { p.t.Helper(); p.waitUntil("the page says "+text, fmt.Sprintf(unsent, text)) }
	tree := func(folder string) string {
		return fmt.Sprintf(`.choose-folder input[value="tree:%s/%s"]`, site.work, folder)
	}
	open := func(folder string) string {
		return fmt.Sprintf(`.choose-folder:has(input[value="tree:%s/%s"]) button`, site.work, folder)
	}
	title := func(folder string) string {
		return fmt.Sprintf(`document.querySelector("#collections-choose-folder").textContent.endsWith("/ %s /")`, folder)
	}

	p.click(box(1))
	says("1 item changed · not saved yet")
	says("62 items · it was 63 KB")
	if !value[bool](p, `!`+ticked(box(1))+` && document.querySelector('`+tree("films")+`').indeterminate && document.activeElement === document.querySelector("`+box(1)+`")`) {
		t.Error("the box is not empty, its folder is not in between, or the focus is gone")
	}
	p.press(" ")
	p.waitUntil("the box is ticked again, and so is its folder", ticked(box(1))+` && !document.querySelector(".choose-side").textContent.includes("not saved yet") && `+
		fmt.Sprintf(`document.querySelector(%[1]q).checked && !document.querySelector(%[1]q).indeterminate`, tree("films")))

	// A range, and at once another box: the second request must not forget the first one.
	p.click(box(3))
	x, y := p.center(box(6))
	p.do("click with Shift", chromedp.MouseClickXY(x, y, chromedp.ButtonModifiers(chromedp.ModifierShift)))
	p.click(box(8))
	says("5 items changed")
	p.waitUntil("the boxes are empty", `[...document.querySelectorAll("tbody input[type=checkbox]")].slice(0, 9).map(b => +b.checked).join("") === "110000101"`)

	// Another page of the list and another folder, with the keyboard.
	p.do("focus Older", chromedp.Focus(chromedp.CSS(".choose-foot button:last-of-type")))
	p.press(kb.Enter)
	p.waitUntil("page 2 is there", `document.querySelectorAll("tbody tr").length === 10 && document.querySelector(".choose-foot").textContent.includes("page 2")`)
	p.click(box(1))
	says("6 items changed")
	p.do("focus the other folder", chromedp.Focus(chromedp.CSS(open("more"))))
	p.press(kb.Enter)
	p.waitUntil("the other folder is open", title("more")+` && document.querySelectorAll("tbody tr").length === 3`)
	if got := value[string](p, `document.activeElement.textContent.replaceAll("\u200b", "")`); got != site.work+"/more" {
		t.Errorf("the focus is on %q", got)
	}
	p.click(tree("more"))
	says("9 items changed")

	// Enter in the filter is a change and no submit. The buttons take what it finds.
	p.click(open("films"))
	p.waitUntil("the first folder is open again", title("films"))
	p.click(`[name="q"]`)
	p.press("film-2" + kb.Enter)
	p.waitUntil("the list has what the filter finds", `document.querySelectorAll("tbody tr").length === 10`)
	p.click(".choose-controls button:last-of-type")
	says("19 items changed")

	// While somebody types, the page loads itself again and a message comes in. Both leave the
	// form as it is.
	p.click(`[name="q"]`)
	p.press(kb.End + "7")
	before := len(requests.all("POST " + routes.CollectionItems("films")))
	p.swap(`<hx-partial hx-target="#collections-choose-now-films" hx-swap="outerMorph"><div id="collections-choose-now-films" class="choose-now">A scan is running.</div></hx-partial>`)
	p.waitUntil("the message is there", `document.querySelector("#collections-choose-now-films").textContent === "A scan is running."`)
	p.run(`htmx.trigger(document.body, "stale")`)
	p.waitUntil("the form has sent itself", `document.querySelector("#collections-choose-now-films").textContent === ""`)
	says("19 items changed")
	if got := value[string](p, `document.activeElement.name + " " + document.activeElement.value`); got != "q film-27" {
		t.Errorf("the focus is on %s", got)
	}
	if n := len(requests.all("POST "+routes.CollectionItems("films"))) - before; n != 1 {
		t.Errorf("there were %d requests", n)
	}

	p.click(".header button")
	if err := p.tab.Settle(); err != nil { // the answer leads to another page
		t.Fatal(err)
	}
	p.waitUntil("the collections have the new amount", `location.pathname === "/collections" && document.querySelector("#collections-list-films").textContent.includes("44 KB")`)
	c, err := site.app.Collection(t.Context(), "films")
	if err != nil || c.Statistics.WaitingItems != 44 || c.Statistics.LaterItems != 19 {
		t.Errorf("the collection has %+v, %v", c.Statistics, err)
	}
	var names []string
	items, err := site.app.CollectionItems(t.Context(), "films", collection.ItemFilter{Folder: site.work + "/films", Show: catalog.ShowLater}, paging.Request{Limit: 100})
	for _, e := range items.Items {
		names = append(names, filepath.Base(e.Path)[len("film-"):])
	}
	if got, want := fmt.Sprint(names), "[03 04 05 06 08 20 21 22 23 24 25 26 27 28 29 51]"; err != nil || got != want {
		t.Errorf("for later are %s, %v, want %s", got, err, want)
	}
}

// TestSomebodyElseChoosesToo saves in another place while the page is open.
func TestSomebodyElseChoosesToo(t *testing.T) {
	t.Parallel()
	site := newFilmsSite(t)
	p := openSized(t, serve(t, site)+routes.CollectionItemsWith("films", routes.ItemsView{Folder: site.work + "/films"}), 390, 800)
	p.expect(routes.CollectionChoice("films") + ": status 409")
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	p.click(fmt.Sprintf(film, 1))
	p.waitUntil("the box is taken", fmt.Sprintf(unsent, "1 item changed"))

	folder := site.work + "/more"
	if _, err := site.app.ChooseItems(t.Context(), "films", collection.ChoiceRequest{Version: 1, Changes: []collection.ItemChoice{{Path: &folder, To: collection.ItemsLater}}}); err != nil {
		t.Fatal(err)
	}
	p.click(".header button")
	p.waitUntil("the page says so and has both", `document.querySelector(".choose-notice")?.textContent.includes("was changed somewhere else") && `+
		fmt.Sprintf(unsent, "1 item changed")+` && `+fmt.Sprintf(unsent, "59 items · it was 60 KB"))
	p.click(".header button")
	if err := p.tab.Settle(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the collections are there", `location.pathname === "/collections"`)
	if c, err := site.app.Collection(t.Context(), "films"); err != nil || c.Statistics.LaterItems != 4 {
		t.Errorf("the collection has %+v, %v", c.Statistics, err)
	}
}

// TestOpenAFolderOfTheList opens a folder with the keyboard whose button is gone then.
func TestOpenAFolderOfTheList(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))+demo.URL(fixture.Everyday, routes.CollectionItems("retro-games")))
	p.do("focus the first folder", chromedp.Focus(chromedp.CSS("tbody button")))
	p.press(kb.Enter)
	p.waitUntil("the folder is open", `document.querySelector("#collections-choose-folder").textContent.endsWith("/ Amiga /")`)
	p.waitUntil("the keyboard goes on at its heading", `document.activeElement.id === "collections-choose-folder"`)
}

// TestATickThatIsNotTaken has as many changes as one choice can have.
func TestATickThatIsNotTaken(t *testing.T) {
	t.Parallel()
	changes := []string{`{"path":"/storage/projects/old-2015","choice":"later"}`}
	for i := range 999 {
		changes = append(changes, fmt.Sprintf(`{"path":"/storage/home/scans/%d","choice":"later"}`, i))
	}
	p := open(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))+demo.URL(fixture.Everyday,
		routes.CollectionItemsWith("family-archive", routes.ItemsView{Folder: "/storage/movies/family", Changes: "[" + strings.Join(changes, ",") + "]"})))
	p.click(fmt.Sprintf(film, 1))
	p.waitUntil("the page says why the box is ticked again",
		`document.querySelector(".choose-notice")?.textContent.includes("more than 1,000 single changes") && document.querySelector("tbody input").checked`)
}
