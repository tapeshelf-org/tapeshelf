package catalog_test

import (
	"cmp"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

// library is a catalog with one collection, and shortcuts for what a scan and a
// job do.
type library struct {
	*catalog.Catalog
	store      *store.Store
	t          testing.TB
	collection int64
	tapes      int64
	scan       int64
	block      int64
	// photos makes it a collection of photos, whose list the random steps check.
	photos bool
	// datedTwice is how often the random steps gave another date to a photo that a file has now
	// and had before.
	datedTwice int
}

// newLibrary returns a library in which the collection has the tapes 1 to 4.
func newLibrary(t testing.TB) *library {
	t.Helper()
	return newLibraryWithoutTapes(t).withTapes()
}

// newLibraryIn has its database in a folder that the test knows.
func newLibraryIn(t testing.TB, dir string) *library {
	t.Helper()
	return newLibraryOf(t, storetest.Open(t, dir)).withTapes()
}

func (l *library) withTapes() *library {
	l.t.Helper()
	for range 4 {
		l.tapes = catalogtest.Tape(l.t, l.store, l.collection)
	}
	return l
}

func newLibraryWithoutTapes(t testing.TB) *library {
	t.Helper()
	return newLibraryOf(t, storetest.New(t))
}

func newLibraryOf(t testing.TB, st *store.Store) *library {
	t.Helper()
	l := &library{Catalog: catalog.New(st), store: st, t: t}
	l.collection = l.addCollection("retro-games")
	l.nextScan()
	return l
}

func (l *library) must(err error) {
	if err != nil {
		l.t.Helper()
		l.t.Fatal(err)
	}
}

func (l *library) addCollection(slug string) int64 {
	l.t.Helper()
	id, err := l.AddCollection(l.t.Context(), catalog.Collection{Slug: slug, Name: slug, Kind: "archive", LabelName: slug, CreatedAt: catalogtest.Now})
	l.must(err)
	return id
}

func (l *library) nextScan() {
	l.t.Helper()
	var err error
	l.scan, err = l.StartScan(l.t.Context(), catalogtest.Now)
	l.must(err)
}

func (l *library) record(found ...catalog.Found) catalog.Changes {
	l.t.Helper()
	changes, err := l.RecordScan(l.t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Found: found})
	l.must(err)
	return changes
}

func (l *library) gone(ids ...int64) catalog.Changes {
	l.t.Helper()
	changes, err := l.RecordScan(l.t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Gone: ids})
	l.must(err)
	return changes
}

// found is a file whose content is text. The time is in minutes.
func found(path, text string, minute int) catalog.Found {
	return catalog.Found{Path: path, Size: int64(len(text)), ModTime: catalogtest.Now.Add(time.Duration(minute) * time.Minute), SHA256: catalogtest.Hash(text)}
}

func unread(f catalog.Found) catalog.Found {
	f.SHA256 = nil
	return f
}

// at returns the file with a path.
func (l *library) at(path string) catalog.File {
	l.t.Helper()
	i := strings.LastIndexByte(path, '/')
	folder, err := l.Folder(l.t.Context(), l.collection, path[:max(i, 0)])
	l.must(err)
	for _, f := range l.files(folder.ID, 1000) {
		if f.Path == path {
			return f
		}
	}
	l.t.Fatalf("there is no file %q", path)
	return catalog.File{}
}

func (l *library) files(folder int64, limit int) []catalog.File {
	l.t.Helper()
	return catalogtest.All(l.t, limit, func(p paging.Request) (paging.Page[catalog.File], error) {
		return l.Files(l.t.Context(), folder, p)
	})
}

func (l *library) root() int64 {
	l.t.Helper()
	folder, err := l.Folder(l.t.Context(), l.collection, "")
	l.must(err)
	return folder.ID
}

// content is what a job read of a file.
func content(f catalog.File, text string) catalog.WrittenContent {
	return catalog.WrittenContent{File: f.ID, Size: int64(len(text)), ModTime: f.ModTime, SHA256: *catalogtest.Hash(text)}
}

// write puts a file on a tape without reading it back.
func (l *library) write(tape int64, path, text string) int64 {
	l.t.Helper()
	c := content(l.at(path), text)
	return l.put(tape, catalog.Written{Size: c.Size, Content: &c})
}

func (l *library) put(tape int64, w catalog.Written) int64 {
	l.t.Helper()
	l.block++
	w.Partition, w.Block = "b", l.block
	ids, err := l.RecordWritten(l.t.Context(), tape, 31, catalogtest.Now, []catalog.Written{w})
	l.must(err)
	return ids[0]
}

// setReadable says whether a tape counts.
func (l *library) setReadable(tape int64, readable bool) {
	l.t.Helper()
	ctx := l.t.Context()
	l.must(l.store.WriteTx(ctx, func(q *gen.Queries) error { return catalog.In(ctx, q).SetReadable(tape, readable) }))
}

func (l *library) verified(ids ...int64) {
	l.t.Helper()
	l.must(l.Verified(l.t.Context(), ids, catalogtest.Now.Add(time.Hour)))
}

// archive writes a file and reads it back.
func (l *library) archive(tape int64, path, text string) {
	l.t.Helper()
	l.verified(l.write(tape, path, text))
}

// history describes the versions of a file, such as "v1=one@T1 v2=two".
func (l *library) history(path string, texts ...string) string {
	l.t.Helper()
	names := map[catalog.SHA256]string{}
	for _, text := range texts {
		names[*catalogtest.Hash(text)] = text
	}
	var all []string
	for _, v := range l.at(path).Versions {
		s := fmt.Sprintf("v%d=", v.N)
		if v.SHA256 == nil {
			s += "?"
		} else {
			s += names[*v.SHA256]
		}
		for _, at := range v.Locations {
			s += fmt.Sprintf("@T%d", at.Tape)
		}
		all = append(all, s)
	}
	return strings.Join(all, " ")
}

