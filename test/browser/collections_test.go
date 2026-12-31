package browser

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// nas is the real application with a storage folder that a scanner can read.
type nas struct {
	t     *testing.T
	app   *app.App
	log   *slog.Logger
	bus   *events.Bus
	root  string // the storage folder
	jobs  *job.Engine
	tapes *library.Library
	reads *slowFolders
}

// slowFolders is the storage folder for the scanner. A folder in held is not listed before
// something comes through its channel.
type slowFolders struct {
	*storage.Folders
	mu   sync.Mutex
	held map[string]chan struct{}
}

func (f *slowFolders) ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error) {
	f.mu.Lock()
	wait := f.held[folder]
	f.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
	return f.Folders.ReadFolder(ctx, at, folder)
}

// hold makes the scanner wait in a folder until release.
func (f *slowFolders) hold(folder string) (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	wait := make(chan struct{})
	f.held = map[string]chan struct{}{folder: wait}
	return func() { close(wait) }
}

// newNAS has no collection, and the folder "work".
func newNAS(t *testing.T) *nas {
	t.Helper()
	return newNASWith(t, nil)
}

// newNASWith has the drives that find returns. Jobs stay in the queue until work.
func newNASWith(t *testing.T, find drives.Source) *nas {
	t.Helper()
	return openNAS(t, find, setuptest.Done)
}

// openNAS is newNASWith with a setup that may not have ended.
func openNAS(t *testing.T, find drives.Source, begin func(testing.TB, *store.Store, *events.Bus) *setup.Setup) *nas {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	log, st, bus := slog.New(slog.NewTextHandler(t.Output(), nil)), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, find)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	a := app.New(log, st, registry, jobs, app.Versions{})
	a.UseSetup(begin(t, st, bus))
	a.UseSettings(current)
	tapes := library.New(st, bus, current)
	a.UseLibrary(tapes)
	blank := blanktape.New(st, tapes, registry)
	a.UseBlankTapes(blank)
	files := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	a.UseStorage(files, current.Get)
	collections := collection.New(st, bus, files)
	a.UseCollections(collections)
	summaries := describing.New(describing.Config{
		Log: log, Collections: collections, Catalog: catalog.New(st), Bus: bus, Folder: filepath.Join(cfg.DataDir.Value, "summaries"), Free: storage.FreeSpace, Size: st.Size, Tapes: tapes.Tapes,
	})
	a.UseSummaries(summaries)
	data := cfg.DataDir.Value
	backups, err := backup.Open(t.Context(), backup.Config{Log: log, Store: st, Bus: bus, DataDir: data, Settings: current.Get})
	if err != nil {
		t.Fatal(err)
	}
	reads := &slowFolders{Folders: files}
	scanner := scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Arrange: collections.Arrange, Files: reads, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	})
	writes := archiving.New(archiving.Config{
		Log: log, Collections: collections, Catalog: catalog.New(st), Library: tapes, Drives: registry, Blank: blank, Folders: files, Settings: current.Get, Scanner: scanner,
		Writer:     &ontape.Writer{Catalog: catalog.New(st), Backups: backups, TempDir: data, Program: "tapeshelf test"},
		StorageDir: root, StagingDir: filepath.Join(data, "staging"),
	})
	jobs.Register(archiving.Name, writes)
	jobs.Register(archiving.SnapshotName, writes.Snapshots())
	restores := restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: catalog.New(st), Library: tapes, Drives: registry, Folders: files, Settings: current.Get, StorageDir: root,
	})
	jobs.Register(restoring.Name, restores)
	a.UseRestores(restores)
	a.UseScanner(scanner)
	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { defer close(ended); scanner.Run(ctx) }()
	described := make(chan struct{})
	go func() { defer close(described); summaries.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		receive(t, "the end of the scanner", ended)
		receive(t, "the end of the exporter", described)
	})
	if find != nil {
		gone := make(chan struct{})
		go func() { defer close(gone); registry.Run(ctx) }()
		t.Cleanup(func() { stop(); receive(t, "the end of the drives", gone) })
	}
	return &nas{t, a, log, bus, root, jobs, tapes, reads}
}

