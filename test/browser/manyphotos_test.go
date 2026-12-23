package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// library50k is the real application with 50,000 photos from 2001 to 2025 in its catalog. T001
// has half of each month. Those from before 2010 have their previews only there.
type library50k struct {
	app  *app.App
	st   *store.Store
	seen *recorder
	site string
}

const manyPhotos = 50_000

func newLibrary50k(t *testing.T) library50k {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log, st, bus, root, data := slog.New(slog.DiscardHandler), storetest.New(t), events.New(), t.TempDir(), t.TempDir()
	files := catalog.New(st)
	photos, err := files.AddCollection(ctx, catalog.Collection{Slug: "photos", Name: "Photos", Kind: "photos", LabelName: "Photos", CreatedAt: catalogtest.Now, Settings: "{}"})
	must(err)
	number, err := files.StartScan(ctx, catalogtest.Now)
	must(err)
	t001 := catalogtest.Tape(t, st, photos)
	storetest.FillPhotos(t, st, photos, number, t001, manyPhotos)
	must(files.FinishScan(ctx, number, catalogtest.Now, []int64{photos}))

	// The pictures are made here, and many photos have the same one.
	var images [][]byte
	for i := range 16 {
		picture, shade := image.NewRGBA(image.Rect(0, 0, 64, 64)), uint8(i*16)
		draw.Draw(picture, picture.Bounds(), image.NewUniform(color.RGBA{shade, 120, 255 - shade, 255}), image.Point{}, draw.Src)
		var content bytes.Buffer
		must(jpeg.Encode(&content, picture, nil))
		images = append(images, content.Bytes())
	}
	pictures, _, err := store.OpenPreviews(ctx, data)
	must(err)
	must(pictures.Close())
	storetest.FillPreviews(t, data, photos, "volume 1", manyPhotos, time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC), images)
	pictures, _, err = store.OpenPreviews(ctx, data)
	must(err)
	t.Cleanup(func() { pictures.Close() })

	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + data})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	a := app.New(log, st, registry, jobs, app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseSettings(current)
	tapes, folders := library.New(st, bus, current), storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	must(tapes.Change(ctx, func(tx *library.Tx) error { return tx.Written("T001", tape.Usage{Capacity: 1.5e12}) }))
	a.UseLibrary(tapes)
	a.UseStorage(folders, current.Get)
	collections := collection.New(st, bus, folders)
	a.UseCollections(collections)
	// Nothing makes previews here, because Run is not called.
	a.UsePreviews(preview.NewService(preview.Config{Log: log, Bus: bus, Store: st, Catalog: files, Previews: pictures, Files: folders, Tapes: tapes.Tapes}))
	backups, err := backup.Open(ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: data, Settings: current.Get})
	must(err)
	a.UseCatalog(files, backups) // for the settings
	jobs.Register(restoring.Name, restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: files, Library: tapes, Drives: registry, Folders: folders, Settings: current.Get, StorageDir: root,
	}))
	seen := record(behindGate(t, web.Routes(log, a, bus, nil)))
	return library50k{app: a, st: st, seen: seen, site: serve(t, seen)}
}

// asked counts the requests whose path begins with a text.
func (l library50k) asked(path string) (n int) {
	l.seen.mu.Lock()
	defer l.seen.mu.Unlock()
	for _, r := range l.seen.requests {
		if strings.HasPrefix(r.URL.Path, path) {
			n++
		}
	}
	return n
}

