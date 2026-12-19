package catalog_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// The list goes over several pages, and a content can have more files than a page.
func TestTapePathsHasEverythingOnce(t *testing.T) {
	st := storetest.New(t)
	c := catalog.New(st)
	const files, twins = 2300, 1200
	filled := catalogtest.Fill(t, st, files)
	var found []catalog.Found
	for i := range twins {
		found = append(found, catalogFound(fmt.Sprintf("twins/%04d", i)))
	}
	_, err := c.RecordScan(t.Context(), catalog.Batch{Scan: filled.Scan, Collection: filled.Collection, Found: found})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := c.Folder(t.Context(), filled.Collection, "twins")
	if err != nil {
		t.Fatal(err)
	}
	page, err := c.Files(t.Context(), folder.ID, paging.Request{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	f := page.Items[0]
	row := filled.Tapes[0]
	if _, err = c.RecordWritten(t.Context(), row, 1, catalogtest.Now, []catalog.Written{{
		Partition: "b", Block: 1 << 40, Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256},
	}}); err != nil {
		t.Fatal(err)
	}

	var want, got []int64
	for _, e := range catalogtest.All(t, 700, func(p paging.Request) (paging.Page[catalog.TapeEntry], error) {
		return c.TapeEntries(t.Context(), row, p)
	}) {
		want = append(want, e.File.ID)
	}
	seen := map[int64]bool{}
	others := 0
	err = c.TapePaths(t.Context(), row, func(p catalog.TapePath) error {
		if seen[p.File.ID] {
			t.Errorf("%s comes twice", p.File.Path)
		}
		seen[p.File.ID] = true
		if p.WrittenAs != "" {
			if others++; p.WrittenAs != f.Path || p.Location.Block != 1<<40 {
				t.Errorf("%s is said to be at %s, block %d", p.File.Path, p.WrittenAs, p.Location.Block)
			}
			return nil
		}
		got = append(got, p.File.ID)
		if p.Item == "" || p.Item != p.File.Path && p.File.Path[:len(p.Item)] != p.Item {
			t.Errorf("%s has the item %q", p.File.Path, p.Item)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) || len(got) != files+1 || others != twins-1 {
		t.Errorf("%d files in their order = %t, and %d with the same content, want %d and %d", len(got), slices.Equal(got, want), others, files+1, twins-1)
	}

	enough := errors.New("enough")
	if err := c.TapePaths(t.Context(), row, func(catalog.TapePath) error { return enough }); !errors.Is(err, enough) {
		t.Errorf("error = %v, want the one of the caller", err)
	}
}

func catalogFound(path string) catalog.Found {
	f := found(path, "all the same", 0)
	f.Item = "twins"
	return f
}
