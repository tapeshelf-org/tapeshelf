package catalog_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

func described(paths ...string) []catalog.SummaryEntry {
	all := make([]catalog.SummaryEntry, len(paths))
	for i, path := range paths {
		path, title, _ := strings.Cut(path, "=")
		all[i] = catalog.SummaryEntry{Entry: summary.Entry{Path: path, Title: title}}
	}
	return all
}

func still(catalog.Tx) error { return nil }

// summarize stores a whole run and returns how many entries had no path.
func (l *library) summarize(entries ...catalog.SummaryEntry) int {
	l.t.Helper()
	ctx := l.t.Context()
	run, err := l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	without, err := run.Add(ctx, entries)
	l.must(err)
	l.must(run.Keep(ctx, func(catalog.SHA256) error { return nil }))
	l.must(run.Finish(ctx, catalog.Summary{At: catalogtest.Now, GeneratedAt: catalogtest.Now, WithoutPath: int64(without)}, still))
	l.must(l.DropSummaryRuns(ctx, l.collection))
	return without
}

// entries describes the entries that count, such as "a=One b=Two(kept)".
func (l *library) entries() string {
	l.t.Helper()
	var all []string
	for after := ""; ; {
		some, err := l.SummaryEntries(l.t.Context(), l.collection, after, 2)
		l.must(err)
		for _, e := range some {
			text := e.Path + "=" + e.Title
			if e.Kept {
				text += "(kept)"
			}
			all = append(all, text)
			after = e.Path
		}
		if len(some) < 2 {
			return strings.Join(all, " ")
		}
	}
}

func (l *library) wantEntries(when, want string) {
	l.t.Helper()
	if got := l.entries(); got != want {
		l.t.Errorf("%s: the entries are\n%q, want\n%q", when, got, want)
	}
	// What is stored is what counts, and nothing else.
	var rows int64
	l.must(l.store.ReadTx(l.t.Context(), func(q *gen.Queries) error {
		last, err := q.GetLastSummaryRun(l.t.Context(), l.collection)
		if err != nil {
			return err
		}
		s, err := catalog.In(l.t.Context(), q).Summary(l.collection)
		if s != nil {
			rows = s.Entries + s.Kept
			if last != 0 && last != s.Run {
				l.t.Errorf("%s: there are entries of run %d, and %d counts", when, last, s.Run)
			}
		}
		return err
	}))
	if want != "" && rows != int64(len(strings.Fields(want))) {
		l.t.Errorf("%s: the state counts %d entries, want %q", when, rows, want)
	}
}

