package browser

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// slowFiles is the sample data with a search that a test can stop.
type slowFiles struct {
	*fixture.App
	mu      sync.Mutex
	endless bool // a search finds nothing, but goes on

	hold string        // a part of the address of requests that get no answer
	held chan struct{} // one for each of them that the browser gave up
}

func (a *slowFiles) Search(ctx context.Context, s collection.Search, page paging.Request) (paging.Page[collection.File], error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.endless {
		return paging.Page[collection.File]{Next: "more"}, nil
	}
	if page.Cursor == "more" {
		page.Cursor = ""
	}
	return a.App.Search(ctx, s, page)
}

func (a *slowFiles) set(endless bool, hold string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.endless, a.hold = endless, hold
}

// filesSite serves the pages with slowFiles.
func filesSite(t *testing.T) (string, *slowFiles) {
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	a := &slowFiles{App: fixture.Open(fixture.Everyday), held: make(chan struct{}, 10)}
	pages := behindGate(t, web.DemoRoutes(log, web.Demo{App: a, Now: func() time.Time { return fixture.Now }, Refusal: fixture.Refused()}))
	return serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		hold := a.hold != "" && strings.Contains(r.URL.RawQuery, a.hold)
		a.mu.Unlock()
		if hold {
			<-r.Context().Done()
			a.held <- struct{}{}
			return
		}
		pages.ServeHTTP(w, r)
	})), a
}

// TestTheStatusOfAFileIsInSight: the list of Files by collection does not scroll sideways, so its last column
// is there at once, whether a file is open beside it or not.
func TestTheStatusOfAFileIsInSight(t *testing.T) {
	t.Parallel()
	server, _ := filesSite(t)
	view := routes.FilesView{Folder: "/storage/games/retro/psx", Open: "Final Fantasy VII (USA)"}
	chosen := view
	chosen.File = 3_196_255
	for _, v := range []routes.FilesView{view, chosen} {
		p := openSized(t, server+routes.CollectionFilesWith("retro-games", v), 1440, 800)
		for _, width := range []int{901, 1000, 1100, 1101, 1300, 1400, 1401, 1440} {
			p.widen(width)
			if got := value[string](p, `(() => {
				const box = document.querySelector(".files-all .table-scroll"), inside = box.getBoundingClientRect();
				const cut = [...box.querySelectorAll("thead th:last-child, .files-status .pill")].filter(e => e.getBoundingClientRect().right > inside.right);
				return cut.length + " cut, " + (box.scrollWidth - box.clientWidth) + " px too wide, " + (box.querySelectorAll(".files-status .pill").length > 10);
			})()`); got != "0 cut, 0 px too wide, true" {
				t.Errorf("at %d px, with the file %d, the list has %s", width, v.File, got)
			}
		}
	}
}

const restoreHeading = `document.querySelector("#restore-form aside h2").textContent`

func panelSays(heading string) string { return restoreHeading + ` === "` + heading + `"` }

// results waits for the title of the list of files. Hits in the summaries are above it.
func (p *page) results(title string) {
	p.t.Helper()
	p.waitUntil("the list says "+title, `document.querySelector("#restore-form section:not(#restore-summaries) h2")?.textContent === "`+title+`"`)
}

// search writes into the field at once, as from the clipboard.
func (p *page) search(text string) {
	p.t.Helper()
	p.run(`(() => { const q = document.querySelector("#restore-q"); q.value = "` + text + `"; q.dispatchEvent(new Event("input", {bubbles: true})); })()`)
}

func pick(file string) string { return `input[name="file"][value="` + file + `"]` }

