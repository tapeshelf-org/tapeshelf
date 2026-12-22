//go:build scale

package scale

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// The page Find and restore with 300,000 files in a collection, 2,000 folders in one folder,
// and 100,000 hits of a search. Every request answers with one page, and quickly.
func TestRestoreFromALargeCollection(t *testing.T) {
	const files, folders, limit, largest = 300_000, 2000, 300 * time.Millisecond, 200_000
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, log, root := t.Context(), slog.New(slog.DiscardHandler), t.TempDir()
	st, bus := storetest.New(t), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	jobs := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: app.Explain})
	a, cat, tapes := app.New(log, st, registry, jobs, app.Versions{}), catalog.New(st), library.New(st, bus, current)
	disk := storage.New(storage.Config{Root: root, Log: log, Bus: bus})
	collections := collection.New(st, bus, disk)
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseSettings(current)
	a.UseLibrary(tapes)
	a.UseStorage(disk, current.Get)
	a.UseCollections(collections)
	jobs.Register(restoring.Name, restoring.New(restoring.Config{
		Log: log, Store: st, Collections: collections, Catalog: cat, Library: tapes, Drives: registry, Folders: disk, Settings: current.Get, StorageDir: root,
	}))

	id, err := cat.AddCollection(ctx, catalog.Collection{Slug: "media", Name: "Media", Kind: "archive", LabelName: "Media", CreatedAt: catalogtest.Now})
	must(err)
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	var row int64
	must(tapes.Change(ctx, func(tx *library.Tx) error {
		_, err1 := tx.Reserve(1, library.Target{Collection: "media", Copy: 1})
		begun, err2 := tx.Begin(1, tape.Tape{Cartridge: "C1", Generation: 5})
		one, err3 := tx.Formatted(1, tape.VolumeInfo{UUID: "u1", Barcode: begun.Barcode}, tape.Usage{Capacity: 1425e9, Free: 1425e9})
		row = one.Row
		return errors.Join(err1, err2, err3)
	}))
	const atOnce = 10_000
	number := int64(0) // of a file; the first one has 1
	for first := 0; first < files; first += atOnce {
		batch := catalog.Batch{Scan: scan, Collection: id}
		var written []catalog.Written
		for i := first; i < first+atOnce; i++ {
			name := "other"
			if i%3 == 0 {
				name = "needle"
			}
			item := fmt.Sprintf("media/folder %04d", i%folders)
			f := catalog.Found{Path: fmt.Sprintf("%s/%s-%06d.bin", item, name, i), Item: item, Size: 1000, ModTime: catalogtest.Now}
			f.SHA256 = catalogtest.Hash(f.Path)
			batch.Found = append(batch.Found, f)
			number++
			written = append(written, catalog.Written{Partition: "b", Block: number, Size: f.Size, Content: &catalog.WrittenContent{File: number, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256}})
		}
		_, err := cat.RecordScan(ctx, batch)
		must(err)
		entries, err := cat.RecordWritten(ctx, row, 1, catalogtest.Now, written)
		must(err)
		must(cat.Verified(ctx, entries, catalogtest.Now))
	}
	must(cat.FinishScan(ctx, scan, catalogtest.Now, nil))

	pages := accesstest.As(accesstest.Owner, web.Routes(log, a, bus, nil))
	ask := func(what, address string, want ...string) string {
		t.Helper()
		var body string
		took := time.Hour
		// Something else on this computer can hold one up, but not three in a row.
		for try := 0; try < 3 && took > limit; try++ {
			r := httptest.NewRequest(http.MethodGet, address, nil)
			r.Header.Set("HX-Request", "true")
			rec, began := httptest.NewRecorder(), time.Now()
			pages.ServeHTTP(rec, r)
			took, body = min(took, time.Since(began)), rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("%s answers %d %s", what, rec.Code, body)
			}
		}
		t.Logf("%-40s %8v, %6d bytes", what, took.Round(100*time.Microsecond), len(body))
		if took > limit || len(body) > largest {
			t.Errorf("%s takes %v and has %d bytes, want %v and %d at most", what, took, len(body), limit, largest)
		}
		for _, text := range want {
			if !strings.Contains(body, text) {
				t.Errorf("%s does not have %q", what, text)
			}
		}
		return body
	}
	media := root + "/media"
	ask("the folder with 2,000 folders", routes.RestoreWith(routes.RestoreView{Collection: "media", Path: media}), "folder 0049/", `name="next"`)
	// A page has 50 files and the first 5 items to which they belong, and counts both.
	ask("a search with 100,000 hits", routes.RestoreWith(routes.RestoreView{Text: "needle"}), "<h2>55 results so far</h2>", `name="next"`)
	ask("a search without a hit", routes.RestoreWith(routes.RestoreView{Text: "needle nothing"}))
	everything := routes.RestoreView{Folders: []string{"media:" + media}}
	ask("everything selected", routes.RestoreWith(everything), "Restore 300,000 files")
	ask("the plan for everything", routes.RestorePlan(everything), "T001", "free at ")
	ask("a link to a file", routes.RestorePath("media/folder 0003/needle-000003.bin"), "Restore 1 file")
	ask("a link to everything", routes.RestorePath("media"), "Restore 300,000 files")
	many := url.Values{"q": {"needle"}}
	for i := range routes.MaxSelected {
		many.Add("file", fmt.Sprint(1+i*2999))
	}
	ask("100 selected files and a search", routes.Restore()+"?"+many.Encode(), "Restore 100 files")
	ask("the plan for 100 files", routes.Restore()+"/plan?"+many.Encode(), "T001")
}
