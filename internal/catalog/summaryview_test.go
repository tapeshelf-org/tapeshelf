package catalog_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
)

// viewed describes the entries of the last run: "nas" for one on the NAS, and its tapes.
func (l *library) viewed(run int64) string {
	l.t.Helper()
	var all []string
	for after := ""; ; {
		some, err := l.ViewedEntries(l.t.Context(), l.collection, run, after, 2)
		l.must(err)
		for _, e := range some {
			text := e.Path + ":"
			if e.OnNAS {
				text += "nas"
			}
			for _, t := range e.Tapes {
				text += fmt.Sprintf("+%d", t)
			}
			all = append(all, text)
			after = e.Path
		}
		if len(some) < 2 {
			return strings.Join(all, " ")
		}
	}
}

func (l *library) lastRun() int64 {
	l.t.Helper()
	s, err := l.Summary(l.t.Context(), l.collection)
	l.must(err)
	return s.Run
}

func TestAViewKnowsWhereTheFilesAre(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	second := catalogtest.Tape(t, l.store, l.collection)
	l.record(found("gone", "1", 0), found("new", "2", 0), found("twice", "3", 0), found("unread", "4", 0), found("changed", "5", 0),
		found("set/a", "6", 0), found("set/sub/b", "7", 0), found("empty/x", "8", 0), found("old/y", "9", 0), found("part/on", "a", 0), found("part/not", "b", 0))
	l.archive(1, "gone", "1")
	l.archive(1, "twice", "3")
	l.archive(second, "twice", "3")
	l.write(1, "unread", "4")
	l.archive(1, "changed", "5")
	l.archive(second, "set/sub/b", "7")
	l.archive(1, "set/a", "6")
	l.archive(1, "old/y", "9")
	l.archive(1, "part/on", "a")
	l.gone(l.at("gone").ID, l.at("old/y").ID)
	l.record(found("changed", "other", 1))
	l.summarize(described("gone=1", "new=2", "twice=3", "unread=4", "changed=5", "set=6", "empty=8", "old=9", "part=a")...)
	// The content of "changed" is another one by now, and the tape still has an old version.
	want := fmt.Sprintf("changed:nas+1 empty:nas gone:+1 new:nas old:+1 part:nas+1 set:nas+1+%d twice:nas+1+%d unread:nas", second, second)
	if got := l.viewed(l.lastRun()); got != want {
		t.Errorf("the view has\n%s, want\n%s", got, want)
	}

	// What was moved is on tape under its old path. One file is enough to say so of a folder.
	l.record(found("moved/a", "6", 0), found("moved/sub/b", "7", 0))
	l.gone(l.at("set/a").ID, l.at("set/sub/b").ID)
	l.summarize(described("moved=M", "moved/a=N")...)
	want = fmt.Sprintf("gone:+1 moved:nas+1 moved/a:nas+1 old:+1 set:+1+%d", second)
	if got := l.viewed(l.lastRun()); got != want {
		t.Errorf("the view has\n%s, want\n%s", got, want)
	}
}

func TestAViewEndsWithItsRun(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a", "1", 0))
	if _, err := l.ViewedEntries(t.Context(), l.collection, 1, "", 9); !errors.Is(err, catalog.ErrOtherRun) {
		t.Errorf("without a run the error is %v", err)
	}
	l.summarize(described("a=A")...)
	first := l.lastRun()
	l.summarize(described("a=B")...)
	if _, err := l.ViewedEntries(t.Context(), l.collection, first, "", 9); !errors.Is(err, catalog.ErrOtherRun) {
		t.Errorf("for the run before the error is %v", err)
	}
	if got := l.viewed(l.lastRun()); got != "a:nas" {
		t.Errorf("the second run has %s", got)
	}
}

func TestPicturesOfARun(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	const n = 25
	var files []catalog.Found
	var entries []catalog.SummaryEntry
	for i := range n {
		path := fmt.Sprintf("f%02d", i)
		files = append(files, found(path, path, 0))
		e := described(path + "=T" + path)[0]
		if i%2 == 0 {
			e.PictureHash = catalogtest.Hash(fmt.Sprint(i % 4)) // several have the same
		}
		entries = append(entries, e)
	}
	l.record(files...)
	l.summarize(entries...)
	var got []string
	l.must(l.PicturesOfRun(t.Context(), l.collection, l.lastRun(), func(p catalog.TitledPicture) { got = append(got, p.Title) }))
	if len(got) != 13 || got[0] != "Tf00" || got[12] != "Tf24" || !slices.IsSorted(got) {
		t.Errorf("the pictures are of %q", got)
	}
	l.must(l.PicturesOfRun(t.Context(), l.collection, l.lastRun()-1, func(catalog.TitledPicture) { t.Error("a run that is gone has pictures") }))
}

