//go:build scale

package scale

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// Somebody keeps a million items for later and takes them back. Nobody who writes waits
// long for it, and what the choice would give is there at once.
func TestChoiceOfAMillionItems(t *testing.T) {
	for _, shape := range []struct {
		name  string
		files int
		place func(i int) (path, item string)
		items int64
	}{
		{"single files in one folder", 1_000_000, func(i int) (string, string) {
			path := fmt.Sprintf("media/%07d.mkv", i)
			return path, path
		}, 1_000_000},
		// Each item is a folder with a folder inside, so there are 400,000 folders to add up.
		{"folders", 1_000_000, func(i int) (string, string) {
			item := fmt.Sprintf("media/%03d/%06d", i/5%200, i/5)
			return fmt.Sprintf("%s/%s%d.bin", item, []string{"", "sub/"}[i%2], i%5), item
		}, 200_000},
	} {
		t.Run(shape.name, func(t *testing.T) { choose(t, shape.files, shape.items, shape.place) })
	}
}

func choose(t *testing.T, files int, items int64, place func(int) (path, item string)) {
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	const atOnce = 10_000
	ctx, st := t.Context(), storetest.New(t)
	cat := catalog.New(st)
	id, err := cat.AddCollection(ctx, catalog.Collection{Slug: "media", Name: "Media", Kind: "archive", LabelName: "Media", CreatedAt: catalogtest.Now})
	must(err)
	scan, err := cat.StartScan(ctx, catalogtest.Now)
	must(err)
	started := time.Now()
	for first := 0; first < files; first += atOnce {
		batch := catalog.Batch{Scan: scan, Collection: id}
		for i := first; i < first+atOnce; i++ {
			path, item := place(i)
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: item, Size: int64(1+i%70) * 1_000_000, ModTime: catalogtest.Now.Add(-time.Duration(i) * time.Minute)})
		}
		_, err := cat.RecordScan(ctx, batch)
		must(err)
	}
	t.Logf("recording %d files took %v", files, time.Since(started))

	read := func(what string, limit time.Duration, do func(catalog.Tx) error) {
		t.Helper()
		started := time.Now()
		must(st.ReadTx(ctx, func(q *gen.Queries) error { return do(catalog.In(ctx, q)) }))
		took := time.Since(started)
		t.Logf("%s took %v", what, took)
		if took > limit {
			t.Errorf("%s took %v, more than %v", what, took, limit)
		}
	}
	for _, tt := range []struct {
		name    string
		choices []catalog.Choice
		later   int64
	}{
		{"everything later", []catalog.Choice{{Later: true}}, items},
		{"everything now", []catalog.Choice{{}}, 0},
		{"a folder later", []catalog.Choice{{Later: true, Folder: "media"}}, items},
		{"all now, then one name later", []catalog.Choice{{}, {Later: true, Names: "000123"}}, -1},
	} {
		var promised catalog.Outcome
		var got catalog.Chosen
		read("what "+tt.name+" would give", 5*time.Second, func(tx catalog.Tx) (err error) {
			promised, err = tx.IfChosen(id, tt.choices)
			return err
		})
		waits := watch(context.WithoutCancel(ctx), st)
		started := time.Now()
		must(st.WriteTx(ctx, func(q *gen.Queries) (err error) {
			if _, err = catalog.In(ctx, q).Choose(id, tt.choices); err == nil {
				got, err = catalog.In(ctx, q).Chosen(id)
			}
			return err
		}))
		took, wait := time.Since(started), waits()
		t.Logf("%s took %v, and another writer waited for %v at most", tt.name, took, wait)
		if got != promised.Chosen || tt.later >= 0 && got.Later.Items != tt.later || got.Later.Items+got.Waiting.Items != items {
			t.Errorf("%s gives %+v, but %+v was promised", tt.name, got, promised)
		}
		if wait > 15*time.Second {
			t.Errorf("%s: another writer waited for %v", tt.name, wait)
		}
	}
	for _, folder := range []string{"", "media", "media/007"} {
		for _, names := range []string{"", "0012"} {
			read(fmt.Sprintf("a page of %q with the names %q", folder, names), 3*time.Second, func(tx catalog.Tx) error {
				_, err := tx.ItemsIn(id, folder, catalog.ShowOpen, names, paging.Request{Limit: 100})
				return err
			})
		}
	}
}
