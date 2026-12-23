package collection_test

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	registry "github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// shelf is a collection with tapes that tests write to.
type shelf struct {
	*library
	registry *registry.Library
}

// found records files as a scan does: "g/a/x=text", "g/b/x<g/a/x=text" for one that was moved, or
// only a path for one that is gone.
func (s *shelf) found(files ...string) {
	s.t.Helper()
	s.foundIn("games", files...)
}

func (s *shelf) foundIn(slug string, files ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	scan, err := s.catalog.StartScan(ctx, catalogtest.Now)
	s.must(err)
	batch := catalog.Batch{Scan: scan, Collection: s.number(slug)}
	for _, one := range files {
		path, text, there := strings.Cut(one, "=")
		if !there {
			batch.Gone = append(batch.Gone, s.file(path).ID)
			continue
		}
		from := int64(0)
		if to, old, moved := strings.Cut(path, "<"); moved {
			path, from = to, s.file(old).ID
		}
		item := strings.Join(strings.Split(path, "/")[:2], "/")
		batch.Found = append(batch.Found, catalog.Found{Path: path, Item: item, Size: int64(len(text)), ModTime: catalogtest.Now, SHA256: catalogtest.Hash(text), MovedFrom: from})
	}
	_, err = s.catalog.RecordScan(ctx, batch)
	s.must(err)
	s.must(s.catalog.FinishScan(ctx, scan, catalogtest.Now, nil))
}

func (s *shelf) file(path string) collection.File {
	s.t.Helper()
	page, err := s.Search(s.t.Context(), collection.Search{Text: path, Gone: true}, paging{Limit: 100})
	s.must(err)
	for _, f := range page.Items {
		if f.Path == s.path(path) {
			return f
		}
	}
	s.t.Fatalf("there is no file %s", path)
	return collection.File{}
}

// tape adds a tape with a copy of a volume.
func (s *shelf) tape(job int64, volume, copy int) (id string) {
	s.t.Helper()
	return s.tapeOf("games", job, volume, copy)
}

func (s *shelf) tapeOf(slug string, job int64, volume, copy int) (id string) {
	s.t.Helper()
	s.must(s.registry.Change(s.t.Context(), func(t *registry.Tx) error {
		_, err1 := t.Reserve(job, registry.Target{Collection: slug, Volume: volume, Copy: copy})
		begun, err2 := t.Begin(job, tape.Tape{Cartridge: fmt.Sprint("C", job), Generation: 5})
		_, err3 := t.Formatted(job, tape.VolumeInfo{UUID: fmt.Sprint("u", job), Barcode: begun.Barcode}, tape.Usage{Capacity: 1425 * gb, Free: 600 * gb})
		id = begun.ID
		return errors.Join(err1, err2, err3)
	}))
	return id
}

// put writes "g/a/x=text", or a part of it as "g/a/x=text@2+3", and reads it back.
func (s *shelf) put(id string, files ...string) {
	s.t.Helper()
	ctx := s.t.Context()
	one, err := s.registry.Tape(ctx, id)
	s.must(err)
	for i, file := range files {
		path, text, _ := strings.Cut(file, "=")
		text, part, _ := strings.Cut(text, "@")
		size, from := int64(len(text)), int64(0)
		if part != "" {
			fmt.Sscanf(part, "%d+%d", &from, &size)
		}
		ids, err := s.catalog.RecordWritten(ctx, one.Row, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: int64(10 + i), Size: size, PartOffset: from, Content: &catalog.WrittenContent{
			File: s.file(path).ID, Size: int64(len(text)), ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(text),
		}}})
		s.must(err)
		s.must(s.catalog.Verified(ctx, ids, catalogtest.Now))
	}
}

func (s *shelf) change(f func(*registry.Tx) error) {
	s.t.Helper()
	s.must(s.registry.Change(s.t.Context(), f))
}

