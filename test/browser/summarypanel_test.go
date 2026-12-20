package browser

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

const (
	tombaPath   = "games/retro/psx/Tomba! (USA)"
	vagrantPath = "games/retro/psx/Vagrant Story (USA)"

	// keepFrame notes whether the frame loads again, and frameKept is true if it has not.
	keepFrame = `window.loads = 0; window.kept = document.querySelector("iframe"); kept.addEventListener("load", () => loads++)`
	frameKept = `loads === 0 && kept.isConnected && kept === document.querySelector("iframe")`
	inTheView = `document.activeElement === document.querySelector("iframe")`
	openInURL = `(new URLSearchParams(location.search).get("entry") ?? "")`
	isOpen    = `document.querySelector("[data-summary-side]").open`
	covers    = `document.querySelector("[data-summary-side]").matches(":modal")`
)

// summaryDemo opens the sample data, with the view of tapeshelf in the frame.
func summaryDemo(t *testing.T, address string, width int) *page {
	t.Helper()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	return openSized(t, server+demo.URL(fixture.Everyday, address), width, 800)
}

// chooses looks for something in the frame, and opens the only thing that is found, all with the
// keyboard. After the first time, the focus in the frame is on what was chosen before.
func (p *page) chooses(text, path string) {
	p.t.Helper()
	p.choosesAfter(7, text, path) // the filters, Stack versions, Grid, List and Show all
}

// choosesAfter is for a summary with another number of controls between the search and the entries.
func (p *page) choosesAfter(between int, text, path string) {
	p.t.Helper()
	p.run(`document.querySelector("iframe").focus()`)
	if value[bool](p, `window.searched === true`) {
		p.do("go back to the search", chromedp.KeyEvent(strings.Repeat("\t", between), chromedp.KeyModifiers(chromedp.ModifierShift)))
		p.press(strings.Repeat("\b", 20))
	} else {
		p.press("\t")
		p.run(`window.searched = true`)
	}
	p.press(text + "\r")
	p.press(strings.Repeat("\t", between))
	p.press("\r")
	p.waitUntil("the panel shows "+path, openPath+` === "`+path+`"`)
}

// goes uses the button Back or Forward, and waits longer than app.js does before it looks where
// the focus is: the browser itself takes it out of the frame for a moment.
func (p *page) goes(to string) {
	p.t.Helper()
	p.run(`new Promise((done) => { navigation.addEventListener("navigatesuccess", () => setTimeout(done, 200), { once: true }); history.` + to + `() })`)
}

// The panel opens beside the frame, and leaves it alone. All of it works with the keyboard.
func TestThePanelOfAnEntry(t *testing.T) {
	t.Parallel()
	p := summaryDemo(t, routes.CollectionSummary("retro-games"), 1440)
	is := func(when, expression, want string) {
		t.Helper()
		if got := value[string](p, `[`+expression+`].join()`); got != want {
			t.Errorf("%s: %s is %s, want %s", when, expression, got, want)
		}
	}
	const state = isOpen + `, ` + openInURL + `, ` + inTheView + `, ` + frameKept
	const inFrameAgain = ` && ` + inTheView
	p.run(keepFrame)
	steps := value[int](p, `history.length`)
	is("at first", state, "false,,false,true")
	p.chooses("tomba", tombaPath)
	is("with an entry", state+`, history.length`, fmt.Sprint("true,", tombaPath, ",true,true,", steps+1))
	is("with an entry", covers+`, document.querySelector("[data-summary-status]").textContent`, "false,Tomba!: T007")
	if got := value[string](p, `document.querySelector(".summary-panel .box").innerText`); got != "On tape\n\nT007 Retro Games Vol. 1 · at Home\n\nRestore\nSelect" {
		t.Errorf("the panel says %q", got)
	}

	// Another one takes its place. Back closes the panel, and not only the last entry.
	p.chooses("vagrant", vagrantPath)
	is("with another entry", state+`, history.length`, fmt.Sprint("true,", vagrantPath, ",true,true,", steps+1))
	p.goes("back")
	p.waitUntil("the panel is closed", `!`+isOpen+inFrameAgain)
	is("after Back", state, "false,,true,true")
	p.goes("forward")
	p.waitUntil("it is open again", openPath+` === "`+vagrantPath+`"`+inFrameAgain)
	is("after Forward", state, "true,"+vagrantPath+",true,true")

	// So does Esc in the panel, and only there, and its button.
	p.run(`document.querySelector(".summary-panel .btn--40").focus()`)
	p.press("\x1b")
	p.waitUntil("the panel is closed", `!`+isOpen+inFrameAgain)
	is("after Esc", state, "false,,true,true")
	p.chooses("vagrant", vagrantPath)
	p.click(".summary-panel .summary-close")
	p.waitUntil("the panel is closed", `!`+isOpen+inFrameAgain)
	is("after ×", state, "false,,true,true")

	// A reload keeps the entry, and so does the way to the restore and back.
	p.chooses("tomba", tombaPath)
	p.run(`location.reload()`)
	p.waitUntil("the panel is there after a reload", `window.kept === undefined && `+openPath+` === "`+tombaPath+`" && `+isOpen)
	p.click(".summary-panel .btn--primary")
	p.waitUntil("the restore has the entry", `location.pathname.endsWith("`+routes.Restore()+`") && document.querySelector("#restore-form input[name=folder]:checked")?.value === "retro-games:/storage/`+tombaPath+`"`)
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the panel is there after Back", openPath+` === "`+tombaPath+`" && `+isOpen)
	p.run(`document.querySelector(".summary-panel .summary-close").click()`)
	p.waitUntil("it closes there too", `!`+isOpen+` && `+openInURL+` === ""`)
}

