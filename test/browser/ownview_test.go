package browser

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/web/static"
)

// These tests open the view of tapeshelf from files, as somebody will do it with a tape. What
// is different in the frame of the page is in summaryframe_test.go.

// ownView writes the view of tapeshelf with these entries into a folder. pictures has the ids
// of the pictures in each file.
func ownView(t *testing.T, h summary.ViewHeader, entries []summary.ViewEntry, pictures map[string][]string) (folder string) {
	t.Helper()
	folder = t.TempDir()
	var small bytes.Buffer
	err := jpeg.Encode(&small, image.NewGray(image.Rect(0, 0, 3, 4)), nil)
	write := func(name string, content func(*os.File) error) {
		f, openErr := os.Create(filepath.Join(folder, name))
		if openErr != nil {
			t.Fatal(openErr)
		}
		err = errors.Join(err, content(f), f.Close())
	}
	for name, content := range static.SummaryView() {
		write(name, func(f *os.File) error { _, err := f.Write(content); return err })
	}
	write("data.js", func(f *os.File) error {
		return summary.WriteViewData(f, h, func(yield func(summary.ViewEntry, error) bool) {
			for _, e := range entries {
				if !yield(e, nil) {
					return
				}
			}
		})
	})
	for name, ids := range pictures {
		write(name, func(f *os.File) error {
			return summary.WriteViewPictures(f, name, func(yield func(summary.SmallPicture, error) bool) {
				for _, id := range ids {
					if !yield(summary.SmallPicture{ID: id, JPEG: small.Bytes()}, nil) {
						return
					}
				}
			})
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func fileURL(folder string) string { return "file://" + filepath.ToSlash(folder) + "/index.html" }

// games is what the header of data.js says in these tests.
func games() summary.ViewHeader {
	return summary.ViewHeader{
		Collection: summary.Named{ID: "games", Name: "Games"}, Exporter: summary.Program{Name: "shelf", Version: "1"}, GeneratedAt: time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC),
		Entry:  summary.Noun{One: "game", Many: "games"},
		Fields: []summary.Field{{Name: "genre", Label: "Genre", Filter: true}, {Name: "players", Label: "Players"}, {Name: "note", Label: "Note", Detail: true}},
	}
}

// typed puts a text into the search, and waits until it counts.
func (p *page) typed(text, count string) {
	p.t.Helper()
	p.run(`document.querySelector("#search").select(); document.querySelector("#search").focus()`)
	if text == "" {
		p.press(kb.Backspace)
	} else {
		p.press(text)
	}
	p.waitUntil("the search finds "+count, `document.querySelector("#count").textContent === "`+count+`"`)
}

// What somebody can choose, such as "Game 00001 Game 00002".
const tiles = `[...document.querySelectorAll("#entries button .tile-title, #entries button.title")].map(e => e.textContent)`

func TestASummaryWith50000Entries(t *testing.T) {
	t.Parallel()
	const n = 50_000
	entries, pictures := make([]summary.ViewEntry, n), map[string][]string{}
	tapes := []summary.Named{{ID: "T007", Name: "Games Vol. 1"}, {ID: "T011", Name: "Games Vol. 2"}}
	for i := range entries {
		e := &entries[i]
		e.Entry = summary.Entry{Path: fmt.Sprintf("games/%05d.zip", i), Title: fmt.Sprintf("Game %05d", i), Subtitle: "System", Year: 1980 + i%40,
			Fields: map[string]any{"genre": []string{[]string{"Action", "Puzzle", "Racing"}[i%3]}, "players": i % 5}}
		e.OnNAS, e.Tapes = true, tapes[i%2:i%2+1]
		e.Picture = &summary.ViewPicture{File: summary.PicturesFile(1 + i/summary.PicturesInFile), ID: fmt.Sprint(i)}
		pictures[e.Picture.File] = append(pictures[e.Picture.File], e.Picture.ID)
	}
	entries[33_333].Title, entries[33_333].Description, entries[33_333].Tags = "Zażółć gęślą jaźń", "Over the hills of Łódź", []string{"ulubiona"}
	entries[33_333].Fields["genre"] = "Racing"
	entries[33_333].Tapes = tapes
	// The last files are missing, as after somebody has copied only a part of a tape.
	for _, name := range []string{summary.PicturesFile(100), summary.PicturesFile(99)} {
		delete(pictures, name)
	}
	p := open(t, fileURL(ownView(t, games(), entries, pictures)))
	p.allow("pictures-099.js")
	p.allow("pictures-100.js")

	// Wherever somebody scrolls, only what is in sight is there.
	bounded := func(when string) {
		t.Helper()
		if n := value[int](p, `document.querySelectorAll("*").length`); n > 1500 {
			t.Errorf("%s, the page has %d elements", when, n)
		}
	}
	const pictured = `[...document.querySelectorAll(".cover img")].some(i => i.naturalWidth === 3 && i.getBoundingClientRect().top < innerHeight && i.getBoundingClientRect().bottom > 0)`
	p.waitUntil("pictures are in sight", pictured)
	bounded("at the top")
	for _, part := range []string{"0.3", "0.8", "0.5"} {
		p.run(`scrollTo(0, document.documentElement.scrollHeight * ` + part + `)`)
		p.waitUntil("pictures are in sight at "+part, pictured)
		bounded("at " + part)
	}
	p.run(`scrollTo(0, document.documentElement.scrollHeight)`)
	p.waitUntil("the last one is in sight", tiles+`.includes("Game 49999")`)
	p.waitUntil("a tile without its picture shows the title", `[...document.querySelectorAll(".cover--title")].some(e => e.textContent === "Game 49999")`)
	bounded("at the end")
	if kept := value[int](p, `document.querySelectorAll("head script").length`); kept > 2 {
		t.Errorf("%d scripts with pictures are in the page", kept)
	}

	// The search folds letters as tapeshelf does, in all texts of an entry, and goes with the
	// menus.
	for _, text := range []string{"zazolc gesla", "JAŹŃ", "lodz hills", "ŁÓDŹ", "Ulubiona"} {
		p.typed(text, "1 of 50,000 games")
	}
	p.typed("game 0000", "14 of 50,000 games")
	choose := func(menu, option, count string) {
		t.Helper()
		p.run(`{ const s = [...document.querySelectorAll("#filters label")].find(l => l.firstChild.textContent === "` + menu + `").querySelector("select");
			s.value = [...s.options].find(o => o.textContent === "` + option + `").value; s.dispatchEvent(new Event("change")) }`)
		p.waitUntil("the menu has chosen "+count, `document.querySelector("#count").textContent === "`+count+`"`)
	}
	choose("Genre", "Racing", "4 of 50,000 games")
	choose("Tape", "T011 Games Vol. 2", "1 of 50,000 games")
	if got := value[string](p, tiles+`.join()`); got != "Game 00005" {
		t.Errorf("the search and the menus leave %s", got)
	}
	p.typed("nothing like it", "0 of 50,000 games")
	if got := value[string](p, `document.querySelector("#end").textContent`); got != "Nothing was found." {
		t.Errorf("without a result, the page says %q", got)
	}
	// What was typed last does not come again when somebody is already further down.
	if got := value[float64](p, `new Promise(done => {
		const search = document.querySelector("#search");
		search.value = "game"; search.dispatchEvent(new Event("input"));
		document.querySelector("#all").click();
		scrollTo(0, 5000);
		setTimeout(() => { done(scrollY); scrollTo(0, 0) }, 150); // after the search, which waits as long
	})`); got != 5000 {
		t.Errorf("after a search was taken back, the list jumped to %v", got)
	}
	p.waitUntil("all are there again", `document.querySelector("#count").textContent === "50,000 games" && document.activeElement.id === "search" && `+tiles+`[0] === "Game 00000"`)

	// The list has the declared fields as columns, without the details.
	p.click("#as-list")
	if got := value[string](p, `[...document.querySelectorAll("thead th")].map(e => e.textContent).join()`); got != "Game,Genre,Players,Year" {
		t.Errorf("the columns are %s", got)
	}
	p.run(`scrollTo(0, document.documentElement.scrollHeight)`)
	p.waitUntil("the last row is in sight", tiles+`.includes("Zażółć gęślą jaźń")`)
	bounded("at the end of the list")
	// All of them are there for somebody who hears the table.
	if got := value[string](p, `document.querySelector("table").getAttribute("aria-rowcount") + " " + [...document.querySelectorAll("tbody tr:not(.gap)")].at(-1).getAttribute("aria-rowindex")`); got != "50001 50001" {
		t.Errorf("the rows have the numbers %s", got)
	}

	// An entry, and the way back to where somebody was.
	before := value[float64](p, `scrollY`)
	p.run(`[...document.querySelectorAll("button.title")].at(-1).focus({ preventScroll: true })`)
	p.press("\r")
	p.waitUntil("the entry is open", `document.activeElement.id === "entry-title"`)
	opened := value[string](p, `document.querySelector("#entry").innerText`)
	for _, text := range []string{"Zażółć gęślą jaźń", "Over the hills of Łódź", "ulubiona", "Racing", "T007 Games Vol. 1", "T011 Games Vol. 2", "games/33333.zip"} {
		if !strings.Contains(opened, text) {
			t.Errorf("%q is missing in the entry:\n%s", text, opened)
		}
	}
	p.press("\x1b")
	p.waitUntil("the entry has the focus again", `document.querySelector("#entry").hidden && document.activeElement.textContent === "Zażółć gęślą jaźń"`)
	if after := value[float64](p, `scrollY`); after < before-200 || after > before+200 {
		t.Errorf("the list was at %v, and is at %v", before, after)
	}
}

// Everything works without a mouse, also from a phone to a wide window.
func TestTheOwnViewWithTheKeyboard(t *testing.T) {
	t.Parallel()
	var entries []summary.ViewEntry
	for i := range 300 {
		entries = append(entries, summary.ViewEntry{Entry: summary.Entry{Path: fmt.Sprint(i), Title: fmt.Sprintf("Game %03d", i)}, OnNAS: true})
	}
	entries[7].Title = "The Game 2000" // sorted as "Game 2000", which is behind "Game 299"
	p := open(t, fileURL(ownView(t, games(), entries, nil)))
	p.click("#as-grid")
	focus := func(title string) {
		t.Helper()
		p.waitUntil("the focus is on "+title, `document.activeElement.textContent.includes("`+title+`") && (({ top, bottom }) => top >= 0 && bottom <= innerHeight)(document.activeElement.getBoundingClientRect())`)
	}
	p.run(`document.querySelector("#entries button").focus()`)
	p.press("\t")
	focus("Game 001")
	const right, down, home, end = kb.ArrowRight, kb.ArrowDown, kb.Home, kb.End
	p.press(right)
	focus("Game 002")
	columns := value[int](p, `new Set([...document.querySelectorAll("#entries li")].map(e => e.style.left)).size`)
	p.press(down)
	focus(fmt.Sprintf("Game %03d", 2+columns+1)) // "Game 007" is at the end
	p.press(end)
	focus("The Game 2000")
	p.press("\r")
	p.waitUntil("the entry is open", `document.activeElement.id === "entry-title" && document.activeElement.textContent === "The Game 2000"`)
	p.press("\t")
	p.waitUntil("the next one is the button", `document.activeElement.getAttribute("aria-label") === "Close"`)
	p.press("\r")
	focus("The Game 2000")
	p.press(home)
	focus("Game 000")

	// On a phone, the entry is all there is, and a thumb can reach everything.
	p.resize(390)
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page is too wide: %s", wide)
	}
	p.press("\r")
	p.waitUntil("the entry is open", `document.activeElement.id === "entry-title"`)
	if got := value[string](p, `(({ x, y, width, height }) => [x, y, width, height].join(" "))(document.querySelector("#entry").getBoundingClientRect())`); got != "0 0 390 844" {
		t.Errorf("the entry is at %s", got)
	}
	p.click(".close")
	focus("Game 000")
	if small := value[string](p, strings.Replace(tooSmall, `document.querySelector("main")`, `document.querySelector(".tools")`, 1)); small != "" {
		t.Errorf("too small for a thumb:\n%s", small)
	}
	for _, name := range []string{`document.querySelector("#search").labels[0].textContent`, `document.querySelector("#filters select")?.labels[0].firstChild.textContent ?? "no menu"`} {
		if got := value[string](p, name); got != "Search" && got != "no menu" {
			t.Errorf("a field is called %q", got)
		}
	}
}

// Data of somebody else is only ever a text.
func TestHostileDataInTheOwnView(t *testing.T) {
	t.Parallel()
	const script = `<script>window.hit = 1</script>`
	const picture = `<img src=x onerror="window.hit = 2">`
	h := games()
	h.Collection.Name, h.Entry.One, h.Exporter.Name = script, picture, script
	h.Fields = append(h.Fields, summary.Field{Name: "evil", Label: picture + script, Filter: true}, summary.Field{Name: "__proto__", Label: "Proto", Filter: true}, summary.Field{Name: "constructor", Label: "Maker", Filter: true})
	p := open(t, fileURL(ownView(t, h, []summary.ViewEntry{{
		Entry: summary.Entry{
			Path: "a/" + picture + "/</script>", Title: script + picture, Subtitle: picture, Description: picture + script + "\u2028</script>", Tags: []string{picture, script},
			Fields: map[string]any{"genre": picture, "evil": []string{script, picture}, "note": script, "constructor": "Somebody"},
			Links: map[string]string{picture: "https://ok.example/?" + picture, "bad 1": "javascript:window.hit=3", "bad 2": " javascript:window.hit=3", "bad 3": "data:text/html," + script,
				"bad 4": "JaVaScRiPt:window.hit=3", "bad 5": "java\nscript:window.hit=3", "bad 6": "//other.example", "bad 7": "file:///etc/passwd"},
		},
		Picture: &summary.ViewPicture{File: "https://other.example/x.js", ID: `"` + picture}, Tapes: []summary.Named{{ID: "T001", Name: picture}, {ID: "T002", Name: script}},
	}, {
		Entry:   summary.Entry{Path: "b", Title: "B"},
		Picture: &summary.ViewPicture{File: "../x.js", ID: "1"},
	}}, nil))+"#q=%3Cscript")
	if got := value[string](p, `document.querySelector("#count").textContent`); !strings.HasPrefix(got, "1 of 2 ") {
		t.Errorf("the search of the address finds %s", got)
	}
	for _, view := range []string{"#as-list", "#as-grid"} {
		p.click(view)
		p.run(`document.querySelector("#entries button").click()`)
	}
	opened := value[string](p, `document.querySelector("#entry").textContent`)
	for _, text := range []string{script + picture, "a/" + picture + "/</script>", "T001 " + picture} {
		if !strings.Contains(opened, text) {
			t.Errorf("%q is missing in the entry:\n%s", text, opened)
		}
	}
	if got := value[string](p, `[...document.querySelectorAll("#filters select")].at(-2).textContent`); got != "AllSomebody" {
		t.Errorf("the menu for the maker has %s", got)
	}
	if got := value[string](p, `[...document.querySelectorAll("a")].map(a => a.protocol + a.host + " " + a.rel + " " + a.target).join()`); got != "https:ok.example noopener noreferrer _blank" {
		t.Errorf("the links are %s", got)
	}
	if got := value[string](p, `[window.hit, document.querySelectorAll("img, main script, aside script").length, document.querySelectorAll("head script").length].join()`); got != ",0,0" {
		t.Errorf("something has run or was made: %s", got)
	}
}

// With a page around it that shows the entry, the view only says which one it is.
func TestTheOwnViewWithAPanel(t *testing.T) {
	t.Parallel()
	h := games()
	h.Panel = true
	for panel, wanted := range map[string]bool{`"panel":true`: true, `"panel":false`: false, `"else":1`: false, `"panel":1`: false} {
		folder := ownView(t, h, []summary.ViewEntry{{Entry: summary.Entry{Path: "a/A", Title: "A"}}, {Entry: summary.Entry{Path: "b", Title: "B"}}}, nil)
		data := filepath.Join(folder, "data.js")
		text, err := os.ReadFile(data)
		if err == nil {
			err = os.WriteFile(data, bytes.Replace(text, []byte(`"panel":true`), []byte(panel), 1), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		p := open(t, fileURL(folder))
		p.run(`window.messages = []; onmessage = (e) => messages.push(JSON.stringify(e.data))`)
		p.click("#entries button")
		p.waitUntil("the message came", `messages.length === 1`)
		if got := value[string](p, `messages[0]`); got != `{"type":"tapeshelf-summary-open","path":"a/A"}` {
			t.Errorf("%s: the message is %s", panel, got)
		}
		if got := value[string](p, `[document.querySelector("#entry").hidden, document.querySelectorAll("[aria-current]").length, document.activeElement.id || document.activeElement.textContent].join()`); got != map[bool]string{
			true: "true,1,A", false: "false,1,entry-title",
		}[wanted] {
			t.Errorf("%s: the entry is %s", panel, got)
		}
	}
}

// A tape has its name at the top, and only its own entries.
func TestTheOwnViewOfATape(t *testing.T) {
	t.Parallel()
	h := games()
	h.Tape = &summary.Named{ID: "T007", Name: "Games Vol. 1"}
	tapes := []summary.Named{*h.Tape, {ID: "T011", Name: "Games Vol. 2"}}
	p := open(t, fileURL(ownView(t, h, []summary.ViewEntry{{Entry: summary.Entry{Path: "a", Title: "A"}, Tapes: tapes}, {Entry: summary.Entry{Path: "b", Title: "B"}, Tapes: tapes[:1]}}, nil)))
	if got := value[string](p, `document.title + " | " + document.querySelector("#tape").innerText.replace(/\s+/g, " ") + " | " + document.querySelectorAll("#filters select").length`); !strings.HasPrefix(got, "T007 · Games Vol. 1 | T007 Games Vol. 1 2 games on this tape · from the exporter shelf, Dec ") || !strings.HasSuffix(got, " | 0") {
		t.Errorf("the top is %s", got)
	}
	p.click("#entries button")
	if got := value[string](p, `document.querySelector("#entry").innerText`); !strings.Contains(got, "On this tape") || !strings.Contains(got, "README.txt on this tape") {
		t.Errorf("the entry says %s", got)
	}

	// Without its data, the page says so.
	folder := ownView(t, h, nil, nil)
	if err := os.Remove(filepath.Join(folder, "data.js")); err != nil {
		t.Fatal(err)
	}
	p = open(t, fileURL(folder))
	p.expect("data.js")
	if got := value[string](p, `document.querySelector("#state").innerText`); !strings.Contains(got, "data.js beside this page is missing") {
		t.Errorf("without the data, the page says %s", got)
	}
}

// A tape can lose any file. Without the script, the browser goes on with the data, and nothing
// but the page itself is there to say what is wrong.
func TestTheOwnViewWithoutItsScript(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		damage  func(script string) error
		problem string
	}{
		"missing":    {os.Remove, "summaryview.js"},
		"cut off":    {func(script string) error { return os.Truncate(script, 20_000) }, "SyntaxError"},
		"only zeros": {func(script string) error { return os.WriteFile(script, make([]byte, 20_000), 0o600) }, "SyntaxError"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			folder := ownView(t, games(), []summary.ViewEntry{{Entry: summary.Entry{Path: "a", Title: "A"}}}, nil)
			if err := tt.damage(filepath.Join(folder, "summaryview.js")); err != nil {
				t.Fatal(err)
			}
			p := open(t, fileURL(folder))
			p.expect(tt.problem)
			if got := value[string](p, `document.body.innerText`); !strings.HasPrefix(got, "The page could not be shown, because the file summaryview.js beside it is missing or damaged.") {
				t.Errorf("the page says %s", got)
			}
		})
	}
}
