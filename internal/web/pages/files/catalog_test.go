package files

import (
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/eventstream"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/render"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// realApp is the application with an empty catalog. Root is the storage folder.
func realApp(t *testing.T) (a *app.App, files *catalog.Catalog, tapes *library.Library, root string) {
	t.Helper()
	ctx := access.With(t.Context(), accesstest.Owner)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root = t.TempDir()
	log, st, bus := slog.New(slog.NewTextHandler(io.Discard, nil)), storetest.New(t), events.New()
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry})
	a = app.New(log, st, registry, jobs, app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	tapes, files = library.New(st, bus, current), catalog.New(st)
	a.UseLibrary(tapes)
	a.UseCatalog(files, nil)
	folders := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	a.UseStorage(folders, current.Get)
	collections := collection.New(st, bus, folders)
	a.UseCollections(collections)
	jobs.Register(restoring.Name, restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: files, Library: tapes,
		Drives: registry, Folders: folders, Settings: current.Get, StorageDir: root,
	}))
	return a, files, tapes, root
}

// A search with more hits than a page shows a page of files and the first items to which they
// belong, and its title counts both, as the mockup counts a whole item as a result. The scale
// test asks the same of 100,000 hits, but is not in make ci.
func TestPagesOfALargeSearch(t *testing.T) {
	t.Parallel()
	ctx := access.With(t.Context(), accesstest.Owner)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, files, _, _ := realApp(t)
	name, kind := "Games", collection.Archive
	_, err := a.CreateCollection(ctx, collection.Changes{Name: &name, Kind: &kind}, nil)
	must(err)
	scan, err := files.StartScan(ctx, catalogtest.Now)
	must(err)
	// Two full pages and 10 hits more, in 8 items that take turns, so every page has hits in
	// more items than it shows.
	batch := catalog.Batch{Scan: scan, Collection: 1}
	for i := range 110 {
		item := fmt.Sprintf("games/Game %d", i%8)
		path := fmt.Sprintf("%s/needle-%03d.bin", item, i)
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: item, Size: 1, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)})
	}
	batch.Found = append(batch.Found, catalog.Found{Path: "games/Game 0/other.bin", Item: "games/Game 0", Size: 1, ModTime: catalogtest.Now})
	_, err = files.RecordScan(ctx, batch)
	must(err)
	must(files.FinishScan(ctx, scan, catalogtest.Now, nil))

	address := routes.RestoreWith(routes.RestoreView{Text: "needle"})
	for n, want := range []struct {
		title        string
		files, items int
	}{
		{"55 results so far", 50, 5},
		{"55 results on this page", 50, 5},
		{"15 results on this page", 10, 5},
	} {
		r := httptest.NewRequest("GET", address, nil)
		r.Header.Set("HX-Request", "true")
		body := serve(a, func() time.Time { return golden.Now }, r).Body.String()
		if !strings.Contains(body, "<h2>"+want.title+"</h2>") {
			_, title, _ := strings.Cut(body, "<h2>")
			title, _, _ = strings.Cut(title, "</h2>")
			t.Errorf("page %d is titled %q, want %q", n+1, title, want.title)
		}
		if got := strings.Count(body, `<tr id="file-`); got != want.files {
			t.Errorf("page %d has %d files, want %d", n+1, got, want.files)
		}
		if got := strings.Count(body, `<tr id="item-`); got != want.items {
			t.Errorf("page %d has %d items, want %d", n+1, got, want.items)
		}
		if strings.Contains(body, copy.FilesPartly) {
			t.Errorf("page %d says that it is not complete", n+1)
		}
		_, next, ok := strings.Cut(body, `name="next" value="`)
		if next, _, _ = strings.Cut(next, `"`); ok != (n < 2) {
			t.Fatalf("page %d goes on: %v", n+1, ok)
		}
		address = routes.RestoreWith(routes.RestoreView{Text: "needle"}) + "&next=" + url.QueryEscape(html.UnescapeString(next))
	}
}