func TestSummaryEntriesFindTheirPaths(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	const composed, decomposed = "Pok\u00e9mon", "Poke\u0301mon"
	l.record(
		found("gba/"+decomposed+"/rom.bin", "1", 0),                        // as a Mac has written it
		found("both/"+composed, "2", 0), found("both/"+decomposed, "3", 0), // two files that look the same
		found("gba/Zelda.gba", "4", 0), found("bad/caf\xe9.gba", "5", 0), // not UTF-8
		found("x"+decomposed+"/y", "6", 0), found("x"+composed+"/y", "7", 0), // two folders that look the same …
		found("x"+composed+"/only"+decomposed, "8", 0), found("was/deleted", "9", 0), // … and only one has this
	)
	l.gone(l.at("was/deleted").ID)
	for path, want := range map[string]string{
		"gba/Zelda.gba":                       "gba/Zelda.gba",
		"gba":                                 "gba",
		"gba/zelda.gba":                       "", // another file
		"gba/" + composed:                     "gba/" + decomposed,
		"gba/" + decomposed:                   "gba/" + decomposed,
		"gba/" + composed + "/rom.bin":        "gba/" + decomposed + "/rom.bin",
		"gba/" + composed + "/other":          "",
		"both/" + composed:                    "both/" + composed, // exactly this one
		"x" + composed + "/only" + composed:   "x" + composed + "/only" + decomposed,
		"x" + decomposed + "/only" + composed: "x" + composed + "/only" + decomposed,
		"x" + composed + "/y":                 "x" + composed + "/y",
		"bad/caf\u00e9.gba":                   "",
		"was/deleted":                         "", // and no tape has it
		"was":                                 "",
		"none/at/all":                         "",
		"gba/Zelda.gba/inside":                "",
	} {
		without := l.summarize(described(path + "=T")...)
		if got := strings.TrimSuffix(l.entries(), "=T"); got != want || without != map[bool]int{true: 1, false: 0}[want == ""] {
			t.Errorf("%q belongs to %q, want %q; %d without a path", path, got, want, without)
		}
	}

	// A path that two files have in another form is nobody's.
	l.record(found("twins/e\u0301\u0323", "a", 0), found("twins/e\u0323\u0301", "b", 0))
	if n := l.summarize(described("twins/\u1eb9\u0301=T")...); n != 1 {
		t.Errorf("a path that two files could have is taken: %s", l.entries())
	}
	// The file and the folder of an entry are known by their numbers.
	l.summarize(described("gba=G", "gba/Zelda.gba=Z")...)
	e, err := l.SummaryEntry(t.Context(), l.collection, "gba/Zelda.gba")
	if err != nil || e == nil || e.File != l.at("gba/Zelda.gba").ID || e.Folder != 0 {
		t.Errorf("the entry of a file is %+v, %v", e, err)
	}
	e, err = l.SummaryEntry(t.Context(), l.collection, "gba")
	if err != nil || e == nil || e.File != 0 || e.Folder == 0 {
		t.Errorf("the entry of a folder is %+v, %v", e, err)
	}
	if e, err = l.SummaryEntry(t.Context(), l.collection, "none"); e != nil || err != nil {
		t.Errorf("an entry that does not exist is %+v, %v", e, err)
	}
}

func TestASummaryIsReplaced(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a", "1", 0), found("b/x", "2", 0), found("b/y", "3", 0), found("c", "4", 0), found("d/x", "5", 0), found("e", "6", 0))
	l.archive(1, "a", "1")
	l.archive(1, "b/x", "2") // of b only a part is on tape
	l.archive(1, "e", "6")
	l.summarize(described("a=A", "b=B", "c=C", "d=D", "e=E")...)
	l.wantEntries("the first run", "a=A b=B c=C d=D e=E")

	// A later line for the same path counts.
	l.summarize(described("a=A1", "a=A2", "b=B", "c=C", "d=D", "e=E")...)
	l.wantEntries("the same path twice", "a=A2 b=B c=C d=D e=E")

	// Everything is still on the NAS, so an entry that is missing is gone, on tape or not.
	l.summarize(described("b=B", "c=C", "d=D", "e=E")...)
	l.wantEntries("without a", "b=B c=C d=D e=E")
	l.summarize(described("a=A", "b=B", "c=C", "d=D", "e=E")...)

	// Nothing is left on the NAS but a.
	l.nextScan()
	for _, path := range []string{"b/x", "b/y", "c", "d/x", "e"} {
		l.gone(l.at(path).ID)
	}
	l.wantEntries("before anybody asks again", "a=A b=B c=C d=D e=E")
	l.summarize(described("a=A")...)
	l.wantEntries("only a is left on the NAS", "a=A b=B(kept) e=E(kept)")
	l.summarize(described("a=New")...)
	l.wantEntries("once more", "a=New b=B(kept) e=E(kept)")
	// An exporter that still knows what is gone can describe it again.
	l.summarize(described("a=A", "e=Better", "c=C")...)
	l.wantEntries("an entry for what only a tape has", "a=A b=B(kept) e=Better")
	// One without any entry keeps the same.
	l.summarize()
	l.wantEntries("no entry at all", "b=B(kept) e=Better(kept)")

	// A path that comes back belongs to the exporter again.
	l.nextScan()
	l.record(found("e", "6", 0))
	l.summarize(described("a=A")...)
	l.wantEntries("e is back and not described", "a=A b=B(kept)")
	l.record(found("b/x", "2", 0))
	l.summarize(described("a=A", "b=Again")...)
	l.wantEntries("b is back", "a=A b=Again")
}