func (l *library) want(path string, nas catalog.NASStatus, tape catalog.TapeStatus, history string) {
	l.t.Helper()
	f := l.at(path)
	if f.NAS != nas || f.TapeStatus(false) != tape {
		l.t.Errorf("%s is %s and %s, want %s and %s", path, f.NAS, f.TapeStatus(false), nas, tape)
	}
	if got := l.history(path, "one", "two", "three"); got != history {
		l.t.Errorf("history of %s: %s, want %s", path, got, history)
	}
}

func TestAFileGetsANewVersionOnlyWhenATapeHasTheOldOne(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("a/f", "one", 0)))
	l.want("a/f", catalog.Present, catalog.Waiting, "v1=?")

	// It changes before anything was written.
	l.nextScan()
	if got := l.record(found("a/f", "three", 1)); got != (catalog.Changes{Changed: 1}) {
		t.Errorf("changes = %+v", got)
	}
	l.want("a/f", catalog.Present, catalog.Waiting, "v1=three")
	if f := l.at("a/f"); f.ChangedBy != l.scan {
		t.Errorf("changed by scan %d, want %d", f.ChangedBy, l.scan)
	}
	// Nothing needs the hash any more that was replaced.
	l.record(found("a/f", "one", 2))
	if _, err := l.store.Read().FindContent(t.Context(), gen.FindContentParams{Sha256: catalogtest.Hash("three")[:], CollectionID: l.collection}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("the forgotten version is still there: %v", err)
	}

	l.archive(1, "a/f", "one")
	l.want("a/f", catalog.Present, catalog.OnTape, "v1=one@T1")

	l.record(unread(found("a/f", "two", 3)))
	l.want("a/f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=?")
	l.archive(2, "a/f", "two")
	l.want("a/f", catalog.Present, catalog.OnTape, "v1=one@T1 v2=two@T2")

	// The old content comes back as a third version, and a tape has it already.
	l.record(found("a/f", "one", 4))
	l.want("a/f", catalog.Present, catalog.OnTape, "v1=one@T1 v2=two@T2 v3=one@T1")
}

func TestAScanWithoutChangesWritesNothing(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	f := found("a/f", "one", 0)
	l.record(f)
	before := l.at("a/f")
	l.nextScan()
	if got := l.record(unread(f), f); got != (catalog.Changes{Unchanged: 2}) {
		t.Errorf("changes = %+v", got)
	}
	if after := l.at("a/f"); !reflect.DeepEqual(after, before) {
		t.Errorf("the file is now %+v, want %+v", after, before)
	}

	// Only the time is another one.
	touched := found("a/f", "one", 9)
	if got := l.record(touched); got != (catalog.Changes{Unchanged: 1}) {
		t.Errorf("changes = %+v", got)
	}
	if after := l.at("a/f"); after.N != 1 || !after.ModTime.Equal(touched.ModTime) || after.ChangedBy != before.ChangedBy {
		t.Errorf("after touch: %+v", after)
	}
}

func TestAFileThatWasOnlyTouchedKeepsItsVersion(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("f", "one", 0))
	l.archive(1, "f", "one")

	// The scan does not read it, so it looks changed until somebody does.
	l.record(unread(found("f", "one", 5)))
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=?")
	l.record(found("f", "one", 5))
	l.want("f", catalog.Present, catalog.OnTape, "v1=one@T1")

	// The same, but a job reads it.
	l.record(unread(found("f", "one", 6)))
	l.archive(2, "f", "one")
	l.want("f", catalog.Present, catalog.OnTape, "v1=one@T1@T2")
}

func TestAFileDisappearsAndComesBack(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("f", "one", 0), found("g", "two", 0))
	l.archive(1, "f", "one")
	first := l.at("f")

	l.nextScan()
	if got := l.gone(l.at("f").ID, l.at("g").ID, l.at("g").ID); got != (catalog.Changes{Gone: 2}) {
		t.Errorf("changes = %+v", got)
	}
	l.want("f", catalog.Deleted, catalog.OnlyCopy, "v1=one@T1")
	l.want("g", catalog.Deleted, catalog.Lost, "v1=two")
	if f := l.at("f"); f.ChangedBy != l.scan {
		t.Errorf("gone since scan %d, want %d", f.ChangedBy, l.scan)
	}

	l.nextScan()
	if got := l.record(unread(found("f", "one", 0))); got != (catalog.Changes{Returned: 1}) {
		t.Errorf("changes = %+v", got)
	}
	l.want("f", catalog.Present, catalog.OnTape, "v1=one@T1")
	if f := l.at("f"); f.ID != first.ID || f.ChangedBy != l.scan {
		t.Errorf("it came back as %+v", f)
	}

	// It comes back with another content.
	l.gone(first.ID)
	if got := l.record(found("f", "two", 7)); got != (catalog.Changes{Changed: 1}) {
		t.Errorf("changes = %+v", got)
	}
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=two")
}

