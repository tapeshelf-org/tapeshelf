package catalog_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// change runs a transaction like those of the package collection.
func (l *library) change(do func(catalog.Tx) error) {
	l.t.Helper()
	l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) error { return do(catalog.In(l.t.Context(), q)) }))
}

// leave takes a folder with everything below it out of the collection.
func (l *library) leave(path string) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) error {
		tree, err := tx.FolderTree(l.collection, path)
		var ids []int64
		for _, f := range tree {
			ids = append(ids, f.ID)
		}
		return errors.Join(err, tx.Leave(ids))
	})
}

func TestLeave(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	in := func(item string, f catalog.Found) catalog.Found {
		f.Item = item
		return f
	}
	l.record(
		in("a/one", found("a/one/written", "written", 0)),
		in("a/one", found("a/one/changed", "old", 0)),
		in("a/one", found("a/one/never", "never", 0)),
		in("a/two", found("a/two/never", "other", 0)),
		in("b", found("b/stays", "stays", 0)),
		found("a/lost", "lost", 0),
		found("a/unverified", "unverified", 0),
		found("a/gone", "gone", 0),
		found("b/duplicate", "written", 0),
	)
	l.archive(1, "a/one/written", "written")
	l.archive(1, "a/one/changed", "old")
	l.archive(2, "a/lost", "lost")
	l.write(3, "a/unverified", "unverified")
	l.archive(1, "a/gone", "gone")
	l.setReadable(2, false)
	l.record(in("a/one", found("a/one/changed", "new", 1)))
	l.gone(l.at("a/gone").ID)
	// A file from b that was moved into a, where no tape has it.
	l.record(found("b/source", "moved", 0))
	moved := found("a/one/target", "moved", 0)
	moved.MovedFrom, moved.Item = l.at("b/source").ID, "a/one"
	l.record(moved)

	l.leave("a")

	var got []string
	for _, f := range l.checkTotals(true) {
		got = append(got, strings.Join([]string{f.Path, string(f.NAS), string(f.TapeStatus(false))}, " "))
	}
	slices.Sort(got)
	want := []string{
		"a/gone deleted only_copy",
		"a/lost left lost",
		"a/one/changed left only_copy",
		"a/one/written left on_tape", // b/duplicate still has the content
		"a/unverified left lost",
		"b/duplicate present on_tape",
		"b/source deleted lost",
		"b/stays present waiting",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if f := l.at("a/one/changed"); len(f.Versions) != 1 || f.Versions[0].N != 1 || f.Size != int64(len("old")) {
		t.Errorf("the changed file has %+v, want only the version that the tape has", f)
	}
	s, err := l.Statistics(t.Context(), l.collection)
	if err != nil || s.Items != 1 || s.WaitingFiles != 1 {
		t.Errorf("statistics = %+v, %v; want only the item b, because a/one has no files on the NAS, and only b/stays waiting", s, err)
	}

	// The folder comes back. A scan sends everything that it finds.
	l.nextScan()
	changes := l.record(found("a/one/written", "written", 0), found("a/one/changed", "new", 1), found("a/one/never", "never", 0))
	if changes.Returned != 1 || changes.Changed != 1 || changes.New != 1 {
		t.Errorf("changes = %+v", changes)
	}
	l.checkTotals(true)
}

func TestDeleteNeedsACollectionWithoutATape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	err := l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).Delete(l.collection) })
	if err == nil {
		t.Error("a collection with tapes was deleted")
	}
}

// Delete must find everything, whatever happened before.
func TestDeleteLeavesNothing(t *testing.T) {
	t.Parallel()
	l := newLibraryWithoutTapes(t)
	l.randomSteps(40, 4)
	l.change(func(tx catalog.Tx) error {
		_, err := tx.AddSource(l.collection, "games", true)
		return errors.Join(err, tx.Delete(l.collection))
	})
	for _, table := range []string{
		"collections", "folders", "dirs", "items", "files", "past_versions", "contents", "packs", "pack_members", "tape_files", "dir_tapes", "dir_moved_tapes", "shared_tapes", "total_changes", "moved_tape_changes", "gone_totals",
	} {
		if n := storetest.Rows(t, l.store, table); n != 0 {
			t.Errorf("%s has %d rows", table, n)
		}
	}
}

func TestDeleteTouchesNoOtherCollection(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/f", "one", 0), found("a/g", "two", 0))
	l.archive(1, "a/f", "one")
	mine := l.collection
	l.collection = l.addCollection("other")
	l.record(found("a/f", "one", 0))
	l.change(func(tx catalog.Tx) error { return tx.Delete(l.collection) })
	_, err := l.Statistics(context.WithoutCancel(t.Context()), l.collection)
	if missing, ok := errors.AsType[*fault.Error](err); !ok || missing.Code != fault.NotFound {
		t.Errorf("the deleted collection answers %v", err)
	}
	l.collection = mine
	if files := l.checkTotals(true); len(files) != 2 {
		t.Errorf("the other collection has %d files", len(files))
	}
}

// A move to new tapes keeps what is gone from the NAS only if a tape that counts has it: a lost tape
// and a file that was never written or not read back do not count, and neither does a file that was
// moved before anything was written under its path. An older version does.
func TestGoneOnTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	other := l.addCollection("films")
	paths := []string{"a/kept", "a/never", "a/lost", "a/old", "a/unverified", "b/here", "c/deep/kept", "e/early", "e/late"}
	var all []catalog.Found
	for _, path := range paths {
		all = append(all, found(path, path, 0))
	}
	l.record(all...)
	for _, path := range []string{"a/kept", "a/old", "b/here", "c/deep/kept", "e/late"} {
		l.archive(1, path, path)
	}
	l.archive(2, "a/lost", "a/lost")
	l.write(1, "a/unverified", "a/unverified")
	l.nextScan()
	early, late := found("f/early", "e/early", 0), found("f/late", "e/late", 0)
	early.MovedFrom, late.MovedFrom = l.at("e/early").ID, l.at("e/late").ID
	l.record(found("a/old", "a/old v2", 1), early, late)
	l.archive(1, "f/early", "e/early") // only under its new path
	var gone []int64
	for _, path := range []string{"a/kept", "a/never", "a/lost", "a/old", "a/unverified", "c/deep/kept"} {
		gone = append(gone, l.at(path).ID)
	}
	l.gone(gone...)
	want := func(when string, files int64) {
		t.Helper()
		l.read(func(tx catalog.Tx) error {
			if got, err := tx.GoneOnTape(l.collection); err != nil || got != files {
				t.Errorf("%s: %d, %v files are gone and on a tape that counts, want %d", when, got, err, files)
			}
			if got, err := tx.GoneOnTape(other); err != nil || got != 0 {
				t.Errorf("%s: the other collection has %d, %v", when, got, err)
			}
			return nil
		})
	}
	want("all tapes count", 5)
	l.setReadable(2, false)
	want("T2 is lost", 4)
	if s, err := l.Statistics(t.Context(), l.collection); err != nil || s.Gone != 8 {
		t.Errorf("%d, %v are gone, want 8", s.Gone, err)
	}
	l.checkTotals(true)
}
