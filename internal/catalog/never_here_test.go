package catalog_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// Every file here was moved, some before a tape had it, some after that, and some both times. Only
// from a path under which nothing was written does nothing come back.
func TestMovedBeforeATapeHadIt(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	move := func(from, to, text string) {
		t.Helper()
		l.nextScan()
		f := found(to, text, 0)
		f.MovedFrom, f.Item = l.at(from).ID, to
		l.record(f)
	}
	l.record(found("before/a", "before", 0), found("after/a", "after", 0), found("both/a", "both", 0),
		found("twin/a", "twin", 0), found("twin/b", "twin", 0), found("changed/a", "old", 0), found("empty/a", "", 0), found("packed/a", "packed", 0))
	move("before/a", "before/b", "before")
	l.archive(1, "before/b", "before")
	l.archive(1, "after/a", "after")
	move("after/a", "after/b", "after")
	move("both/a", "both/b", "both")
	l.archive(1, "both/b", "both")
	move("both/b", "both/c", "both")
	move("both/c", "both/d", "both")
	// A duplicate is on tape without being written, and then it goes somewhere else.
	l.archive(1, "twin/a", "twin")
	move("twin/b", "twin/c", "twin")
	// A tape has an earlier version of this one.
	l.archive(1, "changed/a", "old")
	l.record(found("changed/a", "new", 1))
	move("changed/a", "changed/b", "new")
	l.archive(1, "changed/b", "new")
	move("empty/a", "empty/b", "")
	l.archive(1, "empty/b", "")
	move("packed/a", "packed/b", "packed")
	b := l.at("packed/b")
	l.verified(l.put(1, catalog.Written{Size: 512, Pack: &catalog.WrittenPack{Item: b.Item, Members: []catalog.PackMember{{Offset: 512, WrittenContent: content(b, "packed")}}}}))

	want := map[string]bool{"before/a": true, "both/a": true, "both/c": true, "twin/b": true, "empty/a": true, "packed/a": true}
	var all []string
	for _, dir := range []string{"before", "after", "both", "twin", "changed", "empty", "packed"} {
		folder, err := l.Folder(t.Context(), l.collection, dir)
		l.must(err)
		for _, f := range l.files(folder.ID, 100) {
			all = append(all, f.Path)
			if f.NeverHere != want[f.Path] {
				t.Errorf("%s: NeverHere = %t, want %t", f.Path, f.NeverHere, want[f.Path])
			}
			if f.NeverHere && l.at(f.Path).MovedTo == 0 {
				t.Errorf("nobody learns where %s has gone", f.Path)
			}
		}
	}
	if len(all) != 17 {
		t.Errorf("the catalog has %q", all)
	}

	var onTape []string
	l.must(l.TapePaths(t.Context(), 1, func(p catalog.TapePath) error { onTape = append(onTape, p.File.Path); return nil }))
	slices.Sort(onTape)
	onTape = slices.Compact(onTape)
	var lists []string
	for _, path := range all {
		if !want[path] {
			lists = append(lists, path)
		}
	}
	if slices.Sort(lists); !slices.Equal(onTape, lists) {
		t.Errorf("the manifest lists %q, want %q", onTape, lists)
	}

	// The summary of the tape follows, for files and for folders.
	entries := []string{"before/a=1", "before/b=2", "after/a=3", "after/b=4", "packed/a=5", "packed/b=6", "twin=7"}
	l.summarize(described(entries...)...)
	if got, want := l.onTape(1), "after/a after/b before/b packed/b twin"; got != want {
		t.Errorf("the summary of the tape has %q, want %q", got, want)
	}

	// When everything is gone from the NAS, only what can come back is "only on tape".
	l.nextScan()
	l.gone(l.at("before/b").ID, l.at("after/b").ID)
	var only []string
	for _, dir := range []string{"before", "after"} {
		l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			page, err := catalog.In(t.Context(), q).List(l.collection, dir, catalog.Listing{Filter: catalog.OnlyOnTape}, paging.Request{Limit: 10})
			for _, e := range page.Items {
				only = append(only, e.File.Path)
			}
			return err
		}))
	}
	if want := []string{"before/b", "after/a", "after/b"}; !slices.Equal(only, want) {
		t.Errorf("only on tape are %q, want %q", only, want)
	}
}

