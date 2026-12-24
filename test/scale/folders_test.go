//go:build scale

package scale

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web"
)

// home has the folders of a NAS, and what a scan has counted in them.
type home struct {
	root    string
	folders map[string]*catalog.FolderStats

	catalog     *catalog.Catalog
	collections *collection.Collections
	made        int64 // how many collections, whose numbers begin with 1
	pages       http.Handler
}

func newHome(t *testing.T) *home {
	return &home{root: t.TempDir(), folders: map[string]*catalog.FolderStats{}}
}

// put adds files of the same kind to a folder of the third level or above.
func (h *home) put(t *testing.T, folder, kind string, files, size int64, age int) {
	t.Helper()
	if err := os.MkdirAll(h.root+"/"+folder, 0o755); err != nil {
		t.Fatal(err)
	}
	one := catalog.Amount{Files: files, Bytes: files * size}
	for up := folder; ; up = path.Dir(up) {
		if up == "." {
			up = ""
		}
		f := h.folders[up]
		if f == nil {
			f = &catalog.FolderStats{Path: up}
			f.Kinds = map[string]catalog.Amount{}
			h.folders[up] = f
		}
		f.Amount.Add(one)
		f.Newest = max(f.Newest, catalogtest.Now.AddDate(0, 0, -age).Unix())
		at := 0
		for at < len(catalog.AgeLimits) && time.Duration(age)*24*time.Hour >= catalog.AgeLimits[at] {
			at++
		}
		f.Ages[at].Add(one)
		for at = 0; at < len(catalog.SizeLimits) && size >= catalog.SizeLimits[at]; at++ {
		}
		f.Sizes[at].Add(one)
		sum := f.Kinds[kind]
		sum.Add(one)
		f.Kinds[kind] = sum
		if up == "" {
			return
		}
	}
}

// TestManyFolders measures the pages that list the folders without a collection, and the dialog
// that chooses folders, on homes with 50,000 folders in the first three levels. On the owner's
// Mac, a page takes 0.6 seconds at most. It took 4 to 11 seconds as long as the catalog was asked
// about each folder of a collection, and every guess was compared with every other one.
func TestManyFolders(t *testing.T) {
	const n, limit = 50_000, 3 * time.Second
	// Each chosen folder is opened, to see whether it is still there.
	const limitForAll = 10 * time.Second
	for _, c := range []struct {
		name string
		fill func(h *home, n int)
		// all are the folders that become collections, and in is the one with the most folders.
		all []string
		in  string
	}{
		{"household", func(h *home, n int) {
			for i := 0; len(h.folders) < n*6/10; i++ {
				for j := range 8 {
					h.put(t, fmt.Sprintf("music/Artist %05d/Album %d", i, j), ".flac", 12, 30e6, 30*(i%60))
				}
			}
			for i := 0; len(h.folders) < n*8/10; i++ {
				for j := range 5 {
					h.put(t, fmt.Sprintf("series/Series %05d/Season %d", i, j), ".mkv", 10, 2e9, 20*(i%60))
				}
			}
			for i := 0; len(h.folders) < n; i++ {
				h.put(t, fmt.Sprintf("home/person%d/folder %05d", i%6, i), []string{".odt", ".jpg", ".zip", ".c"}[i%4], 40, 300e3, i%900)
			}
		}, []string{"music", "series", "home/person0", "home/person1", "home/person2"}, "music"},
		{"flat", func(h *home, n int) {
			for i := 0; len(h.folders) < n; i++ {
				size := int64(3e5)
				if i%500 == 0 {
					size = 2e9
				}
				h.put(t, fmt.Sprintf("folder %05d", i), []string{".odt", ".jpg", ".zip", ".mkv"}[i%4], 40, size, i%900)
			}
		}, []string{"folder 00000", "folder 00001"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHome(t)
			c.fill(h, n)
			h.open(t)
			check := func(state string) {
				t.Helper()
				for _, page := range []struct {
					what, address string
					form          url.Values
					limit         time.Duration
				}{
					{"Your data", "/setup/data", nil, limit},
					{"Collections", "/collections", nil, limit},
					{"New collection", "/collections/new", nil, limit},
					{"the folders in the largest one", "/collections/folders/tree?" + url.Values{"for": {"new"}, "in": {strings.TrimSuffix(h.root+"/"+c.in, "/")}}.Encode(), nil, limit},
					{"all of these folders chosen", "/collections/folders/chosen", url.Values{"for": {"new"}, "include_subfolders": {"true"}, "all": {strings.TrimSuffix(h.root+"/"+c.in, "/")}, "names": {""}}, limitForAll},
				} {
					took, size := h.ask(t, page.address, page.form)
					t.Logf("%s, %s: %v, %d kB", state, page.what, took.Round(time.Millisecond), size>>10)
					if took > page.limit {
						t.Errorf("%s, %s takes %v, want %v at most", state, page.what, took, page.limit)
					}
				}
			}
			check("no collection")
			for _, folder := range c.all {
				h.create(t, folder, folder)
			}
			check("large folders in collections")
			// Somebody has chosen very many folders one by one.
			var some []string
			for _, folder := range slices.Sorted(maps.Keys(h.folders)) {
				if up := path.Dir(folder); folder != "" && (up == "series" || up == "." && c.in == "") && !slices.Contains(c.all, folder) && len(some) < 2000 {
					some = append(some, folder)
				}
			}
			h.create(t, "Many", some...)
			check("many folders in a collection")
		})
	}
}

