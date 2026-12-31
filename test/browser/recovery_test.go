package browser

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// safeNow is what the boxes above the two columns of a page about a tape say.
const safeNow = `[...document.querySelectorAll("section > .box h2")].map(e => e.textContent).join(" | ")`

// there is true when the page has looked for every file of the tape.
const there = `!document.querySelector(".lazy")`

// TestLostAndFound marks a tape of the real application as lost and finds it again. The
// page of the other tape, in a second tab, says each time what is only there.
func TestLostAndFound(t *testing.T) {
	t.Parallel()
	s := newShelf(t, nil)
	log, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), events.New()
	folders := storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: bus})
	s.app.UseStorage(folders, nil)
	s.app.UseCollections(collection.New(s.store, bus, folders))
	made, c := catalogtest.Fill(t, s.store, 40), catalog.New(s.store)
	for _, id := range made.Tapes {
		catalogtest.WrittenAt(t, s.store, id, catalogtest.Now)
	}
	// Three files are deleted on the NAS.
	files, err := c.ItemFiles(t.Context(), 1, paging.Request{Limit: 3})
	if err != nil || len(files.Items) != 3 {
		t.Fatal(files, err)
	}
	scan, err := c.StartScan(t.Context(), catalogtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: made.Collection, Gone: []int64{files.Items[0].ID, files.Items[1].ID, files.Items[2].ID}}); err != nil {
		t.Fatal(err)
	}
	is := func(want library.Condition) {
		t.Helper()
		if one, err := s.tapes.Tape(t.Context(), "T001"); err != nil || one.Condition != want {
			t.Errorf("T001 is %s, %v", one.Condition, err)
		}
	}

	site := serve(t, behindGate(t, s.pages))
	other := open(t, site+routes.TapeLost("T002"))
	p := open(t, site+routes.TapeLost("T001"))
	other.waitUntil("it has looked for the files", there)
	p.waitUntil("it has looked for the files", there)
	// Nothing has scanned the NAS here, so the page does not promise anything.
	const safe, alone = "As far as tapeshelf knows, everything on T002 also exists somewhere else: 40 files.", "3 of the 40 files on T002 exist nowhere else."
	if got := value[string](other, safeNow); got != safe {
		t.Errorf("at first, the page of T002 says %q", got)
	}
	if got := value[string](p, `[...document.querySelectorAll("#recovery-lost-T001 button")].filter(b => b.checkVisibility()).map(b => b.textContent.trim()).join()`); got != "Mark lost and rebuild,Only mark as lost,Keep 2 copies of All" {
		t.Errorf("the buttons are %q", got)
	}
	p.click(".recovery-for-lost .btn:not(.btn--primary)")
	p.waitUntil("the page says that the tape is lost", safeNow+`.startsWith("T001 is marked as lost")`)
	is(library.Lost)
	other.waitUntil("the files that are only on T002 are named", safeNow+` === "`+alone+`"`)

	p.click(".recovery-notice .btn")
	p.waitUntil("the tape counts again", `!`+safeNow+`.includes("marked as lost")`)
	is(library.OK)
	other.waitUntil("nothing is only on T002", safeNow+` === "`+safe+`"`)
	if got := value[string](other, `fetch(location.pathname + "/files").then(r => r.text())`); got != "" {
		t.Errorf("the list of T002 is %q", got)
	}

	// The other button marks the tape too, and leads to the plan for a new one.
	p.click(".recovery-for-lost .btn--primary")
	p.waitUntil("the plan for a new tape is there", `location.pathname === "`+routes.TapeRebuild("T001")+`" && !!document.querySelector("#recovery-rebuild-T001:not(.lazy)")`)
	is(library.Lost)
}

