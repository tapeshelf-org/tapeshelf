package catalog_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// list returns what is in a folder, such as "a/ b/ c.txt".
func (l *library) list(limit int, folder string, listing catalog.Listing) string {
	l.t.Helper()
	entries := catalogtest.All(l.t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
		return tx.List(l.collection, folder, listing, p)
	}))
	var names []string
	for _, e := range entries {
		if e.Folder != nil {
			names = append(names, e.Folder.Name+"/")
		} else {
			names = append(names, strings.TrimPrefix(e.File.Path, folder+"/"))
		}
	}
	return strings.Join(names, " ")
}

func (l *library) wantList(folder string, listing catalog.Listing, want string) {
	l.t.Helper()
	for _, limit := range []int{1, 2, 100} {
		if got := l.list(limit, folder, listing); got != want {
			l.t.Errorf("%q with %+v, %d on a page:\n got %s\nwant %s", folder, listing, limit, got, want)
		}
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	all := []catalog.Found{}
	for _, path := range []string{
		"a/waits", "a/safe", "a/deep/er/only", "a/deep/safe too", "a/never", "a/twice", "a/copy of twice", "a/moves", "b/waits", "c/d/never", "e/only lost", "Z/safe Z",
	} {
		f := unread(found(path, strings.TrimPrefix(path, "a/copy of "), 0))
		if strings.HasSuffix(path, "twice") {
			f = found(path, "twice", 0)
		}
		all = append(all, f)
	}
	all[0].Item, all[1].Item, all[11].Item = "a/waits", "a/safe", "Z"
	l.record(all...)
	for _, path := range []string{"a/safe", "a/deep/er/only", "a/deep/safe too", "Z/safe Z"} {
		l.archive(1, path, path)
	}
	l.archive(1, "a/twice", "twice")
	l.archive(1, "a/moves", "a/moves")
	l.archive(2, "e/only lost", "e/only lost")
	l.write(1, "b/waits", "b/waits") // not read back
	moved := found("f/moved", "a/moves", 0)
	moved.MovedFrom = l.at("a/moves").ID
	l.nextScan()
	l.record(moved)
	l.gone(l.at("a/deep/er/only").ID, l.at("a/never").ID, l.at("a/twice").ID, l.at("c/d/never").ID, l.at("e/only lost").ID)
	l.setReadable(2, false)

	tests := []struct {
		folder, want string
		catalog.Listing
	}{
		{folder: "", want: "Z/ a/ b/ c/ e/ f/"},
		{folder: "", want: "Z/ a/ b/ c/ e/ f/", Listing: catalog.Listing{OnlyFolders: true}},
		{folder: "a", want: "deep/ copy of twice moves never safe twice waits"},
		{folder: "a", want: "deep/", Listing: catalog.Listing{OnlyFolders: true}},
		{folder: "a/deep/er", want: "only"},
		// What was not read back does not count, and a lost tape neither.
		{folder: "", want: "a/ b/", Listing: catalog.Listing{Filter: catalog.NotOnTape}},
		{folder: "a", want: "waits", Listing: catalog.Listing{Filter: catalog.NotOnTape}},
		{folder: "b", want: "waits", Listing: catalog.Listing{Filter: catalog.NotOnTape}},
		// The NAS still has the content of a/twice, and of a/moves.
		{folder: "", want: "a/", Listing: catalog.Listing{Filter: catalog.OnlyOnTape}},
		{folder: "a", want: "deep/", Listing: catalog.Listing{Filter: catalog.OnlyOnTape}},
		{folder: "a/deep", want: "er/", Listing: catalog.Listing{Filter: catalog.OnlyOnTape}},
		{folder: "a/deep/er", want: "only", Listing: catalog.Listing{Filter: catalog.OnlyOnTape}},
		{folder: "e", want: "", Listing: catalog.Listing{Filter: catalog.OnlyOnTape}},
		{folder: "", want: "a/ c/ e/", Listing: catalog.Listing{Filter: catalog.DeletedFiles}},
		{folder: "a", want: "deep/ never twice", Listing: catalog.Listing{Filter: catalog.DeletedFiles}},
		{folder: "e", want: "only lost", Listing: catalog.Listing{Filter: catalog.DeletedFiles}},
		// A tape has what was written to it, also if it is lost. A file that was moved
		// later is where it was.
		{folder: "", want: "Z/ a/ b/", Listing: catalog.Listing{Tape: 1}},
		{folder: "a", want: "deep/ moves safe twice", Listing: catalog.Listing{Tape: 1}},
		{folder: "", want: "e/", Listing: catalog.Listing{Tape: 2}},
		{folder: "e", want: "only lost", Listing: catalog.Listing{Tape: 2}},
		{folder: "", want: "", Listing: catalog.Listing{Tape: 3}},
	}
	for _, tt := range tests {
		l.wantList(tt.folder, tt.Listing, tt.want)
	}

	// The tape has what was moved to f, and the copy of a/twice, under other paths.
	entries, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
		return tx.List(l.collection, "", catalog.Listing{}, p)
	})(paging.Request{Limit: 10})
	l.must(err)
	got := ""
	for _, e := range entries.Items {
		f := e.Folder
		got += fmt.Sprintf("%s %s files=%d waiting=%d gone=%d item=%t folders=%t tapes=%v\n", f.Name, f.Status(), f.Files, f.WaitingFiles, f.Gone, f.Item != 0, f.HasFolders, f.Tapes)
	}
	if want := `Z on_tape files=1 waiting=0 gone=0 item=true folders=false tapes=[{1 {1 8}}]
a waiting files=4 waiting=1 gone=4 item=false folders=true tapes=[{1 {6 52}}]
b waiting files=1 waiting=1 gone=0 item=false folders=false tapes=[{1 {1 7}}]
c gone files=0 waiting=0 gone=1 item=false folders=true tapes=[]
e gone files=0 waiting=0 gone=1 item=false folders=false tapes=[{2 {1 11}}]
f on_tape files=1 waiting=0 gone=0 item=false folders=false tapes=[{1 {1 7}}]
`; got != want {
		t.Errorf("the folders are\n%swant\n%s", got, want)
	}

	// The tapes of an item are the same as those of its folder. One that is a file has them too.
	ids := []int64{l.at("Z/safe Z").Item, l.at("a/safe").Item, l.at("a/waits").Item}
	l.change(func(tx catalog.Tx) error {
		tapes, err := tx.ItemTapes(ids)
		if got, want := fmt.Sprint(tapes[ids[0]], tapes[ids[1]], tapes[ids[2]]), "[{1 {1 8}}] [{1 {1 6}}] []"; got != want {
			t.Errorf("the tapes of the items are %s, want %s", got, want)
		}
		return err
	})

	// What is kept for later is not on tape either. The file in b is in no item, so it waits.
	l.choose(catalog.Choice{Later: true, Item: ids[2]})
	l.wantList("", catalog.Listing{Filter: catalog.NotOnTape}, "a/ b/")
	l.wantList("a", catalog.Listing{Filter: catalog.NotOnTape}, "waits")
	l.wantList("", catalog.Listing{Filter: catalog.KeptForLater}, "a/")
	l.wantList("a", catalog.Listing{Filter: catalog.KeptForLater}, "waits")
	l.wantList("b", catalog.Listing{Filter: catalog.KeptForLater}, "")
	l.record(unread(found("a/new", "new", 0)))
	l.wantList("a", catalog.Listing{Filter: catalog.NotOnTape}, "new waits")
	l.wantList("a", catalog.Listing{Filter: catalog.KeptForLater}, "waits")
}