func TestMoves(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("old/f", "one", 0))
	l.archive(1, "old/f", "one")
	old := l.at("old/f")

	move := func(from, to string) {
		t.Helper()
		f := found(to, "one", 0)
		f.MovedFrom = l.at(from).ID
		for range 2 { // a batch may come twice
			l.record(f)
		}
	}
	l.nextScan()
	move("old/f", "new/f")
	l.want("old/f", catalog.Moved, catalog.OnTape, "v1=one@T1")
	l.want("new/f", catalog.Present, catalog.OnTape, "v1=one@T1")
	if f := l.at("old/f"); f.MovedTo != l.at("new/f").ID || f.ChangedBy != l.scan {
		t.Errorf("moved to %d by scan %d", f.MovedTo, f.ChangedBy)
	}
	// The tape still has it under the old path.
	if at := l.at("new/f").Locations[0]; at.WrittenAs != old.ID {
		t.Errorf("written as %d, want %d", at.WrittenAs, old.ID)
	}

	// On to a third path and back to the first.
	move("new/f", "third/f")
	move("third/f", "old/f")
	l.want("old/f", catalog.Present, catalog.OnTape, "v1=one@T1")
	l.want("new/f", catalog.Moved, catalog.OnTape, "v1=one@T1")
	l.want("third/f", catalog.Moved, catalog.OnTape, "v1=one@T1")
	if f := l.at("old/f"); f.ID != old.ID || f.MovedTo != 0 {
		t.Errorf("back at the first path: %+v", f)
	}

	// When the last one goes, the tape has the only copy for all of them.
	l.gone(old.ID)
	l.want("new/f", catalog.Moved, catalog.OnlyCopy, "v1=one@T1")

	// Another file takes a path that was left.
	l.record(found("new/f", "two", 3))
	l.want("new/f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=two")

	for name, f := range map[string]catalog.Found{
		"another hash": found("x", "three", 0),
		"no hash":      unread(found("x", "one", 0)),
	} {
		f.MovedFrom = old.ID
		if _, err := l.RecordScan(t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Found: []catalog.Found{f}}); err == nil {
			t.Errorf("a move with %s was accepted", name)
		}
	}
}

func TestADuplicateIsOnTapeOnlyInItsCollection(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("f", "one", 0))
	l.archive(1, "f", "one")
	l.record(found("copy", "one", 5))
	l.want("copy", catalog.Present, catalog.OnTape, "v1=one@T1")
	// The tape is not the only place while the duplicate is there.
	l.gone(l.at("f").ID)
	l.want("f", catalog.Deleted, catalog.OnTape, "v1=one@T1")

	l.collection = l.addCollection("photos")
	l.record(found("f", "one", 0))
	l.want("f", catalog.Present, catalog.Waiting, "v1=one")
}

func TestFilesAt(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/one", "one", 0), found("a/b/two", "two", 0), found("three", "three", 0))
	l.archive(1, "a/one", "one")
	l.gone(l.at("a/one").ID)
	files, err := l.FilesAt(t.Context(), "retro-games", []string{"a/one", "a/b/two", "three", "a/b/three", "x/y", "a", ""})
	l.must(err)
	if len(files) != 3 || files["a/one"].NAS != catalog.Deleted || len(files["a/one"].Locations) != 1 || files["a/b/two"].Size != 3 || files["three"].ID != l.at("three").ID {
		t.Errorf("the files are %+v", files)
	}
	if files, err := l.FilesAt(t.Context(), "nothing", []string{"three"}); err != nil || len(files) > 0 {
		t.Errorf("a collection that does not exist has %v, %v", files, err)
	}
}

func TestAFileThatChangedWhileItWasWritten(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("f", "one", 0)))
	read := l.at("f")
	l.record(unread(found("f", "two", 1)))
	one := content(read, "one")
	l.verified(l.put(1, catalog.Written{Size: one.Size, Content: &one}))
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=?")
	// Writing it again finds the version.
	l.verified(l.put(2, catalog.Written{Size: one.Size, Content: &one}))
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1@T2 v2=?")

	// The same, but it disappeared meanwhile.
	l.record(found("g", "two", 0))
	l.gone(l.at("g").ID)
	l.archive(1, "g", "two")
	l.want("g", catalog.Deleted, catalog.OnlyCopy, "v1=two@T1")
}

// Somebody has changed a file and kept its size and its time, so no scan sees it. The job
// that writes the file does, and it must not write it again and again.
func TestAChangeThatNoScanSees(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("f", "one", 0))
	l.archive(1, "f", "two")
	l.want("f", catalog.Present, catalog.OnTape, "v1=two@T1")
	l.archive(2, "f", "one") // and once more
	l.want("f", catalog.Present, catalog.OnTape, "v1=two@T1 v2=one@T2")
	l.checkTotals(true)
}

func TestWhatIsNotReadBackDoesNotCount(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("f", "one", 0))
	id := l.write(1, "f", "one")
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1")
	// But a tape has it, so it is not forgotten.
	l.record(found("f", "two", 1))
	l.want("f", catalog.Present, catalog.Waiting, "v1=one@T1 v2=two")
	l.verified(id)
	at := l.at("f").Versions[0].Locations[0]
	want := catalog.Location{
		TapeFile: id, Tape: 1, Partition: "b", Block: 1, Size: 3, WrittenAs: l.at("f").ID, Job: 31,
		WrittenAt: at.WrittenAt, VerifiedAt: at.VerifiedAt, Readable: true,
	}
	if at != want || !at.WrittenAt.Equal(catalogtest.Now) || !at.VerifiedAt.Equal(catalogtest.Now.Add(time.Hour)) {
		t.Errorf("location = %+v, want %+v", at, want)
	}
}