// TestSelectForRestore: what is selected adds up on the server, and stays selected while
// the user looks for more.
func TestSelectForRestore(t *testing.T) {
	t.Parallel()
	const first, second = "4020208", "4020209"
	server, _ := filesSite(t)
	p := open(t, server+routes.Restore())
	p.expect("/jobs: status 409")
	p.waitUntil("nothing is selected", panelSays(copy.RestoreNone))

	// Typing searches by itself. The letters are not in the history, and the field keeps
	// the focus and what was typed.
	before := value[int](p, `history.length`)
	p.click("#restore-q")
	p.press("_0144")
	p.results("5 results")
	p.waitUntil("the address has the text", `location.search.includes("q=_0144")`) // it changes after the list
	if got := value[string](p, `(history.length - `+strconv.Itoa(before)+`) + " " + document.activeElement.id + " " + document.activeElement.value`); got != "0 restore-q _0144" {
		t.Errorf("after typing, there is %s", got)
	}

	p.click(pick(first))
	p.waitUntil("the summary has one file", panelSays("Restore 1 file"))
	// The same with the keyboard: the next checkbox is one step away.
	if got := value[string](p, `document.activeElement.value`); got != first {
		t.Fatalf("after the click, %q has the focus", got)
	}
	p.press(kb.Tab)
	p.press(" ")
	p.waitUntil("the summary has two files", panelSays("Restore 2 files"))
	if got := value[string](p, `document.querySelector("#restore-form aside [role=status]").textContent + " " + document.activeElement.value`); !strings.Contains(got, "2 files") || !strings.HasSuffix(got, " "+second) {
		t.Errorf("a screen reader hears %q", got)
	}

	// Another search does not show the files, so they are in the panel.
	p.search("vagrant bin") // no summary has this, so all boxes are in the list
	p.results("2 results")
	p.waitUntil("both are still selected", panelSays("Restore 2 files")+` && document.querySelectorAll(".restore-also li").length === 2`)
	p.click(`.restore-also ` + pick(second))
	p.waitUntil("one is left", panelSays("Restore 1 file")+` && document.querySelectorAll(".restore-also li").length === 1`)
	p.click(`button[name="all"]`)
	p.waitUntil("all that is shown is selected", `document.querySelectorAll(".restore-pick input:checked").length === 2`)
	// What the user took away comes back with "select all", although the browser remembers
	// that the user has changed it.
	p.click(`.restore-pick input`)
	p.waitUntil("one of them is not selected", `document.querySelectorAll(".restore-pick input:checked").length === 1 && !document.querySelector("#restore-form.htmx-request")`)
	p.click(`button[name="all"]`)
	p.waitUntil("it is selected again", `document.querySelectorAll(".restore-pick input:checked").length === 2`)

	// The address has everything.
	address := value[string](p, `location.href`)
	again := open(t, address)
	again.waitUntil("the link has the same", `document.querySelectorAll(".restore-pick input:checked").length === 2 && document.querySelector("#restore-q").value === "vagrant bin" && document.querySelectorAll('.restore-also `+pick(first)+`:checked').length === 1`)

	p.click(restoreButton)
	p.waitUntil("the error is there", `document.querySelector(".action-error").textContent.trim() !== ""`)

	p.click(`#restore-panel button[name="clear"]`)
	p.waitUntil("nothing is selected any more", panelSays(copy.RestoreNone)+` && document.querySelectorAll("#restore-form input:checked:not([type=radio])").length === 0`)
}

// TestRestoreFromFolders goes through folders and pages with a file selected.
func TestRestoreFromFolders(t *testing.T) {
	t.Parallel()
	const psx = "/storage/games/retro/psx"
	const firstRow = `document.querySelector(".restore-what code").textContent`
	server, _ := filesSite(t)
	p := open(t, server+routes.RestoreWith(routes.RestoreView{Collection: "retro-games", Path: psx, Files: []string{"4020208"}}))
	start := value[string](p, firstRow)

	p.click(`button[name="open"][value="` + psx + `/Final Fantasy VII (USA)"]`)
	p.waitUntil("the folder is open", `document.querySelectorAll(".restore-what").length === 7 && location.search.includes("Final")`)
	p.click(`.restore-pick input[name="file"]`)
	p.waitUntil("a file of it is selected", panelSays("Restore 2 files")+` && location.search.split("file=").length === 3`)
	back(p)
	p.waitUntil("Back leads to the folder around it", firstRow+` === "`+start+`" && `+panelSays("Restore 1 file"))

	p.click(`button[name="next"]`)
	p.waitUntil("the next page is there", firstRow+` !== "`+start+`" && `+panelSays("Restore 1 file")+` && location.search.includes("next=")`)
	back(p)
	p.waitUntil("Back leads to the first page", firstRow+` === "`+start+`" && `+panelSays("Restore 1 file"))
}

func back(p *page) {
	p.t.Helper()
	if err := p.tab.Back(); err != nil {
		p.t.Fatal(err)
	}
}

