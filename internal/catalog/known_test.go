package catalog_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
)

func TestKnownFiles(t *testing.T) {
	l := newLibrary(t)
	l.record(found("games/b", "one", 0), unread(found("games/B", "two", 1)), found("games/a/x", "three", 0), found("games/é", "", 0), found("games/gone", "four", 0))
	l.gone(l.at("games/gone").ID)
	games, err := l.FindFolder(t.Context(), l.collection, "games")
	if err != nil || games.Name != "games" || games.Files != 4 {
		t.Fatalf("the folder is %+v, %v", games, err)
	}

	// Two at a time, in the order of the bytes.
	var names []string
	after := ""
	for {
		page, err := l.KnownFiles(t.Context(), games.ID, after, 2)
		l.must(err)
		for _, f := range page {
			names = append(names, fmt.Sprintf("%s %d %t %t", f.Path, f.Size, f.Present, f.Content != 0))
		}
		if len(page) < 2 {
			break
		}
		after = page[1].Path
	}
	if want := []string{"B 3 true false", "b 3 true true", "gone 4 false true", "é 0 true true"}; !slices.Equal(names, want) {
		t.Errorf("the files are %q, want %q", names, want)
	}
	page, err := l.KnownFiles(t.Context(), games.ID, "", 1)
	l.must(err)
	if at := catalogtest.Now.Add(time.Minute); !page[0].SameTime(at) || page[0].SameTime(at.Add(time.Nanosecond)) || !page[0].ModTime().Equal(at) {
		t.Errorf("the time is %v", page[0].ModTime())
	}

	inside, err := l.KnownFolders(t.Context(), games.ID)
	if err != nil || len(inside) != 1 || inside[0].Name != "a" || inside[0].Files != 1 {
		t.Errorf("the folders are %+v, %v", inside, err)
	}
	if none, err := l.FindFolder(t.Context(), l.collection, "games/none"); err != nil || none != (catalog.KnownFolder{}) {
		t.Errorf("a folder that does not exist: %+v, %v", none, err)
	}
}

func TestUnread(t *testing.T) {
	l := newLibrary(t)
	var all []catalog.Found
	for i := range 23 {
		f := found(fmt.Sprintf("%d/%d", i%4, i), strings.Repeat("x", i), 0)
		if i%3 != 0 {
			f = unread(f)
		}
		all = append(all, f)
	}
	l.record(all...)
	l.gone(l.at("1/1").ID) // unread, but not there
	var paths []string
	var last catalog.Known
	for {
		page, err := l.Unread(t.Context(), last, 4)
		l.must(err)
		for _, f := range page {
			if f.Collection != l.collection || f.Content != 0 || !f.Present {
				t.Errorf("the file is %+v", f)
			}
			paths = append(paths, f.Path)
		}
		if len(page) < 4 {
			break
		}
		last = page[3]
	}
	want := []string{}
	var bytes int64
	for _, f := range all {
		if f.SHA256 == nil && f.Path != "1/1" {
			want = append(want, f.Path)
			bytes += f.Size
		}
	}
	slices.Sort(paths)
	slices.Sort(want)
	if !slices.Equal(paths, want) {
		t.Errorf("unread are %q, want %q", paths, want)
	}
	if files, size, err := l.CountUnread(t.Context()); err != nil || files != int64(len(want)) || size != bytes {
		t.Errorf("%d files with %d bytes, %v, want %d with %d", files, size, err, len(want), bytes)
	}
}

func TestWithContent(t *testing.T) {
	l := newLibrary(t)
	l.record(found("a", "same", 0), found("b/c", "same", 0), found("other", "other", 0))
	first, second := l.at("a"), l.at("b/c")
	l.gone(first.ID)
	known, err := l.KnownByID(t.Context(), []int64{first.ID, 999})
	if err != nil || len(known) != 1 || known[0].Path != "a" || known[0].Present {
		t.Fatalf("the file is %+v, %v", known, err)
	}
	same, err := l.WithContent(t.Context(), known[0].Content)
	if err != nil || len(same) != 2 || same[0].ID != first.ID || same[1].ID != second.ID || same[1].Path != "b/c" || same[1].ChangedBy != l.scan {
		t.Errorf("the files are %+v, %v", same, err)
	}
}

