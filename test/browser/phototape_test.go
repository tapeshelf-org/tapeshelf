package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview/previewtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// camera makes the same preview of every photo. When it was taken is in the name of its folder.
type camera struct{}

func (camera) Make(_ context.Context, f preview.File, _ preview.Want) (preview.Result, error) {
	taken, err := time.Parse("2006-01", strings.Split(f.Path, "/photos/")[1][:7])
	r := preview.Result{Details: &catalog.PhotoDetails{Version: preview.Version, Taken: taken.Add(12 * time.Hour), TakenFrom: catalog.TakenFromPhoto}}
	if strings.Contains(f.Path, "damaged") {
		r.Failure = "it is damaged"
	} else {
		r.JPEG = previewtest.Photo{Width: 64, Height: 48}.JPEG()
	}
	return r, err
}

func (camera) Close() {}

// entryPicture is the picture of every entry of an exporter that program asks.
var entryPicture = previewtest.Photo{Width: 30, Height: 40}.JPEG()

// These names would run a script, or end one, if the page took them for HTML or JavaScript.
var dangerous = []string{
	"2024-07/a\"><img src=x onerror=alert(1)>.jpg",
	"2024-07/b</script><script>alert(2);.jpg",
	"2024-07/c'%41?#&amp; zażółć.jpg",
	"2024-07/d\\\n\u2028.jpg", // a tape cannot have this name, so it is in a pack
}

// photoTape is a tape that the whole program writes.
type photoTape struct {
	t      *testing.T
	p      *page // any page of the program
	root   string
	folder string // with the files of the tape
}

// put puts photos into the storage folder.
func (pt *photoTape) put(photos ...string) {
	t, root := pt.t, pt.root
	t.Helper()
	for _, name := range photos {
		path := filepath.Join(root, "photos", name)
		content := []byte("the original of " + name + "\x00")
		if slices.Contains(dangerous, name) {
			content = append(content, make([]byte, 1_100_000)...) // too large for a pack
		}
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, content, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
}

// tapeWithPhotos writes these files of a collection with an exporter to a tape.
func tapeWithPhotos(t *testing.T, exporter *summarytest.Exporter, photos ...string) *photoTape {
	t.Helper()
	root := t.TempDir()
	pt := &photoTape{t: t, root: root}
	pt.put(photos...)
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	shelf.ShowFiles()
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20_000_000})
	if err == nil {
		err = drive.Insert(blank)
	}
	if err != nil {
		t.Fatal(err)
	}
	pt.p, pt.folder = open(t, program(t, root, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil }, camera{})+routes.Setup()), blank.FilesDir()
	pt.p.waitUntil("the tape is in the drive", shows("#setup-drive-checks", "HU1"))
	path, err := json.Marshal(filepath.Join(root, "photos"))
	if err != nil {
		t.Fatal(err)
	}
	pt.p.run(`window.api = async (path, body, method = "POST") => {
		const answer = await fetch("/api/v1" + path, {method, headers: {"Content-Type": "application/json"}, body: JSON.stringify(body)});
		if (!answer.ok) throw new Error(path + ": " + await answer.text());
		return answer.status === 204 ? null : answer.json();
	}`)
	pt.p.run(`(async () => {
		await api("/setup/complete", {start_first_tape: false});
		const photos = await api("/collections", {name: "Photos", kind: "photos", folders: [{path: ` + string(path) + `}]});
		await api("/collections/photos", {version: photos.version, exporter: {address: "` + exporter.URL() + `"}, archive: {keep_open_above_bytes: 0}}, "PATCH");
	})()`)
	pt.write()
	return pt
}

