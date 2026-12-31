package collection_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	registry "github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (l *library) forWaiting(tapes collection.Tapes) int {
	l.t.Helper()
	n, _, err := l.TapesForWaiting(l.t.Context(), tapes)
	l.must(err)
	return n
}

func TestTapesForWaiting(t *testing.T) {
	t.Parallel()
	l := planned(t)
	want := func(when string, want int) {
		t.Helper()
		if got := l.forWaiting(lto5); got != want {
			t.Errorf("%s: %d tapes, want %d", when, got, want)
		}
	}
	first := 0
	for _, r := range l.first().Order {
		first += r.Tapes
	}
	want("as many as the plan of the first archive has", first)
	if n := l.forWaiting(collection.Tapes{}); n != 0 {
		t.Errorf("without a drive nobody knows how many, but there are %d", n)
	}

	// What nobody is going to write needs no tape.
	l.create("Letters", collection.Archive, "letters")
	l.sizes("letters", 20)
	want("with a collection below its threshold", first)
	update := func(id string, changes collection.Changes) {
		t.Helper()
		_, err := l.Update(t.Context(), id, l.get(id).Version, changes)
		l.must(err)
	}
	for _, state := range []collection.State{collection.Later, collection.Stopped} {
		update("photos", collection.Changes{State: &state})
		want("with photos "+string(state), first-2)
	}
	update("photos", collection.Changes{State: new(collection.Active)})
	want("with photos again", first)
	update("letters", collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: new(int64(10 * gb))}})
	want("with a lower threshold", first+1)
	update("letters", collection.Changes{Archive: &collection.ArchiveChanges{StartVolumeAt: new(int64(50 * gb))}})

	// A job for ps5 was promised one tape of the three.
	l.must(l.tapes().Change(t.Context(), func(t *registry.Tx) error {
		_, err := t.Reserve(1, registry.Target{Collection: "ps5", Copy: 1})
		return err
	}))
	want("with one that a job has", first-1)
	_, blank, err := l.TapesForWaiting(t.Context(), lto5)
	if err != nil || blank.Promised != 1 || blank.Count != nil {
		t.Errorf("the blank tapes are %+v, %v", blank, err)
	}
}

// What fits on the tapes that are there needs no blank one.
func TestTapesForWaitingWithRoom(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "docs")
	l.create("Games", collection.Archive, "games")
	l.create("Docs", collection.Snapshot, "docs")
	l.sizes("games", 300, 300)
	l.sizes("docs", 300)
	if n := l.forWaiting(lto5); n != 2 {
		t.Fatalf("%d tapes at first", n)
	}
	l.addTape("games", 5, 700)
	if n := l.forWaiting(lto5); n != 1 {
		t.Errorf("%d tapes when Games has room", n)
	}
	l.addTape("docs", 5, 700)
	if n := l.forWaiting(lto5); n != 0 {
		t.Errorf("%d tapes when both have room", n)
	}
	l.sizes("docs", 900)
	if n := l.forWaiting(lto5); n != 1 {
		t.Errorf("%d tapes for changes that are larger than the room", n)
	}
	// Nothing goes on a tape that nobody has checked after something was wrong with it.
	l.sizes("docs", 300)
	for number, of := range []string{"games", "docs"} {
		l.must(l.tapes().Change(t.Context(), func(tx *registry.Tx) error { return tx.Suspect(fmt.Sprintf("T%03d", number+1)) }))
		if n := l.forWaiting(lto5); n != number+1 {
			t.Errorf("%d tapes when that of %s is suspect", n, of)
		}
	}
}

// The number stays right through the life of a job. The test in test/scale says that nobody
// plans again meanwhile.
func TestTapesForWaitingWhileAJobWrites(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games")
	l.create("Games", collection.Archive, "games")
	l.sizes("games", 1300, 1300, 1300)
	l.finishScan()
	want := func(when string, want int) {
		t.Helper()
		if got := l.forWaiting(lto5); got != want {
			t.Errorf("%s: %d tapes, want %d", when, got, want)
		}
	}
	want("before the job", 3)
	end := l.writes("games", true, "games/0")
	l.tape = l.addTape("games", 5, 1420)
	want("on the formatted tape", 2)
	l.write("games", "games/0")
	want("after the files", 2)
	l.must(l.tapes().Change(t.Context(), func(t *registry.Tx) error {
		return t.Written("T001", tape.Usage{Capacity: plan.Capacity(5), Free: 100 * gb})
	}))
	want("with the tape nearly full", 2)
	l.verified("games", "games/0")
	end()
	want("after the job", 2)
}

// The folders that belong to nobody are the same ones as on What changed, also after every
// change that moves one.
func TestUnassigned(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "music", "films/new")
	want := func(when, want string) {
		t.Helper()
		u, err := l.Unassigned(t.Context())
		l.must(err)
		c, err := l.Changes(t.Context())
		l.must(err)
		if !reflect.DeepEqual(u, c.NotInCollection) {
			t.Errorf("%s: %+v, but What changed has %+v", when, u, c.NotInCollection)
		}
		got := ""
		for _, f := range u.Folders {
			got += " " + f.Path[len(l.storage)+1:]
		}
		if got != want {
			t.Errorf("%s: the folders are%s, want%s", when, got, want)
		}
	}
	want("before a scan", "")
	stat := func(path string, files int64) catalog.FolderStats {
		return catalog.FolderStats{Path: path, Amount: catalog.Amount{Files: files, Bytes: files * gb}}
	}
	l.seen([]catalog.FolderStats{stat("", 9), stat("games", 4), stat("music", 3), stat("films", 2), stat("films/new", 2)})
	want("after a scan", " games music films")
	l.create("Games", collection.Archive, "games")
	want("with a collection", " music films")
	_, err := l.add("games", "films/new", true)
	l.must(err)
	want("with another folder", " music")
	_, err = l.SetExclusions(t.Context(), []string{l.path("music")})
	l.must(err)
	want("without one that is left out", "")
	l.seen([]catalog.FolderStats{stat("", 5), stat("games", 4), stat("letters", 1)})
	want("after another scan", " letters")
	l.seen([]catalog.FolderStats{stat("", 9), stat("games", 4), stat("letters", 1), stat("cache", 4)})
	want("with a folder of a program", " cache letters")
	_, err = l.SetPatterns(t.Context(), []string{"cache/"})
	l.must(err)
	want("without the names that are left out", " letters")
}