func TestLostAndFoundTapes(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("kept", "one", 0), found("deleted", "two", 0), found("both", "three", 0))
	for path, text := range map[string]string{"kept": "one", "deleted": "two", "both": "three"} {
		l.archive(1, path, text)
	}
	l.archive(2, "both", "three")
	unverified := l.write(1, "both", "three")
	l.gone(l.at("deleted").ID, l.at("both").ID)

	check := func(kept, deleted, both catalog.TapeStatus, onTape int64) {
		t.Helper()
		l.want("kept", catalog.Present, kept, "v1=one@T1")
		l.want("deleted", catalog.Deleted, deleted, "v1=two@T1")
		l.want("both", catalog.Deleted, both, "v1=three@T1@T2@T1")
		if s, err := l.Statistics(t.Context(), l.collection); err != nil || s.OnTapeBytes != onTape {
			t.Errorf("%d bytes on tape, %v, want %d", s.OnTapeBytes, err, onTape)
		}
		for _, at := range l.at("both").Locations {
			if at.TapeFile == unverified && at.Readable {
				t.Error("what was never read back counts")
			}
		}
	}
	check(catalog.OnTape, catalog.OnlyCopy, catalog.OnTape, 11)
	for range 2 {
		l.setReadable(1, false)
		check(catalog.Waiting, catalog.Lost, catalog.OnlyCopy, 5)
	}
	l.setReadable(1, true)
	check(catalog.OnTape, catalog.OnlyCopy, catalog.OnTape, 11)
}

func TestAPackAndItsCopy(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	texts := map[string]string{"game/a.txt": "one", "game/b/c.txt": "two", "game/big": "three"}
	for path, text := range texts {
		f := unread(found(path, text, 0))
		f.Item = "game"
		l.record(f)
	}
	item := l.at("game/big").Item
	pack := catalog.WrittenPack{Item: item, Members: []catalog.PackMember{
		{WrittenContent: content(l.at("game/a.txt"), "one"), Offset: 512},
		{WrittenContent: content(l.at("game/b/c.txt"), "two"), Offset: 1536},
	}}
	big := l.write(1, "game/big", "three")
	packed := l.put(1, catalog.Written{Size: 10240, Pack: &pack})
	copied := l.put(4, catalog.Written{CopyOf: packed})
	copiedBig := l.put(4, catalog.Written{CopyOf: big})
	l.verified(big, packed, copied, copiedBig)

	at := l.at("game/b/c.txt").Locations
	if len(at) != 2 || at[0].Pack == 0 || at[0].Pack != at[1].Pack || at[0].Offset != 1536 || at[1].Offset != 1536 ||
		at[0].Tape != 1 || at[1].Tape != 4 || at[0].Block == at[1].Block || at[0].Size != 3 {
		t.Errorf("locations = %+v", at)
	}
	for path, text := range texts {
		l.want(path, catalog.Present, catalog.OnTape, "v1="+text+"@T1@T4")
	}
	if s, err := l.Statistics(t.Context(), l.collection); err != nil || s.OnTapeBytes != 11 || s.Items != 1 || s.WaitingFiles != 0 {
		t.Errorf("statistics = %+v, %v", s, err)
	}

	// Without the tape of the original, the copy stays complete.
	l.must(l.Forget(t.Context(), []int64{packed, big, big}))
	l.want("game/a.txt", catalog.Present, catalog.OnTape, "v1=one@T4")
	l.must(l.Forget(t.Context(), []int64{copied, copiedBig}))
	l.want("game/a.txt", catalog.Present, catalog.Waiting, "v1=one")
}

func TestAFileSplitOverTwoTapes(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(unread(found("huge", "three", 0)))
	whole := content(l.at("huge"), "three")
	first := l.put(1, catalog.Written{Size: 3, Content: &whole})
	l.verified(first)
	l.want("huge", catalog.Present, catalog.Waiting, "v1=three@T1")
	second := l.put(2, catalog.Written{Size: 2, PartOffset: 3, Content: &whole})
	l.verified(second)
	l.want("huge", catalog.Present, catalog.OnTape, "v1=three@T1@T2")
	if at := l.at("huge").Locations[1]; at.PartOffset != 3 || at.Size != 2 {
		t.Errorf("second part = %+v", at)
	}
	l.setReadable(1, false)
	l.want("huge", catalog.Present, catalog.Waiting, "v1=three@T1@T2")

	_, err := l.RecordWritten(t.Context(), 3, 0, catalogtest.Now, []catalog.Written{{Size: 3, PartOffset: 3, Content: &whole}})
	if err == nil {
		t.Error("a part behind the end was accepted")
	}
}

// Names on Linux are bytes.
func TestNamesAreKeptExactly(t *testing.T) {
	t.Parallel()
	names := []string{
		"é", "e\u0301", "É", // composed, decomposed, capital
		"File", "file", "FILE",
		"not utf-8 \xff\xfe", "\xff", "cut \xc5",
		"new\nline", "tab\t", " ", "%_*?'\"\\", "-rf", "日本語", "…", "a b", "\x01",
		strings.Repeat("x", 255),
	}
	l := newLibrary(t)
	for i, name := range names {
		l.record(found(name+"/"+name, "one", i))
	}
	slices.Sort(names) // byte by byte
	for _, limit := range []int{1, 3, 1000} {
		folders := catalogtest.All(t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
			return tx.List(l.collection, "", catalog.Listing{OnlyFolders: true}, p)
		}))
		var got []string
		for _, f := range folders {
			got = append(got, f.Folder.Path)
		}
		if !slices.Equal(got, names) {
			t.Errorf("limit %d: folders = %q, want %q", limit, got, names)
		}
		files := catalogtest.All(t, limit, func(p paging.Request) (paging.Page[catalog.File], error) {
			return l.PresentFiles(t.Context(), l.root(), p)
		})
		got = nil
		for _, f := range files {
			got = append(got, f.Path)
		}
		want := slices.Clone(names)
		for i := range want {
			want[i] += "/" + want[i]
		}
		if !slices.Equal(got, want) {
			t.Errorf("limit %d: files = %q, want %q", limit, got, want)
		}
	}
	for _, path := range []string{"", "/a", "a/", "a//b", "./a", "a/..", "nul\x00"} {
		if _, err := l.RecordScan(t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Found: []catalog.Found{found(path, "one", 0)}}); err == nil {
			t.Errorf("the path %q was accepted", path)
		}
	}
}