// The same bytes in two collections are two contents, but a file can move from one to
// the other.
func TestAMoveToAnotherCollection(t *testing.T) {
	l := newLibrary(t)
	l.record(found("a", "same", 0), found("b", "other", 0))
	a, b := l.at("a"), l.at("b")
	second := l.addCollection("second")
	l.nextScan()
	to := found("c", "same", 0)
	record := func(from int64) (catalog.Changes, error) {
		to.MovedFrom = from
		return l.RecordScan(t.Context(), catalog.Batch{Scan: l.scan, Collection: second, Found: []catalog.Found{to}})
	}
	if _, err := record(b.ID); err == nil {
		t.Error("a file moved to one with another content")
	}
	changes, err := record(a.ID)
	if want := (catalog.Changes{New: 1, Moved: 1}); err != nil || changes != want {
		t.Errorf("recorded %+v, %v, want %+v", changes, err, want)
	}
	known, err := l.KnownByID(t.Context(), []int64{a.ID})
	l.must(err)
	same, err := l.WithContent(t.Context(), known[0].Content)
	if err != nil || len(same) != 2 || same[0].ID != a.ID || same[1].Collection != second || same[1].Content == same[0].Content {
		t.Errorf("the files are %+v, %v", same, err)
	}
	if f := l.at("a"); f.NAS != catalog.Moved || f.MovedTo != same[1].ID {
		t.Errorf("the file is %+v", f)
	}
}

// It is the same condition as in the totals, whatever is kept for later.
func TestUnsaved(t *testing.T) {
	l := newLibrary(t)
	l.record(found("saved", "one", 0), found("lost", "two two", 0), found("never", "three", 0), unread(found("unread", "four four", 0)), found("written", "five", 0), found("gone", "six", 0))
	l.record(itself(found("never", "three", 0)))
	l.archive(1, "saved", "one")
	l.archive(2, "lost", "two two")
	l.setReadable(2, false)
	l.write(1, "written", "five")
	l.gone(l.at("gone").ID)
	l.choose(catalog.Choice{Later: true, Names: "never"})
	var ids []int64
	for _, path := range []string{"written", "unread", "gone", "never", "lost", "saved"} {
		ids = append(ids, l.at(path).ID)
	}
	files, err := l.Unsaved(t.Context(), append(ids, 999))
	l.must(err)
	var unsaved catalog.Amount
	for i, f := range files {
		if !f.Present || i > 0 && f.ID <= files[i-1].ID || f.Unsaved == (f.ID == l.at("saved").ID) || (f.Content == 0) != (f.ID == l.at("unread").ID) {
			t.Errorf("the file %d is %+v", i, f)
		}
		if f.Unsaved {
			unsaved.Add(catalog.Amount{Files: 1, Bytes: f.Size})
		}
	}
	s, err := l.Statistics(t.Context(), l.collection)
	if err != nil || len(files) != 5 || s.LaterFiles != 1 || unsaved != (catalog.Amount{Files: s.WaitingFiles + s.LaterFiles, Bytes: s.WaitingBytes + s.LaterBytes}) {
		t.Errorf("%d files, of which %+v are on no tape, but the totals are %+v, %v", len(files), unsaved, s, err)
	}
}

// Belongs is asked in the transaction that records the batch.
func TestWhatDoesNotBelongIsLeftOut(t *testing.T) {
	l := newLibrary(t)
	l.record(found("in/x", "one", 0), found("in/y", "two", 0))
	x, y := l.at("in/x"), l.at("in/y")
	batch := catalog.Batch{
		Scan: l.scan, Collection: l.collection, Gone: []int64{y.ID, 999},
		Found: []catalog.Found{
			found("in/new", "three", 0), found("out/new", "four", 0),
			{Path: "in/moved", Size: 3, ModTime: catalogtest.Now, SHA256: catalogtest.Hash("one"), MovedFrom: x.ID},
			// Neither has this content any more, or is in the catalog.
			{Path: "in/wrong", Size: 5, ModTime: catalogtest.Now, SHA256: catalogtest.Hash("other"), MovedFrom: x.ID},
			{Path: "in/none", Size: 5, ModTime: catalogtest.Now, SHA256: catalogtest.Hash("other"), MovedFrom: 999},
		},
	}
	if _, err := l.RecordScan(t.Context(), batch); err == nil {
		t.Error("a wrong batch is recorded without Belongs")
	}
	batch.Belongs = func(tx catalog.Tx) (catalog.Belongs, bool, error) {
		if _, err := tx.Sources(); err != nil {
			return nil, false, err
		}
		return func(folder string) (func(string) (string, error), error) {
			if folder != "in" {
				return nil, nil
			}
			return func(string) (string, error) { return "in", nil }, nil
		}, false, nil
	}
	changes, err := l.RecordScan(t.Context(), batch)
	if want := (catalog.Changes{New: 4, Moved: 1, Gone: 1}); err != nil || changes != want {
		t.Errorf("recorded %+v, %v, want %+v", changes, err, want)
	}
	if folder, err := l.FindFolder(t.Context(), l.collection, "out"); err != nil || folder.ID != 0 {
		t.Errorf("the folder outside is %+v, %v", folder, err)
	}
}

