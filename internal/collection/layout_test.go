package collection_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

func TestLayout(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/snes", "games/vm", "plain/sub")
	l.create("A", collection.Archive, "games")
	l.create("B", collection.Archive, "games/retro")
	_, err := l.SetExclusions(t.Context(), []string{l.path("games/vm")})
	l.must(err)
	if _, err := l.add("b", "plain", false); err != nil {
		t.Fatal(err)
	}
	layout := func() collection.Layout {
		t.Helper()
		layout, err := l.Layout(t.Context())
		l.must(err)
		return layout
	}
	before := layout()
	a, b := l.number("a"), l.number("b")
	for folder, want := range map[string]int64{"": 0, "games": a, "games/x/y": a, "games/retro": b, "games/retro/snes": b, "games/vm": 0, "games/vm/x": 0, "plain": b, "plain/sub": 0, "games2": 0} {
		if source, ok := before.Owner(folder); source.Collection != want || ok != (want != 0) {
			t.Errorf("%q belongs to %+v, want collection %d", folder, source, want)
		}
	}
	if len(before.Sources()) != 3 {
		t.Errorf("the sources are %+v", before.Sources())
	}

	same := func(games, retro bool) {
		t.Helper()
		now := layout()
		if now.SameIn("games", &before) != games || before.SameIn("games", &now) != games || now.SameIn("games/retro", &before) != retro {
			t.Errorf("same: %t and %t, want %t and %t", now.SameIn("games", &before), now.SameIn("games/retro", &before), games, retro)
		}
	}
	same(true, true)
	_, err = l.SetExclusions(t.Context(), []string{l.path("games/vm"), l.path("plain/sub")})
	l.must(err)
	same(true, true)
	_, err = l.SetExclusions(t.Context(), nil)
	l.must(err)
	same(false, true)
	_, err = l.SetExclusions(t.Context(), []string{l.path("games/vm")})
	l.must(err)
	same(true, true)
	for _, f := range l.get("b").Folders {
		l.must(l.RemoveFolder(t.Context(), "b", f.ID))
	}
	same(false, false)
}

// Owns decides with the folders at the moment of the transaction.
func TestOwns(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro")
	l.create("A", collection.Archive, "games")
	scan, err := l.catalog.StartScan(t.Context(), catalogtest.Now)
	l.must(err)
	record := func() int {
		t.Helper()
		changes, err := l.catalog.RecordScan(t.Context(), catalog.Batch{
			Scan: scan, Collection: l.number("a"), Belongs: collection.Owns(l.number("a")),
			Found: []catalog.Found{{Path: "games/x", Size: 1}, {Path: "games/retro/y", Size: 1}, {Path: "z", Size: 1}},
		})
		l.must(err)
		return changes.New + changes.Unchanged
	}
	if n := record(); n != 2 {
		t.Errorf("recorded %d files, want 2", n)
	}
	l.create("B", collection.Archive, "games/retro")
	if n := record(); n != 1 {
		t.Errorf("after games/retro has another owner, recorded %d files, want 1", n)
	}
}

// The totals come from the last scan.
func TestKnownTotals(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro")
	l.create("A", collection.Archive, "games")
	l.scan("a", "games/retro", "games/retro/snes")
	l.must(l.catalog.SetFolderStats(t.Context(), 1, []catalog.FolderStats{{Path: "games", Amount: catalog.Amount{Files: 9, Bytes: 90}}}, nil))
	for folder, want := range map[string]storage.Totals{"": {Files: 9, Bytes: 90}, "games": {Files: 2, Bytes: 20}} {
		name := map[string]string{"": "games", "games": "retro"}[folder]
		got, err := l.Known(t.Context(), folder, []string{name, "never seen"})
		if err != nil || got[name].Totals == nil || *got[name].Totals != want || got["never seen"].Totals != nil {
			t.Errorf("in %q: %+v, %v, want %+v", folder, got, err, want)
		}
	}
}
