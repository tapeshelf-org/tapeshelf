//go:build scale

package scale

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// A million files, each of which is an item by itself: the most rows that a plan can have to
// read. The screen of a collection asks for this plan, so it must not take long, and
// nobody who writes may wait for it.
func TestPlanOfAMillionItems(t *testing.T) {
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, st, bus, root := t.Context(), storetest.New(t), events.New(), t.TempDir()
	must(os.Mkdir(root+"/media", 0o755))
	collections := collection.New(st, bus, storage.New(storage.Config{Root: root, Log: slog.New(slog.DiscardHandler), Bus: bus}))
	_, err := collections.Create(ctx, collection.Changes{Name: new("Media"), Kind: new(collection.Archive)}, []collection.NewFolder{{Path: root + "/media", IncludeSubfolders: true}})
	must(err)

	const files, atOnce = 1_000_000, 10_000
	cat := catalog.New(st)
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	started := time.Now()
	for first := 0; first < files; first += atOnce {
		batch := catalog.Batch{Scan: scan, Collection: 1}
		for i := range atOnce {
			path := fmt.Sprintf("media/%07d.mkv", first+i)
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: int64(1+i%70) * 1_000_000, ModTime: catalogtest.Now})
		}
		_, err := cat.RecordScan(ctx, batch)
		must(err)
	}
	t.Logf("recording %d files took %v", files, time.Since(started))

	waits := watch(context.WithoutCancel(ctx), st)
	started = time.Now()
	p, err := collections.Plan(ctx, "media", collection.Tapes{New: 5}, false)
	took, wait := time.Since(started), waits()
	must(err)
	items := 0
	for _, v := range p.Plan.Volumes {
		items += len(v.Items)
	}
	t.Logf("a plan for %d items on %d volumes took %v, and another writer waited for %v at most", items, len(p.Volumes), took, wait)
	if items != files || took > 5*time.Second || wait > time.Second {
		t.Errorf("%d items have a place, and it took %v", items, took)
	}

	// Overview asks for the first archive with every update, so only the first answer may
	// take as long as a plan.
	first := func() (tapes int, took time.Duration) {
		started := time.Now()
		p, err := collections.FirstArchive(ctx, collection.Tapes{New: 5})
		must(err)
		return p.Order[0].Tapes, time.Since(started)
	}
	tapes, took := first()
	again, quick := first()
	t.Logf("the first archive takes %d tapes; that took %v, and %v when it was asked again", tapes, took, quick)
	if tapes != len(p.Volumes) || again != tapes || took > 5*time.Second || quick > 50*time.Millisecond {
		t.Errorf("the first archive takes %d tapes, then %d, and a plan has %d", tapes, again, len(p.Volumes))
	}
}
