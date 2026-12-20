package browser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// Entries that are versions of one thing, in the view of tapeshelf. These tests open it from
// files, as those in ownview_test.go.

// versions returns the entries of 40 games: "Solo 01" and so on have one version, "Pair" has 3 and
// "Many" 31. Each is on T007, and the second of "Pair" on no tape.
func versions() []summary.ViewEntry {
	one, two := summary.Named{ID: "T007", Name: "Games Vol. 1"}, summary.Named{ID: "T011", Name: "Games Vol. 2"}
	add := func(title, path, group, edition string, tapes ...summary.Named) summary.ViewEntry {
		return summary.ViewEntry{Entry: summary.Entry{Path: "games/" + path, Title: title, Subtitle: "System", Year: 1990, Group: group, Edition: edition,
			Fields: map[string]any{"genre": "Puzzle"}}, Tapes: tapes, OnNAS: true}
	}
	var all []summary.ViewEntry
	for i := 1; i <= 38; i++ {
		group := "" // a group with one entry is as none
		if i%2 == 0 {
			group = fmt.Sprint("solo ", i)
		}
		all = append(all, add(fmt.Sprintf("Solo %02d", i), fmt.Sprintf("solo %02d.zip", i), group, "World", one))
	}
	all = append(all, add("Pair", "pair a.zip", "pair", "Europe", one), add("Pair", "pair b.zip", "pair", "Japan"), add("Der Pair", "pair c.zip", "pair", "Germany, Rev 1", two))
	all[38].Description, all[39].Year, all[40].Links = "A story from Europe", 1991, map[string]string{"Shelf": "https://shelf.example/3"}
	for i := range 31 {
		all = append(all, add("Many", fmt.Sprintf("many/%02d.zip", i), "many", "", one, two))
	}
	return all
}

// stackOf finds the tile or the row of a stack.
func stackOf(title string) string {
	return `[...document.querySelectorAll("#entries button")].find(b => (b.querySelector(".tile-title") ?? b).textContent === "` + title + `")`
}

// rowsOf is what the list of versions says, such as "Europe|pair a.zip|T007|1990".
const rowsOf = `[...document.querySelectorAll(".versions li")].map(li => [...li.querySelectorAll("b, code, .version-name > span, .version-facts > *")].map(e => e.textContent).filter(Boolean).join("|") || li.textContent).join("\n")`

func (p *page) wantVersions(when, want string) {
	p.t.Helper()
	if got := value[string](p, rowsOf); got != want {
		p.t.Errorf("%s: the versions are\n%s\nwant\n%s", when, got, want)
	}
}