// work starts the jobs in the queue.
func (n *nas) work() {
	n.t.Helper()
	if err := n.jobs.Start(n.t.Context()); err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(n.jobs.Stop)
}

// put adds files to the storage folder. Each has its path as its content.
func (n *nas) put(files ...string) {
	n.t.Helper()
	for _, f := range files {
		name := filepath.Join(n.root, f)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(f), 0o600)); err != nil {
			n.t.Fatal(err)
		}
	}
}

// write adds files and starts a scan, which publishes its end.
func (n *nas) write(files ...string) {
	n.t.Helper()
	n.put(files...)
	if _, err := n.app.StartScan(n.t.Context(), scan.Options{}); err != nil {
		n.t.Fatal(err)
	}
}

// TestNewCollection fills in the form with the mouse and the keyboard. What was typed
// survives a change of the kind, which shows other fields without a request, and an error.
func TestNewCollection(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	work := filepath.Join(n.root, "work")
	site := record(behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	p := open(t, serve(t, site)+routes.CollectionNew())
	p.expect("/collections: status 400")
	shown := func(field string) string {
		return `document.querySelector('[name="` + field + `"]').closest(".for-photos, .for-snapshot").checkVisibility()`
	}

	p.click("#collections-chooser-more summary")
	p.click(`[name="kind"][value="snapshot"]`)
	p.waitUntil("the fields of a snapshot", shown("snapshot.pre_command")+` && !`+shown("photos.keep_local"))
	p.click(`[name="snapshot.pre_command"]`)
	p.press("make dump")
	p.click(`[name="kind"][value="photos"]`)
	p.waitUntil("the fields of photos", shown("photos.keep_local")+` && !`+shown("snapshot.pre_command"))
	p.click(`[name="kind"][value="snapshot"]`)

	p.click(entry(work) + " .tree-label")
	p.waitUntil("the folder is chosen", ready("Create collection")+" && "+shows(chosenFolder, "1 folder"))

	// Enter in the name is for the button, also as long as somebody holds the key down.
	const name = `document.querySelector("#collections-new-name")`
	p.run(name + `.select()`)
	p.press(" ")
	enter := kb.Encode('\r')
	p.sendKey(enter[0])
	p.waitUntil("the error is next to the name", shows(nameError, "Name is required."))
	for _, key := range enter[1:] {
		p.sendKey(key)
	}
	if asked := len(site.all("POST " + routes.Collections())); asked != 1 {
		t.Errorf("one press of Enter has sent %d requests", asked)
	}
	if got := value[string](p, `document.querySelector('[name="snapshot.pre_command"]').value`); got != "make dump" {
		t.Errorf("after the error, the command is %q", got)
	}

	p.run(name + `.select()`)
	p.press("Work\r")
	p.waitUntil("the list has the collection",
		`location.pathname === "/collections" && document.querySelector("#collections-list-work h2")?.textContent.includes("Work")`)
}

// TestCollectionSettings changes a collection in two tabs at once, stops it, and looks at
// what has changed on the NAS.
func TestCollectionSettings(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	name, kind := "Work", collection.Archive
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	n.write("work/a/1", "work/a/2")
	base := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	stored := func() *collection.Collection {
		t.Helper()
		c, err := n.app.Collection(t.Context(), "work")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	const counts = `document.querySelector("#collections-counts-work").textContent`
	field := func(name string) string { return `#collections-settings-work [name="` + name + `"]` }

	p := open(t, base+routes.CollectionSettings("work"))
	other := open(t, base+routes.CollectionSettings("work"))
	// The items are counted after the page is there, and not all the time.
	p.waitUntil("the items are counted", counts+`.includes("1 item ") && !document.querySelector("#collections-counts-work[hx-get]")`)

	// The place of the second copy is there when there is one.
	place := `document.querySelector('` + field("copy_places") + `').checkVisibility()`
	if value[bool](p, place) {
		t.Error("the place of a second copy is there without one")
	}
	p.run(`{ const copies = document.querySelector('` + field("copies") + `'); copies.value = "2"; copies.dispatchEvent(new Event("change", { bubbles: true })); }`)
	p.waitUntil("the place of the second copy is there", place)

	// What the settings would do, before they are saved.
	p.run(`document.querySelector('` + field("archive.item_depth") + `').value = "2"`)
	p.click("#collections-counts-work button")
	p.waitUntil("the items are counted again", counts+`.includes("2 items") && `+counts+`.includes("not saved yet")`)
	if c := stored(); c.Copies != 1 || c.Settings.Archive.ItemDepth != 1 {
		t.Errorf("counting has saved %+v", c)
	}

	// Enter saves, as the button does.
	p.click(field("label_name"))
	p.press("\r")
	p.waitUntil("the settings are saved", `document.querySelector("#collections-settings-work [role=status]").textContent.startsWith("Saved at")`)
	p.waitUntil("the items are counted as they are saved", counts+`.includes("2 items") && !`+counts+`.includes("not saved yet")`)
	if c := stored(); c.Copies != 2 || c.Settings.Archive.ItemDepth != 2 || c.LabelName != "Work" {
		t.Errorf("stored %+v", c)
	}

	// The other tab still has the old values, and loses nothing that was typed there.
	other.expect("/collections/work: status 409")
	other.click(field("label_name"))
	other.press(" box")
	other.click(`button[form="collections-settings-work"]`)
	other.waitUntil("the other tab says what has changed", `document.querySelector("#collections-settings-work [role=alert]")?.textContent.includes("changed: Items, Copies")`)
	if c := stored(); c.LabelName != "Work" {
		t.Errorf("the conflict has stored %+v", c)
	}
	other.click(`button[form="collections-settings-work"]`)
	other.waitUntil("the other tab is saved", `document.querySelector("#collections-settings-work [role=status]").textContent.startsWith("Saved at")`)
	if c := stored(); c.Copies != 2 || c.Settings.Archive.ItemDepth != 2 || c.LabelName != "Work box" {
		t.Errorf("after both, stored %+v", c)
	}

	// The dialog adds a folder, and nothing that is not saved yet is lost.
	n.put("more/b/1")
	p.run(`document.querySelector('` + field("label_name") + `').value = "Mine"`)
	p.click(`#collections-folders-work a[aria-haspopup="dialog"]`)
	more := entry(filepath.Join(n.root, "more"))
	p.waitUntil("the dialog is there", focused(more))
	p.press(" ")
	p.waitUntil("the folder is chosen", ready("Add 1 folder to Work"))
	p.click(addFolder)
	p.waitUntil("the folder is there", shows("#collections-folders-work", "/more")+` && !document.querySelector("`+foldersDialog+`")`)
	if got := value[string](p, `document.querySelector('`+field("label_name")+`').value + " " + location.search`); got != "Mine " {
		t.Errorf("after a folder was added, the page has %q", got)
	}
	if c := stored(); len(c.Folders) != 2 || c.LabelName != "Work box" {
		t.Errorf("after a folder was added, stored %+v", c)
	}

	// Stopping asks first. The other tab follows by itself.
	var question string
	answer := false
	p.tab.OnDialog(func(q string) bool { question = q; return answer })
	stop := `#collections-side-work button[hx-action="` + routes.CollectionStop("work") + `"]`
	p.click(stop)
	if err := p.tab.Settle(); err != nil {
		t.Fatal(err)
	}
	if c := stored(); c.State != collection.Active || question == "" {
		t.Errorf("after No to %q, the collection is %s", question, c.State)
	}
	answer = true
	p.click(stop)
	other.waitUntil("the other tab shows that it is stopped", `document.querySelector("#collections-side-work").textContent.includes("Archive again")`)

	// The files. A scan changes the open page.
	q := open(t, base+routes.Changes())
	q.waitUntil("the files are new", `document.querySelector("main").textContent.includes("/work/a/2")`)
	n.write("work/a/3", "work/b/4")
	q.waitUntil("the new files are there", `document.querySelector("#changes-numbers").textContent.includes("5 items") && document.querySelector("main").textContent.includes("/work/b/4")`)
	q.click(`input[name="path"]`)
	q.press(n.root + "/work/b\r")
	q.do("wait for the page of the folder", chromedp.WaitVisible(chromedp.CSS(`input[name="path"][value$="/work/b"]`)))
	if text := value[string](q, `document.querySelector("main").textContent`); !strings.Contains(text, "/work/b/4") || strings.Contains(text, "/work/a/") {
		t.Errorf("the page of one folder is %s", text)
	}

	// The number of tapes for a chain of snapshots. The page says what it means before it is saved.
	tapes := field("snapshot.chain_tapes")
	row := `document.querySelector('#collections-chain-work tr[aria-current="true"] th')?.textContent.trim()`
	other.click(field("kind") + `[value="snapshot"]`)
	other.waitUntil("one tape is chosen", row+`.startsWith("1 tape")`)
	other.run(`document.querySelector('` + tapes + `').select()`)
	other.press("5")
	other.waitUntil("the table has five tapes", row+` === "5 tapes"`)
	if c := stored(); c.Kind != collection.Archive {
		t.Errorf("typing a number has stored %+v", c)
	}
	other.press("\r")
	other.waitUntil("the number is stored", row+`.startsWith("5 tapes") && `+row+`.endsWith("now")`)
	if c := stored(); c.Kind != collection.Snapshot || c.Settings.Snapshot.ChainTapes != 5 {
		t.Errorf("stored %+v %+v", c, c.Settings.Snapshot)
	}
	again := open(t, base+routes.CollectionSettings("work"))
	if got := value[string](again, `document.querySelector('`+tapes+`').value`); got != "5" {
		t.Errorf("after loading the page again, the number is %q", got)
	}
}

// TestTypedNumberOfTapes types a number and presses Enter, while something else changes the page at
// that moment: the page that loads itself again, and an answer that was made before the number was stored.
func TestTypedNumberOfTapes(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	name, kind := "Work", collection.Snapshot
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	n.write("work/a/1")
	chain := hold(web.Routes(n.log, n.app, n.bus, nil), "GET "+routes.CollectionChain("work"))
	p := open(t, serve(t, behindGate(t, chain))+routes.CollectionSettings("work"))
	const row = `document.querySelector('#collections-chain-work tr[aria-current="true"] th')?.textContent.trim()`
	const tapes = `document.querySelector('#collections-settings-work [name="snapshot.chain_tapes"]')`
	p.waitUntil("one tape is stored", row+`.startsWith("1 tape") && `+row+`.endsWith("now")`)
	p.run(tapes + `.select()`)
	p.press("5")
	chain.wait(t)
	chain.letOne(t)
	p.waitUntil("the table has five tapes", row+` === "5 tapes"`)

	// The page loads itself again before Enter. The number stays, with and without the focus.
	p.run(`window.loaded = 0; document.addEventListener("htmx:finally:request", (e) => { if (e.detail.ctx.sourceElement.id === "shell-main") loaded++ })`)
	for _, focus := range []string{"", tapes + `.blur()`} {
		p.run(focus)
		if focus != "" { // leaving the field asks again
			chain.wait(t)
			chain.letOne(t)
		}
		p.run(`loaded = 0; htmx.trigger(document.body, "stale")`)
		p.waitUntil("the page has loaded itself again", `loaded > 0`)
		if got := value[string](p, tapes+`.value`); got != "5" {
			t.Errorf("after the page has loaded itself again, the number is %q", got)
		}
	}

	// Enter is a change of the field too. What the page asks because of that knows nothing of what is
	// saved, and its answer comes last.
	p.run(tapes + `.select()`)
	p.press("6\r")
	chain.wait(t)
	p.waitUntil("the number is saved", `document.querySelector("#collections-settings-work [role=status]").textContent.startsWith("Saved at")`)
	c, err := n.app.Collection(t.Context(), "work")
	if err != nil || c.Settings.Snapshot.ChainTapes != 6 {
		t.Errorf("stored %+v, %v", c.Settings.Snapshot, err)
	}
	close(chain.release)
	if err := p.tab.Settle(); err != nil {
		t.Fatal(err)
	}
	p.waitUntil("the number is shown as stored", row+`.startsWith("6 tapes") && `+row+`.endsWith("now")`)
}

// TestTypedAfterAConflict saves a form after somebody else has changed the same collection. The answer
// has what was typed, and that stays when the page loads itself again.
func TestTypedAfterAConflict(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	name, kind := "Work", collection.Archive
	c, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}})
	if err != nil {
		t.Fatal(err)
	}
	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.CollectionSettings("work"))
	const form, label = "#collections-settings-work", `#collections-settings-work [name="label_name"]`
	const typed = `document.querySelector('` + label + `').value`
	p.run(`window.loaded = 0; document.addEventListener("htmx:finally:request", (e) => { if (e.detail.ctx.sourceElement.id === "shell-main") loaded++ })`)
	reload := func() {
		t.Helper()
		p.run(`loaded = 0; htmx.trigger(document.body, "stale")`)
		p.waitUntil("the page has loaded itself again", `loaded > 0`)
	}
	copies := 2
	if _, err := n.app.UpdateCollection(t.Context(), "work", c.Version, collection.Changes{Copies: &copies}); err != nil {
		t.Fatal(err)
	}

	p.expect("/collections/work: status 409")
	p.run(`document.querySelector('` + label + `').select()`)
	p.press("Mine\r")
	p.waitUntil("the page says what has changed", shows(form+" [role=alert]", "changed: Copies"))
	p.run(`document.activeElement.blur()`)
	reload()
	if got := value[string](p, typed); got != "Mine" || !value[bool](p, shows(form+" [role=alert]", "changed: Copies")) {
		t.Errorf("after the conflict, the page has loaded itself again and has %q", got)
	}

	// Once it is saved, the form follows again.
	p.click(`button[form="collections-settings-work"]`)
	p.waitUntil("the form is saved", shows(form+" [role=status]", "Saved at"))
	c, err = n.app.Collection(t.Context(), "work")
	if err != nil || c.LabelName != "Mine" {
		t.Fatalf("stored %+v, %v", c, err)
	}
	theirs := "Theirs"
	if _, err := n.app.UpdateCollection(t.Context(), "work", c.Version, collection.Changes{LabelName: &theirs}); err != nil {
		t.Fatal(err)
	}
	reload()
	p.waitUntil("the form follows", typed+` === "Theirs"`)
}