// TestLostAndFoundInAChain writes a chain on three tapes and marks the one in the middle as lost. Its page says before
// that what the snapshots on all tapes lack, and the page Snapshots says afterwards that the chain has ended.
func TestLostAndFoundInAChain(t *testing.T) {
	t.Parallel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	must(err)
	a := &archived{}
	a.drive, err = shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	must(err)
	a.nas = newNASWith(t, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{a.drive}, nil })
	_, err = a.app.CreateCollection(t.Context(), collection.Changes{
		Name: new("Docs"), Kind: new(collection.Snapshot), Snapshot: &collection.SnapshotChanges{ChainTapes: new(3)},
	}, []collection.NewFolder{{Path: a.root + "/work", IncludeSubfolders: true}})
	must(err)
	a.work()
	content := rand.NewChaCha8([32]byte{2})
	fill := func(name string, size int) {
		t.Helper()
		b := make([]byte, size)
		content.Read(b)
		must(os.WriteFile(filepath.Join(a.root, "work", name), b, 0o600))
	}
	// Each tape has room for one of them. The large file of the second one changes before the third.
	for _, name := range []string{"1.txt", "2.txt", "3.txt"} {
		fill(name, 100)
	}
	last := time.Time{}
	for i, large := range []string{"a.img", "b.img", "b.img"} {
		fill(large, 2_800_000)
		fill("small.txt", 100)
		for time.Now().Unix() == last.Unix() { // the catalog knows a time only to the second
			time.Sleep(5 * time.Millisecond)
		}
		blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentBlank, Capacity: 5_000_000})
		must(err)
		if i == 0 {
			must(a.drive.Insert(blank))
		}
		one, err := a.app.TakeSnapshot(access.With(t.Context(), accesstest.Owner), "docs")
		must(err)
		if i > 0 {
			a.waitFor("the job asks for a blank tape", func() bool { return a.state(one.ID) == job.Waiting })
			a.change(blank)
		}
		a.waitFor("the snapshot is on tape", func() bool { return a.state(one.ID) == job.Done })
		last = time.Now()
	}

	site := serve(t, behindGate(t, web.Routes(a.log, a.app, a.bus, nil)))
	p := open(t, site+routes.TapeLost("T002"))
	p.waitUntil("it has looked for the files", there)
	const rows = `[...document.querySelectorAll("#recovery-lost-T002 .rows")][0].innerText.replace(/\s+/g, " ")`
	if got := value[string](p, safeNow+` + " / " + `+rows); !strings.Contains(got, "Without T002, 1 of the 3 snapshots lacks files.") || !strings.Contains(got, "on T001 and T003. 2 snapshots") || !strings.Contains(got, "on T002. The rest of each one still comes back. 1 snapshot") {
		t.Errorf("the page says %q", got)
	}
	// What this page would send, for later.
	const old = `[...document.querySelectorAll(".recovery-for-lost button")][0]`
	version := value[string](p, `new URLSearchParams(Object.entries(JSON.parse(`+old+`.getAttribute("hx-vals") ?? "{}"))).toString()`)
	if !strings.Contains(version, "version=") {
		t.Fatalf("the button sends %q", version)
	}
	p.click(".recovery-for-lost .btn--primary")
	p.waitUntil("the page says that the tape is lost", safeNow+`.startsWith("T002 is marked as lost")`)
	if got := value[string](p, safeNow+` + " / " + `+rows); !strings.Contains(got, "Without T002, 1 of the 3 snapshots lacks files.") {
		t.Errorf("afterwards, the page says %q", got)
	}

	p.click(".recovery-notice .btn") // and found again
	p.waitUntil("the tape counts again", `!`+safeNow+`.includes("marked as lost")`)
	answer, err := http.Post(site+routes.TapeLost("T002"), "application/x-www-form-urlencoded", strings.NewReader(version))
	must(err)
	must(answer.Body.Close())
	if answer.StatusCode != http.StatusConflict {
		t.Errorf("a page that is out of date gets the status %d", answer.StatusCode)
	}
	if one, err := a.app.Tape(t.Context(), "T002"); err != nil || one.Condition != library.OK {
		t.Errorf("a page that was out of date has marked T002 as %s, %v", one.Condition, err)
	}

	p.click(".recovery-for-lost .btn--primary")
	p.waitUntil("the tape is lost again", safeNow+`.startsWith("T002 is marked as lost")`)
	p.run(`location.assign("` + routes.Snapshots("docs") + `")`)
	p.waitUntil("the chain has ended, and a snapshot is offered", `document.querySelectorAll(".snapshots-tape").length === 3 && document.body.innerText.includes("This chain has ended, because nobody can rely on T002.") && !document.querySelector('`+button(routes.CollectionSnapshot("docs"))+`').matches("[aria-disabled=true]")`)
}