func TestVersionsAreStacked(t *testing.T) {
	t.Parallel()
	p := open(t, fileURL(ownView(t, games(), versions(), nil)))
	p.run(`window.messages = []; onmessage = (e) => messages.push(e.data.path)`)
	p.click("#as-grid")
	counts := func(when, want string) {
		t.Helper()
		p.waitUntil(when+" the page counts "+want, `document.querySelector("#count").textContent === "`+want+`"`)
	}
	tile := func(title string) string {
		return value[string](p, `[...`+stackOf(title)+`.children].map(e => e.textContent).join("|")`)
	}
	counts("at first", "40 games, 72 versions")
	if n := value[int](p, `document.querySelectorAll("#entries .cards").length`); n != 2 {
		t.Errorf("%d tiles look like a stack", n)
	}
	// The facts are those of all versions, and the name of the button has the number of them.
	for title, want := range map[string]string{
		"Solo 02":  "Solo 02|Solo 02|System|T0071990",
		"Der Pair": "Der Pair3 versions|Der Pair|3 versions|System|1 not on tape yet1990",
		"Many":     "Many31 versions|Many|31 versions|System|T007+11990",
	} {
		if got := tile(title); got != want {
			t.Errorf("the tile of %s is %q, want %q", title, got, want)
		}
	}

	// Opening it chooses the first version. The others are chosen in the list, which keeps the
	// focus, and the page around this one gets each path.
	p.run(stackOf("Der Pair") + `.focus()`)
	p.press("\r")
	p.waitUntil("the stack is open", `document.activeElement.id === "entry-title" && document.activeElement.textContent === "Der Pair"`)
	const all = "Germany, Rev 1|pair c.zip|T011|1990\nEurope|Pair|pair a.zip|T007|1990\nJapan|Pair|pair b.zip|not on tape yet|1991"
	p.wantVersions("opened", all)
	inPanel := func(when string, wanted ...string) {
		t.Helper()
		got := value[string](p, `document.querySelector("#entry h2").textContent + "|" + document.querySelector(".entry-details").innerText`)
		for _, text := range wanted {
			if !strings.Contains(got, text) {
				t.Errorf("%s: %q is not in the entry:\n%s", when, text, got)
			}
		}
	}
	inPanel("the first version", "Der Pair|", "https://shelf.example/3", "games/pair c.zip", "T011 Games Vol. 2")
	on := func(edition string) string {
		return `document.activeElement.classList.contains("version") && document.activeElement.querySelector("b").textContent === "` + edition + `"`
	}
	p.press("\t") // the button that closes it
	p.press("\t")
	p.waitUntil("the chosen version has the focus", on("Germany, Rev 1"))
	p.press(kb.ArrowDown)
	p.press("\r")
	p.waitUntil("the second one has the focus and is chosen", on("Europe")+` && document.activeElement.getAttribute("aria-current") === "true" && document.querySelectorAll(".version[aria-current]").length === 1`)
	inPanel("the second version", "Pair|", "A story from Europe", "games/pair a.zip", "T007 Games Vol. 1")
	p.press(kb.End)
	p.press(" ")
	p.waitUntil("the last one is chosen", on("Japan")+` && document.activeElement.getAttribute("aria-current") === "true"`)
	inPanel("the last version", "Pair|", "games/pair b.zip", "Not on tape yet")
	p.waitUntil("three messages came", `messages.length >= 3`)
	if got := value[string](p, `document.querySelectorAll(".version[tabindex='0']").length + " " + messages.join()`); got != "1 games/pair c.zip,games/pair a.zip,games/pair b.zip" {
		t.Errorf("the messages are %s", got)
	}
	p.press("\x1b")
	p.waitUntil("the tile has the focus again", `document.querySelector("#entry").hidden && document.activeElement === `+stackOf("Der Pair"))

	// Only an entry without versions has no list.
	p.run(stackOf("Solo 01") + `.click()`)
	if got := value[string](p, `[document.querySelector(".versions").hidden, document.querySelector(".entry-name .small").textContent].join()`); got != "true,System · 1990 · World" {
		t.Errorf("an entry that stands for itself is %s", got)
	}
	p.run(stackOf("Many") + `.click()`)
	if got := value[string](p, `document.querySelector(".versions h3").textContent + " " + document.querySelectorAll(".version").length + " " + document.querySelector(".version").innerText`); !strings.HasPrefix(got, "31 versions 31 00.zip") {
		t.Errorf("the stack with 31 versions is %s", got)
	}

	// The list has the same stacks.
	p.press("\x1b")
	p.click("#as-list")
	if got := value[string](p, `[`+stackOf("Many")+`.getAttribute("aria-label"), `+stackOf("Many")+`.closest("th").querySelector(".small").textContent, document.querySelector("table").getAttribute("aria-rowcount")].join("|")`); got != "Many, 31 versions|31 versionsSystem|41" {
		t.Errorf("the row of a stack is %s", got)
	}
	p.run(stackOf("Many") + `.click()`)
	p.waitUntil("it opens", `document.querySelectorAll(".version").length === 31`)

	// Without stacks, each version is a tile that says which one it is.
	p.press("\x1b")
	p.click("#as-grid")
	p.click("#stacked")
	counts("without stacks,", "72 versions")
	if got := value[string](p, `[document.querySelectorAll("#entries .cards").length, [...document.querySelectorAll(".tile-sub")].filter(e => e.textContent === "System · Japan").length].join()`); got != "0,1" {
		t.Errorf("without stacks, the tiles are %s", got)
	}
	p.typed("solo", "38 of 72 versions")
	p.click("#stacked")
	counts("with stacks again,", "38 of 40 games, 38 of 72 versions")
}