// TestLateCount asks what the settings would do, and the answer comes only after they are saved. It does not
// take the place of the numbers for the saved settings.
func TestLateCount(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	n.write("work/a/1", "work/a/2", "work/b/3")
	name, kind := "Work", collection.Archive
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	count := hold(web.Routes(n.log, n.app, n.bus, nil), "POST "+routes.CollectionPreview())
	p := open(t, serve(t, behindGate(t, count))+routes.CollectionSettings("work"))
	const counts = "#collections-counts-work"
	const depth = `document.querySelector('#collections-settings-work [name="archive.item_depth"]')`
	p.waitUntil("the items are counted", shows(counts, "2 items")+` && !document.querySelector("`+counts+`[hx-get]")`)
	p.run(depth + `.value = "2"`)
	p.click(counts + " button")
	count.wait(t)
	p.click(`button[form="collections-settings-work"]`)
	p.waitUntil("the saved settings are counted", shows("#collections-settings-work [role=status]", "Saved at")+` && `+shows(counts, "3 items")+` && !document.querySelector("`+counts+`[hx-get]")`)
	count.letOne(t)
	if err := p.tab.Settle(); err != nil {
		t.Fatal(err)
	}
	if value[bool](p, shows(counts, "not saved yet")) {
		t.Error("a late answer says that the settings are not saved yet")
	}
}