// write scans the photos, asks the exporter and writes everything that waits.
func (pt *photoTape) write() {
	pt.t.Helper()
	pt.p.run(`(async () => {
		const stream = new EventSource("/api/v1/events");
		await new Promise((done) => stream.addEventListener("open", done, {once: true}));
		const event = (name, enough) => new Promise((done) => stream.addEventListener(name, (e) => enough(JSON.parse(e.data)) && done()));
		// The first scan can have begun without the collection, or have found the folder half
		// empty.
		await api("/scan", {});
		for (;;) {
			const ended = event("scan.done", () => true);
			const scan = await (await fetch("/api/v1/scan")).json();
			const found = await (await fetch("/api/v1/collections/photos")).json();
			if (scan.state === "idle") {
				if (scan.result === "complete" && found.stats.waiting_bytes > 0) break;
				await api("/scan", {});
			}
			await ended;
		}
		// The job does not wait for the pictures of entries, so they come before it.
		const pictures = event("summary.updated", (s) => s.running === null && s.last && s.last.picture_files && s.last.picture_files.waiting === 0);
		await api("/collections/photos/summary/update");
		await pictures;
		const written = event("job.updated", (job) => job.state === "done");
		await api("/jobs", {kind: "write", collection: "photos", force: true});
		await written;
		stream.close();
	})()`)
}