// A version in the panel opens with the mouse, and the list stays.
func TestTheVersionsInThePanel(t *testing.T) {
	t.Parallel()
	const of = "games/retro/psx/Final Fantasy VII "
	p := summaryDemo(t, routes.CollectionSummaryEntryOpen("retro-games", "T007", of+"(USA)"), 1440)
	p.run(keepFrame)
	const list = `[...document.querySelectorAll(".summary-versions li")].map((li) => li.classList.contains("summary-versions-other") ? "| " + li.textContent.trim() : li.querySelector("strong").textContent + (li.querySelector("[aria-current]") ? "*" : "")).join(", ")`
	if got := value[string](p, list); got != "Europe, USA*, | Not on T007, Japan, International" {
		t.Errorf("the versions are %s", got)
	}
	p.click(`[data-summary-path$="(Europe)"]`)
	p.waitUntil("the other version is open", openPath+` === "`+of+`(Europe)"`)
	if got := value[string](p, `[`+list+`, `+frameKept+`, document.activeElement.dataset.summaryPath, `+openInURL+`, new URLSearchParams(location.search).get("tape")].join("; ")`); got != "Europe*, USA, | Not on T007, Japan, International; true; "+of+"(Europe); "+of+"(Europe); T007" {
		t.Errorf("after a click: %s", got)
	}
	p.click(`[data-summary-path$="(International)"]`)
	p.waitUntil("one that is on no tape", openPath+` === "`+of+`(Japan) (International)" && !document.querySelector(".summary-panel .btn--40")`)
}

// In a narrow window the panel covers the page, and is a dialog.
func TestThePanelOnAPhone(t *testing.T) {
	t.Parallel()
	p := summaryDemo(t, routes.CollectionSummary("retro-games"), 390)
	p.run(keepFrame)
	const state = covers + `, ` + openInURL + `, ` + frameKept
	closed := func(how string) {
		t.Helper()
		p.waitUntil("the panel is closed after "+how, `!`+isOpen+` && `+inTheView)
		if got := value[string](p, `[`+state+`].join()`); got != "false,,true" {
			t.Errorf("after %s: %s", how, got)
		}
	}
	for how, do := range map[string]func(){
		"its button": func() { p.click(".summary-back-btn") },
		"Esc":        func() { p.press("\x1b") },
		"Back":       func() { p.goes("back") },
	} {
		p.chooses("tomba", tombaPath)
		p.waitUntil("the panel covers the page", covers+` && document.activeElement.id === "summary-title"`)
		if got := value[string](p, `[`+state+`].join()`); got != "true,"+tombaPath+",true" {
			t.Errorf("with the panel: %s", got)
		}
		if got := value[string](p, `(() => { const r = document.querySelector("[data-summary-side]").getBoundingClientRect(); return [r.x, r.y, r.width, r.height - innerHeight, document.documentElement.scrollWidth].join() })()`); got != "0,0,390,0,390" {
			t.Errorf("the panel is at %s", got)
		}
		do()
		closed(how)
	}

	// A wider window has it beside the frame, and back. A link opens it over the page at once.
	p.chooses("tomba", tombaPath)
	p.resize(1440)
	p.waitUntil("it is beside the frame", `!`+covers+` && `+isOpen)
	p.resize(390)
	p.waitUntil("it covers the page again", covers)
	p.run(`location.reload()`)
	p.waitUntil("it covers the page after a reload", `window.kept === undefined && `+openPath+` !== "" && `+covers)
}

