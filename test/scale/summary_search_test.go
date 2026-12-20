//go:build scale

package scale

import (
	"slices"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// An exporter describes 50,000 files with about 600 letters each, in a catalog with a million
// others. Whoever searches them must not wait, so no request may take longer than 50 ms, and a
// new answer of the exporter must not hold up anybody else who writes.
func TestSearchInManySummaries(t *testing.T) {
	const files, entries, limit = 1_000_000, 50_000, 50 * time.Millisecond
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
	catalogtest.Fill(t, st, files)
	described := catalogtest.FillSummaries(t, st, entries)
	run := func(what string) {
		t.Helper()
		waits := watch(ctx, st)
		stored, deleted := described.Run(t)
		wait := waits()
		t.Logf("a run with %d entries, %s: storing them took %v, and deleting the old ones %v. Another writer waited for %v at most", entries, what, stored, deleted, wait)
		if wait > time.Second {
			t.Error("that is too long")
		}
	}
	run("that are the same")
	words := catalogtest.Words()
	for i := range described.Entries {
		described.Entries[i].Entry = catalogtest.Described(words, described.Entries[i].Path, entries+i)
	}
	run("that are all new")

	searches := func(requests int) {
		t.Helper()
		for _, text := range []string{
			words[0], words[40], words[700], words[5900], words[5000] + " " + words[10], words[2] + " " + words[3] + " " + words[4], words[5900][:3], words[5800][:2],
			"q", "a", "ą", "e a i", "zq", "europe", "1997", "europe 1997 " + words[100][:4], "there is nothing like this", "写真", "*",
		} {
			for tape := range int64(2) { // any, and one that has nothing
				var longest time.Duration
				took := func(f func(catalog.Tx) error) {
					t.Helper()
					began := time.Now()
					must(st.ReadTx(ctx, func(q *gen.Queries) error { return f(catalog.In(ctx, q)) }))
					longest = max(longest, time.Since(began))
				}
				found, asked := 0, 0
				for page := (paging.Request{Limit: 100}); asked < requests; {
					var result paging.Page[catalog.FoundSummary]
					took(func(tx catalog.Tx) (err error) {
						result, err = tx.SearchSummaries(catalog.SummarySearch{Text: text, Tape: tape}, page)
						return err
					})
					found += len(result.Items)
					asked++
					if page.Cursor = result.Next; page.Cursor == "" {
						break
					}
				}
				pages := longest
				longest = 0
				var hits catalog.SummaryHits
				took(func(tx catalog.Tx) (err error) {
					hits, err = tx.FindThings(catalog.SummarySearch{Text: text, Collection: described.Collection, Tape: tape}, 6)
					return err
				})
				t.Logf("%-30q tape %d: %5d found with %3d requests, %v at most; the first %d of %d things in %v",
					text, tape, found, asked, pages.Round(10*time.Microsecond), len(hits.Things), hits.Count, longest.Round(10*time.Microsecond))
				if pages > limit || longest > 2*limit {
					t.Errorf("searching for %q takes too long", text)
				}
			}
		}
	}
	searches(20)

	// A catalog from a version without the index.
	must(st.Close())
	storetest.WithoutSummaryIndex(t, dir)
	started := time.Now()
	st, err = store.Open(ctx, dir)
	must(err)
	t.Logf("opening it took %v", time.Since(started))
	searches(3)
	waits := watch(ctx, st)
	started = time.Now()
	must(catalog.New(st).IndexSummaries(ctx))
	took, wait := time.Since(started), waits()
	t.Logf("making the whole index took %v, and another writer waited for %v at most", took, wait)
	if wait > time.Second {
		t.Error("that is too long")
	}
	must(st.ReadTx(ctx, func(q *gen.Queries) error {
		hits, err := catalog.In(ctx, q).FindThings(catalog.SummarySearch{Text: words[700], Collection: described.Collection}, 6)
		if hits.Partly || len(hits.Things) != 6 || !slices.IsSortedFunc(hits.Things, catalog.CompareThings) {
			t.Errorf("with the index, there are %d things", len(hits.Things))
		}
		return err
	}))
}