// What a tape has of a moved file is there under the old path, so both entries stay.
func TestEntriesOfMovedFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("old/f", "one", 0), found("new/g", "two", 0))
	l.archive(1, "old/f", "one")
	l.summarize(described("old=Old", "old/f=F", "new/g=G")...)
	l.nextScan()
	moved := found("new/f", "one", 0)
	moved.MovedFrom = l.at("old/f").ID
	l.record(moved)
	l.summarize(described("new/f=F", "new/g=G")...)
	l.wantEntries("after the move", "new/f=F new/g=G old=Old(kept) old/f=F(kept)")

	// The new folder goes too. No tape has anything under this path, but it has the content.
	l.summarize(described("new=New", "new/f=F", "new/g=G")...)
	l.nextScan()
	l.gone(l.at("new/f").ID, l.at("new/g").ID)
	l.summarize()
	l.wantEntries("everything is gone", "new=New(kept) new/f=F(kept) old=Old(kept) old/f=F(kept)")

	// A lost tape may be found again.
	l.setReadable(1, false)
	l.summarize()
	l.wantEntries("the tape is lost", "new=New(kept) new/f=F(kept) old=Old(kept) old/f=F(kept)")
}

func TestTheExporterIsRemoved(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a", "1", 0), found("b", "2", 0), found("c/x", "3", 0))
	l.archive(1, "a", "1")
	l.archive(1, "c/x", "3")
	l.must(l.EndSummary(t.Context(), l.collection)) // there is nothing
	hash := *catalogtest.Hash("picture")
	with := described("a=A", "b=B", "c=C")
	with[0].Picture, with[0].PictureHash = "pictures/a.png", &hash
	with[1].Picture, with[1].PictureHash = "pictures/a.png", &hash
	with[0].Group, with[1].Group, with[2].Group = "one", "one", "one"
	l.summarize(with...)
	for range 2 { // the second time nothing is left to do
		l.must(l.EndSummary(t.Context(), l.collection))
		l.wantEntries("without an exporter", "a=A(kept) c=C(kept)")
	}
	s, err := l.Summary(t.Context(), l.collection)
	if err != nil || s.Entries != 0 || s.Kept != 2 || s.Things != 1 || s.Pictures != 1 || s.Exporter.Name != "" && s.At.IsZero() {
		t.Errorf("the state is %+v, %v", s, err)
	}
	// Another exporter: a is still on the NAS and it does not know it.
	l.summarize(described("b=Other")...)
	l.wantEntries("another exporter", "b=Other")
	l.must(l.EndSummary(t.Context(), l.collection))
	l.wantEntries("without the other", "")
	if s, err := l.Summary(t.Context(), l.collection); s != nil || err != nil {
		t.Errorf("without entries the state is %+v, %v", s, err)
	}
}