func TestTimesOutsideTheRangeStayStable(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for i, at := range []time.Time{time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2446, 5, 10, 0, 0, 0, 0, time.UTC), time.Unix(0, math.MaxInt64), time.Unix(5, 1)} {
		f := found(fmt.Sprint(i), "one", 0)
		f.ModTime = at
		l.record(f)
		if got := l.record(unread(f)); got.Unchanged != 1 {
			t.Errorf("a file of %v is changed in the next scan: %+v", at, got)
		}
	}
}

// A list that changes between two pages must not repeat or skip what is there
// all the time.
func TestPagesWhileTheListChanges(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	const files = 40
	name := func(i int) string { return fmt.Sprintf("d%02d/f%02d", i/10, i) }
	entries := make([]catalog.WrittenContent, files)
	for i := range files {
		l.record(found(name(i), "one", 0), found(fmt.Sprintf("flat/%02d", i), "one", 0), found(fmt.Sprintf("sub%02d/f", i), fmt.Sprint("two", i), 0))
	}
	for i := range files {
		entries[i] = content(l.at(name(i)), "one")
		l.put(1, catalog.Written{Size: 3, Content: &entries[i]})
	}
	flat, err := l.Folder(t.Context(), l.collection, "flat")
	l.must(err)
	folders := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.Entry], error) {
		return tx.List(l.collection, "", catalog.Listing{OnlyFolders: true}, p)
	})
	onTape := page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.TapeEntry], error) {
		return tx.TapeEntries(1, "", p)
	})

	paths := func(files []catalog.File) []string {
		var all []string
		for _, f := range files {
			all = append(all, f.Path)
		}
		return all
	}
	for list, page := range map[string]func(paging.Request) (names []string, next string, err error){
		"Files": func(r paging.Request) ([]string, string, error) {
			p, err := l.Files(t.Context(), flat.ID, r)
			return paths(p.Items), p.Next, err
		},
		"folders": func(r paging.Request) (names []string, next string, err error) {
			p, err := folders(r)
			for _, e := range p.Items {
				names = append(names, e.Folder.Path)
			}
			return names, p.Next, err
		},
		"PresentFiles": func(r paging.Request) ([]string, string, error) {
			p, err := l.PresentFiles(t.Context(), l.root(), r)
			return paths(p.Items), p.Next, err
		},
		"WaitingFiles": func(r paging.Request) ([]string, string, error) {
			p, err := l.WaitingFiles(t.Context(), l.root(), r)
			return paths(p.Items), p.Next, err
		},
		"TapeFiles": func(r paging.Request) ([]string, string, error) {
			p, err := l.TapeFiles(t.Context(), 1, l.root(), r)
			return paths(p.Items), p.Next, err
		},
		"TapeEntries": func(r paging.Request) (names []string, next string, err error) {
			p, err := onTape(r)
			for _, e := range p.Items {
				names = append(names, e.File.Path)
			}
			return names, p.Next, err
		},
	} {
		before, next, err := page(paging.Request{Limit: 1_000_000})
		if err != nil || next != "" {
			t.Fatalf("%s: next %q, error %v", list, next, err)
		}
		seen := map[string]int{}
		request := paging.Request{Limit: 7}
		for round := 0; ; round++ {
			names, next, err := page(request)
			if err != nil {
				t.Fatalf("%s: %v", list, err)
			}
			for _, n := range names {
				seen[n]++
			}
			if next == "" {
				break
			}
			request.Cursor = next
			if round >= 4 {
				continue // only so many, because the list must end
			}
			// New entries in front of the page, in its middle and behind it.
			last := names[len(names)-1]
			var added []catalog.Found
			for _, path := range []string{"flat/!" + list, "flat/~" + list, last + "!", "!" + list, "~" + list} {
				added = append(added, found(fmt.Sprintf("%s-%d/x", path, round), "one", 0))
			}
			l.record(append(added, found(fmt.Sprintf("flat/%02d+%s%d", round*7, list, round), "one", 0))...)
		}
		for _, n := range before {
			if seen[n] != 1 {
				t.Errorf("%s: %s came %d times", list, n, seen[n])
			}
		}
		// The cursor of this list is refused by those with another order.
		other := l.Files
		if list == "Files" {
			other = l.PresentFiles
		}
		var refused *fault.Error
		if _, err := other(t.Context(), flat.ID, request); !errors.As(err, &refused) || refused.Code != fault.BadRequest {
			t.Errorf("another list accepts the cursor of %s: %v", list, err)
		}
	}
}

