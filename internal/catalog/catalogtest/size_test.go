package catalogtest_test

import (
	"cmp"
	"maps"
	"os/exec"
	"runtime/debug"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// TestBytesPerFile measures the catalog on 50,000 files with everything that a user can keep
// about them. With the race detector,
// SQLite takes minutes for that, so the test then runs once more without it.
func TestBytesPerFile(t *testing.T) {
	t.Parallel()
	if raceDetector() {
		cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-run=^TestBytesPerFile$", ".")
		out, err := cmd.CombinedOutput()
		t.Logf("without the race detector:\n%s", out)
		if err != nil {
			t.Error(err)
		}
		return
	}

	const files, limit = 50_000, 320
	dir := t.TempDir()
	s, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	made := catalogtest.Fill(t, s, files)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	sizes := storetest.Sizes(t, dir)
	var total int64
	names := slices.SortedFunc(maps.Keys(sizes), func(a, b string) int { return cmp.Compare(sizes[b], sizes[a]) })
	for _, name := range names {
		total += sizes[name]
		if each := float64(sizes[name]) / files; each >= 1 {
			t.Logf("%6.1f %s", each, name)
		}
	}
	t.Logf("%6.1f bytes per file", float64(total)/files)
	t.Logf("scan %.0f, write %.0f, verify %.0f files per second; longest batch %v",
		files/made.Scanning.Seconds(), files/made.Writing.Seconds(), files/made.Verifying.Seconds(), made.LongestScan)
	s = storetest.Open(t, dir)
	complete := storetest.Rows(t, s, "files JOIN contents ON contents.id = content_id WHERE owner_id IS NOT NULL AND type_id IS NOT NULL")
	if attributes := storetest.Rows(t, s, "files WHERE attributes_id IS NOT NULL"); complete != files || attributes != files/50 {
		t.Errorf("%d files have an owner and a type, and %d have extended attributes", complete, attributes)
	}
	if total > files*limit {
		t.Errorf("%d bytes per file, want at most %d", total/files, limit)
	}
}

func raceDetector() bool {
	info, ok := debug.ReadBuildInfo()
	return ok && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
}