// TestPlaceFromAnotherTab adds a place while a form with something typed and chosen is open. The place
// comes to the lists of the form, and nothing else in it changes.
func TestPlaceFromAnotherTab(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	n.write("work/a/1")
	add := func(name string) {
		if _, err := n.app.AddPlace(t.Context(), library.PlaceChanges{Name: &name}); err != nil {
			t.Fatal(err)
		}
	}
	add("Office")
	name, kind := "Work", collection.Archive
	if _, err := n.app.CreateCollection(t.Context(), collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: n.root + "/work", IncludeSubfolders: true}}); err != nil {
		t.Fatal(err)
	}
	url := serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))
	for i, tt := range []struct{ page, form string }{
		{routes.CollectionSettings("work"), "#collections-settings-work"},
		{routes.CollectionNew(), "#collections-chooser-form"},
	} {
		p := open(t, url+tt.page)
		if tt.form == "#collections-chooser-form" {
			p.click(entry(n.root + "/work"))
		}
		field := func(name string) string { return `document.querySelector('` + tt.form + ` [name="` + name + `"]')` }
		list := field("copy_places")
		p.waitUntil("the form has the list of places", list+` !== null && [...`+list+`.options].some((option) => option.value === "office")`)
		p.run(list + `.value = "office"; ` + list + `.dispatchEvent(new Event("change", { bubbles: true }))`)
		p.run(field("name") + `.value = "Typed"`)
		if err := p.tab.Settle(); err != nil {
			t.Fatal(err)
		}
		place := "Family house " + strconv.Itoa(i)
		add(place)
		p.waitUntil("the new place is on the list", `[...`+list+`.options].filter((option) => option.label === "`+place+`").length === 1`)
		if got := value[string](p, list+`.value + " " + `+field("name")+`.value`); got != "office Typed" {
			t.Errorf("%s: after the new place, the form has %q", tt.page, got)
		}
	}
}

