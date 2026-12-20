package collection_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	registry "github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// described stores what an exporter says about a collection.
func (l *library) described(slug string, entries ...summary.Entry) {
	l.t.Helper()
	ctx := l.t.Context()
	run, err := l.catalog.NewSummaryRun(ctx, l.number(slug))
	l.must(err)
	all := make([]catalog.SummaryEntry, len(entries))
	for i, e := range entries {
		all[i].Entry = e
	}
	without, err := run.Add(ctx, all)
	l.must(err)
	if without != 0 {
		l.t.Fatalf("%d entries have no file", without)
	}
	l.must(run.Finish(ctx, catalog.Summary{At: catalogtest.Now, GeneratedAt: catalogtest.Now}, func(catalog.Tx) error { return nil }))
	l.must(l.catalog.DropSummaryRuns(ctx, run.Collection))
}

// things describes what a search finds: "Game[g/a T001 | g/b-] 1; games 1" has a thing with two
// versions, of which the second is gone from the NAS. An entry with what a restore gets has "=",
// and its kind.
func (l *library) things(search collection.Search, open string) (text string, keys []string) {
	l.t.Helper()
	found, err := l.SummaryThings(l.t.Context(), search, open, 6)
	l.must(err)
	var parts []string
	for _, thing := range found.Things {
		var versions []string
		for _, e := range thing.Versions {
			one := strings.TrimPrefix(e.Path, l.storage+"/")
			if !e.OnNAS {
				one += "-"
			}
			for _, t := range e.Tapes {
				one += " " + t.ID
			}
			switch {
			case e.Of.File != nil:
				one += " = file " + fmt.Sprint(len(e.Of.File.Versions))
			case e.Of.Folder != nil:
				one += fmt.Sprintf(" = folder %d", e.Of.Folder.Files)
			}
			versions = append(versions, one)
		}
		parts = append(parts, fmt.Sprintf("%s[%s]", thing.Versions[0].Title, strings.Join(versions, " | ")))
		keys = append(keys, thing.Key())
	}
	text = strings.Join(parts, " ") + ";"
	for _, c := range found.Collections {
		text += fmt.Sprintf(" %s %d", c.Name, c.Count)
	}
	return text, keys
}

func TestSearchInSummaries(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "b")
	l.create("Games", collection.Archive, "g")
	l.create("Books", collection.Archive, "b")
	s := &shelf{l, l.tapes()}
	s.found("g/a/x=four", "g/a/y=twelve bytes", "g/b/z=old", "g/one=file")
	first, second := s.tape(1, 1, 1), s.tape(2, 1, 2)
	s.put(first, "g/a/x=four", "g/a/y=twelve bytes", "g/one=file")
	s.put(second, "g/a/x=four", "g/a/y=twelve bytes")
	s.found("g/a/x", "g/a/y")
	l.described("games",
		summary.Entry{Path: "g/a", Title: "Żubr", Group: "zubr", Edition: "USA", Year: 1998}, summary.Entry{Path: "g/b", Title: "Żubr", Group: "zubr", Edition: "Europe"},
		summary.Entry{Path: "g/one", Title: "A film about a zubr"})
	scan, err := l.catalog.StartScan(t.Context(), catalogtest.Now)
	l.must(err)
	_, err = l.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: l.number("books"), Found: []catalog.Found{{Path: "b/zubr.pdf", Item: "b/zubr.pdf", Size: 4, ModTime: catalogtest.Now, SHA256: catalogtest.Hash("book")}}})
	l.must(err)
	l.must(l.catalog.FinishScan(t.Context(), scan, catalogtest.Now, nil))
	l.described("books", summary.Entry{Path: "b/zubr.pdf", Title: "Zwierzęta", Description: "Żubr, łoś."})

	const film, book = "A film about a zubr[g/one T001 = file 1]", "Zwierzęta[b/zubr.pdf = file 1]"
	want := func(name string, search collection.Search, open, want string) (keys []string) {
		t.Helper()
		got, keys := l.things(search, open)
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
		return keys
	}
	all := collection.Search{Text: "zubr", Gone: true}
	keys := want("all", all, "", film+" Żubr[g/a- T001 T101 | g/b] "+book+"; Games 2 Books 1")
	want("with the versions open", all, keys[1], film+" Żubr[g/a- T001 T101 = folder 0 | g/b = folder 1] "+book+"; Games 2 Books 1")
	want("with another thing open", all, "games:x", film+" Żubr[g/a- T001 T101 | g/b] "+book+"; Games 2 Books 1")
	want("on the NAS", collection.Search{Text: "zubr"}, "", film+" Żubr[g/b = folder 1] "+book+"; Games 2 Books 1")
	want("in a collection", collection.Search{Text: "zubr", Collection: "books", Gone: true}, "", book+"; Books 1")
	want("on a tape", collection.Search{Text: "zubr", Tape: second, Gone: true}, "", "Żubr[g/a- T001 T101 = folder 0]; Games 1")
	want("on an unknown tape", collection.Search{Text: "zubr", Tape: "T999", Gone: true}, "", ";")
	want("in a folder", collection.Search{Text: "zubr", Folder: s.path("g/b"), Gone: true}, "", "Żubr[g/b = folder 1]; Games 2")
	if _, err := l.SummaryThings(t.Context(), collection.Search{Text: "a", Collection: "none"}, "", 6); err == nil {
		t.Error("there is no such collection")
	}

	// Of two copies somebody needs one.
	needs := func(want string) {
		t.Helper()
		found, err := l.SummaryThings(t.Context(), collection.Search{Text: "1998", Gone: true}, "", 6)
		l.must(err)
		if tapes := found.Things[0].Versions[0].Needs(""); len(tapes) != 1 || tapes[0].ID != want {
			t.Errorf("a restore needs %v, want %s", tapes, want)
		}
	}
	needs(first)
	// A tape that nobody can read any more comes after the others.
	s.change(func(t *registry.Tx) error { _, err := t.Mark(first, registry.Lost); return err })
	want("with a lost tape", collection.Search{Text: "1998", Gone: true}, "", "Żubr[g/a- T101 T001 | g/b]; Games 1")
	needs(second)
}