// The pages with the real application, whose catalog has files in every state.
func TestRealCatalog(t *testing.T) {
	t.Parallel()
	ctx := access.With(t.Context(), accesstest.Owner)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	a, files, tapes, root := realApp(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var err error

	rd := render.New(log)
	live := sse.New(rd, a, eventstream.New(events.New(), a.StillAllowed))
	now := func() time.Time { return golden.Now }
	h := New(rd, live, a, now)
	restore := NewRestore(rd, live, a, now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files", h.Page)
	mux.HandleFunc("GET /collections/{id}/files", h.Page)
	mux.HandleFunc("GET /files/tape", h.Tape)
	mux.HandleFunc("GET /tapes/{id}/files", h.Tape)
	mux.HandleFunc("GET /restore", restore.Page)
	mux.HandleFunc("GET /restore/plan", restore.Plan)
	get := func(address string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		accesstest.As(accesstest.Owner, mux).ServeHTTP(rec, httptest.NewRequest("GET", address, nil))
		if rec.Code != 200 {
			t.Fatalf("%s answers %d: %s", address, rec.Code, rec.Body)
		}
		return html.UnescapeString(strings.Join(strings.Fields(rec.Body.String()), " "))
	}
	has := func(address string, texts ...string) {
		t.Helper()
		body := get(address)
		for _, text := range texts {
			if no, without := strings.CutPrefix(text, "not: "); without == strings.Contains(body, strings.TrimPrefix(text, "not: ")) {
				t.Errorf("%s: %q is wrong (%v)", address, no, without)
			}
		}
	}

	has(routes.Files(), copy.FilesNoCollection)
	has(routes.FilesOnTape(), copy.FilesNoTape)
	has(routes.Restore(), copy.RestoreHow)

	name, kind := "Games", collection.Archive
	_, err = a.CreateCollection(ctx, collection.Changes{Name: &name, Kind: &kind}, nil)
	must(err)
	// The catalog knows nothing of the folder before the first scan.
	has(routes.CollectionFiles("games"), copy.FilesEmpty, "not: "+`role="alert">There`)

	ids := map[string]int64{}
	scan := func(found map[string]string, gone ...string) {
		t.Helper()
		number, err := files.StartScan(ctx, catalogtest.Now)
		must(err)
		batch := catalog.Batch{Scan: number, Collection: 1}
		for path, text := range found {
			item := strings.Join(strings.Split(path, "/")[:2], "/")
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: item, Size: int64(len(text)), ModTime: catalogtest.Now, SHA256: catalogtest.Hash(text)})
		}
		for _, path := range gone {
			batch.Gone = append(batch.Gone, ids[path])
		}
		_, err = files.RecordScan(ctx, batch)
		must(err)
		must(files.FinishScan(ctx, number, catalogtest.Now, nil))
		page, err := a.Search(ctx, collection.Search{Text: "games", Gone: true}, paging.Request{Limit: 100})
		must(err)
		for _, f := range page.Items {
			ids[f.File.Path] = f.ID
		}
	}
	const odd, oddFolder = "games/Other/bad\xffname.bin", "games/Two\r\nlines\xff"
	scan(map[string]string{"games/Zelda/disc.iso": "disc", "games/Zelda/readme.txt": "readme", "games/Other/gone.bin": "gone", odd: "odd", oddFolder + "/small.dat": "small", "games/Waits/new.iso": "new"})
	var row int64
	must(tapes.Change(ctx, func(t *library.Tx) error {
		_, err1 := t.Reserve(1, library.Target{Collection: "games", Copy: 1})
		begun, err2 := t.Begin(1, tape.Tape{Cartridge: "C1", Generation: 5})
		one, err3 := t.Formatted(1, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, tape.Usage{Capacity: 1_400_000_000_000, Free: 1_000_000_000_000})
		row = one.Row
		return errors.Join(err1, err2, err3)
	}))
	for path, text := range map[string]string{"games/Zelda/disc.iso": "disc", "games/Zelda/readme.txt": "readme", "games/Other/gone.bin": "gone", odd: "odd", oddFolder + "/small.dat": "small"} {
		written, err := files.RecordWritten(ctx, row, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: 1234, Size: int64(len(text)), Content: &catalog.WrittenContent{
			File: ids[path], Size: int64(len(text)), ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(text),
		}}})
		must(err)
		must(files.Verified(ctx, written, catalogtest.Now))
	}
	scan(map[string]string{"games/Zelda/disc.iso": "disc has changed"}, "games/Other/gone.bin")

	in := func(folder string, v routes.FilesView) string {
		v.Folder = root + "/" + folder
		return routes.CollectionFilesWith("games", v)
	}
	has(routes.Files()+"?folder=%2F", "games/")
	has(in("games", routes.FilesView{}), "Other/", "Waits/", "Zelda/", copy.FilesWaits, "1 new", "1 deleted from NAS")
	has(in("games", routes.FilesView{Status: "not_on_tape"}), "Waits/", "not: <code>Other/")
	has(in("games", routes.FilesView{Status: "later"}), copy.FilesNoMatch)
	has(in("games/Other", routes.FilesView{}), "bad\uFFFDname.bin", "gone.bin", copy.FilesOnlyCopy, copy.FilesGone)
	has(in("games/Other", routes.FilesView{File: ids[odd]}), "bad\uFFFDname.bin</h2>", "block 1,234", copy.FilesRestore)
	has(in("games/Zelda", routes.FilesView{File: ids["games/Zelda/disc.iso"]}), copy.FilesOnlyEarlier, "Version 2, current", "Version 1")

	has(routes.FilesOnTape(), "T001 · Games Vol. 1", "5 files", "Games Vol. 1")
	has(routes.TapeFilesWith("T001", routes.TapeFilesView{Order: "written"}), "games/Zelda/disc.iso", "block 1,234", "version 1, not the last one")

	look := func(v routes.RestoreView) string { return routes.RestoreWith(v) }
	has(look(routes.RestoreView{Text: "name.bin"}), "bad\uFFFDname.bin", `value="`+number(ids[odd])+`"`)
	has(look(routes.RestoreView{Text: "bin"}), "gone.bin", "3 results") // two files and their item
	has(look(routes.RestoreView{Text: "bin", Include: "nas"}), "not: gone.bin", "2 results<")
	has(look(routes.RestoreView{Text: "iso", Path: root + "/games/Waits"}), copy.RestoreNotYet, "not: type=\"checkbox\"")
	has(look(routes.RestoreView{Files: []string{number(ids["games/Other/gone.bin"])}, Folders: []string{"games:" + root + "/games/Zelda"}}), "Restore 3 files", "T001", copy.RestoreEstimate, copy.RestoreButton)

	// A browser changes line breaks and bytes that are not UTF-8 in a field, so the forms have
	// such a folder encoded, and understand it.
	encoded := fieldPath(root + "/" + oddFolder)
	if encoded[0] != '%' {
		t.Errorf("a field can have %q", encoded)
	}
	for _, address := range []string{in(oddFolder, routes.FilesView{}), routes.TapeFilesWith("T001", routes.TapeFilesView{Folder: root + "/" + oddFolder})} {
		has(address, "small.dat", "Two␍␊lines\uFFFD", `name="folder" value="`+encoded+`"`)
		path, _, _ := strings.Cut(address, "?")
		has(path+"?folder="+url.QueryEscape(encoded), "small.dat")
	}
	has(in(oddFolder, routes.FilesView{}), `name="path" value="`+encoded+`"`)
	has(look(routes.RestoreView{Collection: "games", Path: root + "/games"}), `name="open" value="`+encoded+`"`)
	has(routes.Restore()+"?collection=games&was=games&open="+url.QueryEscape(encoded), "small.dat", `name="path" value="`+encoded+`"`)

	// A link with a path. The folder of a name that no field can have is in the form encoded.
	gone := "file=" + number(ids["games/Other/gone.bin"])
	pathLinks := map[string][]string{
		root + "/games/Other/gone.bin": {gone + ":1", "gone.bin"},
		"games/Other/gone.bin":         {gone + ":1"},
		"games/Zelda/disc.iso":         {"file=" + number(ids["games/Zelda/disc.iso"]) + ":1"}, // the current one is on no tape
		odd:                            {"file=" + number(ids[odd]) + ":1", "bad\uFFFDname.bin"},
		"games/Zelda/":                 {"folder=games:" + root + "/games/Zelda"},
		"games/Waits":                  {"", copy.RestorePathCannot(root+"/games/Waits", copy.RestoreNotYet)},
		"games/Waits/new.iso":          {"", copy.RestoreNotYet, `name="q" value="new.iso"`},
		"games/Zelda/none.iso":         {"", copy.RestorePathUnknown("games/Zelda/none.iso"), `name="q" value="none.iso"`, copy.RestoreNothing},
	}
	for path, want := range pathLinks {
		has(routes.RestorePath(path), want[1:]...)
		if got := ticked(get(routes.RestorePath(path))); got != want[0] && got != strings.TrimSuffix(want[0], ":1") {
			t.Errorf("%q selects %q, want %q", path, got, want[0])
		}
	}

	// The plan comes from the kind of job. The folder for restored files is missing here.
	must(os.MkdirAll(root+"/games", 0o755))
	must(os.Mkdir(root+"/else", 0o755))
	must(os.WriteFile(root+"/file", nil, 0o644))
	plan := func(to string) string {
		return routes.RestorePlan(routes.RestoreView{Files: []string{number(ids["games/Other/gone.bin"])}, To: to})
	}
	has(plan(root+"/else"), "T001", "free at "+root+"/else", "to insert T001")
	has(plan(root+"/file/x"), root+"/file/x is a file, or is below one", "T001", "not: to insert")
	has(plan("/elsewhere"), "/elsewhere must be ")

	// A damaged tape can still be read, but only after a question. Everything can be selected, and nothing
	// says that it is safe.
	must(tapes.Change(ctx, func(t *library.Tx) error { return t.Damage("T001") }))
	const only = "only on T001, which is marked as damaged"
	has(routes.TapeFiles("T001"), copy.TapeFilesDamaged, copy.TapeFilesRestore)
	has(in("games/Other", routes.FilesView{File: ids["games/Other/gone.bin"]}), copy.FilesOnlyDamaged, copy.FilesRestore, "T001 "+copy.FilesUnreadable, "not: "+copy.FilesCannot)
	has(look(routes.RestoreView{Text: "gone", Files: []string{number(ids["games/Other/gone.bin"])}}), only, "Restore 1 file", "T001", "not: "+copy.RestoreButton, "not: "+copy.RestoreLostTapes)
	has(look(routes.RestoreView{Collection: "games", Path: root + "/games"}), only, `value="games:`+root+`/games/Zelda"`)
	has(plan(root+"/else"), "1 file is "+only+".", copy.RestoreDamagedMeans, copy.RestoreDamagedOnly("T001"), "to insert T001", copy.RestoreDamagedMark, `{"allow_damaged_tapes":"true"}`)
	for path, want := range pathLinks {
		if got := ticked(get(routes.RestorePath(path))); got != want[0] && got != strings.TrimSuffix(want[0], ":1") {
			t.Errorf("with a damaged tape, %q selects %q, want %q", path, got, want[0])
		}
	}
	must(tapes.Change(ctx, func(t *library.Tx) error { return t.Repair("T001") }))

	must(tapes.Change(ctx, func(t *library.Tx) error { return t.Lose("T001") }))
	has(routes.TapeFiles("T001"), copy.TapeFilesLost, "not: "+copy.TapeFilesRestore)
	has(in("games/Other", routes.FilesView{File: ids["games/Other/gone.bin"]}), copy.FilesLost, copy.FilesCannot, "T001 "+copy.FilesUnreadable)
	has(look(routes.RestoreView{Text: "gone", Files: []string{number(ids["games/Other/gone.bin"])}}), copy.RestoreLostTapes, "not: Tape needed")

	// Folders that were renamed before anything was written, which no tape that counts has.
	move := func(text, from, to string) {
		t.Helper()
		number, err := files.StartScan(ctx, catalogtest.Now)
		must(err)
		_, err = files.RecordScan(ctx, catalog.Batch{Scan: number, Collection: 1, Found: []catalog.Found{
			{Path: to, Size: int64(len(text)), ModTime: catalogtest.Now, SHA256: catalogtest.Hash(text), MovedFrom: ids[from]},
		}})
		must(err)
	}
	status := func(folder string) string {
		t.Helper()
		_, row, _ := strings.Cut(get(in("games", routes.FilesView{})), "<code>"+folder+"/</code>")
		row, _, _ = strings.Cut(row, "</tr>")
		_, row, _ = strings.Cut(row, `<span class="pill`)
		_, row, _ = strings.Cut(row, ">")
		row, _, _ = strings.Cut(row, "</span>")
		return strings.TrimSpace(row)
	}
	scan(map[string]string{"games/Early/in/a.iso": "a", "games/Early/in/b.iso": "bb", "games/Half/c.iso": "ccc", "games/Half/d.iso": "dddd", "games/Deleted/e.iso": "eeeee"})
	move("a", "games/Early/in/a.iso", "games/Now/in/a.iso")
	if got, want := status("Early"), copy.FilesWaits+" · 1 moved"; got != want {
		t.Errorf("a folder that lost one file to another has the status %q, want %q", got, want)
	}
	move("bb", "games/Early/in/b.iso", "games/Now/in/b.iso")
	move("ccc", "games/Half/c.iso", "games/Now/c.iso")
	scan(nil, "games/Half/d.iso", "games/Deleted/e.iso")
	for folder, want := range map[string]string{
		"Early": copy.FilesMoved, "Half": "1 moved · 1 lost", "Deleted": copy.FilesLost, "Now": copy.FilesWaits,
	} {
		if got := status(folder); got != want {
			t.Errorf("%s has the status %q, want %q", folder, got, want)
		}
	}
	has(in("games/Early", routes.FilesView{}), copy.FilesMoved, copy.FilesMovedSuchAs(root+"/games/Now/in/a.iso"))
	has(in("games/Half", routes.FilesView{}), "not: "+root+"/games/Now")
	// Then they are deleted there, and are nowhere any more.
	scan(nil, "games/Now/in/a.iso", "games/Now/in/b.iso")
	if got := status("Early"); got != copy.FilesLost {
		t.Errorf("after its files were deleted, the old name has the status %q", got)
	}
}