// selected describes what can be restored: "2 files, 9 bytes: T001 1+4, T002 1+5 | g/a/x 4, g/b/ 5".
func (s *shelf) selected(selection collection.Selection) string {
	s.t.Helper()
	result, err := s.Selected(s.t.Context(), selection, nil)
	s.must(err)
	var tapes, entries []string
	for _, on := range result.Tapes {
		tapes = append(tapes, fmt.Sprintf("%s %d+%d", on.Tape.ID, on.Files, on.Bytes))
	}
	for _, e := range result.Entries {
		text := strings.TrimPrefix(e.Path, s.storage+"/")
		if p := e.Photos; p != nil {
			text = p.FirstMonth + ".." + p.LastMonth
		} else if e.File == nil {
			text += "/"
		}
		text += fmt.Sprint(" ", e.Bytes)
		if e.InPhotos {
			text += " in the photos"
		}
		if e.Within != "" {
			text += " in " + strings.TrimPrefix(e.Within, s.storage+"/")
		}
		entries = append(entries, text)
	}
	about := ""
	if result.About {
		about = "about "
	}
	text := fmt.Sprintf("%s%d files, %d bytes: %s | %s", about, result.Files, result.Bytes, strings.Join(tapes, ", "), strings.Join(entries, ", "))
	if result.Unknown > 0 {
		text += fmt.Sprintf(" | %d unknown", result.Unknown)
	}
	return text
}

func TestSelected(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	s.found("g/a/x=four", "g/a/y=twelve bytes", "g/b/z=old", "g/c/large=0123456789", "g/w/new=waits")
	first, second := s.tape(1, 0, 1), s.tape(2, 2, 1)
	s.put(first, "g/a/x=four", "g/a/y=twelve bytes", "g/b/z=old", "g/c/large=0123456789@0+6")
	s.put(second, "g/c/large=0123456789@6+4")
	s.found("g/b/z=changed")

	file := func(path string, version int64) collection.SelectedFile {
		return collection.SelectedFile{ID: s.file(path).ID, Version: version}
	}
	files := func(all ...collection.SelectedFile) collection.Selection { return collection.Selection{Files: all} }
	folders := func(all ...string) (selection collection.Selection) {
		for _, one := range all {
			selection.Folders = append(selection.Folders, collection.SelectedFolder{Collection: "games", Path: s.path(one)})
		}
		return selection
	}
	want := func(name string, selection collection.Selection, want string) {
		t.Helper()
		if got := s.selected(selection); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}

	want("nothing", collection.Selection{}, "0 files, 0 bytes:  | ")
	want("two files", files(file("g/a/x", 0), file("g/a/y", 1)), "2 files, 16 bytes: T001 2+16 | g/a/x 4, g/a/y 12")
	want("a file on two tapes", files(file("g/c/large", 0)), "1 files, 10 bytes: T001 1+6, T002 1+4 | g/c/large 10")
	want("not written yet", files(file("g/w/new", 0)), "0 files, 0 bytes:  | g/w/new 0")
	want("the last version waits", files(file("g/b/z", 0)), "0 files, 0 bytes:  | g/b/z 0")
	want("the one before", files(file("g/b/z", 1)), "1 files, 3 bytes: T001 1+3 | g/b/z 3")
	want("a folder", folders("g/a"), "2 files, 16 bytes: T001 2+16 | g/a/ 16")
	want("a folder with an old version", folders("g/b"), "about 1 files, 3 bytes: T001 1+3 | g/b/ 3")

	item := s.file("g/a/x").File.Item
	both := folders("g/a")
	both.Files, both.Items = files(file("g/a/x", 0)).Files, []int64{item}
	want("the same three times", both, "2 files, 16 bytes: T001 2+16 | g/a/x 4 in g/a, g/a/ 16, g/a/ 16 in g/a")
	old := folders("g/b")
	old.Files = files(file("g/b/z", 1)).Files
	want("an old version is not in its folder", old, "about 2 files, 6 bytes: T001 2+6 | g/b/z 3, g/b/ 3")

	gone := collection.Selection{Files: []collection.SelectedFile{{ID: 99999}, file("g/a/x", 7)}, Items: []int64{99999},
		Folders: []collection.SelectedFolder{{Collection: "games", Path: s.path("g/none")}, {Collection: "none", Path: s.path("g")}, {Collection: "games", Path: "/elsewhere"}}}
	want("what is not there", gone, "0 files, 0 bytes:  |  | 6 unknown")

	// Of two copies, the one at home is read.
	copied := s.tape(3, 1, 2)
	s.put(copied, "g/a/x=four")
	want("two copies", files(file("g/a/x", 0)), "1 files, 4 bytes: T001 1+4 | g/a/x 4")
	s.change(func(t *registry.Tx) error {
		name := "Family house"
		place, err := t.AddPlace(registry.PlaceChanges{Name: &name})
		if err != nil {
			return err
		}
		_, err = t.Arrive(first, place.ID)
		return err
	})
	want("the first is away", files(file("g/a/x", 0)), "1 files, 4 bytes: "+copied+" 1+4 | g/a/x 4")

	s.change(func(t *registry.Tx) error { return t.Lose(first) })
	want("on a lost tape", files(file("g/a/y", 0)), "0 files, 0 bytes:  | g/a/y 0")
	want("a part on a lost tape", files(file("g/c/large", 0)), "0 files, 0 bytes:  | g/c/large 0")
	want("the copy is left", files(file("g/a/x", 0)), "1 files, 4 bytes: "+copied+" 1+4 | g/a/x 4")
}