func TestSummaryState(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	ctx := t.Context()
	l.record(found("a", "1", 0), found("b", "2", 0))
	if s, err := l.Summary(ctx, l.collection); s != nil || err != nil {
		t.Errorf("before the first run: %+v, %v", s, err)
	}
	failed := catalog.SummaryFailure{At: catalogtest.Now.Add(time.Hour).Local(), Reason: "write", Took: 10 * time.Minute, Message: "It does not answer."}
	l.must(l.SummaryFailed(ctx, l.collection, failed, still))
	if s, err := l.Summary(ctx, l.collection); err != nil || s.Run != 0 || !s.At.IsZero() || s.Failure == nil || *s.Failure != failed {
		t.Errorf("after a failure: %+v, %v", s, err)
	}

	hash := *catalogtest.Hash("picture")
	e := catalog.SummaryEntry{PictureHash: &hash, Entry: summary.Entry{
		Path: "a", Title: "Ą", Subtitle: "of", Year: 1999, Description: "two\nlines", Picture: "pictures/1.png", Tags: []string{"RPG", "x"},
		Fields: map[string]any{"one": "text", "list": []string{"p", "q"}, "n": 1.5}, Links: map[string]string{"Home": "https://example.com"}, Group: "gba Ą", Edition: "Europe, Rev 1",
	}}
	run, err := l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	_, err = run.Add(ctx, append(described("b=B"), e))
	l.must(err)
	if got := l.entries(); got != "" {
		t.Errorf("the run counts before its end: %s", got)
	}
	want := catalog.Summary{
		At: catalogtest.Now.Local(), GeneratedAt: catalogtest.Now.Add(-time.Minute).Local(), Reason: "update", Took: 48 * time.Second,
		Exporter: summary.Program{Name: "romm", Version: "0.1"}, Entry: summary.Noun{One: "game", Many: "games"},
		Fields: []summary.Field{{Name: "platform", Label: "Platform", Filter: true}}, WithoutPath: 3, LeftOut: 4, PicturesLeftOut: 7, ItemsWithout: 5,
		Problems: []summary.Problem{{Line: 7, Reason: "year"}, {File: "pictures/2.png", Reason: "large"}}, ProblemCount: 6,
	}
	refused := errors.New("other settings")
	if err := run.Finish(ctx, want, func(catalog.Tx) error { return refused }); !errors.Is(err, refused) || l.entries() != "" {
		t.Errorf("a run that is refused counts: %v", err)
	}
	l.must(run.Finish(ctx, want, still))
	want.Collection, want.Run, want.Entries, want.Things, want.Pictures = l.collection, 1, 2, 2, 1
	got, err := l.Summary(ctx, l.collection)
	l.must(err)
	if want.TextBytes = got.TextBytes; want.TextBytes < 100 || want.TextBytes > 300 {
		t.Errorf("the texts have %d bytes", want.TextBytes)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("the state is\n%+v, want\n%+v", *got, want)
	}
	l.must(l.store.ReadTx(ctx, func(q *gen.Queries) error {
		n, err := catalog.In(ctx, q).SummaryTexts()
		if n != 2*want.TextBytes+400 {
			t.Errorf("all summaries have %d bytes, want %d", n, 2*want.TextBytes+400)
		}
		return err
	}))
	stored, err := l.SummaryEntry(ctx, l.collection, "a")
	l.must(err)
	e.ID, e.File = stored.ID, l.at("a").ID
	if !reflect.DeepEqual(*stored, e) {
		t.Errorf("the entry is\n%+v, want\n%+v", *stored, e)
	}

	l.must(l.SummaryFailed(ctx, l.collection, failed, still))
	if got, err := l.Summary(ctx, l.collection); err != nil || *got.Failure != failed || got.Entries != 2 || got.Exporter.Name != "romm" {
		t.Errorf("a failure has changed the last good run: %+v, %v", got, err)
	}
}

// What an interrupted run has left does not count, and goes.
// All versions of one thing count as one, also those that only a tape has.
func TestVersionsOfOneThing(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	ctx := t.Context()
	l.record(found("a", "1", 0), found("b", "2", 0), found("c", "3", 0), found("d", "4", 0), found("e", "5", 0))
	l.archive(1, "a", "1")
	l.archive(1, "e", "5")
	wantThings := func(when string, things int64, one, many string) {
		t.Helper()
		s, err := l.Summary(ctx, l.collection)
		l.must(err)
		gotOne, gotMany := s.Called()
		if s.Things != things || gotOne != one || gotMany != many {
			t.Errorf("%s: %d entries and %d kept are %d things, %q and %q, want %d, %q and %q", when, s.Entries, s.Kept, s.Things, gotOne, gotMany, things, one, many)
		}
	}
	summarize := func(groups ...string) {
		t.Helper()
		entries := described(groups...)
		for i := range entries { // the title is the group
			entries[i].Group, entries[i].Title = entries[i].Title, entries[i].Path
		}
		l.summarize(entries...)
	}
	summarize("a=1", "b=1", "c=2", "d=", "e=")
	wantThings("a and b are one", 4, "", "versions of ")
	summarize("a=1", "b=2", "c=3", "d=", "e=")
	wantThings("a group of its own for each", 5, "", "")

	// The entries that stay keep their group, and a new version of the same thing joins them.
	summarize("a=1", "b=2", "c=3", "d=4", "e=1")
	wantThings("a and e are one", 4, "", "versions of ")
	l.nextScan()
	for _, path := range []string{"a", "e"} {
		l.gone(l.at(path).ID)
	}
	summarize("b=1", "c=3", "d=4")
	l.wantEntries("a and e are only on tape", "a=a(kept) b=b c=c d=d e=e(kept)")
	wantThings("three versions of one thing, two of them kept", 3, "", "versions of ")
	stored, err := l.SummaryEntry(ctx, l.collection, "e")
	l.must(err)
	if stored.Group != "1" {
		t.Errorf("the group of a kept entry is %q", stored.Group)
	}
}