// The entry of a path stays what it was until the exporter is asked again, so the tape has to know
// by itself which of them it has. A folder that was moved as a whole before it was written has no
// tape, and one that was moved after that has.
func TestEntriesOfAPathThatWasLeftEarly(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("early/x/a", "a", 0), found("late/x/a", "b", 0), found("mixed/a", "c", 0), found("mixed/b", "d", 0))
	l.archive(1, "late/x/a", "b")
	l.summarize(described("early/x=1", "early/x/a=2", "late/x=3", "late/x/a=4", "mixed=5")...)
	l.nextScan()
	for from, text := range map[string]string{"early": "a", "late": "b"} {
		f := found(from+"/y/a", text, 0)
		f.MovedFrom = l.at(from + "/x/a").ID
		l.record(f)
	}
	f := found("else/c", "c", 0)
	f.MovedFrom = l.at("mixed/a").ID
	l.record(f)
	l.archive(1, "early/y/a", "a")
	l.archive(2, "else/c", "c") // and the folder it has left is on another tape
	l.archive(1, "mixed/b", "d")
	if got, want := l.onTape(1), "late/x late/x/a mixed"; got != want {
		t.Errorf("the summary of the tape has %q, want %q", got, want)
	}
	if got := l.onTape(2); got != "" {
		t.Errorf("the summary of the second tape has %q", got)
	}
	// The next answer does not keep them either.
	l.summarize()
	l.wantEntries("later", "late/x=3(kept) late/x/a=4(kept)")
}

// A folder that was renamed before a tape had anything of it is not lost, as long as its files are
// somewhere. The random steps compare the numbers with the files.
func TestAFolderSaysWhatWasMoved(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	want := func(when, path string, moved, gone int64, to string) {
		t.Helper()
		l.checkTotals(true)
		folder, err := l.Folder(t.Context(), l.collection, path)
		l.must(err)
		if folder.Moved != moved || folder.Gone != gone {
			t.Errorf("%s: %d files of %s were moved and %d are gone, want %d and %d", when, folder.Moved, path, folder.Gone, moved, gone)
		}
		l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			got, err := catalog.In(t.Context(), q).WentTo(folder)
			if got != to {
				t.Errorf("%s: %s went to %q, want %q", when, path, got, to)
			}
			return err
		}))
	}
	move := func(from, to, text string) {
		t.Helper()
		l.nextScan()
		f := found(to, text, 0)
		f.MovedFrom = l.at(from).ID
		l.record(f)
	}
	l.record(found("old/in/a", "a", 0), found("old/in/b", "b", 0))
	want("at first", "old", 0, 0, "")
	move("old/in/a", "new/in/a", "a")
	want("a part was moved", "old", 1, 1, "")
	move("old/in/b", "new/in/b", "b")
	want("all of it was moved", "old", 2, 2, "new/in/a")
	move("new/in/a", "third/a", "a")
	want("it was moved again", "old", 2, 2, "third/a")
	want("it was moved again", "new", 1, 1, "")
	l.gone(l.at("third/a").ID)
	want("one is nowhere any more", "old", 1, 2, "")
	l.record(found("else/copy", "a", 0))
	want("the content comes back at another path", "old", 2, 2, "third/a")
	l.archive(1, "else/copy", "a")
	l.gone(l.at("else/copy").ID)
	want("only a tape has it", "old", 2, 2, "third/a")
	l.setReadable(1, false)
	want("the tape is lost", "old", 1, 2, "")
	l.record(found("old/in/b", "b", 0))
	want("one is back", "old", 0, 1, "")
}

// A tape has the first version of changed/a only under the path of another file. When the file is
// empty now and is written, the folder must not count the first version once more.
func TestAnEmptyFileCountsNothingTwice(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("other/a", "old", 0), found("changed/a", "old", 0))
	l.archive(1, "other/a", "old")
	l.record(found("changed/a", "", 1), found("other/b", "", 0))
	id := l.write(2, "changed/a", "")
	l.checkTotals(true)
	l.must(l.Forget(t.Context(), []int64{id}))
	l.checkTotals(true)
}

