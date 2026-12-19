package collection_test

import (
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// scanAt records files with 10 bytes each, as a scan does that began some days after the
// first tape was formatted.
func (l *library) scanAt(days int, files ...string) {
	l.t.Helper()
	ctx, at := l.t.Context(), catalogtest.Now.AddDate(0, 0, days)
	scan, err := l.catalog.StartScan(ctx, at)
	l.must(err)
	batch := catalog.Batch{Scan: scan, Collection: l.number("games"), Belongs: collection.Owns(l.number("games"))}
	for _, f := range files {
		batch.Found = append(batch.Found, catalog.Found{Path: f, Size: 10, ModTime: at, SHA256: catalogtest.Hash(f)})
	}
	_, err = l.catalog.RecordScan(ctx, batch)
	l.must(err)
	l.must(l.catalog.FinishScan(ctx, scan, at, nil))
}

func (l *library) wantLaterSince(when, want string) {
	l.t.Helper()
	since, err := l.LaterSince(l.t.Context())
	l.must(err)
	got := "nothing"
	if at, ok := since["games"]; ok {
		got = fmt.Sprintf("%.0f days", at.Sub(catalogtest.Now).Hours()/24)
	}
	if got != want || len(since) > 1 {
		l.t.Errorf("%s: %s, want %s; %v", when, got, want, since)
	}
}

// TestLaterSince says "new since" only if everything that is kept for later is new.
func TestLaterSince(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.scanAt(-9, "g/old/x")
	l.scanAt(-5, "g/first/x")
	l.setNewItems(collection.ItemsLater)
	l.wantLaterSince("nothing is kept", "nothing")
	l.choose(l.later("g/old"))
	l.wantLaterSince("before the first tape", "nothing")
	l.write("games", "g/first")
	l.wantLaterSince("an item that is older than the tape", "nothing")
	l.choose(l.now("g/old"))
	l.wantLaterSince("the item waits", "nothing")

	l.scanAt(16, "g/new/x", "g/new/y")
	l.scanAt(20, "g/newer/deep/x")
	l.wantLaterSince("two new items", "16 days")
	l.choose(l.now("g/new"))
	l.wantLaterSince("the first of them waits", "20 days")
	l.scanAt(25, "g/old/y")
	l.wantLaterSince("a new file of an item that waits", "20 days")
	l.choose(l.later(""))
	l.wantLaterSince("the old one too", "nothing")
}

func TestLaterSinceOfManyFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.scanAt(-5, "g/first/x")
	l.write("games", "g/first")
	l.setNewItems(collection.ItemsLater)
	files := func(from, to int) (all []string) {
		for i := from; i < to; i++ {
			all = append(all, fmt.Sprintf("g/new/%d/%04d", i%7, i))
		}
		return all
	}
	l.scanAt(3, files(0, 200)...)
	l.wantLaterSince("as many as it looks at", "3 days")
	l.scanAt(4, files(200, 201)...)
	l.wantLaterSince("one more", "nothing")
}
