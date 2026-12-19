package catalog_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// A tape can get a file between the search and the change.
func TestMisplacedFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	in := func(item, path string) catalog.Found {
		f := found(path, path, 0)
		f.Item = item
		return f
	}
	l.record(in("g/a", "g/a/1"), in("g/a", "g/a/2"), in("g/b", "g/b/1"), in("g/b", "g/b/2"), found("g/c/1", "none", 0))
	misplaced := func(folder string, item int64) (files []catalog.Misplaced) {
		t.Helper()
		l.change(func(tx catalog.Tx) error {
			at, err := tx.ItemFolderAt(l.collection, folder)
			l.must(err)
			files, err = tx.Misplaced(at.ID, item, "", 10)
			return err
		})
		return files
	}
	a, c := misplaced("g/a", 0), misplaced("g/c", 0)
	if len(a) != 2 || a[0].Name != "1" || a[0].Item != l.at("g/a/1").Item || len(c) != 1 || c[0].Item != 0 {
		t.Fatalf("misplaced are %+v and %+v", a, c)
	}
	written, old := l.at("g/b/1").Item, l.at("g/a/1").Item
	b := misplaced("g/b", 0)
	l.archive(1, "g/b/1", "g/b/1")
	if again := misplaced("g/b", 0); len(b) != 2 || len(again) != 0 {
		t.Errorf("misplaced are %+v, and after one was written %+v", b, again)
	}
	l.change(func(tx catalog.Tx) error { return tx.PutIntoItems(l.collection, append(append(a, b...), c...), false) })
	if l.at("g/b/1").Item != written || l.at("g/b/2").Item != written {
		t.Error("files of an item on tape have another item")
	}
	for _, path := range []string{"g/a/1", "g/a/2", "g/c/1"} {
		if item, err := l.Item(t.Context(), l.at(path).Item); err != nil || item.Path != path || item.Files != 1 {
			t.Errorf("%s is in %+v, %v", path, item, err)
		}
	}
	if item, err := l.Item(t.Context(), old); err == nil {
		t.Errorf("the empty item %+v is still there", item)
	}
	if s, err := l.Statistics(t.Context(), l.collection); err != nil || s.Items != 4 {
		t.Errorf("%d items, %v, want 4", s.Items, err)
	}
}

// Only what still waits, and what is still the same file, counts.
func TestUnverified(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	in := func(item, path, text string) catalog.Found {
		f := found(path, text, 0)
		f.Item = item
		return f
	}
	l.record(in("g/a", "g/a/one", "1"), in("g/a", "g/a/two", "22"), in("g/a", "g/a/three", "333"), in("g/b", "g/b/one", "4444"), in("g/b", "g/b/two", "55555"), in("g/c", "g/c/one", "666666"))
	want := func(when string, a, b catalog.Amount) {
		t.Helper()
		l.read(func(tx catalog.Tx) error {
			items, err := tx.Unverified(1)
			if items[l.at("g/a/one").Item] != a || items[l.at("g/b/one").Item] != b || items[l.at("g/c/one").Item] != (catalog.Amount{}) {
				t.Errorf("%s: %v, want %v and %v", when, items, a, b)
			}
			return err
		})
	}
	want("before", catalog.Amount{}, catalog.Amount{})
	pack := catalog.WrittenPack{Item: l.at("g/a/one").Item, Members: []catalog.PackMember{
		{WrittenContent: content(l.at("g/a/one"), "1"), Offset: 512}, {WrittenContent: content(l.at("g/a/two"), "22"), Offset: 1536},
	}}
	packed := l.put(1, catalog.Written{Size: 4096, Pack: &pack})
	large := l.write(1, "g/b/one", "4444")
	l.write(1, "g/b/two", "55555")
	l.write(2, "g/c/one", "666666") // on another tape
	want("after a job was cancelled", catalog.Amount{Files: 2, Bytes: 3}, catalog.Amount{Files: 2, Bytes: 9})
	l.verified(large)
	want("after one file was read back", catalog.Amount{Files: 2, Bytes: 3}, catalog.Amount{Files: 1, Bytes: 5})
	l.archive(2, "g/a/one", "1")
	want("after another tape has one", catalog.Amount{Files: 1, Bytes: 2}, catalog.Amount{Files: 1, Bytes: 5})
	l.record(in("g/b", "g/b/two", "another"))
	want("after a file has changed", catalog.Amount{Files: 1, Bytes: 2}, catalog.Amount{})
	l.gone(l.at("g/a/two").ID)
	want("after a file was deleted", catalog.Amount{}, catalog.Amount{})
	l.verified(packed)
}
