package catalog_test

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// read does something in a transaction that reads.
func (l *library) read(do func(catalog.Tx) error) {
	l.t.Helper()
	ctx := l.t.Context()
	l.must(l.store.ReadTx(ctx, func(q *gen.Queries) error { return do(catalog.In(ctx, q)) }))
}

// checkGone compares the stored totals of what is gone with the files, for every scan
// from which they can begin.
func (l *library) checkGone(files []catalog.File) {
	l.t.Helper()
	l.read(func(t catalog.Tx) error {
		for since := range l.scan + 1 {
			var want catalog.GoneTotals
			for _, f := range files {
				one := catalog.Amount{Files: 1, Bytes: f.Size}
				switch {
				case f.ChangedBy <= since:
				case f.NAS == catalog.Moved:
					want.Moved.Add(one)
				case f.NAS == catalog.Deleted:
					want.Deleted.Add(one)
					if catalog.Copies(f.Size, f.Locations) == 0 {
						want.Unsaved.Add(one)
					}
				}
			}
			got, err := t.GoneSince(l.collection, since)
			if err != nil {
				return err
			}
			if got != want {
				l.t.Errorf("after scan %d, %+v are gone, want %+v", since, got, want)
			}
		}
		// What a move to new tapes keeps of what is gone: each file with a version that counts, unless
		// it was moved before anything was written under its path.
		var kept int64
		for _, f := range files {
			if keptByMove(f) {
				kept++
			}
		}
		if got, err := t.GoneOnTape(l.collection); err != nil || got != kept {
			l.t.Errorf("%d, %v files are gone and on a tape that counts, want %d", got, err, kept)
		}
		// The triggers keep that number; the query counts the files.
		if got, err := t.CountGoneOnTape(l.collection); err != nil || got != kept {
			l.t.Errorf("the query counts %d, %v files that are gone and on a tape that counts, want %d", got, err, kept)
		}
		return nil
	})
}

// keptByMove says whether a move to new tapes keeps a file that is gone from the NAS: it has a
// version that counts, and was not moved before anything was written under its path.
func keptByMove(f catalog.File) bool {
	return f.NAS != catalog.Present && !f.NeverHere && slices.ContainsFunc(f.Versions, func(v catalog.Version) bool { return catalog.Copies(v.Size, v.Locations) > 0 })
}

// checkChanges compares the list of changes with the files, in pages of any size, for
// all folders and for some.
func (l *library) checkChanges(files []catalog.File) {
	l.t.Helper()
	const since = 3
	kindOf := func(f catalog.File) catalog.ChangeKind {
		switch {
		case f.NAS == catalog.Present && f.TapeStatus(false) == catalog.Waiting:
			return catalog.NewOrChanged
		case f.NAS == catalog.Moved && f.ChangedBy > since:
			return catalog.MovedAway
		case f.NAS == catalog.Deleted && f.ChangedBy > since:
			return catalog.Gone
		}
		return ""
	}
	for _, folder := range []string{"", "a", "b/c", "nothing"} {
		l.checkWaitingFolders(files, folder)
		var want []int64
		for _, kind := range catalog.ChangeKinds {
			var some []catalog.File
			for _, f := range files { // they are in the order of the folders
				if kindOf(f) == kind && (folder == "" || strings.HasPrefix(f.Path, folder+"/")) {
					some = append(some, f)
				}
			}
			if kind != catalog.NewOrChanged {
				slices.SortFunc(some, func(a, b catalog.File) int {
					return cmp.Or(cmp.Compare(b.ChangedBy, a.ChangedBy), cmp.Compare(a.ID, b.ID))
				})
			}
			for _, f := range some {
				want = append(want, f.ID)
			}
		}
		for _, limit := range []int{1, 3, 1000} {
			var got []int64
			for _, f := range l.changes([]catalog.ChangesIn{{Collection: l.collection, Since: since}}, folder, catalog.ChangeKinds, limit) {
				got = append(got, f.ID)
				if f.Kind != kindOf(f.File) {
					l.t.Errorf("%s is %q in the list, want %q", f.Path, f.Kind, kindOf(f.File))
				}
			}
			if !slices.Equal(got, want) {
				l.t.Errorf("the changes in %q, %d in a page, are %v, want %v", folder, limit, got, want)
			}
		}
	}
}