// open starts tapeshelf on the home, after a scan and before the end of the setup.
func (h *home) open(t *testing.T) {
	t.Helper()
	ctx, log, bus, st := t.Context(), slog.New(slog.DiscardHandler), events.New(), storetest.New(t)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	h.catalog = catalog.New(st)
	scanned, err := h.catalog.StartScan(ctx, catalogtest.Now)
	must(err)
	var stats []catalog.FolderStats
	for _, f := range h.folders {
		stats = append(stats, *f)
	}
	must(h.catalog.SetFolderStats(ctx, scanned, stats, nil))
	must(h.catalog.FinishScan(ctx, scanned, catalogtest.Now, nil))

	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	must(err)
	current, err := settings.Open(ctx, cfg, st)
	must(err)
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	folders := storage.New(storage.Config{Root: h.root, Log: log, Bus: bus})
	h.collections = collection.New(st, bus, folders)
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry}), app.Versions{})
	a.UseSetup(setup.New(st, bus))
	a.UseSettings(current)
	a.UseLibrary(library.New(st, bus, current))
	a.UseStorage(folders, current.Get)
	a.UseScanner(scan.New(scan.Config{
		Root: h.root, Log: log, Bus: bus, Catalog: h.catalog, Layout: h.collections.Layout, Files: folders, Arrange: h.collections.Arrange,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
	}))
	a.UseCatalog(h.catalog, nil)
	a.UseCollections(h.collections)
	h.pages = accesstest.As(accesstest.Owner, web.Routes(log, a, bus, nil))
}

// create adds a collection with folders, and a file in each folder that they have.
func (h *home) create(t *testing.T, name string, folders ...string) {
	t.Helper()
	ctx, kind := t.Context(), collection.Archive
	var added []collection.NewFolder
	for _, folder := range folders {
		added = append(added, collection.NewFolder{Path: h.root + "/" + folder, IncludeSubfolders: true})
	}
	h.made++
	_, err := h.collections.Create(ctx, collection.Changes{Name: &name, Kind: &kind}, added)
	if err != nil {
		t.Fatal(err)
	}
	var found []catalog.Found
	for of := range h.folders {
		if slices.ContainsFunc(folders, func(folder string) bool { return of == folder || strings.HasPrefix(of, folder+"/") }) {
			found = append(found, catalog.Found{Path: of + "/a", Item: of + "/a", Size: 1e6, ModTime: catalogtest.Now})
		}
	}
	scanned, err := h.catalog.StartScan(ctx, catalogtest.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.catalog.RecordScan(ctx, catalog.Batch{Scan: scanned, Collection: h.made, Found: found}); err != nil {
		t.Fatal(err)
	}
}

// ask returns the shortest time of three, and how long the answer is.
func (h *home) ask(t *testing.T, address string, form url.Values) (took time.Duration, size int) {
	t.Helper()
	took = time.Hour
	for range 3 {
		r := httptest.NewRequest(http.MethodGet, address, nil)
		if form != nil {
			r = httptest.NewRequest(http.MethodPost, address, strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w, began := httptest.NewRecorder(), time.Now()
		h.pages.ServeHTTP(w, r)
		took, size = min(took, time.Since(began)), w.Body.Len()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d: %.2000s", address, w.Code, w.Body)
		}
	}
	return took, size
}
