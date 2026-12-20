package store

import (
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
			// it, a few times for each snapshot. The other table has one row for each snapshot.
			if strings.Contains(step, "SCAN") && step != "SCAN d" && step != "SCAN snapshots" {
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