// TestLongPathOfAMovedFile looks at a desktop, where a path must not leave its column.
func TestLongPathOfAMovedFile(t *testing.T) {
	t.Parallel()
	base := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := openSized(t, base+demo.URL(fixture.Everyday, routes.Changes()), 1440, 900)
	const cell = `[...document.querySelectorAll("td.changes-wide")].find(e => e.textContent.includes("now /storage"))`
	p.waitUntil("there is a moved file", cell+` !== undefined`)
	p.run(cell + `.textContent = "now /storage/` + strings.Repeat("a", 200) + `"`)
	if !value[bool](p, `[...document.querySelectorAll("table")].every(t => t.scrollWidth <= t.parentElement.clientWidth)`) {
		t.Error("a long path makes the table wider than its box")
	}
}

// TestFollowWhatIsForLater goes from the line on Collections to the choice of these items.
func TestFollowWhatIsForLater(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))+demo.URL(fixture.Everyday, routes.Collections()))
	const link = `#collections-list-ps4 .collection-state a`
	if got := value[string](p, `document.querySelector("`+link+`").textContent`); got != "1 item for later" {
		t.Errorf("the link says %q", got)
	}
	p.do("focus the link", chromedp.Focus(chromedp.CSS(link)))
	p.press("\r")
	p.waitUntil("the choice has the item", `location.pathname === "`+demo.URL(fixture.Everyday, routes.CollectionItems("ps4"))+`" && document.querySelectorAll(".choose tbody tr").length === 1 && !document.querySelector(".choose tbody input").checked`)
}

