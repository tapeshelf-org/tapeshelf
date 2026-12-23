package catalog_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
)

// A new catalog has the patterns of names that docs/product.md names, and keeps the order
// of a list that replaces them.
func TestPatternsAreKept(t *testing.T) {
	t.Parallel()
	l := newLibraryWithoutTapes(t)
	patterns := func() []string {
		t.Helper()
		var list []string
		l.change(func(tx catalog.Tx) (err error) {
			list, err = tx.Patterns()
			return err
		})
		return list
	}
	want := []string{
		"node_modules/", ".cache/", ".Trash*/", "*.tmp", "Thumbs.db", ".DS_Store",
		"@Recycle/", "@Recently-Snapshot/", ".@__thumb/", "#recycle/", "#snapshot/", "@eaDir/", "@tmp/", ".zfs/", ".recycle/", ".Recycle.Bin/",
		"$RECYCLE.BIN/", "System Volume Information/", ".Spotlight-V100/", ".fseventsd/", ".TemporaryItems/", "lost+found/",
	}
	if got := patterns(); !slices.Equal(got, want) {
		t.Errorf("a new catalog has %q, want %q", got, want)
	}
	for _, list := range [][]string{{"z/", "*.iso", "a"}, {}, {"*.tmp"}} {
		l.change(func(tx catalog.Tx) error { return tx.SetPatterns(list) })
		if got := patterns(); !slices.Equal(got, list) {
			t.Errorf("after %q, the list is %q", list, got)
		}
	}
}

// LeaveFiles takes single files out of the collection as Leave takes folders: what a tape has
// stays, as the version that the tape has, and is left; the rest is forgotten. Only the files
// that are asked for, of that collection and with a name that the function leaves, change.
func TestLeaveFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	other := l.addCollection("other")
	l.record(
		found("a/x.tmp", "tmp", 0), found("a/y.tmp", "written", 0), found("a/z.tmp", "changed", 0),
		found("a/keep", "keep", 0), found("a/asked.txt", "asked", 0),
	)
	l.archive(1, "a/y.tmp", "written")
	l.archive(1, "a/z.tmp", "changed")
	l.record(found("a/z.tmp", "newer", 1))
	ids := []int64{l.at("a/x.tmp").ID, l.at("a/y.tmp").ID, l.at("a/z.tmp").ID, l.at("a/asked.txt").ID}

	var n int
	l.change(func(tx catalog.Tx) (err error) {
		if n, err = tx.LeaveFiles(other, ids, func(string) bool { return true }); err != nil || n != 0 {
			t.Errorf("another collection took %d files, %v", n, err)
		}
		n, err = tx.LeaveFiles(l.collection, ids, func(name string) bool { return strings.HasSuffix(name, ".tmp") })
		return err
	})
	if n != 3 {
		t.Errorf("%d files were taken, want 3", n)
	}
	var got []string
	for _, f := range l.checkTotals(true) {
		got = append(got, f.Path+" "+string(f.NAS))
	}
	slices.Sort(got)
	if want := []string{"a/asked.txt present", "a/keep present", "a/y.tmp left", "a/z.tmp left"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if f := l.at("a/z.tmp"); f.Size != int64(len("changed")) {
		t.Errorf("the changed file has %+v, want the version that the tape has", f)
	}

	// They come back as files that come back to a folder.
	l.nextScan()
	changes := l.record(found("a/x.tmp", "tmp", 0), found("a/y.tmp", "written", 0), found("a/z.tmp", "newer", 1))
	if changes.New != 1 || changes.Returned != 1 || changes.Changed != 1 {
		t.Errorf("changes = %+v", changes)
	}
	l.checkTotals(true)
}
