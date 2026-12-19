//go:build scale

package scale

import (
	"math"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// The photos of a whole life, half of them only on tape. The page asks for all months at
// once, and then for a month at a time, and no request may take longer than 100 ms.
func TestHalfAMillionPhotos(t *testing.T) {
	const photos, limit = 500_000, 100 * time.Millisecond
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	st, err := store.Open(ctx, t.TempDir())
	must(err)
	defer func() { st.Close() }()
	made := catalogtest.FillPhotos(t, st, photos)
	t.Logf("filling the catalog took: scan %v, write and verify %v, read the details %v", made.Recording.Round(time.Second), made.Writing.Round(time.Second), made.Details.Round(time.Second))

	// ask reads all pages of a list, and returns the number of photos.
	ask := func(what string, request func(tx catalog.Tx, cursor string) (found int64, next string, err error)) (found int64) {
		t.Helper()
		var longest, total time.Duration
		requests := 0
		for cursor := ""; ; {
			n, next, took := int64(0), "", time.Duration(math.MaxInt64)
			// Something else on this computer can hold one up, but not three in a row.
			for try := 0; try < 3 && took > limit; try++ {
				began := time.Now()
				must(st.ReadTx(ctx, func(q *gen.Queries) (err error) {
					n, next, err = request(catalog.In(ctx, q), cursor)
					return err
				}))
				took = min(took, time.Since(began))
			}
			cursor = next
			longest, total = max(longest, took), total+took
			requests++
			if found += n; cursor == "" {
				break
			}
		}
		t.Logf("%-40s %6d photos, %4d requests, %v at most, %v in all", what, found, requests, longest.Round(10*time.Microsecond), total.Round(time.Millisecond))
		if longest > limit {
			t.Errorf("%s takes %v, want %v at most", what, longest, limit)
		}
		return found
	}
	most := catalog.PhotoMonth{}
	months := func(what string, f catalog.PhotoFilter) int64 {
		t.Helper()
		return ask("months "+what, func(tx catalog.Tx, cursor string) (found int64, next string, err error) {
			page, err := tx.PhotoMonths(made.Collection, f, cursor)
			for _, m := range page.Items {
				if found += m.Files; m.Files > most.Files {
					most = m
				}
			}
			return found, page.Next, err
		})
	}
	list := func(what string, f catalog.PhotoFilter) int64 {
		t.Helper()
		return ask("photos "+what, func(tx catalog.Tx, cursor string) (int64, string, error) {
			page, err := tx.Photos(made.Collection, f, paging.Request{Limit: paging.MaxLimit, Cursor: cursor})
			return int64(len(page.Items)), page.Next, err
		})
	}
	if found := months("", catalog.PhotoFilter{}); found != photos {
		t.Errorf("the months have %d photos", found)
	}
	tape := most.Tape
	if tape == 0 {
		tape = catalog.NoTape
	}
	month := catalog.PhotoFilter{Month: most.Month, Tape: tape}
	if found := list("of the largest month", month); found != most.Files {
		t.Errorf("the largest month has %d photos, and not %d", found, most.Files)
	}
	list("of all months", catalog.PhotoFilter{})
	for _, text := range []string{"łukasz", "jpg", "2019/12", "e", "there is nothing like this"} {
		found := months(text, catalog.PhotoFilter{Text: text})
		if listed := list(text, catalog.PhotoFilter{Text: text}); listed != found {
			t.Errorf("%s: %d photos in the months, and %d in the list", text, found, listed)
		}
		month.Text = text
		list(text+" in a month", month)
	}
}