// TestLateAnswers: an answer for an earlier word never replaces that for a later one, and
// a search that finds nothing for a long time can be stopped.
func TestLateAnswers(t *testing.T) {
	t.Parallel()
	server, a := filesSite(t)
	p := open(t, server+routes.Restore())
	a.set(false, "q=cast&")
	p.search("cast")
	p.waitUntil("the search has begun", `document.querySelector("#restore-form.htmx-request")`)
	p.search("vagrant")
	p.results("2 results")
	receive(t, "the end of the first request", a.held)
	if got := value[string](p, `document.querySelector("#restore-q").value + " " + location.search.includes("q=vagrant")`); got != "vagrant true" {
		t.Errorf("after the second answer, the page has %s", got)
	}

	// The first answer goes on looking, and that request gets no answer. Nobody sees
	// "nothing found", and Stop stops it.
	a.set(true, "round=")
	p.search("tomba")
	p.do("wait for the search to go on", chromedp.WaitVisible(chromedp.CSS(`button[name="stop"]`)))
	p.click(`button[name="stop"]`)
	receive(t, "the end of the request after Stop", a.held)
	p.waitUntil("the search has stopped", `!document.querySelector('button[name="stop"]') && document.querySelector("#restore-form").textContent.includes("`+copy.RestoreStopped+`")`)

	a.set(false, "")
	p.click(`button[name="next"]`)
	p.results("5 results on this page")
}

func TestFilesOnAPhone(t *testing.T) {
	t.Parallel()
	server, _ := filesSite(t)
	var p *page
	for _, path := range []string{
		routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/games/retro/psx", Open: "Final Fantasy VII (USA)", File: 3_196_255}),
		routes.TapeFiles("T007"),
		routes.RestoreWith(routes.RestoreView{Text: "dsc_0144", Files: []string{"4020208"}}),
	} {
		p = openSized(t, server+path, 390, 844)
		if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
			t.Errorf("%s is %d px wide", path, wide)
		}
	}
	p.click(pick("4020209"))
	p.waitUntil("the summary has two files", panelSays("Restore 2 files"))
}

// TestNamesStayWhole looks at what must not break in the middle: the caption next to a tape, also
// where the list has little room, and the name of a file next to its picture.
func TestNamesStayWhole(t *testing.T) {
	t.Parallel()
	base := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	folder := routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/games/retro/psx", Open: "Final Fantasy VII (USA)"})
	for _, width := range []int{1440, 1300} {
		p := openSized(t, base+demo.URL(fixture.Everyday, folder), width, 900)
		if got := value[string](p, `(() => {
			const all = [...document.querySelectorAll("td.files-tapes .caption")].filter(e => e.textContent);
			const broken = all.filter(e => { const r = document.createRange(); r.selectNodeContents(e); return new Set([...r.getClientRects()].map(b => b.top)).size !== 1; });
			return all.length ? broken.map(e => e.textContent).join() : "no captions";
		})()`); got != "" {
			t.Errorf("at %d px these captions take two lines: %s", width, got)
		}
	}
	for _, width := range []int{1440, 390} {
		p := openSized(t, base+demo.URL(fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "DSC_0144"})), width, 900)
		if got := value[string](p, `(() => {
			const names = [...document.querySelectorAll("main code")].flatMap(e => [...e.childNodes]).filter(n => n.nodeType === 3 && n.data.startsWith("DSC_0144."));
			const broken = names.filter(n => { const r = document.createRange(); r.selectNode(n); return r.getClientRects().length !== 1; });
			return names.length ? broken.map(n => n.data).join() : "no names";
		})()`); got != "" {
			t.Errorf("at %d px these names take two lines: %s", width, got)
		}
	}
}

// TestFolderWithTwoStates looks at a desktop, where the state of a folder can be long, as on the
// pages on the data of TestAYear, and must not leave the box of the list.
func TestFolderWithTwoStates(t *testing.T) {
	t.Parallel()
	base := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, base+demo.URL(fixture.Everyday, routes.CollectionFilesWith("retro-games", routes.FilesView{Folder: "/storage/games/retro/psx"})), 1440, 900)
	p.run(`document.querySelector("td.files-status .pill").textContent = "on NAS · 2,046 deleted from NAS · 1,832 moved on the NAS"`)
	if !value[bool](p, `[...document.querySelectorAll("main table")].every(t => t.scrollWidth <= t.parentElement.clientWidth)`) {
		t.Error("a long state makes the list of files wider than its box")
	}
}