// checkWaitingFolders compares the folders where something waits with the files.
func (l *library) checkWaitingFolders(files []catalog.File, folder string) {
	l.t.Helper()
	want := map[string]catalog.Amount{}
	prefix := ""
	if folder != "" {
		prefix = folder + "/"
	}
	for _, f := range files {
		rest, in := strings.CutPrefix(f.Path, prefix)
		name, _, deeper := strings.Cut(rest, "/")
		if in && deeper && f.NAS == catalog.Present && f.TapeStatus(false) == catalog.Waiting {
			sum := want[prefix+name]
			sum.Add(catalog.Amount{Files: 1, Bytes: f.Size})
			want[prefix+name] = sum
		}
	}
	l.read(func(t catalog.Tx) error {
		folders, err := t.WaitingFolders(l.collection, folder)
		got := map[string]catalog.Amount{}
		for _, f := range folders {
			got[f.Path] = catalog.Amount{Files: f.WaitingFiles, Bytes: f.WaitingBytes}
		}
		if !maps.Equal(got, want) || len(got) != len(folders) {
			l.t.Errorf("in %q, %v wait, want %v", folder, got, want)
		}
		return err
	})
}

func (l *library) changes(in []catalog.ChangesIn, folder string, kinds []catalog.ChangeKind, limit int) []catalog.ChangedFile {
	l.t.Helper()
	return catalogtest.All(l.t, limit, func(p paging.Request) (page paging.Page[catalog.ChangedFile], err error) {
		l.read(func(t catalog.Tx) error {
			page, err = t.ChangedFiles(in, folder, kinds, p)
			return err
		})
		return page, err
	})
}

// Two collections have changes that the same scans found.
func TestChangesOfSeveralCollections(t *testing.T) {
	t.Parallel()
	l := newLibraryWithoutTapes(t)
	first, second := l.collection, l.addCollection("second")
	for _, l.collection = range []int64{first, second} {
		l.record(found("a/1", "one", 0), found("a/2", "two", 0), found("ab/3", "three", 0))
	}
	l.nextScan()
	for _, l.collection = range []int64{first, second} {
		l.gone(l.at("a/1").ID, l.at("ab/3").ID)
	}
	both := []catalog.ChangesIn{{Collection: first}, {Collection: second}}
	for _, c := range []struct {
		name   string
		in     []catalog.ChangesIn
		folder string
		want   string
	}{
		{"both", both, "", "1 a/2, 2 a/2, 1 a/1, 1 ab/3, 2 a/1, 2 ab/3"},
		{"both in a folder", both, "a", "1 a/2, 2 a/2, 1 a/1, 2 a/1"},
		{"one", both[1:], "", "2 a/2, 2 a/1, 2 ab/3"},
		{"one was written since", []catalog.ChangesIn{{Collection: first, Since: l.scan}, {Collection: second}}, "", "1 a/2, 2 a/2, 2 a/1, 2 ab/3"},
		{"none", nil, "", ""},
	} {
		for limit := 1; limit < 8; limit++ {
			var got []string
			for _, f := range l.changes(c.in, c.folder, catalog.ChangeKinds, limit) {
				name := "1 "
				if f.Collection == second {
					name = "2 "
				}
				got = append(got, name+f.Path)
			}
			if text := strings.Join(got, ", "); text != c.want {
				t.Errorf("%s, %d in a page: %s, want %s", c.name, limit, text, c.want)
			}
		}
	}
}

func TestACursorIsForOneListOfChanges(t *testing.T) {
	t.Parallel()
	l := newLibraryWithoutTapes(t)
	l.record(found("a/1", "one", 0), found("a/2", "two", 0))
	in := []catalog.ChangesIn{{Collection: l.collection}}
	l.read(func(tx catalog.Tx) error {
		page, err := tx.ChangedFiles(in, "a", catalog.ChangeKinds, paging.Request{Limit: 1})
		if err != nil || page.Next == "" {
			t.Fatalf("%+v, %v", page, err)
		}
		next := paging.Request{Limit: 1, Cursor: page.Next}
		for name, list := range map[string]func() error{
			"folder": func() error { _, err := tx.ChangedFiles(in, "", catalog.ChangeKinds, next); return err },
			"kind":   func() error { _, err := tx.ChangedFiles(in, "a", catalog.ChangeKinds[:1], next); return err },
		} {
			if f, ok := errors.AsType[*fault.Error](list()); !ok || f.Code != fault.BadRequest {
				t.Errorf("with another %s: %v", name, f)
			}
		}
		return nil
	})
}

func TestLastScanBefore(t *testing.T) {
	t.Parallel()
	l := newLibraryWithoutTapes(t) // with scan 1
	at := func(minutes int) time.Time { return catalogtest.Now.Add(time.Duration(minutes) * time.Minute) }
	l.must(l.FinishScan(t.Context(), 1, at(10), nil))
	l.nextScan()
	l.must(l.FinishScan(t.Context(), 2, at(20), nil))
	l.nextScan() // 3 has not ended
	l.read(func(tx catalog.Tx) error {
		for minutes, want := range map[int]int64{5: 0, 10: 0, 11: 1, 20: 1, 21: 2, 100: 2} {
			if got, err := tx.LastScanBefore(at(minutes)); err != nil || got != want {
				t.Errorf("before minute %d, the last scan is %d, %v, want %d", minutes, got, err, want)
			}
		}
		return nil
	})
}
