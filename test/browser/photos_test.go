package browser

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// mostNodes is the limit for the elements in the grid, in a window of 1440 × 800 px. It
// does not depend on the number of photos.
const mostNodes = 900

// photosPage opens the page with the sample data, with more of its address.
func photosPage(t *testing.T, more string, width, height int) *page {
	t.Helper()
	pages := demo.New(slog.New(slog.DiscardHandler), false)
	p := openSized(t, serve(t, behindGate(t, pages))+demo.URL(fixture.Everyday, routes.Photos("photos"))+more, width, height)
	p.gridIsReady()
	return p
}

// gridIsReady waits for the photos in the window, and gives the page a few functions:
// month finds one by its title, photosOf the photos in it, and focused says where the focus is.
func (p *page) gridIsReady() {
	p.t.Helper()
	p.waitUntil("the photos are there", `document.querySelector(".photogrid--ready [role=option]:not([aria-busy])")`)
	// chromedp sends the event keypress also if the page has handled keydown, which no
	// keyboard does. Then the key Space would scroll the page as well.
	p.run(`
		document.querySelector(".photogrid").addEventListener("keypress", (e) => e.preventDefault());
		window.month = (title) => [...document.querySelectorAll(".photogrid-month")].find((one) => one.querySelector("h2").textContent === title);
		window.photosOf = (title) => [...month(title)?.querySelectorAll("[role=option]:not([aria-busy])") ?? []];
		window.focused = () => document.activeElement.closest(".photogrid-month")?.querySelector("h2").textContent + " " + document.activeElement.ariaPosInSet;
		window.count = () => document.querySelector("[data-photogrid-count]").textContent;
	`)
}

