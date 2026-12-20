package catalogtest

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// Words returns made-up words, as many as a book has different ones, with the letters that words
// have. Each call returns the same ones.
func Words() []string {
	r := rand.New(rand.NewPCG(5, 6))
	starts, middles, ends := strings.Fields("b br c ch d dr f fl g gr h j k l m n p pr r s sh st str t th tr v w"), strings.Fields("a e i o u ea ou ai oo"), strings.Fields("n r s t l nd rk st ng ck m ll ss th")
	words := make([]string, 6000)
	for i := range words {
		for range 1 + r.IntN(3) {
			words[i] += starts[r.IntN(len(starts))] + middles[r.IntN(len(middles))]
		}
		words[i] += ends[r.IntN(len(ends))]
	}
	return words
}

// Described returns an entry with about 600 letters. words are those of Words. Few of them are in
// most entries and most of them in few, as it is in every language.
func Described(words []string, path string, n int) summary.Entry {
	r := rand.New(rand.NewPCG(uint64(n), 7))
	text := func(count int) string {
		some := make([]string, count)
		for i := range some {
			part := r.Float64()
			some[i] = words[int(part*part*part*float64(len(words)))]
		}
		some[0] = strings.ToUpper(some[0][:1]) + some[0][1:]
		return strings.Join(some, " ")
	}
	e := summary.Entry{
		Path: path, Title: text(1 + r.IntN(4)), Subtitle: text(2), Year: 1980 + r.IntN(45), Description: text(75) + ".",
		Tags: []string{words[r.IntN(40)], words[r.IntN(40)]}, Fields: map[string]any{"studio": words[300+r.IntN(900)], "rating": float64(r.IntN(100)) / 10},
		Edition: []string{"Europe", "USA", "Japan"}[n%3],
	}
	if n%6 < 3 {
		e.Group = fmt.Sprint("thing ", n/6)
	}
	return e
}

// Summaries is a collection with an entry for each of its files.
type Summaries struct {
	Collection int64
	Entries    []catalog.SummaryEntry
	store      *store.Store
}

// FillSummaries stores a collection with n files, and the first run with its entries.
func FillSummaries(t testing.TB, st *store.Store, n int) Summaries {
	t.Helper()
	ctx, c, words := t.Context(), catalog.New(st), Words()
	s := Summaries{store: st}
	var err error
	s.Collection, err = c.AddCollection(ctx, catalog.Collection{Slug: "described", Name: "Described", Kind: "archive", LabelName: "Described", CreatedAt: Now})
	must(t, err)
	scan, err := c.StartScan(ctx, Now)
	must(t, err)
	for first := 0; first < n; first += 5000 {
		batch := catalog.Batch{Scan: scan, Collection: s.Collection}
		for i := first; i < min(n, first+5000); i++ {
			path := fmt.Sprintf("described/%03d/%06d.bin", i%200, i)
			batch.Found = append(batch.Found, catalog.Found{Path: path, Item: path, Size: 1_000_000, ModTime: Now})
			s.Entries = append(s.Entries, catalog.SummaryEntry{Entry: Described(words, path, i)})
		}
		_, err = c.RecordScan(ctx, batch)
		must(t, err)
	}
	must(t, c.FinishScan(ctx, scan, Now, []int64{s.Collection}))
	s.Run(t)
	return s
}

// Run stores the entries as another run, in the place of the one before. It returns how long it
// took to store them, and to delete the old ones.
func (s Summaries) Run(t testing.TB) (stored, deleted time.Duration) {
	t.Helper()
	ctx, c, began := t.Context(), catalog.New(s.store), time.Now()
	run, err := c.NewSummaryRun(ctx, s.Collection)
	must(t, err)
	without, err := run.Add(ctx, s.Entries)
	must(t, err)
	if without != 0 {
		t.Fatalf("%d entries have no file", without)
	}
	must(t, run.Finish(ctx, catalog.Summary{At: Now, GeneratedAt: Now}, func(catalog.Tx) error { return nil }))
	stored = time.Since(began)
	must(t, c.DropSummaryRuns(ctx, s.Collection))
	return stored, time.Since(began) - stored
}

func must(t testing.TB, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}
