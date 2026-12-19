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

func (l *library) onTape() (yes bool) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) (err error) {
		yes, err = tx.OnTape(l.collection)
		return err
	})
	return yes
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
	l.must(l.SetReadable(t.Context(), 2, false))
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
	if err != nil || s.Items != 2 || s.WaitingFiles != 1 {
		t.Errorf("statistics = %+v, %v; want the items a/one and b, and only b/stays waiting", s, err)
	}

	// The folder comes back. A scan sends everything that it finds.
	l.nextScan()
	changes := l.record(found("a/one/written", "written", 0), found("a/one/changed", "new", 1), found("a/one/never", "never", 0))
	if changes.Returned != 1 || changes.Changed != 1 || changes.New != 1 {
		t.Errorf("changes = %+v", changes)
	}
	l.checkTotals(true)
}

func TestOnTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/f", "one", 0))
	if l.onTape() {
		t.Error("something is on tape before anything was written")
	}
	id := l.write(1, "a/f", "one")
	if !l.onTape() {
		t.Error("what was not read back yet does not count")
	}
	l.verified(id)
	l.must(l.SetReadable(t.Context(), 1, false))
	l.gone(l.at("a/f").ID)
	if !l.onTape() {
		t.Error("what is lost and gone from the NAS does not count")
	}
	err := l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return catalog.In(t.Context(), q).Delete(l.collection) })
	if err == nil {
		t.Error("a collection with a file on a tape was deleted")
	}
	l.must(l.Forget(t.Context(), []int64{id}))
	if l.onTape() {
		t.Error("what was forgotten counts")
	}
}

// Delete must find everything, whatever happened before.
func TestDeleteLeavesNothing(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	written := l.randomSteps(40)
	l.must(l.Forget(t.Context(), written))
	l.change(func(tx catalog.Tx) error {
		_, err := tx.AddSource(l.collection, "games", true)
		return errors.Join(err, tx.Delete(l.collection))
	})
	for _, table := range []string{
		"collections", "folders", "dirs", "items", "files", "past_versions", "contents", "packs", "pack_members", "tape_files", "dir_tapes", "total_changes",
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
