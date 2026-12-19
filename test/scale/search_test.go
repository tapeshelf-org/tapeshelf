//go:build scale

package scale

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// Five million files, all of them on tapes and most of them in packs. Whoever browses or
// searches them must not wait, so no request may take longer than 100 ms.
func TestSearchInFiveMillionFiles(t *testing.T) {
	const files, limit = 5_000_000, 100 * time.Millisecond
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx, dir := t.Context(), t.TempDir()
	st, err := store.Open(ctx, dir)
	must(err)
	defer func() { st.Close() }()
	started := time.Now()
	made := catalogtest.Fill(t, st, files)
	t.Logf("filling the catalog took %v: scan %v (%.0f files/s, longest transaction %v), write %v, verify %v", time.Since(started).Round(time.Second),
		made.Scanning.Round(time.Second), files/made.Scanning.Seconds(), made.LongestScan, made.Writing.Round(time.Second), made.Verifying.Round(time.Second))

	// ask goes through a list until it has found something, as somebody who presses "Show
	// next". Every request counts by itself.
	ask := func(what string, pages int, request func(catalog.Tx, paging.Request) (found int, next string, err error)) {
		t.Helper()
		var longest time.Duration
		page, requests, found := paging.Request{Limit: 100}, 0, 0
		for ; requests < pages; requests++ {
			began := time.Now()
			n := 0
			must(st.ReadTx(ctx, func(q *gen.Queries) (err error) {
				n, page.Cursor, err = request(catalog.In(ctx, q), page)
				return err
			}))
			longest = max(longest, time.Since(began))
			if found += n; page.Cursor == "" {
				requests++
				break
			}
		}
		t.Logf("%-50s %5d found, %3d requests, %v at most", what, found, requests, longest.Round(10*time.Microsecond))
		if longest > limit {
			t.Errorf("%s takes %v, want %v at most", what, longest, limit)
		}
	}
	search := func(text string, pages int, gone bool) {
		t.Helper()
		ask("search for "+text, pages, func(tx catalog.Tx, page paging.Request) (int, string, error) {
			found, err := tx.Search(catalog.Search{Text: text, Collection: made.Collection, Gone: gone}, page)
			return len(found.Items), found.Next, err
		})
	}
	searches := func() {
		t.Helper()
		for _, text := range []string{
			"castlevania",                  // in many names
			"games",                        // in every path of a half
			"photos/2019/07 0144",          // one folder that does not exist, or a few files
			"DSC_0144.nef",                 // one in each folder
			"Zaświadczenie paszport umowa", // in any order, with accents
			"suikoden vagrant klonoa 12",
			"zaswiadczenie-zaswiadczenie-zaswiadczenie-44.pdf",
			"there is nothing like this",
			"ra", "ra in", "zq", "qu", "q", "x", "5", "ń", "~", "写真",
			"d.ts 16 stream", "nef pdf", "e i a",
		} {
			search(text, 20, true)
		}
	}
	searches()

	list := func(what, folder string, listing catalog.Listing, pages int) {
		t.Helper()
		ask(what, pages, func(tx catalog.Tx, page paging.Request) (int, string, error) {
			found, err := tx.List(made.Collection, folder, listing, page)
			return len(found.Items), found.Next, err
		})
	}
	list("the folders of games/retro/psx", "games/retro/psx", catalog.Listing{}, 20)
	list("the folders of games/retro/psx on the first tape", "games/retro/psx", catalog.Listing{Tape: made.Tapes[0]}, 20)
	list("what is deleted in projects", "projects", catalog.Listing{Filter: catalog.DeletedFiles}, 20)
	ask("the first tape in the order of its places", 20, func(tx catalog.Tx, page paging.Request) (int, string, error) {
		found, err := tx.TapeEntries(made.Tapes[0], "", page)
		return len(found.Items), found.Next, err
	})

	// An older catalog without an index can be searched too, and gets one.
	must(st.Close())
	storetest.WithoutSearchIndex(t, dir)
	st, err = store.Open(ctx, dir)
	must(err)
	search("castlevania", 20, true)
	waits := watch(ctx, st)
	started = time.Now()
	must(catalog.New(st).IndexFiles(ctx))
	took, wait := time.Since(started), waits()
	t.Logf("making the whole index took %v, and another writer waited for %v at most", took, wait)
	if wait > time.Second {
		t.Error("that is too long")
	}
	search("there is nothing like this", 1, true)

	must(st.Close())
	var total, index int64
	for name, size := range storetest.Sizes(t, dir) {
		if total += size; len(name) > 7 && name[:7] == "search_" {
			index += size
		}
	}
	t.Logf("%.1f bytes for each file, of which the search has %.1f", float64(total)/files, float64(index)/files)
	if index > 15*files {
		t.Errorf("the index for the search has %d bytes", index)
	}
}