func TestStatusOfAFolder(t *testing.T) {
	t.Parallel()
	for want, all := range map[catalog.FolderStatus][]catalog.Totals{
		catalog.SomeWaiting: {{Files: 1, WaitingFiles: 1}, {Files: 3, WaitingFiles: 1, LaterFiles: 1, Gone: 1}},
		catalog.SomeLater:   {{Files: 1, LaterFiles: 1}, {Files: 2, LaterFiles: 1, Gone: 1}},
		catalog.AllOnTape:   {{Files: 1}, {Files: 1, Gone: 1}},
		catalog.AllGone:     {{Gone: 1}, {}},
	} {
		for _, totals := range all {
			if got := totals.Status(); got != want {
				t.Errorf("%+v is %s, want %s", totals, got, want)
			}
		}
	}
}

// Files that do not match, and are in front of one that does, take several requests. None
// of them reads everything, and together they find it.
func TestAListReadsOnlyAPartAtOnce(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	var all []catalog.Found
	for i := range 5200 {
		all = append(all, unread(found(fmt.Sprintf("a/0/%04d", i), "", 0)))
	}
	all = append(all, unread(found("a/1/0000", "match", 0)))
	gone := make([]int64, len(all))
	for i := range gone {
		gone[i] = int64(i) + 1 // the numbers of the files in an empty catalog
	}
	for some := range slices.Chunk(all, 2000) {
		l.record(some...)
	}
	l.archive(1, "a/1/0000", "match")
	for some := range slices.Chunk(gone, 2000) {
		l.gone(some...)
	}
	for folder, want := range map[string]int{"": 2, "a": 2, "a/0": 2, "a/1": 1} {
		requests := 0
		entries := catalogtest.All(t, 100, func(p paging.Request) (paging.Page[catalog.Entry], error) {
			requests++
			return page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
				return tx.List(l.collection, folder, catalog.Listing{Filter: catalog.OnlyOnTape}, p)
			})(p)
		})
		if found := folder != "a/0"; (len(entries) == 1) != found || requests != want {
			t.Errorf("%q has %d entries after %d requests, want %d", folder, len(entries), requests, want)
		}
	}
}

