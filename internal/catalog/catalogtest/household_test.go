package catalogtest_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// The catalog that make test-scale measures with five million files has everything that it
// promises, here with 20,000. That takes 2 seconds, and 25 with the race detector, which has
// nothing to find in it.
func TestHousehold(t *testing.T) {
	t.Parallel()
	if runsWithoutRaceDetector(t) {
		return
	}
	const files = 20_000
	st := storetest.New(t)
	h := catalogtest.FillHousehold(t, st, files)
	t.Logf("%+v", h)

	if len(h.Collections) != 4 || h.Files != files {
		t.Fatalf("%d collections with %d files", len(h.Collections), h.Files)
	}
	for name, n := range map[string]int{"changed": h.Changed, "gone": h.Gone, "moved": h.Moved, "added": h.Added} {
		if n < files/1000 || n > files/20 {
			t.Errorf("%d files were %s", n, name)
		}
	}
	tapes := 0
	for slug, of := range h.Tapes {
		if len(of) < 2 && slug != "docs" {
			t.Errorf("%s has the tapes %v, want one for the first scan and one for the second at least", slug, of)
		}
		tapes += len(of)
	}
	if want := len(h.Tapes["games"]) + len(h.Tapes["photos"]) - 2; len(h.Copies) != want {
		t.Errorf("%d tapes have a second copy, want %d", len(h.Copies), want)
	}

	var all catalog.Totals
	c := catalog.New(st)
	for slug, id := range h.Collections {
		s, err := c.Statistics(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if waits := s.WaitingFiles > 0; waits != (slug == "docs") || s.LaterFiles != 0 || s.Files == 0 {
			t.Errorf("%s: %+v, want every file on a tape, except for what changed in docs", slug, s.Totals)
		}
		all.Files, all.Gone = all.Files+s.Files, all.Gone+s.Gone
	}
	if want := int64(files - h.Gone + h.Added); all.Files != want || all.Gone != int64(h.Gone+h.Moved) {
		t.Errorf("the collections have %d files and %d that are gone, want %d and %d", all.Files, all.Gone, want, h.Gone+h.Moved)
	}

	for table, want := range map[string]int{
		"past_versions":                    h.Changed,
		"files WHERE moved_to IS NOT NULL": h.Moved,
		"tapes":                            tapes + len(h.Copies),
	} {
		if got := storetest.Rows(t, st, table); got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}
	// Each renamed folder is on a tape under its old path, and the photos are on their page.
	for _, table := range []string{"dir_moved_tapes", "packs", "photos"} {
		if storetest.Rows(t, st, table) == 0 {
			t.Errorf("%s is empty", table)
		}
	}
}