// A view that talks without being asked opens nothing over the page, and never gets between the
// user and the button Back.
func TestAViewThatTalksByItself(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a", "work/b")
	s.exporter.Sends(summarytest.Bundle(t, []string{`{"path":"work/a","title":"A"}`, `{"path":"work/b","title":"B"}`}, summarytest.File{Name: "view/index.html", Content: echoView}))
	s.ask()
	const many = `(async () => {
		let n = 0;
		const all = new Promise((done) => addEventListener("message", () => { if (++n === 300) done() }));
		for (let i = 0; i < 300; i++) frames[0].postMessage({ type: "tapeshelf-summary-open", path: i % 2 ? "work/b" : "work/a" }, "*");
		await all;
	})()`
	p := s.open()
	steps := value[int](p, `history.length`)
	p.run(many)
	p.waitUntil("the last one is open", openPath+` === "work/b"`)
	if got := value[int](p, `history.length`); got != steps {
		t.Errorf("the view has added %d steps to the history", got-steps)
	}
	p.run(`document.querySelector(".summary-close").click()`)
	p.waitUntil("it closes, and the page stays", `!`+isOpen+` && `+openInURL+` === "" && location.pathname === "`+routes.CollectionSummary("work")+`"`)

	phone := openSized(t, s.url+routes.CollectionSummary("work"), 390, 800)
	before := len(s.requests.all("GET " + routes.CollectionSummaryEntry("work")))
	phone.run(many)
	phone.run(`new Promise((done) => setTimeout(done, 300))`) // longer than the page waits before it asks
	if got := value[bool](phone, isOpen); got || len(s.requests.all("GET "+routes.CollectionSummaryEntry("work"))) != before {
		t.Errorf("the panel is open: %t", got)
	}
}

// A new summary changes the open entry, or takes it away.
func TestAnOpenEntryFollowsTheSummary(t *testing.T) {
	t.Parallel()
	s := newSummarySite(t, "work/a", "work/b")
	s.exporter.Says(`{"path":"work/a","title":"Golden"}`, `{"path":"work/b","title":"Silver"}`)
	s.ask()
	p := open(t, s.url+routes.CollectionSummaryEntryOpen("work", "", "work/a"))
	// Each change gives the frame a new address. A frame that still loads gets no files any more from
	// the old one.
	p.allow("/collections/work/summary/view/")
	p.waitUntil("the entry is open", openPath+` === "work/a"`)
	p.run(`document.querySelector(".summary-path").scrollIntoView(); document.querySelector(".summary-panel a").focus(); window.focused = document.activeElement`)
	s.exporter.Says(`{"path":"work/a","title":"Gold"}`)
	s.ask()
	p.waitUntil("it has the new title", `document.querySelector("#summary-title")?.textContent === "Gold"`)
	if !value[bool](p, `focused === document.activeElement`) {
		t.Error("the focus is lost")
	}
	s.exporter.Says(`{"path":"work/b","title":"Silver"}`)
	s.ask()
	p.waitUntil("it is gone", `!`+isOpen+` && `+openInURL+` === ""`)
}