// TestWhatHappened chooses with the keyboard. The steps and the buttons are those of the
// reason, and what cannot be undone asks first.
func TestWhatHappened(t *testing.T) {
	t.Parallel()
	pages := record(behindGate(t, demo.New(slog.New(slog.NewTextHandler(t.Output(), nil)), false)))
	p := open(t, serve(t, pages)+demo.URL(fixture.Everyday, routes.TapeLost("T005")))
	var asked atomic.Value
	p.tab.OnDialog(func(question string) bool { asked.Store(question); return false })
	p.run(`document.querySelector('[value="lost"]').focus()`)
	p.press(kb.ArrowDown + kb.ArrowDown)
	const shown = `[...document.querySelectorAll(".recovery-do")].filter(e => e.checkVisibility())`
	p.waitUntil("only the steps for a destroyed tape are there", shown+`.length === 1 && `+shown+`[0].textContent.includes("as destroyed")`)
	p.press(kb.Tab) // "See the 109 files" comes before the buttons
	p.press(kb.Tab)
	if got := value[string](p, `document.activeElement.textContent.trim()`); got != "Mark destroyed and rebuild" {
		t.Errorf("after Tab, the focus is on %q", got)
	}
	p.press(kb.Enter)
	p.waitUntil("the question was answered", `!document.querySelector(".htmx-request")`)
	if got, _ := asked.Load().(string); !strings.Contains(got, "Nothing can undo this.") {
		t.Errorf("the question is %q", got)
	}
	if n := len(pages.all("POST " + demo.URL(fixture.Everyday, routes.TapeLost("T005")))); n != 0 {
		t.Errorf("there were %d requests after the answer no", n)
	}
}

// Nobody starts with an empty catalog by accident.
func TestRecoveryWithAnEmptyCatalog(t *testing.T) {
	t.Parallel()
	site := serve(t, behindGate(t, demo.New(slog.New(slog.NewTextHandler(t.Output(), nil)), false)))
	p := openSized(t, site+demo.URL(fixture.Everyday, routes.Recovery()), 390, 844)
	if value[bool](p, `document.querySelector("#recovery-finish-fresh-word").checkVisibility()`) {
		t.Error("the form for an empty catalog is open")
	}
	p.click(".recovery-fresh > summary")
	p.waitUntil("the form is open", `document.querySelector("#recovery-finish-fresh-word").checkVisibility()`)
	p.click("#recovery-finish-fresh-word")
	p.press("no")
	if value[bool](p, `document.querySelector("#recovery-finish-fresh").checkValidity()`) {
		t.Error("another word than FRESH is enough")
	}
}