// So does a tree of many folders with one file each.
func TestAListLooksIntoOnlySomeFoldersAtOnce(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	var all []catalog.Found
	for i := range 300 {
		all = append(all, unread(found(fmt.Sprintf("a/b/%03d/c/file", i), "", 0)))
	}
	l.record(all...)
	gone := make([]int64, len(all))
	for i := range gone {
		gone[i] = int64(i) + 1 // the numbers of the files in an empty catalog
	}
	l.gone(gone...)
	requests := 0
	if entries := catalogtest.All(t, 100, func(p paging.Request) (paging.Page[catalog.Entry], error) {
		requests++
		return page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
			return tx.List(l.collection, "", catalog.Listing{Filter: catalog.OnlyOnTape}, p)
		})(p)
	}); len(entries) != 0 || requests < 3 || requests > 8 {
		t.Errorf("there are %d entries after %d requests", len(entries), requests)
	}
}

func TestListWhileAScanRuns(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for _, path := range []string{"a/b/1", "a/d/1", "a/f/1", "a/b1", "a/d1", "a/f1"} {
		l.record(unread(found(path, "", 0)))
	}
	p := paging.Request{Limit: 1}
	var got []string
	for n := 0; ; n++ {
		result, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
			return tx.List(l.collection, "a", catalog.Listing{}, p)
		})(p)
		l.must(err)
		for _, e := range result.Items {
			if e.Folder != nil {
				got = append(got, e.Folder.Name+"/")
			} else {
				got = append(got, e.File.Path)
			}
		}
		if result.Next == "" {
			break
		}
		p.Cursor = result.Next
		switch n {
		case 0: // behind and before where the list is
			l.record(unread(found("a/a/1", "", 0)), unread(found("a/c/1", "", 0)))
		case 4: // after a/b1
			l.record(unread(found("a/a1", "", 0)), unread(found("a/e1", "", 0)))
			l.gone(l.at("a/b1").ID)
		}
	}
	if want := "b/ c/ d/ f/ a/b1 a/d1 a/e1 a/f1"; strings.Join(got, " ") != want {
		t.Errorf("got %s, want %s", strings.Join(got, " "), want)
	}
}

func TestListOfWhatDoesNotExist(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	list := func(collection int64, folder string, listing catalog.Listing, cursor string) (string, error) {
		result, err := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
			return tx.List(collection, folder, listing, p)
		})(paging.Request{Limit: 1, Cursor: cursor})
		return result.Next, err
	}
	l.wantList("", catalog.Listing{}, "") // nothing was scanned
	l.record(unread(found("a/1", "", 0)), unread(found("a/2", "", 0)))
	if _, err := list(1, "a/b", catalog.Listing{}, ""); codeOf(err) != fault.NotFound {
		t.Errorf("a folder that does not exist: %v", err)
	}
	next, err := list(1, "a", catalog.Listing{}, "")
	l.must(err)
	for _, listing := range []catalog.Listing{{Filter: catalog.NotOnTape}, {Tape: 1}, {OnlyFolders: true}} {
		if _, err := list(1, "a", listing, next); codeOf(err) != fault.BadRequest {
			t.Errorf("%+v accepts the cursor of another list: %v", listing, err)
		}
	}
}

func TestTapeEntriesOfAFolder(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("b/2", "two", 0)), unread(found("a/1", "one", 0)), unread(found("a b/3", "three", 0)), unread(found("a/c/4", "four", 0)))
	for _, one := range []string{"b/2 two", "a/c/4 four", "a b/3 three", "a/1 one"} {
		at := strings.LastIndexByte(one, ' ')
		l.archive(1, one[:at], one[at+1:])
	}
	for folder, want := range map[string]string{"": "b/2 a/c/4 a b/3 a/1", "a": "a/c/4 a/1", "a/c": "a/c/4", "c": ""} {
		for _, limit := range []int{1, 2, 10} {
			var got []string
			for _, e := range catalogtest.All(t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.TapeEntry], error) {
				return tx.TapeEntries(1, folder, p)
			})) {
				got = append(got, e.File.Path)
			}
			if strings.Join(got, " ") != want {
				t.Errorf("%q, %d on a page: %q, want %s", folder, limit, got, want)
			}
		}
	}
}