// restored returns what the newest job restores.
func (l library50k) restored(t *testing.T) restoring.Request {
	t.Helper()
	list, err := l.app.Jobs(t.Context(), nil, paging.Request{Limit: 1})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("there are %d jobs, %v", len(list.Items), err)
	}
	row, err := l.st.Read().GetJob(t.Context(), list.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var r restoring.Request
	if err := json.Unmarshal([]byte(row.Params), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

const (
	facts     = `document.querySelector("[data-photogrid-facts]").innerText.replace(/\s+/g, " ")`
	inSight   = `[...document.querySelectorAll("#photos-grid [role=option]")].filter((one) => one.getBoundingClientRect().bottom > 0 && one.getBoundingClientRect().top < innerHeight)`
	allLoaded = inSight + `.length > 20 && ` + inSight + `.every((one) => !one.ariaBusy && [...one.querySelectorAll("img")].every((img) => img.complete && img.naturalWidth === 64))`
)

// jumpTo chooses one of the years in the list "Jump to", an array.
func (p *page) jumpTo(one string) {
	p.t.Helper()
	p.run(`(() => {
		const list = document.querySelector("[name=at]");
		list.value = [...list.options].` + one + `.value;
		list.dispatchEvent(new Event("change", {bubbles: true}));
	})()`)
}

// TestManyPhotos has one library for all of its parts, because it takes some seconds to make.
func TestManyPhotos(t *testing.T) {
	t.Parallel()
	l := newLibrary50k(t)
	t.Run("select and restore", l.selectAndRestore)
	t.Run("on a phone", l.onAPhone)
	t.Run("photos that nobody needs", l.nobodyNeeds)
	t.Run("delete the previews", l.deletePreviews)
}

// deletePreviews does that in the settings on a phone, with the keyboard, while the form has
// something that is not saved. It is the last one, because the others need the previews.
func (l library50k) deletePreviews(t *testing.T) {
	p := openSized(t, l.site+routes.SettingsCatalog(), 390, 844)
	const prefix, button, dialog = "#settings-catalog-prefix", "#settings-previews .btn", "#photos-dialog"
	p.run(`document.querySelector("` + prefix + `").select()`)
	p.press("K")

	ask := func() {
		t.Helper()
		p.run(`document.querySelector("` + button + `").focus()`)
		p.press(kb.Enter)
		p.waitUntil("the dialog says what would be deleted", `document.querySelector("`+dialog+`")?.open && document.querySelector("`+dialog+`").contains(document.activeElement)`)
	}
	ask()
	if got := value[string](p, `document.querySelector("`+dialog+` dl").innerText.replace(/\s+/g, " ")`); !strings.HasPrefix(got, "Deleted here 17,695 previews · 18 MB Stay here 17,699 previews · 18 MB No tape ") {
		t.Errorf("the dialog says %q", got)
	}
	if wide := value[int](p, `Math.max(document.documentElement.scrollWidth, document.querySelector("`+dialog+`").getBoundingClientRect().right)`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	p.press(kb.Escape)
	p.waitUntil("the dialog is closed, and the focus is back", `!document.querySelector("`+dialog+`")?.open && document.activeElement.matches("`+button+`")`)

	ask()
	p.run(`document.querySelector("` + dialog + ` .btn--solid").focus()`)
	p.press(" ")
	p.waitUntil("half of them are gone", `!document.querySelector("`+dialog+`")?.open && document.querySelector("#settings-previews").innerText.includes("18 MB in ")`)
	if got := value[string](p, `document.querySelector("`+prefix+`").value`); got != "K" {
		t.Errorf("after deleting, the prefix is %q", got)
	}
	ask()
	p.waitUntil("nothing more can go", `document.querySelector("`+dialog+`").innerText.includes("17,699 previews") && !document.querySelector("`+dialog+` .btn--solid")`)

	// The page Photos opens the same one.
	p = open(t, l.site+routes.Photos("photos"))
	const same = `[aria-haspopup="dialog"]`
	p.click(same)
	p.waitUntil("the dialog is on the page Photos", `document.querySelector("`+dialog+`")?.open && document.querySelector("`+dialog+`").innerText.includes("17,699 previews")`)
	p.press(kb.Escape)
	p.waitUntil("the focus is back on the button", `!document.querySelector("`+dialog+`")?.open && document.activeElement.matches('`+same+`')`)
}

// selectAndRestore looks around, selects whole months and years, and restores them. The grid
// never has more elements, or asks for more, than the window needs.
func (l library50k) selectAndRestore(t *testing.T) {
	p := openSized(t, l.site+routes.Photos("photos"), 1440, 800)
	p.gridIsReady()
	p.waitUntil("the pictures in the window are there", allLoaded)
	if rows, pictures := l.asked("/collections/photos/photos/files"), l.asked("/previews/"); rows > 8 || pictures > 250 {
		t.Errorf("the first window asked for %d months and %d pictures", rows, pictures)
	}
	p.run(`window.most = 0;
		new MutationObserver(() => { most = Math.max(most, document.querySelectorAll("#photos-grid *").length) }).observe(document.querySelector("#photos-grid"), {childList: true, subtree: true})`)

	// A jump far away does not load what is in between.
	before := l.asked("/")
	p.jumpTo(`find((one) => one.label === "2014")`)
	p.waitUntil("the year is at the top", `month("December 2014")?.getBoundingClientRect().top < 20`)
	p.waitUntil("its pictures are there", allLoaded)
	if after := l.asked("/"); after-before > 300 {
		t.Errorf("the jump made %d requests", after-before)
	}
	// Somebody scrolls by everything.
	for part := range 10 {
		p.run(fmt.Sprintf(`scrollTo(0, document.documentElement.scrollHeight * %d / 10); new Promise(requestAnimationFrame)`, part))
	}
	p.waitUntil("the last ones are there", inSight+`.length > 10 && `+inSight+`.every((one) => !one.ariaBusy)`)
	if most := value[int](p, `most`); most > mostNodes || most < 100 {
		t.Errorf("the grid had up to %d elements, the limit is %d", most, mostNodes)
	}
	if pictures := l.asked("/previews/"); pictures > 2000 {
		t.Errorf("the page asked for %d of %d pictures", pictures, manyPhotos)
	}

	// The old months have their previews only on the tape.
	p.jumpTo(`at(-1)`)
	p.waitUntil("the button names the tape", `[...document.querySelectorAll(".photogrid-note")].some((one) => one.textContent.includes("only on T001") && one.querySelector("button")?.textContent === "Load from T001")`)

	// A whole year, with the keyboard.
	p.run(`scrollTo(0, 0); document.querySelector("#photos-whole select").focus()`)
	p.press("2012")
	p.waitUntil("the button says how many", `/^Select [\d,]+ files$/.test(document.querySelector("#photos-whole button").textContent) && document.querySelector("#photos-whole select").value === "2012"`)
	requests := l.asked("/")
	p.press(kb.Tab)
	p.press(" ")
	p.waitUntil("the year is selected", facts+`.includes("January 2012 to December 2012") && document.querySelector("#photos-whole button").textContent.startsWith("Unselect ")`)
	if n := l.asked("/") - requests; n > 0 {
		t.Errorf("to select a year took %d requests", n)
	}
	year := value[string](p, `count()`)

	// One photo of it stays out, and a month of another year comes to it.
	p.jumpTo(`find((one) => one.label === "2012")`)
	tiles := `[...document.querySelectorAll(".photogrid-month")].find((one) => one.textContent.includes("December 2012") && one.querySelector(".photogrid-all").checkVisibility())`
	p.waitUntil("the photos of the year are there", tiles+`?.querySelectorAll("[role=option][aria-selected=true]").length > 5`)
	p.run(tiles + `.querySelectorAll("[role=option]")[2].focus()`)
	p.press(" ")
	p.waitUntil("one is out", fmt.Sprintf(`document.activeElement.ariaSelected === "false" && count() !== %q`, year))
	out := value[int64](p, `document.activeElement.photo.file.id`)
	p.jumpTo(`find((one) => one.label === "2019")`)
	other := strings.ReplaceAll(tiles, "December 2012", "November 2019")
	p.waitUntil("another year is there", other+`?.querySelector(".photogrid-all").ariaLabel === "Select all, November 2019"`)
	p.run(other + `.querySelector(".photogrid-all").focus()`)
	p.press(" ")
	p.waitUntil("the month is selected", facts+`.includes("November 2019") && document.activeElement.textContent === "Unselect all"`)
	if got := value[string](p, facts); !strings.Contains(got, "January 2012 to December 2012, November 2019") || !strings.Contains(got, "T001") {
		t.Errorf("the selection says %s", got)
	}

	selected := value[string](p, `document.querySelector("[data-photogrid-restore] button").textContent`)
	p.click("[data-photogrid-restore] button")
	p.waitUntil("the page Restore has the same", `location.pathname.endsWith("/restore") && `+panelSays(selected))
	if got := value[string](p, `document.querySelector("#restore-form aside").innerText`); !strings.Contains(got, "Photos, January 2012 to December 2012, on T001") || !strings.Contains(got, "without 1") || !strings.Contains(got, "Photos, November 2019, on T001") {
		t.Errorf("the page Restore says %s", got)
	}
	p.planSays("T001")
	p.click(restoreButton)
	p.waitUntil("the job is there", `location.pathname.includes("/jobs")`)
	job := l.restored(t)
	if len(job.Photos) != 2 || len(job.Files) != 0 || job.Photos[0].FirstMonth != "2012-01" || job.Photos[0].LastMonth != "2012-12" || len(job.Photos[0].Except) != 1 || job.Photos[0].Except[0] != out || job.Photos[1].FirstMonth != "2019-11" {
		t.Errorf("the job restores %+v", job.Photos)
	}

	// The selection is still there, also on a page that is new.
	p.run(`location.href = ` + fmt.Sprintf("%q", routes.Photos("photos")))
	p.waitUntil("the page Photos is there again", `location.pathname.endsWith("/photos") && document.querySelector(".photogrid--ready")`)
	p.gridIsReady()
	if got := value[string](p, `document.querySelector("[data-photogrid-restore] button").textContent`); got != selected {
		t.Errorf("after the way back, the button says %q, and not %q", got, selected)
	}

	// Everything on a tape.
	p.click("[data-photogrid-clear]")
	p.run(`const tape = document.querySelector("[name=tape]"); tape.value = "T001"; tape.dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("only the tape is left", `document.querySelector("#photos-whole button").textContent === "Select 25,000 files"`)
	p.click("#photos-whole button")
	p.waitUntil("everything is selected", `count() === "25,000 selected"`)
	p.click("[data-photogrid-restore] button")
	p.waitUntil("the page Restore has everything", `location.pathname.endsWith("/restore") && `+panelSays("Restore 25,000 files"))
	if got := value[int](p, `[...new URLSearchParams(location.search).keys()].filter((one) => one !== "collection").length`); got != 1 {
		t.Errorf("the address is %s", value[string](p, `location.search`))
	}
}

// onAPhone selects more single photos than an address has room for, with a text
// in the filter, in a narrow window.
func (l library50k) onAPhone(t *testing.T) {
	p := openSized(t, l.site+routes.Photos("photos")+"?tape=T001&at=2015-06", 390, 844)
	p.gridIsReady()
	p.waitUntil("the month is there", `photosOf("June 2015").length > 0`)
	for _, element := range []string{
		`month("June 2015").querySelector(".photogrid-all")`,
		`document.querySelector("#photos-whole select")`, // far above, so the month is gone then
	} {
		p.run(element + `.scrollIntoView({block: "center"}); new Promise(requestAnimationFrame)`)
		if at := value[[]float64](p, `(() => { const r = `+element+`.getBoundingClientRect(); return [r.left, r.right, r.height] })()`); at[0] < 0 || at[1] > 390 || at[2] < 40 {
			t.Errorf("%s is at %v", element, at)
		}
	}
	p.jumpTo(`find((one) => one.label === "2015")`)
	p.run(`document.querySelector("[name=q]").value = "IMG_0"; document.querySelector("[name=q]").dispatchEvent(new Event("input", {bubbles: true}))`)
	p.waitUntil("only some photos are left, and no whole months", `new URL(location).searchParams.get("q") === "IMG_0" && !document.querySelector("#photos-whole").checkVisibility() && document.querySelector(".photogrid-month .photogrid-all")`)
	p.run(`new Promise(requestAnimationFrame)`)
	first := `[...document.querySelectorAll(".photogrid-month")].find((one) => Number(one.querySelector(".photogrid-files").textContent.match(/(\d+) files?$/)?.[1]) > 40)`
	p.waitUntil("a month has more than one field can have", first)
	p.run(`window.title = ` + first + `.querySelector("h2").textContent; window.many = Number(` + first + `.querySelector(".photogrid-files").textContent.match(/(\d+) files?$/)[1]); ` + first + `.querySelector(".photogrid-all").click()`)
	p.waitUntil("all that were found are selected", `count() === many + " selected" && month(title).querySelector(".photogrid-all").textContent === "Unselect all"`)
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page is %d px wide", wide)
	}
	many := value[int](p, `many`)
	p.click("[data-photogrid-restore] button")
	p.waitUntil("the page Restore has them in one line", fmt.Sprintf(`location.pathname.endsWith("/restore") && document.querySelector("#restore-form aside").innerText.includes("%d photos picked on the page Photos")`, many))
	p.waitUntil("all of them can be restored", panelSays(fmt.Sprintf("Restore %d files", many)))
	if wide := value[int](p, `document.documentElement.scrollWidth`); wide > 390 {
		t.Errorf("the page Restore is %d px wide", wide)
	}
}

// Somebody who scrolls by a month does not wait for its photos, so the next ones come sooner.
func (l library50k) nobodyNeeds(t *testing.T) {
	given := make(chan struct{}, 10)
	var slow atomic.Bool
	site := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slow.Load() && strings.HasSuffix(r.URL.Path, "/photos/files") {
			<-r.Context().Done() // this one never gets an answer
			given <- struct{}{}
			return
		}
		l.seen.ServeHTTP(w, r)
	}))
	p := openSized(t, site+routes.Photos("photos"), 1440, 800)
	p.gridIsReady()
	slow.Store(true)
	p.run(`scrollTo(0, document.documentElement.scrollHeight / 3)`)
	p.waitUntil("the page waits for photos", inSight+`.some((one) => one.ariaBusy)`)
	slow.Store(false)
	p.run(`scrollTo(0, document.documentElement.scrollHeight * 2 / 3)`)
	p.waitUntil("the photos that are in the window now are there", allLoaded)
	receive(t, "the end of the request for photos that nobody sees", given)
}

// TestWholeMonthsChange has months that are selected while a scan, a job and somebody who has
// lost a tape change them.
func TestWholeMonthsChange(t *testing.T) {
	t.Parallel()
	p := standalone(t, `<form data-photogrid-filter><select name="tape"><option value="">All</option><option>T002</option></select><input name="q"></form>
<div data-photogrid-selection><b data-photogrid-count></b><i data-photogrid-status></i><dl data-photogrid-facts></dl>
<form data-photogrid-restore><input name="collection" value="photos"><button>Restore</button></form></div>
<div data-photogrid-whole hidden><select></select><button type="button"></button></div>
<div id="load"></div><div id="grid" class="photogrid"></div><script>`+quickClock+`</script><script src="photogrid.js"></script><script>
		window.buckets = [];
		for (let i = 12; i > 0; i--) buckets.push({month: "2020-" + String(i).padStart(2, "0"), tape: i > 6 ? "T002" : "T001", files: 10, size_bytes: 100, previews: "local"});
		buckets.splice(3, 0, {month: "2020-09", tape: "", files: 5, size_bytes: 50, previews: "none"});
		const photos = ({month, tape}) => Array.from({length: buckets.find((b) => b.month === month && b.tape === (tape === "none" ? "" : tape)).files}, (_, i) => ({file: {id: Number(month.slice(5)) * 1000 + (tape === "none" ? 500 : 0) + i + 1, path: "/" + month + "/" + i, size_bytes: 10}}));
		window.open = (pages) => photogrid(document.getElementById("grid"), {
			months: async ({tape, q}) => structuredClone(buckets).filter((b) => !tape || b.tape === tape).map((b) => (q ? {...b, files: 3, size_bytes: 30} : b)),
			photos: async ({month, tape, q, cursor, limit}) => {
				const from = Number(cursor ?? 0), all = photos({month, tape}).slice(0, q ? 3 : undefined);
				return {items: all.slice(from, from + limit), next_cursor: from + limit < all.length ? String(from + limit) : null};
			},
		});
		window.grid = open();
		window.sent = () => [...new FormData(document.querySelector("[data-photogrid-restore]"))].slice(1).map((one) => one.join("=")).join(" ");
		window.all = (title) => month(title).querySelector(".photogrid-all");
		window.change = (name, value) => { const f = document.querySelector("[name=" + name + "]"); f.value = value; f.dispatchEvent(new Event(name === "q" ? "input" : "change", {bubbles: true})); };
		window.alter = (f) => { f(buckets); grid.refresh(); };
	</script>`)
	p.gridIsReady()
	sends := func(what, want string) {
		t.Helper()
		p.waitUntil(what+": "+want, fmt.Sprintf(`sent() === %q`, want))
	}
	p.run(`document.querySelector("[data-photogrid-whole] button").click()`)
	sends("everything", "photos=photos:2020-01..2020-06:T001 photos=photos:2020-07..2020-12:T002")
	if got := value[string](p, `count() + " " + document.querySelector("[data-photogrid-whole] button").textContent`); got != "120 selected Unselect 120 files" {
		t.Errorf("the page says %s", got)
	}
	p.run(`photosOf("December 2020")[1].click(); photosOf("December 2020")[2].click()`)
	sends("without two photos", "photos=photos:2020-01..2020-06:T001 photos=photos:2020-07..2020-12:T002:99e.1")
	p.run(`all("November 2020").click()`)
	sends("without a month", "photos=photos:2020-01..2020-06:T001 photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T002:99e.1")

	// With a text, only what it has found changes: the first three photos of the month.
	p.run(`change("q", "x")`)
	p.waitUntil("the filter has a text", `month("November 2020")?.textContent.includes("3 files") && !document.querySelector("[data-photogrid-whole]").checkVisibility()`)
	p.run(`all("November 2020").click()`)
	sends("with three photos", "photos=photos:2020-01..2020-06:T001 photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T002:99e.1 file=11001 file=11002 file=11003")
	p.run(`change("q", "")`)
	p.waitUntil("the text is gone", `month("November 2020")?.textContent.includes("10 files")`)
	p.run(`all("November 2020").click(); all("November 2020").click()`) // the rest, and then nothing of it
	sends("without the month again", "photos=photos:2020-01..2020-06:T001 photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T002:99e.1")

	// The photos of one tape say nothing about the months of another.
	p.run(`change("tape", "T002")`)
	p.waitUntil("only T002 is shown", `!month("June 2020") && count() === "108 selected"`)
	p.run(`change("tape", "")`)
	p.waitUntil("all are shown", `count() === "108 selected" && document.querySelector("[data-photogrid-whole] button").textContent === "Select 120 files"`)

	// T001 is lost, and the copy has its photos. A scan finds that February has two more.
	p.run(`alter((all) => { for (const one of all) if (one.tape === "T001") one.tape = "T101"; })`)
	sends("from the copy", "photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T002:99e.1 photos=photos:2020-01..2020-06:T101")
	p.run(`alter((all) => { all.find((one) => one.month === "2020-02").files = 12; })`)
	p.waitUntil("two more are selected", `count() === "110 selected"`)
	// A month that is gone is selected no more, and a month in between that is not selected divides the others.
	p.run(`alter((all) => { all.splice(all.findIndex((one) => one.month === "2020-04"), 1); })`)
	p.waitUntil("a month is gone", `count() === "100 selected"`)
	sends("the others follow each other", "photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T002:99e.1 photos=photos:2020-01..2020-06:T101")
	p.run(`alter((all) => { all.push({month: "2019-12", tape: "T101", files: 1, size_bytes: 1, previews: "local"}); all.find((one) => one.month === "2020-12").tape = "T003"; })`)
	sends("the month with exceptions has moved", "photos=photos:2020-07..2020-10:T002 photos=photos:2020-12..2020-12:T003:99e.1 photos=photos:2020-01..2020-06:T101")

	p.run(`document.querySelector("[data-photogrid-selection]").insertAdjacentHTML("beforeend", "<button data-photogrid-clear></button>"); document.querySelector("[data-photogrid-clear]").click()`)
	sends("nothing", "")
	if got := value[string](p, `count() + document.querySelector("[data-photogrid-status]").textContent`); !strings.Contains(strings.ToLower(got), "nothing") {
		t.Errorf("without a selection, the page says %q", got)
	}

	// Nobody knows what T101 has, so the page offers to load from it as long as it has a button.
	p.run(`alter((all) => { for (const one of all) if (one.month === "2020-12") { one.previews = "none"; one.previews_tape = "T101"; } })`)
	p.waitUntil("a line says so", `month("December 2020").querySelector(".photogrid-note")?.textContent.startsWith("T101 may have the previews") && !month("December 2020").querySelector(".photogrid-note button")`)
	p.run(`document.querySelector("#load").innerHTML = '<div data-photogrid-load="T101" hidden><button onclick="window.pressed = true"></button></div>'; grid.refresh()`)
	p.waitUntil("there is a button", `month("December 2020").querySelector(".photogrid-note button")?.textContent === "Load from T101"`)
	p.run(`month("December 2020").querySelector(".photogrid-note button").click()`)
	if !value[bool](p, `window.pressed`) {
		t.Error("the button in the grid does not press that of the page")
	}
	p.run(`document.querySelector("#load").innerHTML = ""; grid.refresh()`)
	p.waitUntil("the button is gone", `!month("December 2020").querySelector(".photogrid-note button")`)
}

// Some ids, as writePicked in web/pages/files writes them too.
func TestPickedPhotos(t *testing.T) {
	t.Parallel()
	p := standalone(t, `<script src="photogrid.js"></script>`)
	for ids, want := range map[string]string{
		"[]": "", "[1]": "1", "[92]": "2k", "[12, 10, 11, 20]": "a.1-2.8", "[100, 101]": "2s.1", "[4019349, 4020208, 4020209, 4020210, 4020211]": "2e5cl.nv.1-3",
	} {
		if got := value[string](p, `photogrid.pick(`+ids+`)`); got != want {
			t.Errorf("%s are %q, want %q", ids, got, want)
		}
	}
}