// A link has a path, and the page needs what a restore gets for it.
func TestAtPath(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "g/a")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	const odd = "g/a/two\nlines\xff"
	s.found("g/a/x=four", "g/b/z=old", "g/w/new=waits", odd+"=odd")
	s.put(s.tape(1, 0, 1), "g/a/x=four", "g/b/z=old")
	s.found("g/b/z=changed")
	want := func(name, want string) {
		t.Helper()
		e, err := s.AtPath(t.Context(), name)
		got := fmt.Sprintf("%s %s %d", e.Collection, strings.TrimPrefix(e.Path, s.storage+"/"), e.Files)
		if e.File != nil {
			got += fmt.Sprintf(" version %d", e.Version)
		}
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("%q is %s, want %s", name, got, want)
		}
	}
	want(s.path("g/b/z"), "games g/b/z 1 version 1") // the newest that a tape has
	want("g/b/z", "games g/b/z 1 version 1")
	want("g/b/", "games g/b 1")
	want("g/w/new", "games g/w/new 0 version 1")
	want(odd, "games "+odd+" 0 version 1")

	// Several at once, where one that is not there takes nothing from the others.
	entries, err := s.AtPaths(t.Context(), "games", []string{"g/b/z", "g/none", "/etc/passwd", "g/b"})
	s.must(err)
	if len(entries) != 4 || entries[0].File == nil || entries[0].Files != 1 || entries[1].File != nil || entries[1].Folder != nil || entries[2].Path != "" || entries[3].Folder == nil {
		t.Errorf("the entries are %+v", entries)
	}
	if _, err := s.AtPaths(t.Context(), "none", nil); err == nil {
		t.Error("a collection that does not exist has paths")
	}

	// The folder goes to another collection, whose tapes do not have it yet.
	l.create("Docs", collection.Archive, "g/a")
	l.record("games", nil, "g/a/x")
	l.record("docs", []string{"g/a/x"})
	want("g/a/x", "games g/a/x 1 version 1")
	one, err := s.registry.Tape(t.Context(), s.tapeOf("docs", 2, 0, 1))
	s.must(err)
	ids, err := s.catalog.RecordWritten(t.Context(), one.Row, 1, catalogtest.Now, []catalog.Written{{Partition: "b", Block: 9, Size: 10, Content: &catalog.WrittenContent{
		File: l.files("docs")["g/a/x"].ID, Size: 10, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash("g/a/x"),
	}}})
	s.must(err)
	s.must(s.catalog.Verified(t.Context(), ids, catalogtest.Now))
	want("g/a/x", "docs g/a/x 1 version 1") // both have it, and here it belongs now
	want("g", "games g 2")
	for _, name := range []string{"", "/", s.storage, "g/b/none", "g/b/z/deeper", "../g/b/z", "/etc/passwd", "g/B/z", "none"} {
		want(name, "The catalog has no such file or folder.")
	}
}

