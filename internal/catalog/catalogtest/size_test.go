package catalogtest_test

import (
	"cmp"
	"maps"
	"os/exec"
	"runtime/debug"
	"slices"
	"strings"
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
	if runsWithoutRaceDetector(t) {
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

// The index for the search in the summaries, for entries with about 600 letters.
func TestBytesPerSummary(t *testing.T) {
	t.Parallel()
	if runsWithoutRaceDetector(t) {
		return
	}
	const entries, limit = 10_000, 500
	dir := t.TempDir()
	s := storetest.Open(t, dir)
	catalogtest.FillSummaries(t, s, entries)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var index, all int64
	for name, size := range storetest.Sizes(t, dir) {
		if strings.HasPrefix(name, "summary_") {
			t.Logf("%6.1f %s", float64(size)/entries, name)
			all += size
		}
		if strings.HasPrefix(name, "summary_search") || name == "summary_entries_by_search" || name == "summary_entries_by_title" {
			index += size
		}
	}
	t.Logf("%.1f bytes per entry, of which the search has %.1f", float64(all)/entries, float64(index)/entries)
	if index > entries*limit {
		t.Errorf("the index has %d bytes per entry, want at most %d", index/entries, limit)
	}
}

// runsWithoutRaceDetector runs a test once more without the race detector, if it has one.
func runsWithoutRaceDetector(t *testing.T) bool {
	t.Helper()
	if !raceDetector() {
		return false
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-run=^"+t.Name()+"$", ".")
	out, err := cmd.CombinedOutput()
	t.Logf("without the race detector:\n%s", out)
	if err != nil {
		t.Error(err)
	}
	return true
}

func raceDetector() bool {
	info, ok := debug.ReadBuildInfo()
	return ok && slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"})
}