// TestPhotos looks for photos on two tapes and selects some, with the keyboard.
func TestPhotos(t *testing.T) {
	t.Parallel()
	p := photosPage(t, "?at=2022-01", 1440, 800)
	p.waitUntil("the page shows the month of its address", `photosOf("January 2022").length > 0 && month("January 2022").getBoundingClientRect().top < 20`)
	if got := value[string](p, `document.querySelector("#photos-filter [name=at]").value`); !strings.HasPrefix(got, "2022") {
		t.Errorf("Jump to says %s", got)
	}
	if got := value[int](p, `document.querySelectorAll("#photos-grid [tabindex='0']").length`); got != 1 {
		t.Errorf("the key Tab stops at %d photos", got)
	}

	// Two photos of T005, then one of the month before, which is on T003.
	p.run(`document.querySelector("#photos-grid [tabindex='0']").focus()`)
	p.waitUntil("the focus is in the grid", `focused() === "January 2022 1"`)
	p.press(" ")
	p.press(kb.ArrowRight)
	p.press(kb.Enter)
	p.waitUntil("two are selected", `count() === "2 selected" && focused() === "January 2022 2"`)
	p.press(kb.PageDown)
	p.waitUntil("December 2021 has the focus", `focused() === "December 2021 1" && !document.activeElement.ariaBusy`)
	p.press(" ")
	p.waitUntil("three are selected", `count() === "3 selected"`)
	chosen := value[[]string](p, `[...document.querySelectorAll("#photos-grid [role=option][aria-selected=true]")].map((one) => {
		const title = one.closest(".photogrid-month").querySelector("h2").textContent;
		return {"January 2022": "2022/01/", "December 2021": "2021/12/"}[title] + one.title.match(/^\S+\.[A-Z0-9]+/)[0] })`)
	if got := value[string](p, `document.querySelector("[data-photogrid-facts]").innerText.replace(/\s+/g, " ")`); !strings.Contains(got, "T003 · Photos Vol. 1 · at Home · 1 file T005 · Photos Vol. 2 · at Home · 2 files") || !strings.Contains(got, "2021/12/, 2022/01/") {
		t.Errorf("the selection is %s", got)
	}
	if got := value[string](p, `document.querySelector("[data-photogrid-status]").textContent`); !strings.HasPrefix(got, "3 selected, ") || !strings.HasSuffix(got, " on T003, T005.") {
		t.Errorf("a screen reader says %q", got)
	}

	// The month has all of its photos now, and the place and the focus stay.
	before := value[float64](p, `document.activeElement.getBoundingClientRect().top`)
	p.run(`month("December 2021").querySelector(".photogrid-more").click()`)
	p.waitUntil("all of the month are shown", `month("December 2021").querySelector(".photogrid-more").ariaExpanded === "true"`)
	if after := value[float64](p, `document.activeElement.getBoundingClientRect().top`); math.Abs(after-before) > 1 {
		t.Errorf("the photo with the focus moved from %v to %v px", before, after)
	}
	p.press(kb.End)
	p.waitUntil("the last one has the focus", `document.activeElement.ariaPosInSet === document.activeElement.ariaSetSize && !document.activeElement.ariaBusy`)
	p.press(kb.Home)
	p.waitUntil("the first one has the focus again", `focused() === "December 2021 1" && document.activeElement.ariaSelected === "true"`)

	// Something changes on the server.
	p.run(`document.activeElement.kept = true; document.querySelector("#photos-grid").heard = 0;
		document.querySelector("#photos-grid").addEventListener("photogrid:refresh", (e) => e.target.heard++)`)
	p.swap(`<hx-partial hx-target="#photos-changed" hx-swap="outerMorph"><div id="photos-changed" hidden></div></hx-partial>`)
	p.waitUntil("the grid has counted again", `document.querySelector("#photos-grid").heard === 1 && !document.querySelector("#photos-grid").ariaBusy`)
	if !value[bool](p, `document.activeElement.kept && count() === "3 selected"`) {
		t.Errorf("the focus is on %s after a change", value[string](p, `focused()`))
	}

	// Another size shows other numbers of photos in a row, and the same month.
	across := `new Set(photosOf("December 2021").map((one) => one.style.left)).size`
	medium := value[int](p, across)
	p.run(`document.querySelector("[name=size]").value = "large"; document.querySelector("[name=size]").dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("the pictures are larger", fmt.Sprintf(`%s < %d && new URL(location).searchParams.get("size") === "large"`, across, medium))
	if got := value[string](p, `focused()`); got != "December 2021 1" {
		t.Errorf("with large pictures, the focus is on %s", got)
	}

	p.click("[data-photogrid-restore] button")
	p.waitUntil("the page Restore is there", `location.pathname.endsWith("/restore")`)
	if q := value[string](p, `location.search`); !strings.HasPrefix(q, "?collection=photos&file=") || strings.Count(q, "&file=") != 3 {
		t.Errorf("the page Restore gets %s", q)
	}
	p.waitUntil("three files are selected", panelSays("Restore 3 files"))
	selected := value[[]string](p, `[...document.querySelectorAll("#restore-form .restore-also li")].filter((one) => one.querySelector("input:checked")).map((one) => one.querySelector("code").textContent.replace("/storage/photos/", ""))`)
	slices.Sort(chosen)
	slices.Sort(selected)
	if len(chosen) != 3 || !slices.Equal(selected, chosen) {
		t.Errorf("the page Restore has %s, and %s were selected", selected, chosen)
	}
	if got := value[string](p, `document.querySelector("#restore-form aside").innerText`); !strings.Contains(got, "T003") || !strings.Contains(got, "T005") {
		t.Errorf("the page Restore says %s", got)
	}
}

// TestPhotosFilter narrows the photos. The address says what the page shows.
func TestPhotosFilter(t *testing.T) {
	t.Parallel()
	p := photosPage(t, "", 1440, 800)
	if got := value[[]string](p, `[...document.querySelectorAll(".photogrid-month h2")].slice(0, 2).map((one) => one.textContent)`); got[0] != "November 2026" || got[1] != "October 2026" {
		t.Errorf("the first months are %s", got)
	}
	p.run(`photosOf("November 2026")[0].click()`)
	p.waitUntil("one on no tape is selected", `count() === "1 selected" && document.querySelector("[data-photogrid-rest]").textContent.startsWith("1 of them")`)
	if value[bool](p, `document.querySelector("[data-photogrid-restore]").checkVisibility()`) {
		t.Error("a photo that is on no tape can be restored")
	}

	p.click("#photos-filter [name=q]")
	p.press("2016/07 mov")
	p.waitUntil("only videos are left", `photosOf("July 2016").length > 0 && document.querySelectorAll(".photogrid-month").length === 1 && photosOf("July 2016").every((one) => one.title.startsWith("MOV_"))`)
	p.waitUntil("the address has the words", `new URL(location).searchParams.get("q") === "2016/07 mov"`)
	if got := value[string](p, `count()`); got != "1 selected" {
		t.Errorf("after the filter: %s", got)
	}
	p.run(`document.querySelector("[name=tape]").value = "T005"; document.querySelector("[name=tape]").dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("no photo is left", `document.querySelectorAll(".photogrid-month").length === 0 && document.querySelector(".photogrid-message").textContent === "No photo fits the filter."`)
	p.run(`document.querySelector("[name=q]").value = ""; document.querySelector("[name=q]").dispatchEvent(new Event("input", {bubbles: true}))`)
	p.waitUntil("the photos of T005 are there", `photosOf("September 2026").length > 0 && month("September 2026").textContent.includes("T005")`)
	p.waitUntil("the address is current", `location.search === "?tape=T005"`)

	p.run(`const at = document.querySelector("[name=at]"); at.value = [...at.options].find((one) => one.label === "2023").value; at.dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("the year is at the top", `month("December 2023")?.getBoundingClientRect().top < 20 && new URL(location).searchParams.get("at") === "2023-12"`)

	p.waitUntil("its photos are there", `photosOf("December 2023").length > 0`)
	p.run(`photosOf("December 2023")[0].click()`)
	p.waitUntil("there is something to restore", `count() === "2 selected" && document.querySelector("[data-photogrid-restore] button").textContent === "Restore 1 file"`)
	p.click("[data-photogrid-restore] button")
	p.waitUntil("the page Restore is there", `location.pathname.endsWith("/restore")`)
	if q := value[string](p, `location.search`); strings.Count(q, "&file=") != 1 {
		t.Errorf("the page Restore gets %s", q)
	}
}

// TestPreviewsOnTape has the photos whose previews are not here any more.
func TestPreviewsOnTape(t *testing.T) {
	t.Parallel()
	p := photosPage(t, "?tape=T003&at=2015-12", 1440, 800)
	p.waitUntil("the years are one line", `month("2010–2015")?.textContent.includes("14,880 files")`)
	if value[int](p, `document.querySelectorAll(".photogrid-empty[role], .photogrid-empty[tabindex]").length`) > 0 {
		t.Error("an empty place can be selected")
	}
	p.expect("/collections/photos/previews/load: status 409")
	p.run(`month("2010–2015").querySelector(".photogrid-note button").click()`)
	p.waitUntil("the error is in sight", `(() => {
		const error = document.querySelector("#photos-changed-error");
		const at = error.getBoundingClientRect();
		return error.textContent !== "" && at.top >= 0 && at.bottom < innerHeight;
	})()`)

	p.run(`month("2010–2015").querySelector(".photogrid-more").click()`)
	p.waitUntil("the first month has names", `photosOf("December 2015")[0]?.textContent.startsWith("DSC_") && focused() === "December 2015 1"`)
	p.press(" ")
	p.waitUntil("it is selected", `count() === "1 selected"`)
}

func TestPhotosOnAPhone(t *testing.T) {
	t.Parallel()
	p := photosPage(t, "?at=2016-07", 390, 844)
	p.waitUntil("the month is there", `photosOf("July 2016").length > 1`)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	if value[bool](p, `document.querySelector("#photos-selection").checkVisibility()`) {
		t.Error("the selection takes room although there is none")
	}
	p.run(`photosOf("July 2016")[1].click()`)
	p.waitUntil("the selection is in sight", `(() => {
		const at = document.querySelector("#photos-selection").getBoundingClientRect();
		return at.height > 0 && Math.abs(at.bottom - innerHeight) < 1;
	})()`)
	// The photo with the focus is never below it.
	for range 8 {
		p.press(kb.ArrowDown)
	}
	if !value[bool](p, `document.activeElement.getBoundingClientRect().bottom <= document.querySelector("#photos-selection").getBoundingClientRect().top`) {
		t.Error("the selection covers the photo with the focus")
	}
}

// A picture of one pixel.
const pixel = "data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"

// standalone opens a page from a file, without any server. photogrid.js is next to it, as
// on a tape.
func standalone(t *testing.T, body string) *page {
	t.Helper()
	static, err := filepath.Abs("../../internal/web/static")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(static, "photogrid.js"))
	if err != nil {
		t.Fatal(err)
	}
	file := func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }
	dir := t.TempDir()
	html := `<!doctype html><html lang="en"><meta charset="utf-8"><title>Photos</title><link rel="icon" href="data:,">
<link rel="stylesheet" href="` + file(filepath.Join(static, "tokens.css")) + `"><link rel="stylesheet" href="` + file(filepath.Join(static, "app.css")) + `">
<body>` + body + `</body></html>`
	for name, content := range map[string]string{"index.html": html, "photogrid.js": string(script)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return openSized(t, file(filepath.Join(dir, "index.html")), 1440, 800)
}

// TestPhotoGridFromAFile has 6,000 photos in a page that no server sent, as on a tape.
// Only a few of them are ever in the document.
func TestPhotoGridFromAFile(t *testing.T) {
	t.Parallel()
	type object map[string]any
	var months []object
	id := 0
	for year := 2024; year > 2014; year-- {
		for month := 12; month > 0; month-- {
			var items []object
			for range 50 {
				id++
				items = append(items, object{
					"file":    object{"id": id, "path": fmt.Sprintf("/storage/photos/%d/%02d/IMG_%05d.JPG", year, month, id), "size_bytes": 4e6},
					"preview": object{"url": pixel},
				})
			}
			months = append(months, object{"month": fmt.Sprintf("%d-%02d", year, month), "tape": "T003", "items": items})
		}
	}
	months[0]["items"].([]object)[0]["file"].(object)["path"] = "/storage/photos/2024/12/Zażółć łódź.jpg"
	all, err := json.Marshal(object{"names": true, "root": "/storage/photos/", "photos": months, "texts": object{"show_all": "All {n}"}})
	if err != nil {
		t.Fatal(err)
	}
	p := standalone(t, `<form data-photogrid-filter><input name="q"></form><p data-photogrid-selection><b data-photogrid-count></b><i data-photogrid-status></i></p>
<div class="photogrid" data-photogrid><script type="application/json">`+string(all)+`</script></div><script src="photogrid.js"></script>`)
	p.gridIsReady()
	if got := value[string](p, `photosOf("December 2024")[1].querySelector(".photogrid-name").textContent + ", " + month("December 2024").querySelector(".photogrid-more").textContent`); got != "IMG_00002.JPG, All 50" {
		t.Errorf("the first month says %q", got)
	}

	p.run(`window.most = 0;
		new MutationObserver(() => { most = Math.max(most, document.querySelectorAll(".photogrid *").length) }).observe(document.querySelector(".photogrid"), {childList: true, subtree: true});
		photosOf("December 2024")[1].focus()`)
	p.press(" ")
	for year := 2023; year > 2014; year -= 2 {
		p.run(fmt.Sprintf(`scrollTo(0, document.documentElement.scrollHeight * %d / 10)`, 2025-year))
		p.waitUntil("other photos are there", `[...document.querySelectorAll("[role=option] img")].filter((one) => one.complete && one.getBoundingClientRect().top > 0 && one.getBoundingClientRect().top < innerHeight).length > 20`)
	}
	if most := value[int](p, `most`); most > mostNodes || most < 100 {
		t.Errorf("the grid had up to %d elements, the limit is %d", most, mostNodes)
	}
	// The one with the focus is still there, far above the window.
	if got := value[string](p, `focused()`); got != "December 2024 2" {
		t.Errorf("the focus is on %s", got)
	}
	p.press(kb.ArrowRight)
	p.waitUntil("the window follows the focus", `focused() === "December 2024 3" && document.activeElement.getBoundingClientRect().top >= 0`)
	if got := value[string](p, `count()`); got != "1 selected" {
		t.Errorf("the page says %q", got)
	}

	p.click("[name=q]")
	p.press("ZAZOLC lodz")
	p.waitUntil("one photo is left", `document.querySelectorAll("[role=option]").length === 1 && photosOf("December 2024")[0]?.title.startsWith("Zażółć")`)
}

// TestPhotoGridLoader gives the grid a loader that is slow, and fails at first. The grid
// asks only for what is near the window, and not for too much at the same time.
func TestPhotoGridLoader(t *testing.T) {
	t.Parallel()
	p := standalone(t, `<div id="grid" class="photogrid"></div><script src="photogrid.js"></script><script>
		window.asked = []; window.busy = window.most = 0; window.broken = true;
		window.months = Array.from({length: 240}, (_, i) => ({month: (2020 - Math.floor(i / 12)) + "-" + String(12 - i % 12).padStart(2, "0"), tape: "", files: 300, size_bytes: 1, previews: "local"}));
		const loader = {
			months: async () => { if (broken) throw new Error("no months"); return months; },
			photos: async ({month, cursor, limit, signal}) => {
				asked.push(month);
				most = Math.max(most, ++busy);
				await new Promise(requestAnimationFrame);
				busy--;
				if (broken) throw new Error("no photos");
				const from = Number(cursor ?? 0);
				return {items: Array.from({length: Math.min(limit, 300 - from)}, (_, i) => ({file: {id: month + (from + i), path: "/" + month + "/" + (from + i)}})), next_cursor: from + limit < 300 ? String(from + limit) : null};
			},
		};
		window.grid = photogrid(document.getElementById("grid"), loader);
	</script>`)
	p.waitUntil("the error is there", `document.querySelector(".photogrid-message")?.textContent.includes("could not be loaded")`)
	p.run(`months.length = 240; broken = false; document.querySelector(".photogrid-message button").click()`)
	p.gridIsReady()
	if got := value[int](p, `asked.length`); got > 12 {
		t.Errorf("the grid asked for %d months although the window has only a few", got)
	}

	p.run(`broken = true; scrollTo(0, document.documentElement.scrollHeight / 2)`)
	p.waitUntil("a month could not be loaded", `document.querySelector(".photogrid-failed button")`)
	p.run(`broken = false; window.again = [...document.querySelectorAll(".photogrid-failed")].find((one) => one.getBoundingClientRect().top > 0); window.tried = again.closest(".photogrid-month").querySelector("h2").textContent; again.querySelector("button").click()`)
	p.waitUntil("trying again helps", `photosOf(tried).length > 0`)

	p.run(`scrollTo(0, document.documentElement.scrollHeight)`)
	p.waitUntil("the last month is there", `photosOf("January 2001").length > 0`)
	if most, asked := value[int](p, `most`), value[int](p, `new Set(asked).size`); most > 4 || asked > 60 {
		t.Errorf("the grid asked for %d months, and for %d at the same time", asked, most)
	}

	// A month has fewer photos than before, and another one has gone.
	p.run(`months.pop(); months.at(-1).files = 3; grid.refresh()`)
	p.waitUntil("the grid has the new months", `!month("January 2001") && month("February 2001")?.textContent.includes("3 files")`)
}

// TestPhotoGridWritesSizes compares the only size that a script writes with the others.
func TestPhotoGridWritesSizes(t *testing.T) {
	t.Parallel()
	p := standalone(t, `<script src="photogrid.js"></script>`)
	var sizes []int64
	for n := int64(1); n < 2e13; n = n*13/10 + 1 {
		sizes = append(sizes, n)
	}
	for unit := int64(1e3); unit < 1e13; unit *= 10 {
		sizes = append(sizes, unit-1, unit, unit+1, unit/1000*995, unit/10000*9949, unit/1000*9995)
	}
	list, _ := json.Marshal(sizes)
	for i, got := range value[[]string](p, string(list)+`.map(photogrid.size)`) {
		if want := format.Bytes(sizes[i]); got != want {
			t.Errorf("%d bytes are %s in the grid, and %s elsewhere", sizes[i], got, want)
		}
	}
}
