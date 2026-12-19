//go:build scale

// Package scale checks with a large catalog what a fast test with a small one cannot show:
// that nothing takes too long, and that nobody waits for it. Run it with make test-scale.
package scale

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// The numbers of the mockup CollectionEdit come out of the endpoint, for a tree with 413,000
// files in the catalog. Then every file gets another item, while others write.
func TestItemsOfManyFiles(t *testing.T) {
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, log, st, bus, root := t.Context(), slog.New(slog.DiscardHandler), storetest.New(t), events.New(), t.TempDir()
	must(os.MkdirAll(root+"/games/retro", 0o755))
	registry, err := drives.Open(ctx, log, st, bus, nil)
	must(err)
	collections, files := collection.New(st, bus, storage.New(storage.Config{Root: root, Log: log, Bus: bus})), catalog.New(st)
	a := app.New(log, st, registry, nil, app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	a.UseCollections(collections)
	server := accesstest.As(accesstest.Owner, api.New(log, a, bus))

	name, kind := "Retro Games", collection.Archive
	_, err = collections.Create(ctx, collection.Changes{Name: &name, Kind: &kind}, []collection.NewFolder{{Path: root + "/games/retro", IncludeSubfolders: true}})
	must(err)

	scan, err := files.StartScan(ctx, catalogtest.Now)
	must(err)
	started := time.Now()
	var longest time.Duration
	for found := range slices.Chunk(slices.Collect(withoutItems), 2000) {
		began := time.Now()
		_, err := files.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: 1, Found: found, Belongs: collection.Owns(1)})
		must(err)
		longest = max(longest, time.Since(began))
	}
	must(files.FinishScan(ctx, scan, catalogtest.Now, []int64{1}))
	t.Logf("recording the scan took %v, and one transaction %v at most", time.Since(started), longest)

	arrange := func(what string) {
		t.Helper()
		waits := watch(ctx, st)
		started := time.Now()
		must(collections.Arrange(ctx))
		took, wait := time.Since(started), waits()
		t.Logf("arranging %s took %v, and another writer waited for %v at most", what, took, wait)
		if took > time.Minute || wait > time.Second {
			t.Errorf("%s: it takes too long", what)
		}
	}
	setDepth := func(depth int) {
		t.Helper()
		c, err := collections.Get(ctx, "retro-games")
		must(err)
		_, err = collections.Update(ctx, c.ID, c.Version, collection.Changes{Archive: &collection.ArchiveChanges{ItemDepth: &depth}})
		must(err)
	}
	arrange("after the markers were found")

	started = time.Now()
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "POST", "/api/v1/collections/preview", strings.NewReader(`{"collection":"retro-games"}`)))
	t.Logf("the preview took %v: %s", time.Since(started), rec.Body)
	var got struct {
		Items    int64 `json:"items"`
		Marked   int64 `json:"marked_items"`
		Largest  int64 `json:"largest_item_bytes"`
		Packed   int64 `json:"packed_files"`
		Packs    int64 `json:"packs"`
		Estimate bool  `json:"estimated"`
	}
	must(json.Unmarshal(rec.Body.Bytes(), &got))
	want := got
	want.Items, want.Marked, want.Largest = catalogtest.RetroItems, catalogtest.RetroMarked, catalogtest.RetroLargest
	want.Packed, want.Packs, want.Estimate = catalogtest.RetroSmallFiles, catalogtest.RetroPacks, false
	if got != want {
		t.Errorf("the preview says %+v, want %+v", got, want)
	}
	if c, err := collections.Get(ctx, "retro-games"); err != nil || c.Statistics.Items != catalogtest.RetroItems {
		t.Errorf("the collection has %d items, %v", c.Statistics.Items, err)
	}

	for _, url := range []string{"/api/v1/collections/retro-games", "/api/v1/collections"} {
		started = time.Now()
		rec = httptest.NewRecorder()
		server.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, "GET", url, nil))
		took := time.Since(started)
		t.Logf("%s took %v: %s", url, took, rec.Body)
		if rec.Code != 200 || took > time.Second {
			t.Errorf("%s = %d after %v", url, rec.Code, took)
		}
	}

	setDepth(2) // the folder media becomes the item
	arrange("at depth 2")
	setDepth(3) // each folder in it does
	arrange("at depth 3")
	must(st.WriteTx(ctx, func(q *gen.Queries) error { return catalog.In(ctx, q).ItemsChanged(1) }))
	arrange("without a change")
	setDepth(1)
	arrange("at depth 1")
	if c, err := collections.Get(ctx, "retro-games"); err != nil || c.Statistics.Items != catalogtest.RetroItems {
		t.Errorf("back at depth 1, the collection has %d items, %v", c.Statistics.Items, err)
	}
}

// withoutItems has the files as the scanner finds them.
func withoutItems(yield func(catalog.Found) bool) {
	for f := range catalogtest.RetroGames() {
		f.Item = ""
		if !yield(f) {
			return
		}
	}
}

// watch writes something small again and again. The function that it returns stops that and
// returns how long one of the writes took at most.
func watch(ctx context.Context, st *store.Store) (stop func() time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	var longest time.Duration
	var done sync.WaitGroup
	done.Go(func() {
		for ctx.Err() == nil {
			began := time.Now()
			// When it is stopped, the write may still wait. That counts as well.
			_ = st.WriteTx(ctx, func(q *gen.Queries) error { return catalog.In(ctx, q).Leave(nil) })
			longest = max(longest, time.Since(began))
			time.Sleep(time.Millisecond)
		}
	})
	return func() time.Duration { cancel(); done.Wait(); return longest }
}