const (
	selectedInURL = `new URLSearchParams(location.search).getAll("folder").concat(new URLSearchParams(location.search).getAll("file")).map((v) => v.split("/").pop()).join()`
	boxSays       = `(document.querySelector("#summary-selected")?.textContent ?? "")`
	ticksAre      = `[...document.querySelectorAll("[data-summary-tick]")].map((t) => t.checked ? "x" : "-").join("")`
)

// What is ticked stays while other entries are open, after Back, a reload and with another tape.
func TestSelectingEntries(t *testing.T) {
	t.Parallel()
	for _, width := range []int{1440, 390} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			t.Parallel()
			p := summaryDemo(t, routes.CollectionSummary("retro-games"), width)
			p.run(keepFrame)
			is := func(when, expression, want string) {
				t.Helper()
				if got := value[string](p, `[`+expression+`].join("; ")`); got != want {
					t.Errorf("%s: %s is %s, want %s", when, expression, got, want)
				}
			}
			const ff = "games/retro/psx/Final Fantasy VII "
			p.chooses("final fantasy vii", ff+"(Europe)")
			p.run(`document.querySelector("[data-summary-tick]").focus()`)
			p.press(" ")
			p.waitUntil("one is selected", boxSays+` === "1 selected"`)
			is("with one", ticksAre+`, `+selectedInURL+`, document.activeElement.matches("[data-summary-tick]"), `+frameKept, "x-; Final Fantasy VII (Europe); true; true")
			is("with one", `document.querySelector("[data-summary-selected]").textContent.split(" · ")[0]`, "1 selected")
			p.click("[data-summary-all]")
			p.waitUntil("both are selected", boxSays+` === "2 selected"`)
			is("with both", ticksAre, "xx")

			// Two clicks, faster than any answer, and one of them is taken back.
			p.run(`for (const i of [0, 1, 1]) document.querySelectorAll("[data-summary-tick]")[i].click()`)
			p.waitUntil("one is left", selectedInURL+` === "Final Fantasy VII (USA)"`)
			is("after three clicks", ticksAre, "-x")

			// Another entry, and the panel closes in the moment of the click.
			p.goes("back")
			p.waitUntil("the panel is closed", `!`+openInURL+` && `+boxSays+` === "1 selected"`)
			is("after Back", selectedInURL+`, `+inTheView, "Final Fantasy VII (USA); true")
			if at := value[float64](p, `document.querySelector(".photos-selection").getBoundingClientRect().bottom - innerHeight`); width == 390 && at != 0 {
				t.Errorf("the box ends %f px below the window", at)
			}
			p.chooses("tomba", tombaPath)
			p.run(`document.querySelector("[data-summary-tick]").click(); history.back()`)
			p.waitUntil("the tick counts all the same", boxSays+` === "2 selected" && !`+openInURL)
			is("after closing", `!document.querySelector(".summary-panel"), `+frameKept, "true; true")

			p.run(`location.reload()`)
			p.waitUntil("the selection is there after a reload", `window.kept === undefined && `+boxSays+` === "2 selected" && `+isOpen)
			p.run(`{ const pick = document.querySelector("form[data-pick]"); pick.elements.tape.value = "T007"; pick.requestSubmit() }`)
			p.waitUntil("and with another tape", `new URLSearchParams(location.search).get("tape") === "T007" && `+boxSays+` === "2 selected"`)
			p.click(".photos-selection [type=submit]")
			p.waitUntil("Find and restore has both", `location.pathname.endsWith("`+routes.Restore()+`") && document.querySelectorAll("#restore-form input[name=folder]:checked").length === 2`)
			if err := p.tab.Back(); err != nil {
				t.Fatal(err)
			}
			p.waitUntil("and the page has them after Back", boxSays+` === "2 selected"`)
			p.run(`document.querySelector("[data-summary-clear]").focus()`)
			p.press("\r")
			p.waitUntil("nothing is selected", boxSays+` === "" && !`+isOpen+` && !location.search.includes("folder") && `+inTheView)
		})
	}
}

