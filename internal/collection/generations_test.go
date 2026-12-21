package collection_test

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	registry "github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

func noDrives() []drives.Drive { return nil }

// applies stores choices for LTO-5, based on the library as it is now.
func (l *library) applies(leaving, startNow map[string]bool) {
	l.t.Helper()
	w := l.Choosing(l.tapes(), noDrives, collection.GenerationChoices{Generation: 5, Version: l.facts().Version, Leaving: leaving, StartNow: startNow})
	l.must(w.Alone(l.t.Context()))
	if !w.Publish() {
		l.t.Error("nobody is told about the choices")
	}
}

func (l *library) facts() collection.GenerationFacts {
	l.t.Helper()
	f, err := l.GenerationFacts(l.t.Context(), nil)
	l.must(err)
	return f
}

// The tapes to buy follow the choices as the jobs do.
func TestTapesForWaitingAfterChoices(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "docs", "letters")
	l.create("Games", collection.Archive, "games")
	l.create("Docs", collection.Snapshot, "docs")
	l.create("Letters", collection.Archive, "letters")
	l.sizes("games", 300)
	l.sizes("docs", 300)
	l.sizes("letters", 20)
	l.addTape("games", 5, 700)
	l.addTape("docs", 5, 700)
	for _, tt := range []struct {
		when     string
		leaving  map[string]bool
		startNow map[string]bool
		want     int
	}{
		{"nobody has chosen anything", nil, nil, 0},
		{"the open volume is closed", map[string]bool{"T001": true}, nil, 1},
		{"the chain begins again too", map[string]bool{"T002": true}, nil, 2},
		{"too little does not have to wait", nil, map[string]bool{"letters": true}, 3},
		{"all of it is taken back", map[string]bool{"T001": false, "T002": false}, map[string]bool{"letters": false}, 0},
	} {
		l.applies(tt.leaving, tt.startNow)
		if n := l.forWaiting(lto5); n != tt.want {
			t.Errorf("%s: %d tapes, want %d", tt.when, n, tt.want)
		}
	}
	// It is about one generation only.
	l.applies(nil, map[string]bool{"letters": true})
	if n := l.forWaiting(collection.Tapes{New: 6, Append: tape.Generation(6).Writes}); n != 0 {
		t.Errorf("%d tapes of another generation", n)
	}
}

// The chain begins again with the next snapshot, also if nothing has changed since the last one.
func TestTapeForALeavingChain(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	l.create("Docs", collection.Snapshot, "docs")
	l.sizes("docs", 300)
	l.tape = l.addTape("docs", 5, 700)
	l.write("docs", "docs/0")
	l.verified("docs", "docs/0")
	if n := l.forWaiting(lto5); n != 0 {
		t.Errorf("%d tapes although nothing waits", n)
	}
	l.applies(map[string]bool{"T001": true}, nil)
	if n := l.forWaiting(lto5); n != 1 {
		t.Errorf("%d tapes for a new chain", n)
	}
}

// Choices are for the library that somebody has seen, also if it changes at the last moment. Nothing
// is stored then, and neither is it if something else in the transaction fails.
func TestChoicesAreForOneState(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games")
	l.create("Games", collection.Archive, "games")
	l.addTape("games", 5, 700)
	before := l.facts()
	if again := l.facts(); again.Version != before.Version {
		t.Error("the version changes by itself")
	}
	set := collection.GenerationChoices{Generation: 7, Version: before.Version, Leaving: map[string]bool{"T001": true}}

	failed := errors.New("no drive")
	err := l.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		return l.Choosing(l.tapes(), noDrives, set).Before(func(context.Context, *gen.Queries) error { return failed })(t.Context(), q)
	})
	if now := l.facts(); !errors.Is(err, failed) || now.Version != before.Version || now.Applied != nil {
		t.Errorf("after a failure: %v, %+v", err, now)
	}

	seen := []drives.Drive{{Role: drives.RoleAll}}
	refused := func(what string, w *collection.ChoicesWrite) {
		t.Helper()
		if f, ok := errors.AsType[*fault.Error](w.Alone(t.Context())); !ok || f.Code != fault.Conflict || w.Publish() {
			t.Errorf("%s: %v", what, f)
		}
	}
	refused("another drive", l.Choosing(l.tapes(), func() []drives.Drive { return seen }, set))
	l.addTape("games", 5, 700)
	refused("another tape", l.Choosing(l.tapes(), noDrives, set))
	if now := l.facts(); now.Applied != nil {
		t.Errorf("it is applied: %+v", now)
	}
}

// A move keeps a file that is gone from the NAS only while a tape that counts has it: neither one on
// a lost tape nor one that was never written.
func TestGoneOnTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "docs")
	l.create("Games", collection.Archive, "g")
	l.create("Docs", collection.Archive, "docs")
	s := &shelf{l, l.tapes()}
	s.found("g/a/kept=kept", "g/a/lost=lost", "g/b/never=never", "g/b/here=here")
	first, second := s.tape(1, 0, 1), s.tape(2, 2, 1)
	s.put(first, "g/a/kept=kept", "g/b/here=here")
	s.put(second, "g/a/lost=lost")
	s.found("g/a/kept", "g/a/lost", "g/b/never")
	want := func(when string, kept map[string]int64) {
		t.Helper()
		got, err := s.GoneOnTape(t.Context())
		if err != nil || !maps.Equal(got, kept) {
			t.Errorf("%s: %v, %v, want %v", when, got, err, kept)
		}
	}
	want("both tapes count", map[string]int64{"games": 2})
	s.change(func(t *registry.Tx) error { _, err := t.Mark(second, registry.Lost); return err })
	want("the second tape is lost", map[string]int64{"games": 1})
	if gone := s.get("games").Statistics.Gone; gone != 3 {
		t.Errorf("%d files are gone, want 3", gone)
	}
}