// The data folder is lost. With one tape and the keyboard, on a phone, everything is back, and
// nothing begins before Finish. One folder is not mounted at that moment.
func TestTheWholeRecovery(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"films/One/film.mkv", "docs/letter.txt"} {
		path := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("the content of "+name), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20_000_000})
	if err := errors.Join(err, drive.Insert(blank)); err != nil {
		t.Fatal(err)
	}
	source := func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil }
	if !t.Run("write the tape", func(t *testing.T) { // the instance that is lost ends with it
		p := open(t, program(t, root, source, nil)+routes.Setup())
		p.waitUntil("the tape is in the drive", shows("#setup-drive-checks", "HU1"))
		p.writeFirstTape(object{"name": "Docs", "kind": "snapshot", "folders": []object{{"path": filepath.Join(root, "docs")}}},
			object{"name": "Films", "kind": "archive", "folders": []object{{"path": filepath.Join(root, "films")}}})
	}) {
		return
	}

	if err := os.Rename(filepath.Join(root, "docs"), filepath.Join(root, "not mounted")); err != nil {
		t.Fatal(err)
	}
	if err := drive.PullOut(); err != nil {
		t.Fatal(err)
	}
	// The setup is open when the tape is inserted, and somebody types. The page says it at once
	// and takes nothing away. Other pages lead to the recovery by themselves.
	p := openSized(t, program(t, root, source, nil)+routes.SetupPlan(), 390, 844)
	p.click("#setup-plan-blank-count")
	p.press("12")
	if err := drive.Insert(blank); err != nil {
		t.Fatal(err)
	}
	const notice = "#setup-recovery a"
	p.waitUntil("the setup leads to the recovery", shows(notice, "Rebuild catalog"))
	if got := value[string](p, `location.pathname + " " + document.activeElement.id + " " + document.activeElement.value`); got != routes.SetupPlan()+" setup-plan-blank-count 12" {
		t.Errorf("after the tape was found, somebody who types is at %q", got)
	}
	p.press(kb.Backspace + kb.Backspace) // nothing is left to save
	p.click(notice)
	const read = `[id^="recovery-steps:post:/recovery/read-tape"]`
	p.waitUntil("the recovery begins with the tape in the drive", at(routes.Recovery(), read)+` && !document.querySelector('`+read+`').ariaDisabled`)
	p.run(`document.querySelector('` + read + `').focus()`)
	p.press(kb.Enter)
	const finish = `#recovery-finish button[hx-action="/setup/complete"]`
	// The scan stores what it has not found a moment before it ends, and the page can show that.
	p.waitUntil("the catalog was compared with the NAS", shows("#recovery-steps", "Most files of the catalog are not in "+filepath.Join(root, "docs"))+` && `+shows("#recovery-steps", "On your NAS and in the catalog:")+` && document.querySelector('`+finish+`')`)
	for _, want := range []string{
		"On your NAS and in the catalog: 1 file,", "Nothing new waits for a tape.", "HP Ultrium", "so nobody gets a message", "Command before a snapshot of Docs", "The old tokens do not work any more.", "There is none, so everybody who can reach this address",
	} {
		if !value[bool](p, shows("#recovery-steps", want)) {
			t.Errorf("the page does not say %q:\n%s", want, value[string](p, `document.querySelector("#recovery-steps").innerText`))
		}
	}
	p.resize(390)
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page is too wide: %s", wide)
	}
	if small := value[string](p, tooSmall); small != "" {
		t.Errorf("a thumb misses these: %s", small)
	}

	// The folder is there again.
	if err := os.Rename(filepath.Join(root, "not mounted"), filepath.Join(root, "docs")); err != nil {
		t.Fatal(err)
	}
	const again = `#recovery-steps button[hx-action="/scan"]`
	p.run(`document.querySelector('` + again + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("everything is there", shows("#recovery-steps", "New or changed since the last tape: 1 file,")+` && !document.querySelector('`+again+`') && !document.querySelector('`+finish+`').ariaDisabled`)
	const jobs = `fetch("/api/v1/jobs?state=queued,waiting,running").then(r => r.json()).then(page => page.items.map(j => j.kind).join())`
	if jobs := value[string](p, jobs); jobs != "" {
		t.Errorf("the jobs %q have begun before Finish", jobs)
	}
	p.run(`document.querySelector('` + finish + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("Overview is there", `location.pathname === "/" && `+shows("h1", "Overview"))
	// Docs has no snapshot yet, and everything is as after any other setup.
	if jobs := value[string](p, `(async () => {
		for (;;) {
			const jobs = await `+jobs+`;
			if (jobs) return jobs;
			await new Promise((done) => setTimeout(done, 50));
		}
	})()`); jobs != "snapshot" {
		t.Errorf("the jobs %q have begun after Finish", jobs)
	}
	p.run(`location.href = "` + routes.Recovery() + `"`)
	p.waitUntil("nothing is left to recover", at(routes.Recovery(), "h1")+` && document.body.innerText.includes("There is nothing to recover")`)

	// The snapshot has ejected the tape, and waits for a blank one. Without that job, the tape can be read again.
	p.waitUntil("the drive is empty", shows("#recovery-add", "The drive is empty"))
	if err := errors.Join(drive.TakeOut(), drive.Insert(blank)); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the page names the job", shows("#recovery-add", "Cancel that job"))
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page after the setup is too wide: %s", wide)
	}
	if small := value[string](p, tooSmall); small != "" {
		t.Errorf("after the setup, a thumb misses these: %s", small)
	}
	p.run(`fetch("/api/v1/jobs?state=waiting").then(r => r.json()).then(page => fetch("/api/v1/jobs/" + page.items[0].id + "/cancel", {method: "POST"}))`)
	const add = `[id^="recovery-add:post:/recovery/read-tape"]`
	p.waitUntil("nothing is in the way", `!`+shows("#recovery-add", "Cancel that job")+` && document.querySelector('`+add+`') && !document.querySelector('`+add+`').ariaDisabled`)
	p.run(`document.querySelector('` + add + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the tape was read", shows("#recovery-add", "T001 was read. The catalog knew every file on it already.")+` && `+shows("#recovery-add a", "Show the tape"))
}

type object = map[string]any

// writeFirstTape ends the setup, adds collections and archives the last one of them. Nothing else
// is started. A tape has to be in the drive.
func (p *page) writeFirstTape(collections ...object) {
	p.t.Helper()
	all, err := json.Marshal(collections)
	if err != nil {
		p.t.Fatal(err)
	}
	p.run(`(async () => {
		const api = async (path, body) => {
			const answer = await fetch("/api/v1" + path, {method: "POST", headers: {"Content-Type": "application/json"}, body: JSON.stringify(body)});
			if (!answer.ok) throw new Error(path + ": " + await answer.text());
			return answer.json();
		};
		await api("/setup/complete", {start_first_tape: false});
		const ids = [];
		for (const one of ` + string(all) + `) ids.push((await api("/collections", one)).id);
		const stream = new EventSource("/api/v1/events");
		await new Promise((done) => stream.addEventListener("open", done, {once: true}));
		const event = (name, enough) => new Promise((done) => stream.addEventListener(name, (e) => enough(JSON.parse(e.data)) && done()));
		for (;;) {
			const ended = event("scan.done", () => true);
			const scan = await (await fetch("/api/v1/scan")).json();
			const all = await Promise.all(ids.map(async (id) => (await fetch("/api/v1/collections/" + id)).json()));
			if (scan.state === "idle") {
				if (scan.result === "complete" && all.every((c) => c.stats.waiting_bytes > 0)) break;
				await api("/scan", {});
			}
			await ended;
		}
		const written = event("job.updated", (job) => job.state === "done");
		await api("/jobs", {kind: "write", collection: ids.at(-1), force: true});
		await written;
		stream.close();
	})()`)
}

// TestLoseATapeAndRebuildIt is the whole way with the keyboard, on a phone: a tape is lost, one of
// its files is only there, and a new tape takes its place.
func TestLoseATapeAndRebuildIt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"One", "Two", "Three"} {
		path := filepath.Join(root, "films", name, "film.mkv")
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte("the content of "+name), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	if err != nil {
		t.Fatal(err)
	}
	insert := func() {
		t.Helper()
		blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 20_000_000})
		if err := errors.Join(err, drive.Insert(blank)); err != nil {
			t.Fatal(err)
		}
	}
	insert()
	p := openSized(t, program(t, root, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{drive}, nil }, nil)+routes.Setup(), 390, 844)
	p.waitUntil("the tape is in the drive", shows("#setup-drive-checks", "HU1"))
	p.writeFirstTape(object{"name": "Films", "kind": "archive", "folders": []object{{"path": filepath.Join(root, "films")}}})
	if err := errors.Join(drive.Eject(), drive.TakeOut(), os.Remove(filepath.Join(root, "films", "Two", "film.mkv"))); err != nil {
		t.Fatal(err)
	}

	p.run(`location.href = "` + routes.TapeLost("T001") + `"`)
	p.waitUntil("the tape is not in the drive any more", at(routes.TapeLost("T001"), `[value="lost"]`)+` && `+there)
	// The page notices by itself that the NAS has a file less. What somebody has chosen stays.
	p.run(`document.querySelector('[value="damaged"]').focus()`)
	p.press(" ")
	p.run(`fetch("/api/v1/scan", {method: "POST", headers: {"Content-Type": "application/json"}, body: "{}"})`)
	p.waitUntil("one file is only there", safeNow+` === "1 of the 3 files on T001 exists nowhere else."`)
	if got := value[string](p, `document.activeElement.value + " " + document.querySelector("[name=reason]:checked").value`); got != "damaged damaged" {
		t.Errorf("after the update, the focus and the choice are on %q", got)
	}
	p.run(`document.querySelector('[value="lost"]').focus()`)
	p.press(" ")
	p.resize(390)
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page is too wide: %s", wide)
	}
	const both = `.recovery-for-lost .btn--primary`
	p.waitUntil("the button is free", `!document.querySelector("`+both+`").ariaDisabled`)
	p.run(`document.querySelector("` + both + `").focus()`)
	p.press(kb.Enter)

	const now = `button[id*="/rebuild:false"]`
	p.waitUntil("the plan is there", at(routes.TapeRebuild("T001"), now)+` && !document.querySelector('`+now+`').ariaDisabled`)
	for _, want := range []string{"T001 is marked as lost", "Where the 3 files come from", "Nobody has counted yours", "T002"} {
		if !value[bool](p, shows("main", want)) {
			t.Errorf("the plan does not say %q:\n%s", want, value[string](p, `document.querySelector("main").innerText`))
		}
	}
	p.run(`document.querySelector('` + now + `').focus()`)
	p.press(kb.Enter)
	p.waitUntil("the job waits for a tape", shows("#recovery-job-T001", "Waiting for a tape")+` && !document.querySelector('`+now+`')`)
	insert()
	p.waitUntil("the new tape is in the place of the old one", shows("#recovery-rebuild-T001", "T002 is in its place")+` && !document.querySelector("#recovery-job-T001 .pill")`)
	if got := value[string](p, `fetch("/api/v1/tapes/T002").then(r => r.json()).then(t => t.state + " " + t.missing_files)`); got != "full 1" {
		t.Errorf("the new tape is %q", got)
	}

	// The old one turns up. It even has the file that the new one lacks.
	p.run(`location.href = "` + routes.TapeLost("T001") + `"`)
	p.waitUntil("the old tape can come back", at(routes.TapeLost("T001"), `button[id$="/keep"]`)+` && `+shows("#recovery-lost-T001", "T001 was replaced"))
	if wide := value[string](p, tooWide); wide != "" {
		t.Errorf("the page about a replaced tape is too wide: %s", wide)
	}
	p.run(`document.querySelector('button[id$="/keep"]').focus()`)
	p.press(kb.Enter)
	p.waitUntil("it counts again", `!document.querySelector('button[id$="/keep"]') && !`+shows("#recovery-lost-T001", "T001 was replaced"))
	if got := value[string](p, `fetch("/api/v1/tapes/T001").then(r => r.json()).then(t => t.state + " " + t.copy_number)`); got != "check_due 2" {
		t.Errorf("the old tape is %q", got)
	}
}