// If the server does not take a tick, it goes back, and the page says why. One that waits for its
// answer while the panel closes counts all the same.
func TestATickThatFails(t *testing.T) {
	t.Parallel()
	program := demo.New(slog.New(slog.DiscardHandler), false)
	var broken atomic.Bool
	var slow atomic.Bool
	asked, answer := make(chan struct{}, 10), make(chan struct{})
	server := serve(t, behindGate(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() && strings.HasSuffix(r.URL.Path, "/summary/entry") {
			r.URL.Path = strings.Replace(r.URL.Path, "/retro-games/", "/none/", 1)
		}
		if slow.Load() && strings.HasSuffix(r.URL.Path, "/summary/entry") {
			asked <- struct{}{}
			select {
			case <-answer:
			case <-r.Context().Done():
			}
		}
		program.ServeHTTP(w, r)
	})))
	p := openSized(t, server+demo.URL(fixture.Everyday, routes.CollectionSummaryEntryOpen("retro-games", "", tombaPath)), 1440, 800)
	p.expect("/summary/entry")
	broken.Store(true)
	p.click("[data-summary-tick]")
	p.waitUntil("the page says so", `document.querySelector("#summary-side-in-error").textContent !== "" && `+ticksAre+` === "-"`)
	if got := value[string](p, openPath+` + `+openInURL+` + `+boxSays); got != tombaPath+tombaPath {
		t.Errorf("the panel has changed: %s", got)
	}
	broken.Store(false)
	p.click("[data-summary-tick]")
	p.waitUntil("the next one counts", boxSays+` === "1 selected" && document.querySelector("#summary-side-in-error").textContent === ""`)

	slow.Store(true)
	p.click("[data-summary-tick]")
	<-asked
	p.click("[data-summary-close]:not(.summary-back-btn)")
	p.waitUntil("the panel is closed", `!`+openInURL)
	if got := value[string](p, boxSays); got != "1 selected" {
		t.Errorf("before the answer, the box says %q", got)
	}
	close(answer)
	p.waitUntil("the tick is gone", boxSays+` === ""`)
}

// pickView is a view in which every entry is a button.
var pickView = []summarytest.File{
	{Name: "view/index.html", Content: `<!DOCTYPE html><title>Games</title><div id="all"></div><script src="view.js"></script><script src="data.js"></script>` + where},
	{Name: "view/view.js", Content: `
		function tapeshelfSummary(data) {
			for (const e of data.entries) {
				const button = document.createElement("button");
				button.textContent = button.id = e.path.split("/").pop().replace(".", "-");
				button.onclick = () => parent.postMessage({ type: "tapeshelf-summary-open", path: e.path }, "*");
				document.getElementById("all").append(button);
			}
		}`},
}