func TestAnInterruptedSummary(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	ctx := t.Context()
	var paths []string
	for i := range 1200 { // more than one transaction
		path := fmt.Sprintf("f/%04d", i)
		l.record(found(path, path, 0))
		paths = append(paths, path+"=1")
	}
	l.summarize(described(paths...)...)
	before := l.entries()
	run, err := l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	_, err = run.Add(ctx, described("f/0001=2", "f/0002=2"))
	l.must(err)
	if l.entries() != before {
		t.Error("half a run counts")
	}
	l.must(l.DropSummaryRuns(ctx, l.collection))
	l.wantEntries("after the sweep", before)

	// Files that are gone for good take their entries with them, also in the middle of a run.
	run, err = l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	_, err = run.Add(ctx, described("f/0001=2", "f=Folder"))
	l.must(err)
	l.leave("f")
	if got := l.entries(); got != "" {
		t.Errorf("the files have left, and the entries are still there: %d bytes", len(got))
	}
	l.must(run.Keep(ctx, func(catalog.SHA256) error { return nil }))
	l.must(run.Finish(ctx, catalog.Summary{}, still))
	if got := l.entries(); got != "f=Folder" { // a folder never goes, and the next run drops it
		t.Errorf("the entries are %q", got)
	}
	l.summarize()
	l.wantEntries("the next run", "")
}

func TestPicturesOfKeptEntries(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	ctx := t.Context()
	l.record(found("a", "1", 0), found("b", "2", 0))
	l.archive(1, "a", "1")
	hash, other := *catalogtest.Hash("picture"), *catalogtest.Hash("other")
	with := described("a=A", "b=B")
	with[0].PictureHash, with[1].PictureHash = &hash, &other
	l.summarize(with...)
	l.nextScan()
	l.gone(l.at("a").ID, l.at("b").ID)
	var kept []catalog.SHA256
	run, err := l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	l.must(run.Keep(ctx, func(h catalog.SHA256) error { kept = append(kept, h); return nil }))
	if !slices.Equal(kept, []catalog.SHA256{hash}) {
		t.Errorf("the pictures that stay are %v", kept)
	}
	var paths []string
	l.must(run.Paths(ctx, func(path string) { paths = append(paths, path) }))
	if !slices.Equal(paths, []string{"a"}) {
		t.Errorf("the run has %q", paths)
	}
	failed := errors.New("the disk is full")
	l.must(l.DropSummaryRuns(ctx, l.collection))
	run, err = l.NewSummaryRun(ctx, l.collection)
	l.must(err)
	if err := run.Keep(ctx, func(catalog.SHA256) error { return failed }); !errors.Is(err, failed) {
		t.Errorf("the error of a picture is %v", err)
	}
	l.wantEntries("after the error", "a=A b=B")
}

func TestPresentItems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	one, inside, gone := found("a/one", "1", 1), found("a/deep/er/two", "22", 5), found("a/three", "333", 9)
	for _, f := range []*catalog.Found{&one, &inside, &gone} {
		f.Item = "a"
	}
	single, deleted := found("b/file", "4444", 3), found("c/x", "5", 0)
	single.Item, deleted.Item = "b/file", "c"
	l.record(one, inside, gone, single, deleted)
	l.gone(l.at("a/three").ID, l.at("c/x").ID)
	var got []string
	l.must(l.PresentItems(t.Context(), l.collection, func(i catalog.PresentItem) error {
		got = append(got, fmt.Sprintf("%s:%d:%s", i.Path, i.Bytes, i.Changed.Sub(catalogtest.Now)))
		return nil
	}))
	if want := []string{"a:3:5m0s", "b/file:4:3m0s"}; !slices.Equal(got, want) {
		t.Errorf("the items are %q, want %q", got, want)
	}
}
