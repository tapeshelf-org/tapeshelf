package store

import (
	"slices"
	"strings"
	"testing"
)

// A collection of snapshots can have millions of files, and other collections many more.
func TestSnapshotQueryPlans(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	queries := generated(t, "snapshots")
	if len(queries) < 10 {
		t.Fatalf("there are only %d queries", len(queries))
	}
	for name, text := range queries {
		for _, step := range plan(t, s, text) {
			// There is no index for the folders of a collection, because only these queries would use
			// it, a few times for each snapshot. Some of the others have one row for each snapshot,
			// collection or tape. The rest are no tables: the folders found so far, their first
			// one, and the few tapes that have one file.
			known := []string{"SCAN d", "SCAN snapshot_skips", "SCAN snapshot_copies", "SCAN snapshot_holds", "SCAN snapshot_tapes", "SCAN tapes", "SCAN tree", "SCAN CONSTANT ROW", "SCAN has"}
			if strings.Contains(step, "SCAN") && !strings.HasPrefix(step, "SCAN snapshots") && !slices.Contains(known, step) {
				t.Errorf("%s: %s", name, step)
			}
			// All files of the tape again for each file of the snapshot. With 300,000 files, that
			// never came to an end.
			if strings.Contains(step, "tape_files_by_position") {
				t.Errorf("%s: %s", name, step)
			}
		}
	}
}