// Three entries, one of them with two versions, come back from a tape with one restore: selected
// with the keyboard and with the mouse, in a wide window and on a phone.
func TestRestoringSeveralEntries(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 50_000_000})
	if err == nil {
		err = drive.Insert(blank)
	}
	if err != nil {
		t.Fatal(err)
	}
	n := newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil })
	s := summarySiteOn(t, n, "work/Apple/1.bin", "work/Banana (Europe).zip", "work/Banana (USA).zip", "work/Cherry.zip", "work/Date.zip")
	entries := []string{`{"path":"work/Apple","title":"Apple"}`, `{"path":"work/Banana (Europe).zip","title":"Banana","group":"b","edition":"Europe"}`, `{"path":"work/Banana (USA).zip","title":"Banana","group":"b","edition":"USA"}`,
		`{"path":"work/Cherry.zip","title":"Cherry"}`, `{"path":"work/Date.zip","title":"Date"}`}
	s.exporter.Says(entries...)
	s.ask()
	s.work()
	if _, err := s.app.ArchiveCollection(access.With(t.Context(), accesstest.Owner), "work", true); err != nil {
		t.Fatal(err)
	}
	p := open(t, s.url+routes.Jobs())
	p.waitUntil("the tape is written", shows("#jobs-done", "T001"))
	want := map[string]string{"Apple/1.bin": "work/Apple/1.bin", "Banana (Europe).zip": "work/Banana (Europe).zip", "Banana (USA).zip": "work/Banana (USA).zip", "Cherry.zip": "work/Cherry.zip"}

	runs := 0
	restored := func(how string, p *page) {
		t.Helper()
		runs++
		p.waitUntil("Find and restore has them", `location.pathname === "`+routes.Restore()+`" && `+panelSays("Restore 4 files"))
		p.planSays("T001")
		const add = `#restore-form [hx-action="/jobs"]`
		p.run(`document.querySelector('` + add + `').focus()`)
		p.press("\r")
		p.waitUntil("the job has ended", `location.pathname === "/jobs" && document.querySelector("#jobs-done").textContent.split("4 files were restored to").length === `+fmt.Sprint(runs+1))
		days, err := filepath.Glob(filepath.Join(s.root, "restore", "*"))
		if err != nil || len(days) != 1 {
			t.Fatalf("%s: the folders are %q, %v", how, days, err)
		}
		got := map[string]string{}
		for name, content := range s.below(strings.TrimPrefix(days[0], s.root)) {
			got[strings.TrimPrefix(name, "work/")] = content
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: %q came back", how, got)
		}
		if err := os.RemoveAll(filepath.Join(s.root, "restore")); err != nil {
			t.Fatal(err)
		}
	}
	count := func(p *page, n int) {
		t.Helper()
		p.waitUntil(fmt.Sprint(n, " are selected"), boxSays+` === "`+fmt.Sprint(n)+` selected"`)
	}

	for _, width := range []int{1440, 390} {
		p := openSized(t, s.url+routes.CollectionSummary("work"), width, 800)
		tick := func(title, path string) {
			t.Helper()
			p.choosesAfter(5, title, path) // Stack versions, Grid, List and Show all
			if width == 390 {
				p.waitUntil("the panel has the focus", covers+` && document.activeElement.id === "summary-title"`)
			}
			const first = `document.querySelector("[data-summary-all], [data-summary-tick]")`
			if title != "cherry" {
				p.run(first + `.focus()`)
				return
			}
			// The panel is next after the frame. Whoever leaves the frame with Tab begins at its top
			// the next time, so only the last one does that here.
			for range 20 {
				if value[bool](p, `document.activeElement === `+first) {
					return
				}
				p.press("\t")
			}
			t.Error("the key Tab does not lead to the tick")
		}
		tick("apple", "work/Apple")
		p.press(" ")
		count(p, 1)
		if width == 390 {
			p.press("\x1b")
			p.waitUntil("the panel is closed", `!`+openInURL+` && `+inTheView)
		}
		tick("banana", "work/Banana (Europe).zip")
		p.press("\r") // Select all
		count(p, 3)
		if width == 390 {
			p.press("\x1b")
			p.waitUntil("the panel is closed", `!`+openInURL+` && `+inTheView)
		}
		tick("cherry", "work/Cherry.zip")
		p.press(" ")
		count(p, 4)
		p.run(`document.querySelector(".photos-selection [type=submit]").focus()`)
		p.press("\r")
		restored(fmt.Sprint("with the keyboard at ", width), p)
	}

	s.exporter.Sends(summarytest.Bundle(t, entries, pickView...))
	s.ask()
	for _, width := range []int{1440, 390} {
		p := openSized(t, s.url+routes.CollectionSummary("work"), width, 800)
		choose := func(id, path string) {
			t.Helper()
			clickInFrame(p, `[id="`+id+`"]`)
			p.waitUntil("the panel shows "+path, openPath+` === "`+path+`"`)
		}
		done := func() {
			t.Helper()
			if width == 390 {
				p.click(".summary-back-btn")
				p.waitUntil("the panel is closed", `!`+isOpen+` || !`+covers)
			}
		}
		choose("Apple", "work/Apple")
		p.click("[data-summary-tick]")
		count(p, 1)
		done()
		choose("Banana (USA)-zip", "work/Banana (USA).zip")
		p.click("[data-summary-tick]")
		p.click("li:last-child [data-summary-tick]")
		count(p, 3)
		done()
		choose("Cherry-zip", "work/Cherry.zip")
		p.click("[data-summary-tick]")
		count(p, 4)
		done()
		p.click(".photos-selection [type=submit]")
		restored(fmt.Sprint("with the mouse at ", width), p)
	}
}