// Every tape with something of an entry is named, also those that cannot be read any more.
// One game was renamed before a tape had it, and one after that. A folder brings back what a tape
// had and what the NAS has had, but not the name under which nothing was ever written.
func TestARenamedGameIsSelectedOnce(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	ctx := t.Context()
	s.found("g/early/x=four", "g/late/x=seventy")
	s.found("g/early, renamed/x<g/early/x=four")
	tape := s.tape(1, 0, 1)
	s.put(tape, "g/early, renamed/x=four", "g/late/x=seventy")
	s.found("g/late, renamed/x<g/late/x=seventy")

	comes := func(selection collection.Selection) string {
		t.Helper()
		var all []string
		for at := (collection.SelectionCursor{}); !at.Done; {
			files, next, unknown, err := s.Chosen(ctx, selection, at, 1)
			s.must(err)
			if unknown > 0 {
				t.Errorf("the catalog does not know %d entries", unknown)
			}
			for _, f := range files {
				all = append(all, strings.TrimPrefix(f.Path, s.storage+"/"))
			}
			at = next
		}
		slices.Sort(all)
		return strings.Join(all, ", ")
	}
	old := s.file("g/early/x")
	for _, test := range []struct{ folder, want string }{
		{"g", "g/early, renamed/x, g/late, renamed/x, g/late/x"},
		{"g/early", ""},
		{"g/late", "g/late/x"},
	} {
		if got := comes(collection.Selection{Folders: []collection.SelectedFolder{{Collection: "games", Path: s.path(test.folder)}}}); got != test.want {
			t.Errorf("%s brings back %q, want %q", test.folder, got, test.want)
		}
	}
	if got := comes(collection.Selection{Items: []int64{old.Item}}); got != "" {
		t.Errorf("the item that was renamed early brings back %q", got)
	}
	if got, want := s.selected(collection.Selection{Files: []collection.SelectedFile{{ID: old.ID}}}), "0 files, 0 bytes:  | g/early/x 0"; got != want {
		t.Errorf("the file alone is %q, want %q", got, want)
	}
	e, err := s.AtPath(ctx, "g/early/x")
	s.must(err)
	if held := e.Held(); len(held) != 0 || old.MovedTo != s.path("g/early, renamed/x") {
		t.Errorf("the old path is on %+v and has moved to %q", held, old.MovedTo)
	}
}

