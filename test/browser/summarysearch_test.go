package browser

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// "All 14 in Retro Games" on the page Find and restore opens the view of tapeshelf with the same
// search, and it has to find the same 14. One of them is written in JavaScript and the other in
// Go, so this test asks both for texts in which the two languages could differ.
func TestTheViewFindsWhatTheCatalogFinds(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(11, 12))
	letters := []rune("aabbcc11 -_.'*\"%&#+ęĘłŁßİıΣςσæﬁ①½写ガか゛\u0301\u00a0\u2003\ufeff\u0085\n„”’–—́Ⅷ🎮\u200d")
	awkward := func(most int) string {
		all := make([]rune, 1+r.IntN(most))
		for i := range all {
			all[i] = letters[r.IntN(len(letters))]
		}
		return string(all)
	}
	st := storetest.New(t)
	s := catalogtest.FillSummaries(t, st, 240)
	for i := range s.Entries {
		e := &s.Entries[i].Entry
		*e = summary.Entry{Path: e.Path, Title: "t" + awkward(8), Subtitle: awkward(5), Description: awkward(25), Edition: awkward(4), Year: []int{0, 1998, 2001}[i%3], Tags: []string{awkward(4), awkward(4)},
			Fields: map[string]any{"genre": []string{awkward(4), awkward(3)}, "players": float64(r.IntN(4000)-2000) / 16, "note": awkward(9)}}
		if i%5 != 0 {
			e.Group = fmt.Sprint("thing ", i/8)
		}
	}
	for i, e := range []summary.Entry{
		{Title: "Żółw i Łódź", Description: "ZAŻÓŁĆ GĘŚLĄ JAŹŃ"},
		{Title: "Straße nach Ærø", Subtitle: "ὈΔΥΣΣΕΎΣ, ΟΔΟΣ"},
		{Title: "100% *Star* \"quoted\"", Tags: []string{"a&b=c#d+e?f%41", "\\d+ [x] (y)"}},
		{Title: "The King's Quest", Description: "The king’s „quest” – part one"},
		{Title: "Numbers", Fields: map[string]any{"players": 1e21, "genre": "x", "note": 1e-7}},
		{Title: "More numbers", Fields: map[string]any{"players": 0.1 + 0.2, "genre": 123456789012345680000.0, "note": -0.000001}},
		{Title: "İstanbul ISPARTA ılık", Description: "ﬀﬁ ½ ㎏ Ⅷ"},
		{Title: "ファイナルファンタジー", Subtitle: "ファイナル 写真"},
	} {
		e.Path = s.Entries[i].Path
		s.Entries[i].Entry = e
	}
	s.Run(t)

	entries := make([]summary.ViewEntry, len(s.Entries))
	things := map[string]bool{}
	for i, e := range s.Entries {
		entries[i] = summary.ViewEntry{Entry: e.Entry, OnNAS: true}
		things[cmp.Or(e.Group, e.Path)] = true
	}
	searches := strings.Split("ż|zolw|ZÓŁW|lodz|łódź i|jazn gesla|strasse|aero|æro|οδος|ΟΔΟΣ|οδοσ|οδυσσευς|*|\"|*star*|\"quoted\"|%|100%|&|a&b=c#d+e?f%41|\\d+|[x]|(y)|king's|king’s|\"quest\"|„quest”|- part|–|"+
		"1e+21|1e21|1e-7|0.30000000000000004|123456789012345680000|-0|-0.000001|0.000001|istanbul|İSTANBUL|isparta|ilik|ffi|1⁄2|½|kg|viii|Ⅷ|ファイナル|ﾌｧｲﾅﾙ|写|写真|.|1998|1998 t|t|a|b a|\u0085|a\u0085b|a\ufeffb|\ufeff|\u00a0a|🎮|_|thing|described", "|")
	for range 250 {
		e := s.Entries[r.IntN(len(s.Entries))]
		from := []rune(e.Description + "\n" + e.Title + "\n" + e.Edition)
		at := r.IntN(len(from))
		text := string(from[at:min(len(from), at+1+r.IntN(5))])
		if r.IntN(3) == 0 {
			text += " " + string(letters[r.IntN(len(letters))])
		}
		if r.IntN(4) == 0 {
			text = strings.ToUpper(text)
		}
		searches = append(searches, text)
	}

	want, plain := make([]string, len(searches)), make([]string, len(searches))
	found, none := 0, 0
	if err := st.ReadTx(t.Context(), func(q *gen.Queries) error {
		tx := catalog.In(t.Context(), q)
		for i, text := range searches {
			// This is what the page puts into the address of the frame.
			plain[i] = app.PlainSearch(text)
			look := catalog.SummarySearch{Text: text, Collection: s.Collection}
			hits, err := tx.FindThings(look, 6)
			if refused, ok := errors.AsType[*fault.Error](err); ok && refused.Code == fault.BadRequest { // nothing but spaces and accents, and no page leads there
				want[i] = fmt.Sprintf("%d things, %d versions", len(things), len(entries))
				continue
			}
			if err != nil {
				return err
			}
			versions := len(catalogtest.All(t, 100, func(p paging.Request) (paging.Page[catalog.FoundSummary], error) { return tx.SearchSummaries(look, p) }))
			if want[i] = fmt.Sprintf("%d of %d things, %d of %d versions", hits.Count, len(things), versions, len(entries)); versions > 0 {
				found++
			} else {
				none++
			}
			if hits.More {
				t.Fatalf("%q finds more than somebody can compare", text)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found < 100 || none < 5 {
		t.Errorf("%d searches find something and %d nothing, which tests too little", found, none)
	}

	header := games()
	header.Entry = summary.Noun{One: "thing", Many: "things"}
	p := open(t, fileURL(ownView(t, header, entries, nil)))
	list, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	got := value[[]string](p, `(async () => {
		const counts = [];
		for (const text of `+string(list)+`) {
			const changed = new Promise((done) => addEventListener("hashchange", () => done(), { once: true }));
			const before = location.href;
			location.hash = "q=" + encodeURIComponent(text) + "&n=" + counts.length;
			if (location.href !== before) await changed;
			counts.push(document.querySelector("#count").textContent);
		}
		return counts;
	})()`)
	for i, text := range searches {
		if got[i] != want[i] {
			t.Errorf("%+q: the view finds %s, and the catalog %s", text, got[i], want[i])
		}
	}
}

// described asks an exporter about the collection of an archived NAS, and waits for its entries.
func (a *archived) described(entries ...string) {
	a.t.Helper()
	exporter := summarytest.Start(a.t)
	exporter.Sends(summarytest.Bundle(a.t, entries, summarytest.File{Name: "pictures/a.png", Content: summarytest.PNG}))
	c, err := a.app.Collection(a.t.Context(), "films")
	if err == nil {
		_, err = a.app.UpdateCollection(a.t.Context(), "films", c.Version, collection.Changes{Exporter: &collection.ExporterChanges{Address: new(exporter.URL())}})
	}
	if err == nil {
		_, err = a.app.UpdateSummary(a.t.Context(), "films")
	}
	if err != nil {
		a.t.Fatal(err)
	}
	a.waitFor("the entries are there", func() bool {
		s, err := a.app.Summary(a.t.Context(), "films")
		return err == nil && s.Last != nil && s.Running == nil
	})
}

// Somebody remembers a film, not the name of its folder, and gets it back: from a word to the
// files on the disk, with the keyboard only, and with a look at the summary on the way.
func TestFromAWordToARestore(t *testing.T) {
	t.Parallel()
	a := newArchived(t)
	a.described(
		`{"path":"work/First","title":"Żubr","subtitle":"Nature","year":1998,"description":"A bison walks through the forest.","group":"zubr","edition":"Director’s cut","picture":"pictures/a.png"}`,
		`{"path":"work/Second","title":"Żubr","subtitle":"Nature","group":"zubr","edition":"Television","fields":{"director":["Nobody"]}}`,
		`{"path":"work/Second/notes.txt","title":"Notes about the forest"}`,
	)
	if err := errors.Join(os.RemoveAll(filepath.Join(a.root, "work", "First")), os.Mkdir(filepath.Join(a.root, "back"), 0o755)); err != nil {
		t.Fatal(err)
	}
	a.write()
	a.waitFor("the folder is gone", func() bool {
		found, err := a.app.Search(t.Context(), collection.Search{Text: "work/First"}, paging.Request{Limit: 10})
		return err == nil && len(found.Items) == 0
	})
	url := serve(t, behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))
	p := open(t, url+routes.Restore())
	const titles = `[...document.querySelectorAll(".found-card b")].map(b => b.textContent).join()`
	p.run(`document.querySelector("#restore-q").focus()`)
	p.press("forest")
	p.waitUntil("the strip has two things", titles+` === "Notes about the forest,Żubr"`)
	p.search("nobody")
	p.waitUntil("the strip has what a field says", titles+` === "Żubr"`)
	p.search("forest")
	p.waitUntil("the strip has both again", titles+` === "Notes about the forest,Żubr"`)
	p.run(`document.querySelector("#restore-q").focus(); document.querySelector("#restore-q").setSelectionRange(99, 99)`)
	p.press(" bison")
	p.waitUntil("the strip has one thing", titles+` === "Żubr" && document.querySelector("#restore-q").value === "forest bison"`)
	settled := `!document.querySelector("#restore-form.htmx-request")`

	// Tab leads to the versions, and Enter opens them and keeps the focus.
	tabTo := func(what, condition string) {
		t.Helper()
		for range 30 {
			p.press("\t")
			if value[bool](p, `Boolean(`+condition+`)`) {
				return
			}
		}
		t.Fatalf("no Tab leads to %s", what)
	}
	p.waitUntil("the search has ended", settled)
	tabTo("the versions", `document.activeElement.name === "show"`)
	p.press(kb.Enter)
	p.waitUntil("the versions are open", `document.querySelectorAll(".found-versions li").length === 2 && document.activeElement.name === "show" && document.activeElement.ariaExpanded === "true" && `+settled)
	first := value[string](p, `document.querySelector(".found-versions li").innerText`)
	for _, text := range []string{"Director’s cut", "First", "T001", "deleted from NAS"} {
		if !strings.Contains(strings.ReplaceAll(first, "\n", " "), text) {
			t.Errorf("%q is not in the first version: %s", text, first)
		}
	}
	tabTo("the first version", `document.activeElement.type === "checkbox"`)
	p.press(" ")
	p.waitUntil("the version is selected", panelSays("Restore 4 files")+` && document.activeElement.type === "checkbox" && document.activeElement.checked && `+settled)
	if n := value[int](p, `document.querySelectorAll('#restore-form input[type="checkbox"]:checked').length`); n != 1 {
		t.Errorf("%d boxes are ticked", n)
	}

	// The link to all of them opens the view with the same search.
	tabTo("the link to all hits", `document.activeElement.closest(".found-links")`)
	p.press(kb.Enter)
	p.waitUntil("the summary is there", `location.pathname === "`+routes.CollectionSummary("films")+`" && document.querySelector("iframe")?.src.endsWith("#q=forest%20bison")`)
	p.waitUntil("the view is there", `document.readyState === "complete"`)
	p.run(`window.chosen = ""; addEventListener("message", (e) => { chosen = e.data.path ?? chosen }); document.querySelector("iframe").focus()`)
	p.press("\t\t\t\t\t\t\t") // over the search, the menu for the tape, Grid, List, the versions and Show all
	p.press("\r")
	p.waitUntil("the first film is the one that was searched for", `chosen === "work/First"`)
	// Going back closes the entry first, and leaves the page then. What is selected stays beside
	// the frame all the time.
	p.waitUntil("the film is open", openInURL+` !== ""`)
	p.run(`history.back()`)
	p.waitUntil("the film is closed", openInURL+` === ""`)
	if err := p.tab.Back(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the selection is still there", panelSays("Restore 4 files")+` && document.querySelectorAll(".found-versions li").length === 2`)

	// A link that only the keyboard finds leads to the restore.
	p.run(`document.querySelector("#restore-q").focus()`)
	tabTo("the link to the restore", `document.activeElement.classList.contains("found-jump")`)
	if !value[bool](p, `document.activeElement.getBoundingClientRect().width > 50`) {
		t.Error("the link to the restore cannot be seen when it has the focus")
	}
	p.press(kb.Enter)
	p.waitUntil("the panel has the focus", `document.activeElement.id === "restore-panel"`)
	p.planSays("to insert T001;")
	tabTo("another folder", `document.activeElement.name === "to"`)
	p.run(`document.querySelector('[name="to"][value="other"]').click()`)
	p.waitUntil("the field for the folder is there", `document.querySelector("#restore-other").checkVisibility() && `+settled)
	p.run(`document.querySelector("#restore-other").focus()`)
	p.press(a.root + "/back")
	p.press("\t")
	p.planSays("free at " + a.root + "/back")
	p.run(`document.querySelector('` + restoreButton + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the job is on Jobs", `location.pathname === "/jobs" && `+shows("#jobs-running-card", "T001"))
	list, err := a.app.Jobs(t.Context(), []job.State{job.Running, job.Waiting}, paging.Request{Limit: 10})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("the jobs are %+v, %v", list.Items, err)
	}
	a.waitFor("the job needs the first tape", func() bool { return a.state(list.Items[0].ID) == job.Waiting })
	a.change(a.tapes[0])
	p.waitUntil("the job has ended", shows("#jobs-done", "4 files were restored to "+a.root+"/back."))
	for name, want := range a.files {
		got, err := os.ReadFile(filepath.Join(a.root, "back", name))
		if there := strings.HasPrefix(name, "work/First/"); there && !bytes.Equal(got, want) || !there && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q has %d bytes, %v", name, len(got), err)
		}
	}
}

// On a telephone, the selection stays at the lower edge, and leads to the restore.
func TestHitsInANarrowWindow(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))+demo.URL(fixture.Everyday, routes.RestoreWith(routes.RestoreView{Text: "tomb"})))
	p.resize(390)
	p.run(`document.querySelector(".found-card input").scrollIntoView({ block: "center" })`)
	p.click(".found-card input")
	const bar = `document.querySelector(".restore-bar")`
	p.waitUntil("the bar has the selection", bar+`?.querySelector("h2").textContent.startsWith("Restore ")`)
	if bottom := value[float64](p, `innerHeight - `+bar+`.getBoundingClientRect().bottom`); bottom < 0 || bottom > 20 {
		t.Errorf("the bar is %v px above the lower edge", bottom)
	}
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page is too wide: %s", wide)
	}
	p.click(".restore-bar a")
	p.waitUntil("the panel is in sight", `document.querySelector("#restore-panel").getBoundingClientRect().top < innerHeight / 2`)
	p.resize(1440)
	if value[bool](p, bar+`.checkVisibility()`) {
		t.Error("a wide window has the bar too")
	}
}