func TestAPageEndsInsideAPack(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	var members []catalog.PackMember
	var want []string
	for i := range 5 {
		f := found(fmt.Sprintf("game/%d", i), fmt.Sprint("text", i), 0)
		f.Item = "game"
		l.record(f)
		members = append(members, catalog.PackMember{WrittenContent: content(l.at(f.Path), fmt.Sprint("text", i)), Offset: int64(512 + 1024*i)})
		want = append(want, f.Path)
	}
	l.record(found("first", "one", 0), found("last", "two", 0), found("empty", "", 0))
	l.write(1, "first", "one")
	l.put(1, catalog.Written{Size: 10240, Pack: &catalog.WrittenPack{Item: l.at("game/0").Item, Members: members}})
	l.write(1, "last", "two")
	l.write(2, "last", "two")
	// An empty file has no place.
	empty := content(l.at("empty"), "")
	_, err := l.RecordWritten(t.Context(), 1, 0, catalogtest.Now, []catalog.Written{{Content: &empty}})
	l.must(err)
	want = slices.Concat([]string{"empty", "first"}, want, []string{"last"})
	for limit := 1; limit <= len(want)+1; limit++ {
		entries := catalogtest.All(t, limit, page(l, func(tx catalog.Tx, p paging.Request) (paging.Page[catalog.TapeEntry], error) {
			return tx.TapeEntries(1, "", p)
		}))
		var got []string
		for _, e := range entries {
			got = append(got, e.File.Path)
			if e.N != 1 || e.Location.Tape != 1 || e.Location.Size != e.File.Size {
				t.Errorf("entry = %+v", e)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("limit %d: %q, want %q", limit, got, want)
		}
		if !slices.IsSortedFunc(entries, func(a, b catalog.TapeEntry) int {
			x, y := a.Location, b.Location
			return cmp.Or(cmp.Compare(x.Partition, y.Partition), cmp.Compare(x.Block, y.Block), cmp.Compare(x.TapeFile, y.TapeFile), cmp.Compare(x.Offset, y.Offset))
		}) {
			t.Errorf("limit %d: not in the order of the tape", limit)
		}
	}
}

func TestTapeFilesShowsOldVersions(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("a/f", "one", 0), found("a/g", "three", 0))
	l.archive(1, "a/f", "one")
	l.record(found("a/f", "two", 1))
	l.archive(2, "a/f", "two")
	for tape, n := range map[int64]int64{1: 1, 2: 2} {
		page, err := l.TapeFiles(t.Context(), tape, l.root(), paging.Request{Limit: 10})
		l.must(err)
		if len(page.Items) != 1 || page.Items[0].Path != "a/f" || len(page.Items[0].Versions) != 2 {
			t.Errorf("tape %d has %+v", tape, page.Items)
		}
		if entries := catalogtest.TapeEntries(t, l.store, tape); len(entries) != 1 || entries[0].N != n {
			t.Errorf("tape %d has %+v, want version %d", tape, entries, n)
		}
	}
}

func TestItems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	add := func(path, item string) {
		f := found(path, path, 0)
		f.Item = item
		l.record(f)
	}
	add("g/psx/ff7/disc1", "g/psx/ff7")
	add("g/psx/ff7/art/cover", "g/psx/ff7")
	add("g/psx/ff7/extra/own", "g/psx/ff7/extra") // has a marker
	add("g/psx/rom", "g/psx/rom")                 // a file
	add("g/other", "")

	items := catalogtest.WaitingItems(t, l.store, l.collection)
	want := map[string][]string{
		"g/psx/ff7":       {"g/psx/ff7/disc1", "g/psx/ff7/art/cover"},
		"g/psx/ff7/extra": {"g/psx/ff7/extra/own"},
		"g/psx/rom":       {"g/psx/rom"},
	}
	if len(items) != len(want) {
		t.Errorf("items = %+v", items)
	}
	for _, id := range items {
		item, err := l.Item(t.Context(), id)
		l.must(err)
		files := catalogtest.All(t, 1, func(p paging.Request) (paging.Page[catalog.File], error) {
			return l.ItemFiles(t.Context(), item.ID, p)
		})
		var got []string
		for _, f := range files {
			got = append(got, f.Path)
		}
		if !slices.Equal(got, want[item.Path]) || item.Files != int64(len(got)) || item.WaitingFiles != item.Files {
			t.Errorf("%+v has the files %q, want %q", item, got, want[item.Path])
		}
	}
	l.archive(1, "g/psx/rom", "g/psx/rom")
	again, err := l.Item(t.Context(), l.at("g/psx/rom").Item)
	if err != nil || again.WaitingFiles != 0 || again.Files != 1 {
		t.Errorf("after writing it: %+v, %v", again, err)
	}
	f := found("g/x", "one", 0)
	f.Item = "g/psx"
	if _, err := l.RecordScan(t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Found: []catalog.Found{f}}); err == nil {
		t.Error("an item that does not contain the file was accepted")
	}
}

func TestSourcesSayWhenTheyWereScanned(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for _, path := range []string{"games/ps5", "games/ps4"} {
		_, err := l.AddSource(t.Context(), l.collection, path, true)
		l.must(err)
	}
	sources, err := l.Sources(t.Context(), l.collection)
	l.must(err)
	if len(sources) != 2 || sources[0].Path != "games/ps5" || sources[0].ScannedAt != nil {
		t.Fatalf("sources = %+v", sources)
	}
	l.must(l.FinishScan(t.Context(), l.scan, catalogtest.Now, []int64{sources[1].ID}))
	sources, err = l.Sources(t.Context(), l.collection)
	if err != nil || sources[0].ScannedAt != nil || sources[1].ScannedAt == nil || !sources[1].ScannedAt.Equal(catalogtest.Now) {
		t.Errorf("sources = %+v, %v", sources, err)
	}
	if _, err := l.AddSource(t.Context(), l.addCollection("other"), "games/ps5", true); err == nil {
		t.Error("a folder belongs to two collections")
	}
}

func TestWhatDoesNotExist(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for name, get := range map[string]func() error{
		"file": func() error {
			return l.store.ReadTx(t.Context(), func(q *gen.Queries) error { _, err := catalog.In(t.Context(), q).FileByID(99); return err })
		},
		"item":       func() error { _, err := l.Item(t.Context(), 99); return err },
		"item files": func() error { _, err := l.ItemFiles(t.Context(), 99, paging.Request{Limit: 1}); return err },
		"folder":     func() error { _, err := l.Folder(t.Context(), l.collection, "a/b"); return err },
		"collection": func() error { _, err := l.Statistics(t.Context(), 99); return err },
	} {
		var missing *fault.Error
		if err := get(); !errors.As(err, &missing) || missing.Code != fault.NotFound {
			t.Errorf("%s: %v, want not_found", name, err)
		}
	}
}