// A stack is there if one version fits, and then that one comes first. The menu for the tapes
// leaves nothing of the others.
func TestTheSearchInStacks(t *testing.T) {
	t.Parallel()
	entries := versions()
	entries[40].Fields["genre"] = "Action" // "Der Pair"
	for i := range entries[41:] {
		if i%2 == 1 {
			entries[41+i].Tapes = entries[41+i].Tapes[:1]
		}
	}
	p := open(t, fileURL(ownView(t, games(), entries, nil)))
	p.click("#as-grid")
	choose := func(menu, option, count string) {
		t.Helper()
		p.run(`{ const s = [...document.querySelectorAll("#filters label")].find(l => l.firstChild.textContent === "` + menu + `").querySelector("select");
			s.value = [...s.options].find(o => o.textContent === "` + option + `").value; s.dispatchEvent(new Event("change")) }`)
		p.waitUntil("the menu has chosen "+count, `document.querySelector("#count").textContent === "`+count+`"`)
	}
	open := func(title string) {
		t.Helper()
		p.run(stackOf(title) + `.click()`)
	}

	p.typed("japan", "1 of 40 games, 1 of 72 versions")
	open("Pair") // not "Der Pair", which does not fit
	p.wantVersions("with a search", "Japan|pair b.zip|not on tape yet|1991\nOther versions\nGermany, Rev 1|Der Pair|pair c.zip|T011|1990\nEurope|pair a.zip|T007|1990")
	if got := value[string](p, `document.querySelector(".versions h3").textContent + "|" + document.querySelector("#entry code").textContent`); got != "1 of 3 versions found|pair b.zip" {
		t.Errorf("above the versions is %s", got)
	}
	// The list of an open stack goes with the search, and what was chosen stays.
	p.typed("story", "1 of 40 games, 1 of 72 versions") // as before, so it can be the old search
	p.waitUntil("the search is done", `document.querySelector("#how").textContent.includes("story") && document.querySelectorAll(".version").length === 3`)
	p.wantVersions("with another search", "Europe|pair a.zip|T007|1990\nOther versions\nGermany, Rev 1|Der Pair|pair c.zip|T011|1990\nJapan|pair b.zip|not on tape yet|1991")
	if got := value[string](p, `document.querySelector(".version[aria-current] b").textContent`); got != "Japan" {
		t.Errorf("the chosen version is %s", got)
	}
	p.run(`document.querySelector("#all").click()`)
	choose("Genre", "Action", "1 of 40 games, 1 of 72 versions")
	if got := value[string](p, tiles+`.join()`); got != "Der Pair" {
		t.Errorf("the menu for the genre leaves %s", got)
	}
	// With another first version, the stack has another place.
	choose("Genre", "Puzzle", "40 of 40 games, 71 of 72 versions")
	if got := value[string](p, tiles+`.slice(0, 3).join()`); got != "Many,Pair,Solo 01" {
		t.Errorf("the first tiles are %s", got)
	}
	choose("Genre", "All", "40 games, 72 versions")

	choose("Tape", "T011 Games Vol. 2", "2 of 40 games, 17 of 72 versions")
	open("Many")
	if got := value[string](p, `document.querySelector(".versions h3").textContent + " " + document.querySelectorAll(".version").length`); got != "16 versions 16" {
		t.Errorf("of the 31 versions, the tape has %s", got)
	}
	// Only one version of the pair is left, so it is an entry like any other.
	open("Der Pair")
	if got := value[string](p, `[`+stackOf("Der Pair")+`.querySelector(".cards"), `+stackOf("Der Pair")+`.querySelector(".tile-sub").textContent, document.querySelector(".versions").hidden].join("|")`); got != "|System · Germany, Rev 1|true" {
		t.Errorf("the only version on the tape is %s", got)
	}
	choose("Tape", "On no tape", "1 of 40 games, 1 of 72 versions")
	choose("Tape", "T007 Games Vol. 1", "40 of 40 games, 70 of 72 versions")
}

// The tile is that of the first version: one with a picture, then by title and path. It is the
// same however the entries are ordered, and on a tape there is only what the tape has.
func TestTheFirstVersionOfAStack(t *testing.T) {
	t.Parallel()
	tape := []summary.Named{{ID: "T007", Name: "Games Vol. 1"}}
	entry := func(path, title, edition, picture string) summary.ViewEntry {
		e := summary.ViewEntry{Entry: summary.Entry{Path: path, Title: title, Group: "g", Edition: edition}, OnNAS: path != "c", Tapes: tape}
		if picture != "" {
			e.Picture = &summary.ViewPicture{File: "pictures-001.js", ID: picture}
		}
		return e
	}
	all := []summary.ViewEntry{entry("a", "B", "no picture", ""), entry("d", "B", "third", "1"), entry("b", "B", "second", "2"), entry("c", "A", "gone", ""), entry("e", "The AA", "first", "3")}
	h := games()
	for _, ofTape := range []bool{false, true} {
		if ofTape {
			h.Tape = &tape[0]
		}
		for turn := range 2 {
			entries := append(append([]summary.ViewEntry{}, all[turn*2:]...), all[:turn*2]...)
			p := open(t, fileURL(ownView(t, h, entries, map[string][]string{"pictures-001.js": {"1", "2", "3"}})))
			p.run(`document.querySelector("#entries button").click()`)
			if got := value[string](p, `[...document.querySelectorAll(".version b")].map(e => e.textContent).join()`); got != "first,second,third,gone,no picture" {
				t.Errorf("on a tape %v, turn %d: the versions are %s", ofTape, turn, got)
			}
			facts := value[string](p, `document.querySelector(".facts").textContent + "|" + document.querySelector("#tape-sub").textContent.slice(0, 18)`)
			if want := map[bool]string{false: "T0071 deleted from NAS|", true: "|1 game, 5 versions"}[ofTape]; facts != want {
				t.Errorf("on a tape %v: the tile says %q, want %q", ofTape, facts, want)
			}
		}
	}
}

