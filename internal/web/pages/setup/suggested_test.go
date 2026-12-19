package setup

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// The real application suggests the order of the mockup for collections of the same kinds
// and sizes. The files are fewer and larger than in the sample, one for each item.
//
// It plans more tapes than the mockup, which divides the sizes by 1,500 GB, as it says on
// an LTO-5 tape. LTFS leaves 1,425 GB of it, so photos and ps4 need three tapes, not two.
func TestTheApplicationSuggestsTheOrderOfTheMockup(t *testing.T) {
	t.Parallel()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, st, bus, root := t.Context(), storetest.New(t), events.New(), t.TempDir()
	real := collection.New(st, bus, storage.New(storage.Config{Root: root, Log: slog.New(slog.DiscardHandler), Bus: bus}))
	cat := catalog.New(st)
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	sample := fixture.Open(fixture.FreshInstall)
	all, err := sample.Collections(ctx)
	must(err)
	ids := map[string]string{} // of the sample, by the id in the catalog
	for i, c := range all {
		folder := fmt.Sprint("folder", i)
		must(os.Mkdir(filepath.Join(root, folder), 0o755))
		made, err := real.Create(ctx, collection.Changes{Name: &c.Name, Kind: &c.Kind}, []collection.NewFolder{{Path: filepath.Join(root, folder), IncludeSubfolders: true}})
		must(err)
		ids[made.ID] = c.ID
		files := max(c.Statistics.WaitingItems, 1) // a snapshot has no items
		batch := catalog.Batch{Scan: scan, Collection: int64(i + 1)}
		for n := range files {
			path := fmt.Sprintf("%s/%05d", folder, n)
			item := path
			if c.Kind == collection.Snapshot {
				item = ""
			}
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: item, Size: c.Statistics.WaitingBytes / files, ModTime: catalogtest.Now})
		}
		_, err = cat.RecordScan(ctx, batch)
		must(err)
	}

	got, err := real.FirstArchive(ctx, collection.Tapes{New: 5})
	must(err)
	want, err := sample.FirstPlan(ctx)
	must(err)
	more := map[string]int{"photos": 1, "ps4": 1}
	if len(got.Order) != len(want.Order) || !got.Suggested || want.Needed() != 11 {
		t.Fatalf("%d collections, and %d in the mockup on %d tapes", len(got.Order), len(want.Order), want.Needed())
	}
	for i, r := range got.Order {
		if w := want.Order[i]; ids[r.Collection] != w.Collection || r.Tapes != w.Tapes+more[w.Collection] {
			t.Errorf("place %d has %s on %d tapes, but in the mockup %s on %d", i+1, r.Collection, r.Tapes, w.Collection, w.Tapes)
		}
	}
}