// The stored totals must equal those that the files give, after any order of
// changes.
func TestTotalsNeverDrift(t *testing.T) {
	t.Parallel()
	inAnyOrder(t, func(t *testing.T, steps int, seed uint64) { newLibrary(t).randomSteps(steps, seed) })
}

var (
	randomSeeds = flag.Int("seeds", 1, "how many orders of random steps to try")
	stepsOfSeed = flag.Int("steps", 60, "how many random steps each order has")
)

// inAnyOrder runs random steps in one order, or in as many as the flags say.
func inAnyOrder(t *testing.T, run func(t *testing.T, steps int, seed uint64)) {
	for seed := range uint64(*randomSeeds) {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) { run(t, *stepsOfSeed, seed) })
	}
}

// randomSteps does what scans, jobs and people do, in any order, and checks the
// totals after each step. Without tapes, nothing is written.
func (l *library) randomSteps(steps int, seed uint64) {
	t := l.t
	r := rand.New(rand.NewPCG(3, seed))
	ctx := t.Context()
	var written []int64
	var files []catalog.File
	for step := range steps {
		if step%6 == 5 {
			l.nextScan()
		}
		text := strings.Repeat("x", r.IntN(9)) // few contents, so that files share them
		path := fmt.Sprintf("%c/%c/%d", 'a'+r.IntN(3), 'a'+r.IntN(3), r.IntN(4))
		if l.photos {
			path += []string{".jpg", ".MOV", ".xmp"}[r.IntN(3)]
			if r.IntN(3) == 0 {
				l.randomDetails(r, files)
			}
		}
		action := r.IntN(13)
		if len(files) > 0 && r.IntN(4) == 0 { // a file changes, or somebody takes its change back
			f := files[r.IntN(len(files))]
			if changed := slices.DeleteFunc(slices.Clone(files), func(f catalog.File) bool { return len(f.Versions) < 2 }); len(changed) > 0 {
				f = changed[r.IntN(len(changed))]
				text = strings.Repeat("x", int(f.Versions[r.IntN(len(f.Versions))].Size))
			}
			path, action = f.Path, 0
		}
		f := found(path, text, r.IntN(3))
		if r.IntN(3) == 0 {
			f.SHA256 = nil
		}
		if r.IntN(2) == 0 {
			f.Item = []string{path, path[:3], path[:1]}[r.IntN(3)]
		}
		switch {
		case action < 4 || len(files) == 0:
			l.record(f)
		case action == 4:
			l.gone(files[r.IntN(len(files))].ID)
		case action == 5:
			from := files[r.IntN(len(files))]
			if from.SHA256 != nil && from.Path != path {
				f.Size, f.SHA256, f.MovedFrom = from.Size, from.SHA256, from.ID
				l.record(f)
			}
		case l.tapes == 0 && action != 9:
		case action < 8:
			var entries []catalog.Written
			pack := catalog.WrittenPack{}
			for i, f := range files {
				if r.IntN(3) > 0 {
					continue
				}
				hash := catalogtest.Hash(strings.Repeat("x", int(f.Size)))
				c := catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *hash}
				switch {
				case f.Item != 0 && (pack.Item == 0 || pack.Item == f.Item):
					pack.Item = f.Item
					pack.Members = append(pack.Members, catalog.PackMember{WrittenContent: c, Offset: int64(i)})
				case f.Size > 1 && r.IntN(2) == 0:
					var part *catalog.SHA256 // nobody looks at its value here
					if r.IntN(2) == 0 {
						part = hash
					}
					entries = append(entries, catalog.Written{Size: 1, PartSHA256: part, Content: &c}, catalog.Written{Size: f.Size - 1, PartOffset: 1, PartSHA256: part, Content: &c})
				default:
					entries = append(entries, catalog.Written{Size: f.Size, Content: &c})
				}
			}
			if len(pack.Members) > 0 {
				entries = append(entries, catalog.Written{Size: 100, Pack: &pack})
			}
			if len(written) > 0 {
				entries = append(entries, catalog.Written{CopyOf: written[r.IntN(len(written))]})
			}
			ids, err := l.RecordWritten(ctx, int64(1+r.IntN(4)), 0, catalogtest.Now, entries)
			l.must(err)
			l.must(l.Verified(ctx, ids[:r.IntN(len(ids)+1)], catalogtest.Now))
			written = append(written, ids...)
		case action == 8 && len(written) > 0:
			at := r.IntN(len(written))
			l.must(l.Forget(ctx, written[at:at+1]))
			written = slices.Delete(written, at, at+1)
		case action == 9:
			l.leave([]string{path[:1], path[:3]}[r.IntN(2)])
		case action > 10:
			l.choose(l.anyChoices(r, files)...)
		default:
			if len(written) > 0 {
				l.checked(written[r.IntN(len(written))], false, []int64{0}[:r.IntN(2)]...)
			}
			l.setReadable(int64(1+r.IntN(4)), r.IntN(2) == 0)
		}
		files = l.checkTotals(step%10 == 9)
		if l.photos {
			l.checkPhotos()
		}
		if t.Failed() {
			t.Fatalf("after step %d", step)
		}
	}
}