// Whatever happens to files: what a tape has can come back from at least one path, and the queries
// agree with NeverHere.
func TestNothingOnATapeIsHidden(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	r := rand.New(rand.NewPCG(1, 2))
	var paths []string
	for step := range 150 {
		l.nextScan()
		path, text := fmt.Sprintf("%c/%d", 'a'+r.IntN(4), r.IntN(6)), strings.Repeat("x", r.IntN(12))
		if len(paths) == 0 || r.IntN(5) == 0 {
			l.record(found(path, text, step))
			paths = append(paths, path)
			continue
		}
		f := l.at(paths[r.IntN(len(paths))])
		if f.NAS != catalog.Present {
			continue
		}
		switch r.IntN(5) {
		case 0, 1:
			if path != f.Path {
				moved := catalog.Found{Path: path, Size: f.Size, ModTime: f.ModTime, SHA256: f.SHA256, MovedFrom: f.ID}
				l.record(moved)
				paths = append(paths, path)
			}
		case 2, 3:
			if f.TapeStatus(false) == catalog.Waiting { // jobs write nothing else
				l.archive(int64(1+r.IntN(4)), f.Path, strings.Repeat("x", int(f.Size)))
			}
		case 4:
			l.gone(f.ID)
		}
	}
	can, there, hidden := map[catalog.SHA256]bool{}, map[catalog.SHA256]string{}, 0
	for _, f := range l.checkTotals(false) {
		on := false
		for _, v := range f.Versions {
			if len(v.Locations) > 0 {
				on = true
				there[*v.SHA256] = f.Path
				can[*v.SHA256] = can[*v.SHA256] || !f.NeverHere
			}
		}
		if f.NeverHere && on {
			hidden++
		}
		l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			said, err := q.FileIsOnTape(t.Context(), f.ID)
			if (said != 0) != (on && !f.NeverHere) {
				t.Errorf("%s: the query says %d, and the file has versions on a tape: %t, was never here: %t", f.Path, said, on, f.NeverHere)
			}
			return err
		}))
	}
	for hash, path := range there {
		if !can[hash] {
			t.Errorf("a tape has the content of %s, and no path brings it back", path)
		}
	}
	if hidden == 0 {
		t.Error("no file was moved before a tape had it, so this has tested nothing")
	}
}

// checkMoved compares what is stored about folders and tapes with the files: of which of them a tape
// has the content, but not under their path.
func (l *library) checkMoved(folders []catalog.Folder, files []catalog.File) {
	t := l.t
	t.Helper()
	type place struct {
		folder string
		tape   int64
	}
	want := map[place]catalog.Amount{}
	for _, f := range files {
		if f.NeverHere {
			continue
		}
		seen := map[catalog.SHA256]bool{}
		for _, v := range f.Versions {
			if v.SHA256 == nil || v.Size == 0 || seen[*v.SHA256] {
				continue
			}
			seen[*v.SHA256] = true
			here, has := map[int64]bool{}, map[int64]int64{}
			for _, at := range v.Locations {
				here[at.Tape] = here[at.Tape] || at.WrittenAs == f.ID
				has[at.Tape] = min(v.Size, has[at.Tape]+at.Size)
			}
			for tape, bytes := range has {
				for folder := path.Dir(f.Path); !here[tape]; folder = path.Dir(folder) {
					at := place{strings.TrimPrefix(folder, "."), tape}
					sum := want[at]
					sum.Add(catalog.Amount{Files: 1, Bytes: bytes})
					if want[at] = sum; at.folder == "" {
						break
					}
				}
			}
		}
	}
	paths, ids := map[int64]string{}, []int64{}
	for _, f := range folders {
		paths[f.ID], ids = f.Path, append(ids, f.ID)
	}
	got := map[place]catalog.Amount{}
	l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
		rows, err := q.ListMovedTapesIn(t.Context(), ids)
		for _, r := range rows {
			got[place{paths[r.DirID], r.TapeID}] = catalog.Amount{Files: r.Files, Bytes: r.Bytes}
		}
		return err
	}))
	if !maps.Equal(got, want) {
		t.Errorf("of files that were written elsewhere, the folders have %+v, want %+v", got, want)
	}
	if n := storetest.Rows(t, l.store, "moved_tape_changes"); n != 0 {
		t.Errorf("%d changes are left", n)
	}
}