// onTape describes the entries of the last run of which a tape has content.
func (l *library) onTape(tape int64) string {
	l.t.Helper()
	var all []string
	for after := ""; ; {
		some, err := l.SummaryEntriesOnTape(l.t.Context(), l.collection, l.lastRun(), tape, after, 2)
		l.must(err)
		for _, e := range some {
			if !slices.Contains(e.Tapes, tape) || !slices.IsSorted(e.Tapes) {
				l.t.Errorf("%s is said to be on the tapes %d", e.Path, e.Tapes)
			}
			all = append(all, e.Path)
			after = e.Path
		}
		if len(some) < 2 {
			return strings.Join(all, " ")
		}
	}
}

func TestTheEntriesOfATape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	second, third := catalogtest.Tape(t, l.store, l.collection), catalogtest.Tape(t, l.store, l.collection)
	l.record(found("one", "1", 0), found("both", "2", 0), found("none", "3", 0), found("unread", "4", 0),
		found("split/a", "5", 0), found("split/sub/b", "6", 0), found("waits/x", "7", 0), found("here/y", "8", 0), found("changed", "9", 0),
		found("empty", "", 0), found("waits/.nomedia", "", 0), found("here/.nomedia", "", 0))
	l.archive(1, "empty", "")
	l.archive(1, "one", "1")
	l.archive(1, "both", "2")
	l.archive(second, "both", "2")
	l.write(1, "unread", "4")
	l.archive(1, "split/a", "5")
	l.archive(second, "split/sub/b", "6")
	l.archive(second, "here/y", "8")
	l.archive(1, "changed", "9")
	l.record(found("changed", "other", 1))
	l.summarize(described("one=1", "both=2", "none=3", "unread=4", "split=5", "waits=7", "here=8", "changed=9")...)
	for tape, want := range map[int64]string{1: "both changed one split", second: "both here split", third: ""} {
		if got := l.onTape(tape); got != want {
			t.Errorf("the tape %d has %q, want %q", tape, got, want)
		}
	}

	// The page of the whole collection does not name tapes either that only have an empty file.
	entries, err := l.ViewedEntries(t.Context(), l.collection, l.lastRun(), "v", 9)
	l.must(err)
	if len(entries) != 1 || entries[0].Path != "waits" || len(entries[0].Tapes) > 0 {
		t.Errorf("the last entry is %+v", entries)
	}

	// Both were moved into one folder, which has a new file on the third tape besides.
	l.record(found("moved/a", "5", 0), found("moved/sub/b", "6", 0), found("moved/new", "c", 0))
	l.gone(l.at("split/a").ID, l.at("split/sub/b").ID)
	l.archive(third, "moved/new", "c")
	l.summarize(described("moved=M", "one=1")...)
	for tape, want := range map[int64]string{1: "moved one split", second: "moved split", third: "moved"} {
		if got := l.onTape(tape); got != want {
			t.Errorf("after a move, the tape %d has %q, want %q", tape, got, want)
		}
	}
	if _, err := l.SummaryEntriesOnTape(t.Context(), l.collection, l.lastRun()-1, 1, "", 9); !errors.Is(err, catalog.ErrOtherRun) {
		t.Errorf("for the run before the error is %v", err)
	}
}

func TestWhetherATapeHasASummary(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	noon := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for _, want := range []*catalog.TapeSummary{nil, {GeneratedAt: noon, Entries: 3}, {GeneratedAt: noon.Add(time.Second), Entries: 4}, nil} {
		l.must(l.SetTapeSummary(t.Context(), 1, want))
		got, err := l.TapeSummary(t.Context(), 1)
		l.must(err)
		if (got == nil) != (want == nil) || got != nil && (!got.GeneratedAt.Equal(want.GeneratedAt) || got.Entries != want.Entries) {
			t.Errorf("the tape has %v, want %v", got, want)
		}
	}
}