// checkTotals compares the stored totals with the files, and returns all files.
// Those of items and tapes take longer and are only compared if everything is
// true.
func (l *library) checkTotals(everything bool) []catalog.File {
	t, ctx := l.t, l.t.Context()
	t.Helper()
	root, err := l.Folder(ctx, l.collection, "")
	l.must(err)
	var files []catalog.File
	var folders []catalog.Folder
	items := map[int64]catalog.Totals{}
	var visit func(folder catalog.Folder) (catalog.Totals, int64, int64)
	visit = func(folder catalog.Folder) (sum catalog.Totals, moved, kept int64) {
		for _, f := range l.files(folder.ID, 1000) {
			files = append(files, f)
			one := catalog.Totals{Files: 1, Bytes: f.Size}
			if f.NAS != catalog.Present {
				one = catalog.Totals{Gone: 1}
			} else if status := f.TapeStatus(false); status == catalog.Waiting {
				one.WaitingFiles, one.WaitingBytes = 1, f.Size
			} else if status == catalog.Later {
				one.LaterFiles, one.LaterBytes = 1, f.Size
			}
			sum = plus(sum, one)
			if f.NAS == catalog.Moved && f.TapeStatus(false) != catalog.Lost {
				moved++
			}
			if keptByMove(f) {
				kept++
			}
			if f.Item != 0 {
				items[f.Item] = plus(items[f.Item], one)
			}
		}
		subfolders, err := l.KnownFolders(ctx, folder.ID)
		l.must(err)
		for _, f := range subfolders {
			sub, err := l.Folder(ctx, l.collection, strings.TrimPrefix(folder.Path+"/"+f.Name, "/"))
			l.must(err)
			inside, movedInside, keptInside := visit(sub)
			sum, moved, kept = plus(sum, inside), moved+movedInside, kept+keptInside
		}
		if folder.Totals != sum {
			t.Errorf("folder %q has %+v, want %+v", folder.Path, folder.Totals, sum)
		}
		if folder.Moved != moved {
			t.Errorf("folder %q says that %d files were moved and are not lost, want %d", folder.Path, folder.Moved, moved)
		}
		if folder.Kept != kept {
			t.Errorf("folder %q says that a move keeps %d files that are gone, want %d", folder.Path, folder.Kept, kept)
		}
		folders = append(folders, folder)
		return sum, moved, kept
	}
	sum, _, _ := visit(root)

	onTape := map[catalog.SHA256]int64{}
	tapes := map[int64]map[int64]bool{} // the files on each
	for _, f := range files {
		for _, v := range f.Versions {
			if v.SHA256 != nil && catalog.Copies(v.Size, v.Locations) > 0 {
				onTape[*v.SHA256] = v.Size
			}
			for _, at := range v.Locations {
				if at.WrittenAs == f.ID {
					if tapes[at.Tape] == nil {
						tapes[at.Tape] = map[int64]bool{}
					}
					tapes[at.Tape][f.ID] = true
				}
			}
		}
	}
	var bytes int64
	for _, size := range onTape {
		bytes += size
	}
	if got, err := l.Statistics(ctx, l.collection); err != nil || got.OnTapeBytes != bytes || got.Totals != sum {
		t.Errorf("statistics = %+v, %v, want %d bytes on tape and %+v", got, err, bytes, sum)
	}
	l.checkGone(files)
	l.checkMoved(folders, files)
	if !everything {
		return files
	}
	l.checkChanges(files)
	inside := map[string]catalog.ItemCounts{} // by folder
	for id, want := range items {
		got, err := l.Item(ctx, id)
		if err != nil || got.Totals != want {
			t.Errorf("item %d has %+v, %v, want %+v", id, got.Totals, err, want)
		}
		if want.Files == 0 {
			continue
		}
		for path := got.Path; ; path = path[:max(strings.LastIndexByte(path, '/'), 0)] {
			counts := inside[path]
			counts.Items++
			if want.WaitingFiles > 0 {
				counts.WaitingItems++
			}
			if want.LaterFiles > 0 {
				counts.LaterItems++
			}
			if inside[path] = counts; path == "" {
				break
			}
		}
	}
	for _, folder := range folders {
		if folder.ItemCounts != inside[folder.Path] {
			t.Errorf("folder %q has %+v, want %+v", folder.Path, folder.ItemCounts, inside[folder.Path])
		}
	}
	if got, err := l.Statistics(ctx, l.collection); err != nil || got.ItemCounts != inside[""] {
		t.Errorf("the collection has %+v, %v, want %+v", got.ItemCounts, err, inside[""])
	}
	// The walks skip folders by their totals, so they prove that those of a tape
	// are right as well.
	for tape := range int64(4) {
		want := tapes[tape+1]
		got := catalogtest.All(t, 10, func(p paging.Request) (paging.Page[catalog.File], error) {
			return l.TapeFiles(ctx, tape+1, root.ID, p)
		})
		if len(got) != len(want) {
			t.Errorf("tape %d has %d files, want %d", tape+1, len(got), len(want))
		}
	}
	waiting := catalogtest.All(t, 10, func(p paging.Request) (paging.Page[catalog.File], error) {
		return l.WaitingFiles(ctx, root.ID, p)
	})
	if int64(len(waiting)) != sum.WaitingFiles {
		t.Errorf("%d files wait, want %d", len(waiting), sum.WaitingFiles)
	}
	later := catalogtest.All(t, 10, func(p paging.Request) (paging.Page[catalog.File], error) {
		return l.LaterFiles(ctx, root.ID, p)
	})
	if int64(len(later)) != sum.LaterFiles {
		t.Errorf("%d files are kept for later, want %d", len(later), sum.LaterFiles)
	}
	return files
}

func plus(a, b catalog.Totals) catalog.Totals {
	return catalog.Totals{
		Files: a.Files + b.Files, Bytes: a.Bytes + b.Bytes,
		WaitingFiles: a.WaitingFiles + b.WaitingFiles, WaitingBytes: a.WaitingBytes + b.WaitingBytes,
		LaterFiles: a.LaterFiles + b.LaterFiles, LaterBytes: a.LaterBytes + b.LaterBytes,
		Gone: a.Gone + b.Gone,
	}
}
