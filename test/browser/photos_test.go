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

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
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

	// The line about the previews comes and goes above the grid.
	top := `document.activeElement.getBoundingClientRect().top`
	before = value[float64](p, top)
	p.run(`document.querySelector("#photos-progress").append("Making previews"); document.querySelector("#photos-progress").style.height = "60px"`)
	p.waitUntil("the page is longer", fmt.Sprintf(`Math.abs(%s - %v) < 1.5`, top, before))
	p.run(`document.querySelector("#photos-progress").replaceChildren(); document.querySelector("#photos-progress").style.height = ""; new Promise(requestAnimationFrame)`)
	if after := value[float64](p, `new Promise(requestAnimationFrame).then(() => `+top+`)`); math.Abs(after-before) > 1.5 {
		t.Errorf("the photo with the focus moved from %v to %v px", before, after)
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
	// The months come with several answers, in any order.
	p.waitUntil("the photos of the first month are there", `photosOf("November 2026").length > 0`)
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

// TestPreviewsStillToCome has the day of the setup, when only the newest months have pictures.
func TestPreviewsStillToCome(t *testing.T) {
	t.Parallel()
	pages := demo.New(slog.New(slog.DiscardHandler), false)
	p := openSized(t, serve(t, behindGate(t, pages))+demo.URL(fixture.FreshInstall, routes.Photos("photos")), 1440, 800)
	p.gridIsReady()
	p.waitUntil("the newest month has pictures", `photosOf("September 2026")[0]?.querySelector("img")?.naturalWidth > 0`)
	if got := value[string](p, `month("September 2026").querySelector(".photogrid-files").textContent`); strings.Contains(got, "previews") {
		t.Errorf("a month with pictures says %q", got)
	}

	// November 2023 has only those of its newest photos, and the month before it none.
	p.run(`const at = document.querySelector("[name=at]"); at.value = [...at.options].find((one) => one.label === "2023").value; at.dispatchEvent(new Event("change", {bubbles: true}))`)
	p.run(`month("November 2023").scrollIntoView({block: "start"})`)
	p.run(`month("November 2023").querySelector(".photogrid-more").click()`)
	p.waitUntil("a month with some says that more are to come", `month("November 2023")?.querySelector(".photogrid-files").textContent.includes("previews still to come")`)
	p.run(`month("November 2023").querySelector(".photogrid-more").click()`)
	p.waitUntil("the month is folded again", `month("October 2023")`)
	p.run(`month("October 2023").scrollIntoView({block: "start"})`)
	const says = `month("October 2023").querySelector(".photogrid-files").textContent`
	p.waitUntil("a month without previews has names", `photosOf("October 2023")[0]?.textContent.startsWith("DSC_")`)
	if got := value[string](p, says); !strings.Contains(got, "previews still to come") || strings.Contains(got, "no previews yet") {
		t.Errorf("a month whose previews are to come says %q", got)
	}
	// The work is over, and this month has none.
	p.run(`document.querySelector("[data-photogrid-coming]").removeAttribute("data-photogrid-coming"); document.querySelector("#photos-grid").dispatchEvent(new Event("photogrid:refresh"))`)
	p.waitUntil("nothing is to come any more", says+`.includes("no previews yet")`)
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

// quickClock is a clock that the test turns, because the grid waits for a quiet moment. It goes
// on by itself, a tenth of a second for each frame, unless the test has stopped it.
const quickClock = `
		let time = 0, last = 0;
		const timers = new Map();
		performance.now = () => time;
		window.setTimeout = (f, ms = 0) => (timers.set(++last, {f, at: time + ms}), last);
		window.clearTimeout = (id) => timers.delete(id);
		window.pass = (ms) => {
			time += ms;
			for (const [id, {f, at}] of [...timers]) if (at <= time && timers.delete(id)) f();
		};
		window.stopped = false;
		const turn = () => { if (!stopped) pass(100); requestAnimationFrame(turn); };
		turn();
	`

// TestPhotoGridChanges gives the grid a catalog that changes while somebody looks at it:
// the service for previews finds dates, a scan finds photos, and a job writes them.
func TestPhotoGridChanges(t *testing.T) {
	t.Parallel()
	p := standalone(t, `<form data-photogrid-filter><input name="q"></form>
<div data-photogrid-selection><b data-photogrid-count></b><i data-photogrid-status></i><dl data-photogrid-facts></dl></div>
<div id="grid" class="photogrid"></div><script>
`+quickClock+`
	</script><script src="photogrid.js"></script><script>
		window.buckets = new Map();
		window.counted = 0;
		window.conflicts = 0;
		let version = 0, numbers = 0;
		window.photo = (name) => ({day: "2020-01-01", file: {id: ++numbers, path: "/" + name, size_bytes: 10}, preview: {available: "none"}});
		window.change = (key, f) => buckets.set(key, {version: ++version, items: f(buckets.get(key)?.items ?? [])});
		window.many = (n, name) => Array.from({length: n}, (_, i) => photo(name + " " + i));
		for (let i = 12; i > 0; i--) change("2020-" + String(i).padStart(2, "0") + "/", () => many(130, "old " + i));
		window.grid = photogrid(document.getElementById("grid"), {
			months: async () => {
				counted++;
				return [...buckets].sort(([a], [b]) => b.slice(0, 7).localeCompare(a.slice(0, 7)) || a.localeCompare(b)).map(([key, {version, items}]) => {
					const [month, tape] = key.split("/");
					return {month, tape, version, files: items.length, size_bytes: items.length * 10, gone_files: 0, previews: window.state ?? "none"};
				});
			},
			photos: async ({month, tape, cursor, limit}) => {
				const {version, items} = buckets.get(month + "/" + (tape === "none" ? "" : tape)) ?? {version: 0, items: []};
				const [from, was] = cursor ? cursor.split(" ").map(Number) : [0, version];
				if (was !== version) {
					conflicts++;
					throw Object.assign(new Error("changed"), {status: 409});
				}
				return {items: structuredClone(items.slice(from, from + limit)), next_cursor: from + limit < items.length ? from + limit + " " + version : null};
			},
		});
		window.names = (title) => photosOf(title).map((one) => one.title.split(",")[0]);
	</script>`)
	p.gridIsReady()

	// Somebody looks at July, and has selected a photo there.
	p.run(`scrollTo(0, document.documentElement.scrollHeight * 5 / 12)`)
	p.waitUntil("July is there", `photosOf("July 2020").length > 20`)
	p.run(`month("July 2020").querySelector(".photogrid-more").click()`)
	p.waitUntil("all of July is there", `photosOf("July 2020").length > 70`)
	p.run(`photosOf("July 2020")[70].focus({preventScroll: true})`)
	p.press(" ")
	p.waitUntil("it is selected", `count() === "1 selected"`)
	where := `new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(Math.round(document.activeElement.getBoundingClientRect().top)))))`
	name, top := value[string](p, `document.activeElement.title`), value[int](p, where)
	counted := value[int](p, `counted`)
	p.run(`change("2020-12/", (items) => [...many(400, "new"), ...items]);
		change("2021-01/", () => many(3, "newest"));
		change("2020-07/", (items) => [...many(45, "found"), ...items]);
		grid.refresh(); grid.refresh(); grid.refresh()`)
	p.waitUntil("July has the new photos", `month("July 2020").textContent.includes("175 files") && names("July 2020").includes("found 44")`)
	if got := value[string](p, `document.activeElement.title`); got != name || value[string](p, `document.activeElement.ariaSelected`) != "true" {
		t.Errorf("the focus was on %q, and is on %q", name, got)
	}
	if got := value[int](p, where); got < top-1 || got > top+1 {
		t.Errorf("the photo with the focus was at %d px, and is at %d px", top, got)
	}
	if got := value[int](p, `counted`); got != counted+1 {
		t.Errorf("after three events at once, the grid has counted %d times", got-counted)
	}
	p.run(`scrollTo(0, 0)`)
	p.waitUntil("the new month is above", `names("January 2021").join() === "newest 0,newest 1,newest 2"`)

	// Nothing moves as long as somebody scrolls.
	p.run(`window.stopped = true; window.before = counted;
		window.scrollFor = (ms) => { for (let i = 0; i < ms; i += 500) { dispatchEvent(new Event("scroll")); pass(500); } };
		change("2021-01/", (items) => items.slice(1)); grid.refresh(); scrollFor(20000)`)
	if value[int](p, `counted - before`) != 0 || value[int](p, `photosOf("January 2021").length`) != 3 {
		t.Error("the grid changes while somebody scrolls")
	}
	p.run(`scrollFor(20000)`)
	if value[int](p, `counted - before`) != 1 {
		t.Error("somebody who never stops scrolling sees old photos for ever")
	}
	p.run(`stopped = false`)
	p.waitUntil("the grid has changed afterwards", `names("January 2021").join() === "newest 1,newest 2"`)

	// A month changes between two of its pages.
	p.run(`change("2020-12/", (items) => items.slice(400, 520)); grid.refresh()`)
	p.waitUntil("December is small again", `month("December 2020").textContent.includes("120 files") && names("December 2020").includes("old 12 0")`)
	p.run(`window.conflicts = 0; change("2020-12/", (items) => [items.at(-1), ...items.slice(0, -1)]); month("December 2020").querySelector(".photogrid-more").click()`)
	p.waitUntil("all of December is there", `photosOf("December 2020").length === 120`)
	if got, want := value[string](p, `names("December 2020").join()`), value[string](p, `buckets.get("2020-12/").items.map((one) => one.file.path.slice(1)).join()`); got != want || value[int](p, `conflicts`) == 0 {
		t.Errorf("after a change, December has %s", got)
	}

	// A job writes half of July. The selected photo is now on a tape.
	p.run(`const all = buckets.get("2020-07/").items; change("2020-07/", () => all.slice(0, 20)); change("2020-07/T007", () => all.slice(20)); grid.refresh()`)
	p.waitUntil("the selection names the tape", `count() === "1 selected" && document.querySelector("[data-photogrid-facts]").textContent.includes("T007")`)

	// A job loads the previews of a month that had some here already, so nothing that is
	// counted changes.
	p.run(`window.state = "local"; change("2021-02/T007", () => many(2, "loaded").map((one) => ({...one, preview: {available: "on_tape"}}))); grid.refresh(); scrollTo(0, 0)`)
	p.waitUntil("the month is there without pictures", `names("February 2021").length === 2 && !photosOf("February 2021")[0].querySelector("img")`)
	p.run(`for (const one of buckets.get("2021-02/T007").items) one.preview = {available: "local", url: "` + pixel + `"}; grid.refresh()`)
	p.waitUntil("the pictures are there", `photosOf("February 2021")[1]?.querySelector("img")`)

	p.run(`buckets.clear(); grid.refresh()`)
	p.waitUntil("nothing is left", `!document.querySelector(".photogrid-month") && document.querySelector(".photogrid-message").textContent !== ""`)
	p.run(`change("2020-01/", () => many(2, "back")); grid.refresh()`)
	p.waitUntil("something is there again", `names("January 2020").join() === "back 0,back 1" && document.querySelector(".photogrid-message").textContent === ""`)
}

// A page without photos has no grid, so it is loaded again when the first ones come.
func TestThePageWaitsForPhotos(t *testing.T) {
	t.Parallel()
	pages := demo.New(slog.New(slog.DiscardHandler), true) // without the catalogue, no page waits for anything
	p := openSized(t, serve(t, behindGate(t, pages))+demo.URL(fixture.Everyday, routes.Photos("photos")), 1440, 800)
	p.gridIsReady()
	p.run(`document.querySelector("#photos-grid").remove(); document.querySelector("script[src*=photogrid]").remove()`)
	p.swap(`<hx-partial hx-target="#photos-changed" hx-swap="outerMorph"><div id="photos-changed" hidden></div></hx-partial>`)
	p.gridIsReady()
}