func TestLastScans(t *testing.T) {
	l := newLibrary(t)
	l.must(l.SetScanResult(t.Context(), l.scan, `{"result":"complete"}`))
	l.must(l.FinishScan(t.Context(), l.scan, catalogtest.Now.Add(time.Hour), nil))
	l.nextScan()
	scans, err := l.LastScans(t.Context(), 5)
	if err != nil || len(scans) != 2 || scans[0].ID != l.scan || scans[0].FinishedAt != nil || scans[0].Result != "" ||
		!scans[1].FinishedAt.Equal(catalogtest.Now.Add(time.Hour)) || scans[1].Result != `{"result":"complete"}` {
		t.Errorf("the scans are %+v, %v", scans, err)
	}
	if scans, err = l.LastScans(t.Context(), 1); err != nil || len(scans) != 1 {
		t.Errorf("one scan is %+v, %v", scans, err)
	}
}

func TestScannedMounts(t *testing.T) {
	l := newLibrary(t)
	l.must(l.SetScannedMount(t.Context(), "games", "a"))
	l.must(l.SetScannedMount(t.Context(), "", "b"))
	l.must(l.SetScannedMount(t.Context(), "games", "c"))
	if got, err := l.ScannedMounts(t.Context()); err != nil || !reflect.DeepEqual(got, map[string]string{"games": "c", "": "b"}) {
		t.Errorf("the mounts are %v, %v", got, err)
	}
	l.must(l.SetScannedMount(t.Context(), "games", ""))
	if got, err := l.ScannedMounts(t.Context()); err != nil || len(got) != 1 {
		t.Errorf("the mounts are %v, %v", got, err)
	}
}

func TestFolderStats(t *testing.T) {
	l := newLibrary(t)
	stats := []catalog.FolderStats{
		{Amount: catalog.Amount{Files: 3, Bytes: 30}},
		{Path: "a", Amount: catalog.Amount{Files: 2, Bytes: 20}},
		{Path: "a/b", Amount: catalog.Amount{Files: 1, Bytes: 10}, FolderDetails: catalog.FolderDetails{
			Newest: 7, Kinds: map[string]catalog.Amount{".jpg": {Files: 1, Bytes: 10}},
		}},
	}
	stats[2].Ages[4], stats[2].Sizes[1] = catalog.Amount{Files: 1}, catalog.Amount{Bytes: 1}
	l.must(l.SetFolderStats(t.Context(), l.scan, stats, nil))
	got, err := l.FolderStats(t.Context())
	for i := range stats {
		stats[i].ScannedAt = catalogtest.Now
	}
	if err != nil || len(got) != 3 || !got[0].ScannedAt.Equal(catalogtest.Now) {
		t.Fatalf("the statistics are %+v, %v", got, err)
	}
	for i := range got {
		got[i].ScannedAt = catalogtest.Now
	}
	if !reflect.DeepEqual(got, stats) {
		t.Errorf("the statistics are\n%+v, want\n%+v", got, stats)
	}

	l.record(found("a/b/deep/x", "one", 0), found("a/b/old/y", "two", 0))
	l.gone(l.at("a/b/old/y").ID)
	for _, c := range []struct {
		folder     string
		collection int64
		want       map[string]catalog.Amount
	}{
		{"a", 0, map[string]catalog.Amount{"b": {Files: 1, Bytes: 10}}},
		{"a/b", 0, map[string]catalog.Amount{}},
		{"a/b", l.collection, map[string]catalog.Amount{"deep": {Files: 1, Bytes: 3}, "old": {}}}, // without statistics, from the collection
		{"none", l.collection, map[string]catalog.Amount{}},
	} {
		l.change(func(tx catalog.Tx) error {
			got, err := tx.FolderAmounts(c.folder, c.collection)
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("in %s: %v, want %v", c.folder, got, c.want)
			}
			return err
		})
	}

	l.must(l.SetFolderStats(t.Context(), l.scan, nil, []string{"a/b", "a"}))
	if got, err := l.FolderStats(t.Context()); err != nil || len(got) != 1 {
		t.Errorf("after two were forgotten: %+v, %v", got, err)
	}
}