// A folder that was renamed after a tape had it can be selected under its new name, alone, as an
// item and as a part of what is around it. What no tape has never counts.
func TestARenamedFolderCanBeSelected(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "other")
	l.create("Games", collection.Archive, "g")
	l.create("Other", collection.Archive, "other")
	s := &shelf{l, l.tapes()}
	s.found("g/once/x=four", "g/once/disc/y=seventy", "g/once/empty=", "g/twice/x=fifteen chars..", "g/early/x=eight ch", "g/away/x=five5", "g/more/x=three", "g/split/x=first", "g/split/y=second")
	s.found("g/early 2/x<g/early/x=eight ch")
	first, second := s.tape(1, 0, 1), s.tape(2, 0, 1)
	s.put(first, "g/once/x=four", "g/once/disc/y=seventy", "g/once/empty=", "g/twice/x=fifteen chars..", "g/early 2/x=eight ch", "g/away/x=five5", "g/more/x=three", "g/split/x=first")
	s.put(second, "g/split/y=second")
	s.found("g/once 2/x<g/once/x=four", "g/once 2/disc/y<g/once/disc/y=seventy", "g/once 2/empty<g/once/empty=", "g/twice 2/x<g/twice/x=fifteen chars..",
		"g/more 2/x<g/more/x=three", "g/more 2/new=nobody wrote this", "g/split 2/x<g/split/x=first", "g/split 2/y<g/split/y=second")
	s.found("g/twice 3/x<g/twice 2/x=fifteen chars..")
	// The other collection has tapes of its own, so the file waits there, and this one keeps the old path.
	s.found("g/away/x")
	s.foundIn("other", "other/away/x=five5")

	folder := func(slug, path string) collection.Selection {
		return collection.Selection{Folders: []collection.SelectedFolder{{Collection: slug, Path: s.path(path)}}}
	}
	for _, test := range []struct{ slug, folder, want string }{
		{"games", "g/once 2", "3 files, 11 bytes: T001 2+11 | g/once 2/ 11"},
		{"games", "g/once 2/disc", "1 files, 7 bytes: T001 1+7 | g/once 2/disc/ 7"},
		{"games", "g/once", "about 3 files, 11 bytes: T001 3+11 | g/once/ 11"},
		{"games", "g/twice", "about 1 files, 15 bytes: T001 1+15 | g/twice/ 15"},
		{"games", "g/twice 2", "0 files, 0 bytes:  | g/twice 2/ 0"}, // no tape has ever had this name
		{"games", "g/twice 3", "1 files, 15 bytes: T001 1+15 | g/twice 3/ 15"},
		{"games", "g/early", "0 files, 0 bytes:  | g/early/ 0"},
		{"games", "g/early 2", "1 files, 8 bytes: T001 1+8 | g/early 2/ 8"},
		{"games", "g/more 2", "1 files, 5 bytes: T001 1+5 | g/more 2/ 5"},
		{"games", "g/split 2", "2 files, 11 bytes: T001 1+5, T002 1+6 | g/split 2/ 11"},
		{"games", "g/away", "about 1 files, 5 bytes: T001 1+5 | g/away/ 5"},
		{"other", "other/away", "0 files, 0 bytes:  | other/away/ 0"},
		// The old paths come back too. There is one file more, g/once 2/empty, which needs no tape.
		{"games", "g", "about 15 files, 97 bytes: T001 13+85, T002 2+12 | g/ 97"},
	} {
		if got := s.selected(folder(test.slug, test.folder)); got != test.want {
			t.Errorf("%s is %q, want %q", test.folder, got, test.want)
		}
	}
	item := s.file("g/once 2/x").Item
	if got, want := s.selected(collection.Selection{Items: []int64{item}}), "3 files, 11 bytes: T001 2+11 | g/once 2/ 11"; got != want {
		t.Errorf("the item is %q, want %q", got, want)
	}
	one, err := s.Item(t.Context(), item)
	s.must(err)
	if len(one.Tapes) != 1 || one.Tapes[0].Tape.ID != first || one.Tapes[0].Amount != (catalog.Amount{Files: 2, Bytes: 11}) {
		t.Errorf("the item is on %+v", one.Tapes)
	}
	// Without the tape, nothing is said to come back.
	s.change(func(t *registry.Tx) error { _, err := t.Mark(second, registry.Lost); return err })
	if got, want := s.selected(folder("games", "g/split 2")), "1 files, 5 bytes: T001 1+5 | g/split 2/ 5"; got != want {
		t.Errorf("with a lost tape it is %q, want %q", got, want)
	}
}

func TestHeld(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	s.found("g/a/x=four", "g/a/large=0123456789", "g/a/new=waits")
	first, second, third := s.tape(1, 0, 1), s.tape(2, 1, 2), s.tape(3, 2, 1)
	s.put(first, "g/a/x=four", "g/a/large=0123456789@0+6", "g/a/large=0123456789@6+2")
	s.put(second, "g/a/x=four")
	s.put(third, "g/a/large=0123456789@8+2")
	want := func(when, path, want string) {
		t.Helper()
		e, err := s.AtPath(t.Context(), path)
		s.must(err)
		var all []string
		for _, h := range e.Held() {
			all = append(all, fmt.Sprintf("%s %d %t", h.Tape.ID, h.Bytes, h.Counts))
		}
		if got := strings.Join(all, ", "); got != want {
			t.Errorf("%s, %s is on %s, want %s", when, path, got, want)
		}
	}
	want("at first", "g/a/x", first+" 4 true, "+second+" 4 true")
	want("at first", "g/a/large", first+" 8 true, "+third+" 2 true")
	want("at first", "g/a/new", "")
	want("at first", "g/a", first+" 12 true, "+third+" 2 true, "+second+" 4 true")
	s.change(func(t *registry.Tx) error { return t.Lose(first) })
	want("without the first", "g/a/x", second+" 4 true, "+first+" 4 false")
	want("without the first", "g/a/large", third+" 2 true, "+first+" 8 false")
	want("without the first", "g/a", third+" 2 true, "+second+" 4 true, "+first+" 12 false")
}