// A tape with photos has a page that works without tapeshelf, from the files of the tape
// alone. No name of a file can do anything in it.
func TestThePageOnATapeWithPhotos(t *testing.T) {
	t.Parallel()
	photos := slices.Concat(dangerous, []string{"2023-12/one.jpg", "2023-12/two.jpg", "2023-12/damaged.jpg", "2022-01/old.jpg"})
	exporter := summarytest.Start(t)
	picture := summarytest.File{Name: "pictures/1", Content: summarytest.PNG}
	entries := []string{`{"path":"photos/2024-07","title":"Zażółć gęślą jaźń","description":"Over the hills of Łódź","picture":"pictures/1","fields":{"studio":"Outside"}}`,
		`{"path":"photos/2023-12/one.jpg","title":"The first one","picture":"pictures/1","fields":{"studio":"At home"}}`, `{"path":"photos/2023-12","title":"Winter","fields":{"studio":"At home"}}`}
	exporter.Sends(summarytest.Bundle(t, entries, picture))
	written := tapeWithPhotos(t, exporter, photos...)
	folder := written.folder
	index := (&url.URL{Scheme: "file", Path: filepath.Join(folder, "_tapeshelf", "index.html")}).String()
	p := openSized(t, index, 1440, 800)
	p.gridIsReady()
	const months = `[...document.querySelectorAll(".photogrid-month")].map((one) => one.querySelector("h2").textContent)`
	if got := value[[]string](p, months); !slices.Equal(got, []string{"July 2024", "December 2023", "January 2022"}) {
		t.Errorf("the page has the months %q", got)
	}
	p.waitUntil("the pictures are there", `[...document.querySelectorAll("[role=option] img")].filter((one) => one.naturalWidth === 64).length === 7`)
	var names []string
	for _, n := range dangerous {
		names = append(names, n[strings.LastIndex(n, "/")+1:])
	}
	got := value[[]string](p, `photosOf("July 2024").map((one) => one.querySelector(".photogrid-name").textContent)`)
	slices.Sort(got)
	slices.Sort(names)
	if !slices.Equal(got, names) {
		t.Errorf("July 2024 has %q, want %q", got, names)
	}

	// The place of each selected photo leads to its file.
	p.run(`photosOf("July 2024")[0].focus()`)
	for range dangerous {
		p.press(" ")
		p.press(kb.ArrowRight)
	}
	p.waitUntil("the places are there", `document.querySelectorAll("#places li").length === 4`)
	var original []string
	for _, link := range value[[]string](p, `[...document.querySelectorAll("#places a")].map((one) => one.href)`) {
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(u.Path)
		if err != nil {
			t.Error(err)
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(string(content), "the original of "), "\x00")
		original = append(original, name)
	}
	slices.Sort(original)
	if want := dangerous[:3]; !slices.Equal(original, want) {
		t.Errorf("the links lead to %q, want %q", original, want)
	}
	if got := value[string](p, `[...document.querySelectorAll("#places li")].find((one) => one.querySelector("code")).textContent`); !strings.Contains(got, ".tar") || !strings.Contains(got, "d\\\n\u2028.jpg") {
		t.Errorf("the photo in a pack is at %q", got)
	}

	// The filter finds a name without its accents, and the photos without a preview.
	p.run(`document.querySelector("[name=q]").focus()`)
	p.press("ZAZOLC")
	p.waitUntil("one is found", months+`.join() === "July 2024" && photosOf("July 2024").length === 1`)
	p.run(`document.querySelector("[name=q]").value = ""; document.querySelector("[name=tape]").value = "missing"; document.querySelector("[name=tape]").dispatchEvent(new Event("change", {bubbles: true}))`)
	p.waitUntil("the damaged one is found", months+`.join() === "December 2023" && photosOf("December 2023").length === 1 && document.querySelector(".phototape-missing").innerText.includes("damaged")`)

	if asked := value[[]string](p, `performance.getEntriesByType("resource").map((one) => one.name).filter((name) => !name.startsWith("file:") && !name.startsWith("data:"))`); len(asked) > 0 {
		t.Errorf("the page has asked for %q", asked)
	}

	// From there, a link leads to what the exporter has said. That page needs nobody either.
	summaryPage := (&url.URL{Scheme: "file", Path: filepath.Join(folder, "_tapeshelf", "summary", "index.html")}).String()
	p.click(`a[href="summary/index.html"]`)
	p.waitUntil("the summary is there", `location.href === "`+summaryPage+`" && document.querySelector("#count")?.textContent === "3 films"`)
	p.waitUntil("the pictures are there", `[...document.querySelectorAll("#entries img")].filter((one) => one.naturalWidth === 30).length === 2`)
	if got := value[string](p, `document.querySelector("#tape").innerText.replace(/\s+/g, " ")`); !strings.Contains(got, "T001") || !strings.Contains(got, "Photos Vol. 1") {
		t.Errorf("the page is about %q", got)
	}
	p.typed("zazolc LODZ", "1 of 3 films")
	p.typed("", "3 films")
	p.run(`{ const s = document.querySelector("#filters select"); s.value = [...s.options].find((one) => one.textContent === "At home").value; s.dispatchEvent(new Event("change")) }`)
	p.waitUntil("the filter leaves two", `document.querySelector("#count").textContent === "2 of 3 films"`)
	p.click("#all")
	p.waitUntil("all are there again", `document.querySelector("#count").textContent === "3 films"`)
	p.run(`[...document.querySelectorAll("#entries button")].find((one) => one.textContent.includes("jaźń")).click()`)
	p.waitUntil("the entry is open", `document.activeElement.id === "entry-title"`)
	opened := value[string](p, `document.querySelector("#entry").innerText`)
	for _, text := range []string{"Zażółć gęślą jaźń", "Over the hills of Łódź", "T001 Photos Vol. 1", "photos/2024-07"} {
		if !strings.Contains(opened, text) {
			t.Errorf("%q is missing in the entry:\n%s", text, opened)
		}
	}

	// On a phone, nothing is wider than the window, and the selection stays in reach.
	small := openSized(t, index, 390, 844)
	small.gridIsReady()
	small.run(`photosOf("July 2024")[0].click()`)
	small.waitUntil("the place is at the bottom", `document.querySelector("#places li") && document.documentElement.scrollWidth <= 390
		&& Math.abs(document.querySelector(".photos-selection").getBoundingClientRect().bottom - innerHeight) < 2`)

	// The next job brings the page of the exporter, here the example in docs/exporters.md. It
	// finds the picture in the file that was there before.
	own, err := os.ReadFile(filepath.Join(exampleView(t, func(text string) string { return text }), "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	exporter.Sends(summarytest.Bundle(t, append(entries, `{"path":"photos/2025-01","title":"New"}`), picture, summarytest.File{Name: "view/index.html", Content: string(own)}))
	written.put("2025-01/new.jpg")
	written.write()
	p = open(t, summaryPage+"#q=ja%C5%BA%C5%84")
	p.click("#found button")
	p.waitUntil("the picture is there in the page of the exporter", `document.querySelector("#opened img")?.naturalWidth === 30`)
	if got := value[string](p, `document.querySelector("#search").value = "", document.querySelector("#search").dispatchEvent(new Event("input")), document.querySelectorAll("#found button").length + " " + document.querySelector("#opened").innerText`); !strings.HasPrefix(got, "4 ") || !strings.Contains(got, "T001 Photos Vol. 1") {
		t.Errorf("the page of the exporter shows %q", got)
	}
}