// TestChooseFirst creates a collection whose items wait, and stays on the page of the choice
// until the first scan has found them.
func TestChooseFirst(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	for _, f := range []string{"a/1", "a/2", "b/1"} {
		name := filepath.Join(n.root, "work", f)
		if err := errors.Join(os.MkdirAll(filepath.Dir(name), 0o755), os.WriteFile(name, []byte(f), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.CollectionNew()+"?folder="+n.root+"/work")
	p.click("#collections-chooser-more summary")
	p.run(`{ const select = document.querySelector('` + chosenFolder + ` [name="archive.new_items"]'); select.value = "later"; select.dispatchEvent(new Event("change", { bubbles: true })); }`)
	p.waitUntil("the name of the folder is suggested", `document.querySelector("#collections-new-name").value === "Work" && `+ready("Create collection"))
	p.click(addFolder)
	const noScan = `document.querySelector("#collections-choose-first-work")?.textContent.includes("No scan has found anything")`
	p.waitUntil("the choice says that no scan was there", `location.pathname === "`+routes.CollectionItems("work")+`" && `+noScan)

	// What somebody has set before the scan is not lost.
	p.run(`{ const select = document.querySelector('[name="new_items"]'); select.value = "now"; select.dispatchEvent(new Event("change", { bubbles: true })); }`)
	p.waitUntil("the change is not saved yet", `document.querySelector(".choose-side").textContent.includes("not saved yet")`)
	p.click("#collections-choose-first-work button")
	p.waitUntil("the items are there, and nothing is ticked", `document.querySelectorAll(".choose tbody tr").length === 2 && !document.querySelector(".choose tbody input:checked") && !document.querySelector("#collections-choose-first-work")`)
	if got := value[string](p, `document.querySelector('[name="new_items"]').value`); got != "now" {
		t.Errorf("new items are %q after the scan", got)
	}
	if c, err := n.app.Collection(t.Context(), "work"); err != nil || c.Statistics.LaterItems != 2 || c.Statistics.WaitingItems != 0 {
		t.Errorf("the collection has %+v, %v", c.Statistics, err)
	}
	choices, err := n.app.ItemChoices(t.Context())
	if want := (app.ItemChoice{NewLater: true, Later: 2, LaterBytes: 9}); err != nil || choices["work"] != want {
		t.Errorf("the choice is %+v, %v, want %+v", choices, err, want)
	}
}

// sendKey sends one part of a key press, such as only that it goes down.
func (p *page) sendKey(key *input.DispatchKeyEventParams) {
	p.t.Helper()
	p.do("send a part of a key press", chromedp.Func(func(ctx context.Context, tab *chromedp.Target) error {
		_, err := cdp.Call(ctx, tab, input.DispatchKeyEvent, *key)
		return err
	}))
}

// TestLeaveOutAFolderThatCannotBeRead ends the note about a folder in no collection at once, and
// another scan does not bring it back.
func TestLeaveOutAFolderThatCannotBeRead(t *testing.T) {
	t.Parallel()
	n := newNAS(t)
	closed := []string{filepath.Join(n.root, "closed"), filepath.Join(n.root, "locked")}
	for _, folder := range closed {
		if err := os.Mkdir(folder, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(folder, 0o755) })
	}
	n.write("work/a")
	p := open(t, serve(t, behindGate(t, web.Routes(n.log, n.app, n.bus, nil)))+routes.Collections())
	const list = "#collections-undecided-unread"
	p.waitUntil("the page counts them", shows(list, "2 folders could not be read"))
	p.click(list + " summary")
	p.click(list + ` [aria-label="Leave out, ` + closed[0] + `"]`)
	p.waitUntil("one is off the list, which is still open", shows(list, "1 folder could not be read")+` && document.querySelector("`+list+`").open`)
	p.click(list + ` [aria-label="Leave out, ` + closed[1] + `"]`)
	p.waitUntil("the list is gone", `!document.querySelector("`+list+`")`)
	n.write("work/b")
	p.waitUntil("a scan has ended, and those that are left out say why nobody knows their size",
		`document.querySelectorAll("#collections-undecided li .caption").length >= 2 && !document.querySelector("`+list+`")`)
	if s, err := n.app.Scan(t.Context()); err != nil || len(s.Problems) != 0 {
		t.Errorf("the scan has the problems %+v, %v", s.Problems, err)
	}
}
