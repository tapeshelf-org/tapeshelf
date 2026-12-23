package browser

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestSuggestions goes from the first scan to a suggested collection and back, with the
// real application and two pages.
func TestSuggestions(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	films, long := filepath.Join(n.root, "films"), time.Now().AddDate(-2, 0, 0)
	if err := os.MkdirAll(filepath.Join(films, "series"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 14 {
		name := filepath.Join(films, fmt.Sprintf("%02d.avi", i))
		if i >= 12 {
			name = filepath.Join(films, "series", fmt.Sprintf("%02d.avi", i))
		}
		if err := errors.Join(os.WriteFile(name, []byte("film"), 0o600), os.Chtimes(name, long, long)); err != nil {
			t.Fatal(err)
		}
	}
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	p, other := open(t, url+routes.SetupData()), openSized(t, url+routes.SetupData(), 390, 844)
	const list = "#setup-data-collections"
	p.waitUntil("the page says what it waits for", shows(list, "After the first scan"))

	if _, err := n.app.StartScan(t.Context(), scan.Options{}); err != nil {
		t.Fatal(err)
	}
	add := list + ` button[aria-label="Add, Films"]`
	p.waitUntil("the suggestion comes by itself", shows(list, "Nothing has changed since")+` && !!document.querySelector('`+add+`')`)
	other.waitUntil("the phone has it too", `!!document.querySelector('`+add+`')`)
	if got := value[int](other, `document.documentElement.scrollWidth`); got > 390 {
		t.Errorf("the page is %d px wide on a phone", got)
	}
	p.waitUntil("the folder has the same guess", shows("#setup-data-undecided", "a new collection, Archive"))
	if all, err := n.app.Collections(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("before anybody has agreed there are %+v, %v", all, err)
	}

	p.run(`document.querySelector('` + add + `').focus()`)
	p.press(kb.Enter)
	undo := list + ` button[aria-label="Undo, Films"]`
	for _, p := range []*page{p, other} {
		p.waitUntil("the collection is there", `document.querySelector("`+list+`-films [name=name]")?.value === "Films" && !document.querySelector('`+add+`')`)
		p.waitUntil("it can be undone", `!!document.querySelector('`+undo+`')`)
		p.waitUntil("the folder is off the list", `!document.querySelector("#setup-data-undecided .rows")`)
	}

	other.click(undo)
	for _, p := range []*page{other, p} {
		p.waitUntil("it is a suggestion again", `!!document.querySelector('`+add+`') && !document.querySelector("`+list+`-films")`)
	}
	if all, err := n.app.Collections(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("after undo there are %+v, %v", all, err)
	}

	// With another depth, the items are counted again at once.
	p.click(add)
	const card = list + "-films"
	p.waitUntil("the folder with two files is one item", shows(card+" .collection-counts", "13 items"))
	p.run(`{
		const depth = document.querySelector('` + card + ` [name="archive.item_depth"]');
		depth.value = "2";
		depth.dispatchEvent(new Event("change", {bubbles: true}));
	}`)
	p.waitUntil("now each file is one", shows(card+" .collection-counts", "14 items"))
	if c, err := n.app.Collection(t.Context(), "films"); err != nil || c.Settings.Archive.ItemDepth != 2 {
		t.Errorf("stored %+v, %v", c, err)
	}
}

// TestSuggestionsOfAHome has the folders of a home with names that need room: long ones, and
// one with a character that a Mac writes in place of "*". None is wider than a phone.
func TestSuggestionsOfAHome(t *testing.T) {
	t.Parallel()
	const (
		starred = "\uf021drafts"
		series  = "A made-up series with a very long name (1999) Season 1-9 S01-S09 (1080p BluRay x265 10bit AAC 5.1)"
	)
	n := newNAS(t)
	long := time.Now().AddDate(-2, 0, 0)
	for _, folder := range []string{series, starred, "watch/series/one", "watch/series/two", "watch/films"} {
		if err := os.MkdirAll(filepath.Join(n.root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 12 {
			name := filepath.Join(n.root, folder, fmt.Sprintf("%02d.avi", i))
			if err := errors.Join(os.WriteFile(name, []byte("film"), 0o600), os.Chtimes(name, long, long)); err != nil {
				t.Fatal(err)
			}
		}
	}
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	if _, err := n.app.StartScan(t.Context(), scan.Options{}); err != nil {
		t.Fatal(err)
	}
	const (
		list = "#setup-data-collections"
		add  = list + ` button[aria-label="Add, Small archives"]`
	)
	wide, phone := open(t, url+routes.SetupData()), openSized(t, url+routes.SetupData(), 390, 844)
	for _, p := range []*page{wide, phone} {
		p.waitUntil("the folders at the top are together", `document.querySelectorAll("`+list+` .chip").length === 3 && !!document.querySelector('`+add+`')`)
		p.waitUntil("the reason is there", shows(list, "Collections never share a tape"))
		p.waitUntil("the folders have a list too", `document.querySelectorAll("#setup-data-undecided .path").length === 3`)
		if got := value[string](p, `[...document.querySelectorAll(".chip .path-name")].map(e => e.textContent).sort().join("|")`); got != "*drafts|"+series+"|watch" {
			t.Errorf("the folders are %q", got)
		}
		// Each path and each size has one line, and the whole path is in the page.
		if got := value[string](p, `[...document.querySelectorAll(".path > span, .chip-note")].filter(e => e.getClientRects().length !== 1 || e.offsetHeight > 24).map(e => e.textContent).join()`); got != "" {
			t.Errorf("on several lines: %q", got)
		}
		if got := value[string](p, `[...document.querySelectorAll(".path")].filter(e => e.title !== e.textContent || !e.title.startsWith("/")).map(e => e.title).join()`); got != "" {
			t.Errorf("without the whole path: %q", got)
		}
		if got := value[int](p, `document.documentElement.scrollWidth - document.documentElement.clientWidth`); got > 0 {
			t.Errorf("the page is %d px too wide", got)
		}
	}
	if !value[bool](phone, `[...document.querySelectorAll(".chip .path-name")].some(e => e.scrollWidth > e.clientWidth)`) {
		t.Error("nothing is shortened on the phone, so the test shows nothing")
	}

	if got := value[string](phone, `[...document.querySelectorAll(".path-name")].filter(e => e.textContent.length < 10 && e.scrollWidth > e.clientWidth).map(e => e.textContent).join()`); got != "" {
		t.Errorf("the short names %q are shortened before the folders above", got)
	}

	// The collection gets the folder as it is on the disk.
	wide.click(add)
	wide.waitUntil("the collection is there", `!!document.querySelector('`+list+` button[aria-label="Undo, Small archives"]')`)
	c, err := n.app.Collection(t.Context(), "small-archives")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range c.Folders {
		found = found || f.Path == filepath.Join(n.root, starred)
	}
	if !found || len(c.Folders) != 3 {
		t.Errorf("the collection has %+v", c.Folders)
	}
}
