//go:build scale

package scale

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// checkLeftUnreadable measures what the pages before a rebuild and a move ask each time: which files are left
// only where the last check could not read them. The first tape of games is lost, and more and more files of its
// second copy cannot be read. A tape with ten thousand of them is nearly useless, and the page still opens.
func checkLeftUnreadable(t *testing.T, st *store.Store, h catalogtest.Household) {
	t.Helper()
	const limit = 100 * time.Millisecond // the other requests in TestCatalogOfFiveMillionFiles
	ctx := t.Context()
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	lost := h.Tapes["games"][0]
	other := h.Copies[lost]
	w := catalog.Wanted{On: []int64{lost}, Unread: []int64{other}}
	rows, err := st.Read().ListTapes(ctx)
	must(err)
	for _, row := range rows {
		if row.ID != lost {
			w.Sources = append(w.Sources, row.ID)
		}
	}
	// A move of another tape, with the lost one as an older copy whose files it wants too.
	beside := w
	beside.On, beside.Beside = h.Tapes["photos"][:1], []int64{lost}
	ask := func(what string, w catalog.Wanted, limit time.Duration) (files int64) {
		t.Helper()
		took := time.Hour
		for try := 0; try < 3 && took > limit; try++ {
			began := time.Now()
			must(st.ReadTx(ctx, func(q *gen.Queries) error {
				tx := catalog.In(ctx, q)
				_, err := tx.TapesWithUnreadable()
				counts, err2 := tx.LeftUnreadable(w)
				files = counts[other]
				return errors.Join(err, err2)
			}))
			took = min(took, time.Since(began))
		}
		t.Logf("%s: %d files are left only there, found in %v (limit %v)", what, files, took.Round(10*time.Microsecond), limit)
		if took > limit {
			t.Errorf("%s takes %v, want %v at most", what, took, limit)
		}
		return files
	}
	if n := ask("nothing is unreadable", w, limit); n != 0 {
		t.Errorf("%d files are unreadable, want none", n)
	}

	bad, marked, page := map[int64][]int64{}, 0, paging.Request{Limit: paging.MaxLimit}
	for _, want := range []int{1000, 10_000} {
		for marked < want {
			entries := catalogtest.Read(t, st, func(tx catalog.Tx) (paging.Page[catalog.TapeEntry], error) { return tx.TapeEntries(other, "", page) })
			for _, e := range entries.Items {
				offset := int64(0)
				if e.Location.Pack != 0 {
					offset = e.Location.Offset
				}
				bad[e.Location.TapeFile] = append(bad[e.Location.TapeFile], offset)
				marked++
			}
			if page.Cursor = entries.Next; page.Cursor == "" {
				break
			}
		}
		must(st.WriteTx(ctx, func(q *gen.Queries) (err error) {
			for id, offsets := range bad {
				err = errors.Join(err, catalog.In(ctx, q).Checked(id, offsets, true))
			}
			return err
		}))
		for _, way := range []struct {
			what string
			w    catalog.Wanted
		}{{"a rebuild", w}, {"a move with an older copy", beside}} {
			if n := ask(fmt.Sprintf("%s, %d files unreadable", way.what, marked), way.w, limit); n == 0 || n > int64(marked) {
				t.Errorf("%s: %d of %d unreadable files are left only there", way.what, n, marked)
			}
		}
	}
	must(st.WriteTx(ctx, func(q *gen.Queries) (err error) {
		for id := range bad {
			err = errors.Join(err, catalog.In(ctx, q).Checked(id, nil, true))
		}
		return err
	}))
}
