package collection_test

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Before its files are frozen, the plan of a snapshot is an estimate from what the last scan
// has found. It goes on one tape, and never on two.
func TestPlanOfASnapshot(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	c := l.create("Docs", collection.Snapshot, "docs")
	full := lto5
	full.Snapshot = &collection.SnapshotWork{}
	want := func(when, want string, files, bytes int64, first bool) {
		t.Helper()
		if got := l.plan("docs", full, false); got != want {
			t.Errorf("%s: the plan is %q, want %q", when, got, want)
		}
		p, err := l.Plan(t.Context(), "docs", full, false)
		l.must(err)
		if s := p.Snapshot; s.Files != files || s.Bytes != bytes*gb || s.First != first {
			t.Errorf("%s: it has %+v", when, s)
		}
	}
	l.sizes("docs", 300, 400)
	want("at first", "V1 planned of 1425 +700 enough", 2, 700, true)
	l.addTape("docs", 5, 900)
	want("on an empty tape", "V1 open of 1425 +700 enough", 2, 700, true)
	l.addTape("docs", 5, 600)
	want("without room", "V1 open of 1425 +0, V2 open of 1425 +0, V3 planned of 1425 +700 enough", 2, 700, true)
	l.sizes("docs", 900, 900)
	if p, err := l.Plan(t.Context(), "docs", full, true); err != nil || len(p.Plan.TooLarge) != 1 {
		t.Errorf("what no tape has room for: %+v, %v", p, err)
	}
	l.must(l.Stop(t.Context(), c.ID))
	if got := l.plan("docs", full, true); got != "V1 open of 1425 +0, V2 open of 1425 +0 nothing" {
		t.Errorf("a stopped collection has the plan %q", got)
	}
}

// The preview of the settings says the same about the tapes, and how many a full copy needs that is too large.
func TestPreviewOfSnapshots(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	l.create("Docs", collection.Snapshot, "docs")
	for _, tt := range []struct {
		sizes           []int
		tapes, tooLarge int64
	}{{[]int{700, 700}, 1, 0}, {[]int{700, 900}, 2, 1}} {
		l.sizes("docs", tt.sizes...)
		l.complete("docs")
		if p := l.preview(collection.PreviewRequest{Collection: "docs", Tapes: lto5}); p.TapesNeeded == nil || *p.TapesNeeded != tt.tapes || *p.TooLarge != tt.tooLarge {
			t.Errorf("%d GB: %+v", tt.sizes, p)
		}
	}
}

func TestRoomForSnapshots(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	l.create("Docs", collection.Snapshot, "docs")
	room := func(gigabytes int64) int {
		t.Helper()
		n, err := l.RoomForSnapshots(t.Context(), "docs", catalog.Amount{Files: 10, Bytes: gigabytes * gb})
		l.must(err)
		return n
	}
	if n := room(1); n != 0 {
		t.Errorf("without a tape there is room for %d", n)
	}
	l.addTape("docs", 5, 1000)
	for gigabytes, want := range map[int64]int{100: 9, 450: 2, 999: 0, 2000: 0} {
		if n := room(gigabytes); n != want {
			t.Errorf("there is room for %d of %d GB, want %d", n, gigabytes, want)
		}
	}
	l.addTape("docs", tape.Generation(5), 200)
	if n := room(100); n != 1 {
		t.Errorf("on the newest tape there is room for %d, want 1", n)
	}
	_, err := l.RoomForSnapshots(t.Context(), "nothing", catalog.Amount{})
	wantFault(t, err, fault.NotFound, "")
}
