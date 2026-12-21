package fixture

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// The page What changed shows the sums, the folders and the files next to each other.
func TestChangesAgree(t *testing.T) {
	for _, scenario := range Scenarios {
		a := Open(scenario)
		all, err := a.Changes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var sums collection.Amounts
		for _, c := range all.Collections {
			sums.NewOrChanged.Add(c.NewOrChanged)
			id := c.Collection.ID
			folders, err := a.ChangedFolders(t.Context(), collection.ChangeFilter{Collection: id})
			if err != nil {
				t.Fatal(err)
			}
			var files, bytes int64
			for _, f := range folders.Folders {
				files, bytes = files+f.Files, bytes+f.Bytes
				if !slices.ContainsFunc(c.Collection.Folders, func(own collection.Folder) bool { return own.Path == f.Path }) {
					t.Errorf("%s: %s is no folder of %s", scenario, f.Path, id)
				}
			}
			// The files have the same size, so a few bytes are left.
			if files != c.NewOrChanged.Files || c.NewOrChanged.Bytes-bytes >= max(files, 1) || bytes > c.NewOrChanged.Bytes {
				t.Errorf("%s: the folders of %s have %d files with %d bytes, want %+v", scenario, id, files, bytes, c.NewOrChanged)
			}
		}
		if sums.NewOrChanged != all.NewOrChanged {
			t.Errorf("%s: %+v are new, want %+v", scenario, sums.NewOrChanged, all.NewOrChanged)
		}
		for kind, want := range map[catalog.ChangeKind]int64{catalog.MovedAway: all.Moved.Files, catalog.Gone: all.Deleted.Files} {
			// In pages of 5, so that the cursor is used.
			got, page := int64(0), paging.Request{Limit: 5}
			for {
				files, err := a.ChangedFiles(t.Context(), collection.ChangeFilter{Kind: kind}, page)
				if err != nil {
					t.Fatal(err)
				}
				got += int64(len(files.Items))
				if page.Cursor = files.Next; page.Cursor == "" {
					break
				}
			}
			if got != want {
				t.Errorf("%s: the list has %d files that are %s, want %d", scenario, got, kind, want)
			}
		}
	}
}

// Your data shows the largest item of every collection that has items, as its mockup does,
// and each of them fits on a tape.
func TestLargestItems(t *testing.T) {
	for _, scenario := range Scenarios {
		a := Open(scenario)
		all, err := a.Collections(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range all {
			p, err := a.PreviewCollection(t.Context(), collection.PreviewRequest{Collection: c.ID})
			if err != nil {
				t.Fatal(err)
			}
			if (p.LargestItem != nil) != (p.Items != nil) || p.LargestItem != nil && (*p.LargestItem <= 0 || *p.LargestItem > lto5) {
				t.Errorf("%s: %s has %v items, the largest %v", scenario, c.ID, p.Items, p.LargestItem)
			}
		}
	}
}
