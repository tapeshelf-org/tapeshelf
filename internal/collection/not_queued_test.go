package collection_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup/setuptest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// The package archiving tests the reasons with jobs that write and real scans.

// notQueued is such as "films too_little 20 | photos soon". The numbers are in GB.
func (l *library) notQueued(tapes collection.Tapes) string {
	l.t.Helper()
	all, err := l.NotQueued(l.t.Context(), tapes)
	l.must(err)
	var list []string
	for _, n := range all {
		text := fmt.Sprintf("%s %s", n.Collection, n.Reason)
		if n.Missing > 0 {
			text += fmt.Sprint(" ", n.Missing/1e9)
		}
		list = append(list, text)
		if !n.CanForce() && n.Reason == collection.NotEnough {
			l.t.Errorf("%s cannot be started by hand", n.Collection)
		}
	}
	return strings.Join(list, " | ")
}

// finishScan ends the last scan.
func (l *library) finishScan() {
	l.t.Helper()
	scans, err := l.catalog.LastScans(l.t.Context(), 1)
	l.must(err)
	l.must(l.catalog.FinishScan(l.t.Context(), scans[0].ID, catalogtest.Now, nil))
}

// ended ends a write job of a collection.
func (l *library) ended(id string, state job.State, left catalog.HoldReason) {
	l.t.Helper()
	l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) error {
		return l.Ended(l.t.Context(), q, id, 7, state, left)
	}))
}

func TestNotQueued(t *testing.T) {
	t.Parallel()
	l := planned(t)
	want := func(when string, tapes collection.Tapes, want string) {
		t.Helper()
		if got := l.notQueued(tapes); got != want {
			t.Errorf("%s: %s\nwant %s", when, got, want)
		}
	}
	want("a fresh installation", lto5, "photos first_tape | ps5 first_tape | films first_tape")
	l.write("films", "films/0")
	want("during a scan", lto5, "films scan | photos scan | ps5 scan")
	l.finishScan()
	want("with a tape", lto5, "films soon | photos soon | ps5 soon")
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(t.Context()) }))
	want("with a catalog that came back from the tapes", lto5, "films not_seen | photos not_seen | ps5 not_seen")
	layout, err := l.Layout(t.Context())
	l.must(err)
	for _, s := range layout.Sources() {
		l.must(l.catalog.SetSeen(t.Context(), []int64{s.ID}))
	}
	want("without a drive", collection.Tapes{}, "films no_drive | photos no_drive | ps5 no_drive")
	want("with a drive again", lto5, "films soon | photos soon | ps5 soon")
	l.must(l.tapes().SetBlankTapes(t.Context(), 2))
	want("with two blank tapes, of which docs gets one, and films has a tape with room", lto5, "films soon | photos soon | ps5 blank_tape")
	var queue []string
	all, err := l.ToQueue(t.Context(), lto5)
	l.must(err)
	for _, n := range all {
		queue = append(queue, fmt.Sprint(n.Collection, " ", n.Snapshot))
	}
	if got := strings.Join(queue, ", "); got != "films false, docs true, photos false" {
		t.Errorf("the jobs are added in the order %s", got)
	}
	l.must(l.tapes().SetBlankTapes(t.Context(), 9))

	end := l.writes("ps5", false)
	want("with a job", lto5, "films soon | photos soon")
	end()

	// How the last job has ended, and what makes it start again.
	for _, tt := range []struct {
		state job.State
		left  catalog.HoldReason
		want  string
	}{
		{job.Cancelled, "", "films cancelled 50"}, {job.Failed, catalog.HoldUnreachable, "films failed 50"},
		{job.Done, catalog.HoldNothingWritten, "films nothing_written 50"}, {job.Done, catalog.HoldUnreachable, "films unreachable 50"},
		{job.Done, "", "films soon"},
	} {
		l.ended("films", tt.state, tt.left)
		if got := l.notQueued(lto5); !strings.Contains(got, tt.want) {
			t.Errorf("after a job that is %s, left %q: %s", tt.state, tt.left, got)
		}
	}
	l.ended("films", job.Failed, "")
	l.ended("nothing", job.Failed, "") // the collection was deleted

	// Items of a size that no tape has.
	l.find("photos", "photos/0/g", 1300, "photos/1/g", 1300)
	l.finishScan()
	want("too large", lto5, "ps5 soon | films failed 50 | photos too_large")

	// A single file of that size goes on several tapes.
	l.must(os.MkdirAll(l.path("disks"), 0o755))
	l.create("Disks", collection.Archive, "disks")
	l.find("disks", "disks/image", 3000)
	l.finishScan()
	if got := l.notQueued(lto5); !strings.Contains(got, "disks soon") {
		t.Errorf("a file that is larger than a tape: %s", got)
	}
}

// A library that was recovered in the setup has tapes already. Nothing begins by itself all the
// same until the user is through.
func TestNothingIsDueDuringTheSetup(t *testing.T) {
	t.Parallel()
	l := newInSetup(t, "games")
	l.create("Games", collection.Archive, "games")
	l.sizes("games", 1300, 1300)
	l.finishScan()
	l.write("games", "games/0")
	if got := l.notQueued(lto5); got != "games first_tape" {
		t.Errorf("during the setup: %s", got)
	}
	setuptest.Done(t, l.store, events.New())
	if got := l.notQueued(lto5); got != "games soon" {
		t.Errorf("after the setup: %s", got)
	}
}

// What is kept for later is no reason to write anything, and everybody sees how much it is.
func TestNotQueuedForLater(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "disks")
	l.create("Games", collection.Archive, "games")
	l.sizes("games", 10, 30)
	l.finishScan()
	l.write("games", "games/0")
	c := l.get("games")
	choose := func(to string) {
		t.Helper()
		_, err := l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: c.Version, Changes: []collection.ItemChoice{{All: true, To: to}}}, lto5, false)
		l.must(err)
		c = l.get("games")
	}
	choose(collection.ItemsLater)
	all, err := l.NotQueued(t.Context(), lto5)
	if err != nil || len(all) != 1 || all[0].Reason != collection.NotLater || all[0].Waiting != 0 || all[0].Later != (catalog.ItemAmount{Items: 2, Bytes: 40e9}) || all[0].CanForce() {
		t.Errorf("%+v, %v", all, err)
	}
	l.ended("games", job.Cancelled, "")
	choose(collection.ItemsNow)
	if got := l.notQueued(lto5); got != "games too_little 10" {
		t.Error(got)
	}
}