func TestSearchInAFolderAndOnATape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	s.found("g/a/save=1", "g/ab/save=2", "g/b/a/save=3", "g/b/other=4")
	first := s.tape(1, 0, 1)
	s.put(first, "g/ab/save=2", "g/b/other=4")
	deep := strings.Repeat("long folder ", 18)
	s.found("g/" + deep + "/save=5")

	for _, tt := range []struct {
		name   string
		search collection.Search
		want   string
	}{
		{"everywhere", collection.Search{Text: "save"}, "g/a/save g/ab/save g/b/a/save g/" + deep + "/save"},
		{"not in a folder with the same beginning", collection.Search{Text: "save", Folder: "g/a"}, "g/a/save"},
		{"with a slash at the end", collection.Search{Text: "save", Folder: "g/b/"}, "g/b/a/save"},
		{"the whole storage", collection.Search{Text: "a/save", Folder: "."}, "g/a/save g/b/a/save"},
		{"the folder is longer than a search", collection.Search{Text: "save", Folder: "g/" + deep}, "g/" + deep + "/save"},
		{"on a tape", collection.Search{Text: "save", Tape: first}, "g/ab/save"},
		{"on no such tape", collection.Search{Text: "save", Tape: "T999"}, ""},
	} {
		if tt.search.Folder != "" {
			tt.search.Folder = s.path(tt.search.Folder)
		}
		var all []string
		for cursor := ""; ; {
			page, err := s.Search(t.Context(), tt.search, paging{Limit: 1, Cursor: cursor})
			s.must(err)
			for _, f := range page.Items {
				all = append(all, strings.TrimPrefix(f.Path, s.storage+"/"))
			}
			if cursor = page.Next; cursor == "" {
				break
			}
		}
		if got := strings.Join(all, " "); got != tt.want {
			t.Errorf("%s: found %q, want %q", tt.name, got, tt.want)
		}
	}

	folder, err := s.Folder(t.Context(), "games", s.path("g/b"))
	if err != nil || folder.Files != 2 || folder.WaitingFiles != 1 || folder.Path != s.path("g/b") || len(folder.Tapes) != 1 || folder.Tapes[0].Tape.ID != first {
		t.Errorf("the folder is %+v, %v", folder, err)
	}
	if all, err := s.Folder(t.Context(), "games", ""); err != nil || all.Files != 5 || all.Path != s.storage {
		t.Errorf("the storage folder is %+v, %v", all, err)
	}
}