// Texts of somebody else stay texts in the list, a group can have any name, and a stack with
// thousands of versions does not stop the browser. On a phone everything fits.
func TestStrangeStacks(t *testing.T) {
	t.Parallel()
	const evil = `<img src=x onerror="window.hit = 1">`
	var entries []summary.ViewEntry
	for i, group := range []string{"__proto__", "__proto__", "constructor", evil, evil, "7"} {
		entries = append(entries, summary.ViewEntry{Entry: summary.Entry{Path: fmt.Sprintf("evil/%d%s", i, strings.ReplaceAll(evil, "/", "")), Title: evil, Group: group, Edition: evil + strings.Repeat("long", 60)}, OnNAS: true})
	}
	for i := range 5000 {
		entries = append(entries, summary.ViewEntry{Entry: summary.Entry{Path: fmt.Sprintf("all/%04d", i), Title: "All", Group: "all"}, OnNAS: true})
	}
	p := open(t, fileURL(ownView(t, games(), entries, nil)))
	p.resize(390)
	if got := value[string](p, `document.querySelector("#count").textContent`); got != "5 games, 5,006 versions" {
		t.Errorf("there are %s", got)
	}
	for _, view := range []string{"#as-grid", "#as-list"} {
		p.click(view)
		if wide := value[string](p, tooWide); wide != "" {
			t.Errorf("%s: the page is too wide: %s", view, wide)
		}
	}
	p.run(`[...document.querySelectorAll("#entries button")].find(b => b.getAttribute("aria-label") && b.textContent !== "All").click()`)
	if got := value[string](p, `[window.hit, document.querySelectorAll("main img").length, document.querySelectorAll(".version").length, document.querySelector(".version b").textContent.startsWith("<img"), `+tooWide+`].join()`); got != ",0,2,true," {
		t.Errorf("the hostile stack is %s", got)
	}
	if small := value[string](p, strings.Replace(tooSmall, `document.querySelector("main")`, `document.querySelector("#entry")`, 1)); small != "" {
		t.Errorf("too small for a thumb:\n%s", small)
	}
	p.click(".close")

	p.run(stackOf("All") + `.click()`)
	listed := func(n int) {
		t.Helper()
		p.waitUntil(fmt.Sprint(n, " versions are listed"), fmt.Sprintf(`document.querySelectorAll(".version").length === %d`, n))
	}
	listed(200)
	p.run(`document.querySelector(".versions .link").click()`)
	listed(400)
	if got := value[string](p, `document.activeElement.querySelector("b").textContent`); got != "0200" {
		t.Errorf("after more versions came, the focus is on %s", got)
	}
}

// What an exporter without groups has said is shown as if nobody had thought of versions.
func TestWithoutGroupsNothingIsStacked(t *testing.T) {
	t.Parallel()
	entries := versions()
	for i := range entries {
		entries[i].Group, entries[i].Edition = "", ""
	}
	p := open(t, fileURL(ownView(t, games(), entries, nil)))
	p.click("#as-grid")
	if got := value[string](p, `[document.querySelector("#count").textContent, document.querySelector("#stacking").hidden, document.querySelectorAll("#entries .cards, #entries .many").length, document.body.innerText.includes("version")].join()`); got != "72 games,true,0,false" {
		t.Errorf("without groups the page is %s", got)
	}
	p.typed("pair", "3 of 72 games")
	p.run(`document.querySelector("#entries button").click()`)
	if !value[bool](p, `document.querySelector(".versions").hidden`) {
		t.Error("an entry has a list of versions")
	}
}

// The page around the view shows the entry, but only the view knows the other versions of it.
func TestAStackWithAPanel(t *testing.T) {
	t.Parallel()
	h := games()
	h.Panel = true
	p := open(t, fileURL(ownView(t, h, versions(), nil)))
	p.run(`window.messages = []; onmessage = (e) => messages.push(e.data.path)`)
	p.click("#as-grid")
	p.run(stackOf("Der Pair") + `.click()`)
	p.run(`document.querySelectorAll(".version")[1].click()`)
	p.waitUntil("both messages came", `messages.join() === "games/pair c.zip,games/pair a.zip"`)
	if got := value[string](p, `[document.querySelector("#entry").hidden, document.querySelectorAll(".version").length, document.querySelector(".entry-details").hidden].join()`); got != "false,3,true" {
		t.Errorf("the stack is %s", got)
	}
	p.run(stackOf("Solo 01") + `.click()`)
	p.waitUntil("an entry without versions needs nothing", `document.querySelector("#entry").hidden && messages.at(-1) === "games/solo 01.zip"`)
}