// What only a damaged tape has is apart from what can be restored, and never in it: for everything else, the tape
// is like a lost one.
func TestRest(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	s := &shelf{l, l.tapes()}
	s.found("g/a/both=four", "g/a/only=twelve bytes", "g/a/large=0123456789", "g/a/gone=deleted", "g/b/older=old", "g/a/twin=twelve bytes", "g/c/good=good", "g/a/new=waits")
	good, bad, second := s.tape(1, 0, 1), s.tape(2, 1, 2), s.tape(3, 2, 1)
	s.put(good, "g/a/both=four", "g/b/older=old", "g/c/good=good", "g/a/large=0123456789@0+6")
	s.put(bad, "g/a/both=four", "g/a/only=twelve bytes", "g/a/gone=deleted", "g/a/large=0123456789@0+6")
	s.found("g/b/older=newer", "g/a/gone")
	s.put(second, "g/b/older=newer", "g/a/large=0123456789@6+4")

	rest := func(selection collection.Selection) string {
		t.Helper()
		result, err := s.Selected(t.Context(), selection, nil)
		s.must(err)
		text := fmt.Sprintf("%d files, %d bytes:", result.Rest.Files, result.Rest.Bytes)
		for _, on := range result.Rest.Tapes {
			text += fmt.Sprintf(" %s %d+%d", on.Tape.ID, on.Files, on.Bytes)
		}
		if result.Rest.About {
			return "about " + text
		}
		return text
	}
	file := func(path string) collection.Selection {
		return collection.Selection{Files: []collection.SelectedFile{{ID: s.file(path).ID}}}
	}
	folder := func(path string, each bool) collection.Selection {
		return collection.Selection{Folders: []collection.SelectedFolder{{Collection: "games", Path: s.path(path)}}, EachRest: each}
	}
	item := collection.Selection{Items: []int64{s.file("g/a/both").File.Item}, EachRest: true}
	selections := map[string]collection.Selection{"only": file("g/a/only"), "both": file("g/a/both"), "large": file("g/a/large"), "a": folder("g/a", true), "b": folder("g/b", true), "all": folder("g", true), "item": item}
	all := func() (list []string) {
		for _, name := range slices.Sorted(maps.Keys(selections)) {
			list = append(list, name+": "+s.selected(selections[name]))
		}
		return list
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		for name, selection := range selections {
			if got := rest(selection); got != cmp.Or(want[name], "0 files, 0 bytes:") {
				t.Errorf("%s, the rest of %s is %s, want %s", when, name, got, cmp.Or(want[name], "nothing"))
			}
		}
	}
	check("with good tapes", nil)
	s.change(func(t *registry.Tx) error { return t.Lose(bad) })
	lost := all()
	check("with a lost tape", nil)
	s.change(func(t *registry.Tx) error { return errors.Join(t.Find(bad), t.Damage(bad)) })
	if damaged := all(); !slices.Equal(damaged, lost) {
		t.Errorf("with a damaged tape, a restore would get\n%s\nand with a lost one\n%s", strings.Join(damaged, "\n"), strings.Join(lost, "\n"))
	}
	// The twin is the same content as the only one.
	check("with a damaged tape", map[string]string{"only": "1 files, 12 bytes: " + bad + " 1+12",
		"a": "3 files, 31 bytes: " + bad + " 3+31", "item": "3 files, 31 bytes: " + bad + " 3+31", "all": "3 files, 31 bytes: " + bad + " 3+31"})

	s.change(func(t *registry.Tx) error { return t.Damage(second) })
	check("with two", map[string]string{"only": "1 files, 12 bytes: " + bad + " 1+12", "large": "1 files, 10 bytes: " + good + " 1+6 " + second + " 1+4",
		"a": "4 files, 41 bytes: " + second + " 1+4 " + bad + " 3+31", "item": "4 files, 41 bytes: " + second + " 1+4 " + bad + " 3+31",
		"b": "1 files, 5 bytes: " + second + " 1+5", "all": "5 files, 46 bytes: " + second + " 2+9 " + bad + " 3+31"})
	// A list has no time to look at each file. It says something only of what is on no other tape at all.
	if got := rest(folder("g/a", false)); got != "0 files, 0 bytes:" {
		t.Errorf("without a look at each file, the rest is %s", got)
	}
	s.change(func(t *registry.Tx) error { return t.Lose(good) })
	if got, want := rest(folder("g/b", false)), "about 1 files, 5 bytes: "+second+" 1+5"; got != want {
		t.Errorf("without the good tape, the rest of the folder is %s, want %s", got, want)
	}
	// The lost tape has both of these too, but nobody can insert it.
	for path, want := range map[string]string{"g/a/both": "1 files, 4 bytes: " + bad + " 1+4", "g/a/large": "1 files, 10 bytes: " + second + " 1+4 " + bad + " 1+6"} {
		if got := rest(file(path)); got != want {
			t.Errorf("with a lost and a damaged tape, the rest of %s is %s, want %s", path, got, want)
		}
	}
}
