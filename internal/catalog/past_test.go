package catalog_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// chain is a collection with snapshots, next to a simple list of what each of them has.
type chain struct {
	t          *testing.T
	st         *store.Store
	cat        *catalog.Catalog
	collection int64
	tape       int64
	block      int64
	onTape     map[catalog.SHA256]bool
	now        map[string]then
	taken      []frozen
}

// then is a file as it was. leftOut is true if nobody could read it.
type then struct {
	content string
	leftOut bool
}

type frozen struct {
	catalog.Snapshot
	files map[string]then
}

func (f then) size() int64 { return int64(1000 + len(f.content)*7) }

func (f then) time(name string) time.Time {
	return catalogtest.Now.Add(time.Duration(len(f.content)+len(name)) * time.Second)
}

func newChain(t *testing.T) *chain {
	st := storetest.New(t)
	c := &chain{t: t, st: st, cat: catalog.New(st), onTape: map[catalog.SHA256]bool{}, now: map[string]then{}}
	var err error
	if c.collection, err = c.cat.AddCollection(t.Context(), catalog.Collection{Slug: "docs", Name: "Docs", Kind: "snapshot", LabelName: "Docs", CreatedAt: catalogtest.Now}); err != nil {
		t.Fatal(err)
	}
	c.tape = catalogtest.Tape(t, st, c.collection)
	return c
}

func (c *chain) write(do func(catalog.Tx) error) {
	c.t.Helper()
	if err := c.st.WriteTx(c.t.Context(), func(q *gen.Queries) error { return do(catalog.In(c.t.Context(), q)) }); err != nil {
		c.t.Fatal(err)
	}
}

func (c *chain) read(do func(catalog.Tx) error) {
	c.t.Helper()
	if err := c.st.ReadTx(c.t.Context(), func(q *gen.Queries) error { return do(catalog.In(c.t.Context(), q)) }); err != nil {
		c.t.Fatal(err)
	}
}

// ids has the numbers of all files that the catalog knows.
func (c *chain) ids() map[string]catalog.File {
	all := map[string]catalog.File{}
	c.read(func(tx catalog.Tx) error {
		for _, f := range catalogtest.All(c.t, 100, func(r paging.Request) (paging.Page[catalog.File], error) { return tx.FilesBelow(c.collection, "", r) }) {
			all[f.Path] = f
		}
		return nil
	})
	return all
}

// freeze scans the files and begins a snapshot.
func (c *chain) freeze(files map[string]then) (id int64) {
	c.t.Helper()
	at := catalogtest.Now.Add(time.Duration(len(c.taken)) * 24 * time.Hour)
	scan, err := c.cat.StartScan(c.t.Context(), at)
	if err != nil {
		c.t.Fatal(err)
	}
	batch, known := catalog.Batch{Scan: scan, Collection: c.collection}, c.ids()
	for name, f := range files {
		batch.Found = append(batch.Found, catalog.Found{Path: name, Item: name[:1], Size: f.size(), ModTime: f.time(name), SHA256: catalogtest.Hash(f.content)})
	}
	for name, f := range known {
		if _, there := files[name]; !there && f.NAS == catalog.Present {
			batch.Gone = append(batch.Gone, f.ID)
		}
	}
	if _, err := c.cat.RecordScan(c.t.Context(), batch); err != nil {
		c.t.Fatal(err)
	}
	c.now = maps.Clone(files)
	c.write(func(tx catalog.Tx) (err error) { id, err = tx.Freeze("docs", 1, at); return err })
	return id
}

// put writes everything that the snapshot needs, but not what is left out, and puts it on its tape.
func (c *chain) put(id int64, full bool) catalog.Snapshot {
	c.t.Helper()
	known := c.ids()
	var written []catalog.Written
	for name, f := range c.now {
		hash := *catalogtest.Hash(f.content)
		if f.leftOut || c.onTape[hash] {
			continue
		}
		c.onTape[hash] = true
		c.block++
		written = append(written, catalog.Written{Partition: "b", Block: c.block, Size: f.size(), Content: &catalog.WrittenContent{File: known[name].ID, Size: f.size(), ModTime: f.time(name), SHA256: hash}})
	}
	entries, err := c.cat.RecordWritten(c.t.Context(), c.tape, 1, catalogtest.Now, written)
	if err == nil {
		err = c.cat.Verified(c.t.Context(), entries, catalogtest.Now)
	}
	if err != nil {
		c.t.Fatal(err)
	}
	var s catalog.Snapshot
	c.write(func(tx catalog.Tx) (err error) {
		if err = tx.WrittenForSnapshot(id, written); err == nil {
			s, err = tx.PutSnapshotOnTape(id, c.tape, 1, full)
		}
		return err
	})
	return s
}

// take takes a whole snapshot.
func (c *chain) take(files map[string]then, full bool) {
	c.t.Helper()
	// What is left out must really not be on the tape.
	for name, f := range files {
		if f.leftOut && c.onTape[*catalogtest.Hash(f.content)] {
			f.leftOut = false
			files[name] = f
		}
	}
	id := c.freeze(files)
	s := c.put(id, full)
	c.write(func(tx catalog.Tx) error { return tx.SnapshotDone(id) })
	c.taken = append(c.taken, frozen{s, maps.Clone(files)})
}

// want returns the files of a part of snapshot n by their paths, as somebody would find them who
// compares the two lists.
func (c *chain) want(n int, only catalog.Only) map[string]then {
	here, before, next := c.taken[n].files, map[string]then{}, map[string]then{}
	if n > 0 {
		before = c.taken[n-1].files
	}
	if n+1 < len(c.taken) {
		next = c.taken[n+1].files
	}
	result := map[string]then{}
	for name, f := range here {
		old, was := before[name]
		later, stays := next[name]
		var in bool
		switch only {
		case catalog.AllOfSnapshot:
			in = true
		case catalog.OnlyNew:
			in = !f.leftOut && !was
		case catalog.OnlyChanged:
			in = !f.leftOut && was && (old.leftOut || old.content != f.content)
		case catalog.OnlyLeftOut:
			in = f.leftOut
		case catalog.OnlyDeleted:
			in = !stays
		case catalog.OnlyReplaced:
			in = stays && !later.leftOut && (f.leftOut || later.content != f.content)
		}
		if in {
			result[name] = f
		}
	}
	return result
}

func (c *chain) past(n int, only catalog.Only) catalog.Past {
	p := catalog.Past{Snapshot: c.taken[n].ID, Only: only}
	if n+1 < len(c.taken) {
		p.Next = c.taken[n+1].ID
	}
	return p
}

// sums adds up the files that are in a folder or below it.
func sums(files map[string]then, folder string) (a catalog.Amount, leftOut int64) {
	for name, f := range files {
		if folder == "" || strings.HasPrefix(name, folder+"/") {
			if f.leftOut {
				leftOut++
			} else {
				a.Add(catalog.Amount{Files: 1, Bytes: f.size()})
			}
		}
	}
	return a, leftOut
}

func (c *chain) compare(what string, got []catalog.PastFile, want map[string]then) {
	c.t.Helper()
	var paths []string
	for _, f := range got {
		paths = append(paths, f.Path)
		w, ok := want[f.Path]
		if !ok || f.LeftOut != w.leftOut || !w.leftOut && (len(f.Versions) != 1 || *f.SHA256 != *catalogtest.Hash(w.content) || f.Size != w.size()) {
			c.t.Errorf("%s: %s is %+v, left out %v, want %+v, %v", what, f.Path, f.Version, f.LeftOut, w, ok)
		}
		now, there := c.now[f.Path]
		if (f.Now.NAS == catalog.Present) != there || there && *f.Now.SHA256 != *catalogtest.Hash(now.content) {
			c.t.Errorf("%s: %s is %+v now, want %+v", what, f.Path, f.Now.Version, now)
		}
	}
	if sorted := slices.Sorted(maps.Keys(want)); !slices.Equal(slices.Sorted(slices.Values(paths)), sorted) {
		c.t.Errorf("%s: it has %q, want %q", what, paths, sorted)
	}
}

// check compares everything that the catalog says about all snapshots with the simple lists.
func (c *chain) check() {
	c.t.Helper()
	folders := []string{""}
	for name := range c.ids() {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if !slices.Contains(folders, dir) {
				folders = append(folders, dir)
			}
		}
	}
	c.read(func(tx catalog.Tx) error {
		for n, s := range c.taken {
			for _, only := range append([]catalog.Only{catalog.AllOfSnapshot}, catalog.Onlys...) {
				if only.ByNext() && n+1 == len(c.taken) {
					continue
				}
				p, want := c.past(n, only), c.want(n, only)
				what := fmt.Sprintf("snapshot %d, %q", n, only)
				// The numbers in the table of snapshots are those of the lists.
				number, full := map[catalog.Only]int64{
					catalog.AllOfSnapshot: s.Files + s.LeftOut, catalog.OnlyNew: s.New, catalog.OnlyChanged: s.Changed, catalog.OnlyLeftOut: s.LeftOut,
				}[only], int64(len(want))
				if only.ByNext() {
					number = map[catalog.Only]int64{catalog.OnlyDeleted: c.taken[n+1].Deleted, catalog.OnlyReplaced: c.taken[n+1].Changed}[only]
				}
				if number != full {
					c.t.Errorf("%s: the table says %d, want %d", what, number, full)
				}
				for _, folder := range folders {
					c.checkFolder(tx, what+" in "+folder, folder, p, want)
				}
			}
		}
		return nil
	})
}

func (c *chain) checkFolder(tx catalog.Tx, what, folder string, p catalog.Past, want map[string]then) {
	c.t.Helper()
	must := func(err error) {
		if err != nil {
			c.t.Helper()
			c.t.Fatal(what, err)
		}
	}
	inside := maps.Clone(want)
	maps.DeleteFunc(inside, func(name string, _ then) bool { return folder != "" && !strings.HasPrefix(name, folder+"/") })
	amount, leftOut := sums(inside, "")
	here, err := tx.FolderAsOf(c.collection, folder, p)
	must(err)
	wantFiles := amount.Files
	if p.Only != catalog.AllOfSnapshot {
		wantFiles = int64(len(inside)) // also those that cannot come back
	}
	if here.Files != wantFiles || here.Bytes != amount.Bytes || p.Only == catalog.AllOfSnapshot && here.LeftOut != leftOut {
		c.t.Errorf("%s: the folder has %+v, want %+v and %d left out", what, here, amount, leftOut)
	}

	var files []catalog.PastFile
	below := map[string]int64{}
	var order []string
	for _, limit := range []int{1, 3, 100} {
		files, order = nil, nil
		clear(below)
		for _, e := range catalogtest.All(c.t, limit, func(r paging.Request) (paging.Page[catalog.PastEntry], error) {
			return tx.ListAsOf(c.collection, folder, p, r)
		}) {
			if e.Folder != nil {
				below[e.Folder.Path] = e.Folder.Files + e.Folder.LeftOut
				order = append(order, "0"+e.Folder.Path)
			} else {
				files = append(files, *e.File)
				order = append(order, "1"+e.File.Path)
			}
		}
		if !slices.IsSorted(order) {
			c.t.Errorf("%s: the list is not sorted: %q", what, order)
		}
	}
	direct, deeper := map[string]then{}, map[string]int64{}
	for name, f := range inside {
		rest := strings.TrimPrefix(strings.TrimPrefix(name, folder), "/")
		if first, _, ok := strings.Cut(rest, "/"); ok {
			deeper[path.Join(folder, first)]++
		} else {
			direct[name] = f
		}
	}
	c.compare(what, files, direct)
	if p.Only == catalog.OnlyLeftOut { // both numbers are the same files
		for name := range below {
			below[name] /= 2
		}
	} else if p.Only != catalog.AllOfSnapshot {
		for name := range below {
			f, err := tx.FolderAsOf(c.collection, name, p)
			must(err)
			below[name] = f.Files
		}
	}
	if !maps.Equal(below, deeper) {
		c.t.Errorf("%s: the folders have %v, want %v", what, below, deeper)
	}

	// What a restore of the folder would take.
	scope, err := tx.InFolder(c.collection, folder)
	must(err)
	parts, left, err := tx.SumAsOf(p.Snapshot, scope.Of(p))
	must(err)
	var sum catalog.Amount
	for _, part := range parts {
		sum.Add(part.Amount)
	}
	if sum != amount || left != leftOut {
		c.t.Errorf("%s: a restore gets %+v without %d, want %+v without %d", what, sum, left, amount, leftOut)
	}
	if names, err := tx.LeftOutAsOf(p.Snapshot, scope.Of(p), 1000); err != nil || int64(len(names)) != leftOut {
		c.t.Errorf("%s: %q were left out, %v, want %d", what, names, err, leftOut)
	}
	if p.Only == catalog.AllOfSnapshot {
		return
	}
	all, ok, err := tx.AllDifferent(c.collection, folder, p, 1000)
	must(err)
	if !ok {
		c.t.Errorf("%s: there is no short list", what)
	}
	c.compare(what+", at once", all, inside)
	if len(inside) > 1 {
		if _, ok, err := tx.AllDifferent(c.collection, folder, p, len(inside)-1); err != nil || ok {
			c.t.Errorf("%s: the short list is longer than it may be, %v", what, err)
		}
	}
	chosen := catalogtest.All(c.t, 2, func(r paging.Request) (paging.Page[catalog.File], error) {
		return tx.FilesOfPast(c.collection, folder, p, r)
	})
	restored, err := tx.PastFiles(p.Snapshot, chosen)
	must(err)
	c.compare(what+", for a restore", restored, inside)
	those, err := tx.ThoseOf(p, slices.Collect(maps.Values(c.ids())))
	must(err)
	if len(those) != len(want) {
		c.t.Errorf("%s: %d files belong to it, want %d", what, len(those), len(want))
	}
}

// Files come, go, change, move and come back, and some cannot be read. What the catalog says about
// each snapshot is what somebody finds who compares the lists of all files.
func TestPastSnapshots(t *testing.T) {
	t.Parallel()
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r, c := rand.New(rand.NewPCG(seed, 5)), newChain(t)
			files, made := map[string]then{}, 0
			fresh := func() then { made++; return then{content: fmt.Sprintf("%d.%s", made, strings.Repeat("x", made%9))} }
			folders := []string{"d", "d/a", "d/a/deep", "d/a!", "d/b", "e/only"}
			for range 25 {
				files[fmt.Sprintf("%s/%02d.txt", folders[r.IntN(len(folders))], r.IntN(60))] = fresh()
			}
			for n := range 7 {
				for name, f := range files {
					f.leftOut = false
					switch r.IntN(10) {
					case 0:
						delete(files, name)
						continue
					case 1:
						f = fresh()
					case 2:
						f = fresh()
						f.leftOut = true
					case 3: // another folder
						delete(files, name)
						name = folders[r.IntN(len(folders))] + "/" + path.Base(name)
					case 4: // it stays as bad as it was, or was never good
						f.leftOut = !c.onTape[*catalogtest.Hash(f.content)]
					}
					files[name] = f
				}
				for range r.IntN(6) {
					files[fmt.Sprintf("%s/%02d.txt", folders[r.IntN(len(folders))], r.IntN(60))] = fresh()
				}
				if n == 4 { // nothing has changed
					files = maps.Clone(c.taken[3].files)
				}
				c.take(files, n == 0 || n == 5)
			}
			c.check()
		})
	}
}

// A snapshot that is not complete changes nothing for those before it, and neither does one that is
// given up. When its tape fails, what was left out gets another chance.
func TestPastOfAnUnfinishedSnapshot(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	c.take(map[string]then{"d/a.txt": {content: "a"}, "d/b.txt": {content: "b"}}, true)
	before := c.now
	id := c.freeze(map[string]then{"d/a.txt": {content: "a"}, "d/c.txt": {content: "c", leftOut: true}})
	c.check()
	if s := c.put(id, false); s.Files != 1 || s.New != 0 || s.Deleted != 1 || s.LeftOut != 1 {
		t.Errorf("the snapshot is %+v", s)
	}
	c.check()
	c.write(func(tx catalog.Tx) error { return tx.TakeSnapshotOffTape(id) })
	c.now["d/c.txt"] = then{content: "c"}
	if s := c.put(id, false); s.Files != 2 || s.New != 1 || s.Deleted != 1 || s.LeftOut != 0 {
		t.Errorf("after the second attempt, it is %+v", s)
	}
	c.write(func(tx catalog.Tx) error { return tx.ForgetSnapshotOf(1) })
	c.check()
	c.take(before, false)
	c.check()
	if s := c.taken[1]; s.New+s.Changed+s.Deleted != 0 || s.Files != 2 {
		t.Errorf("nothing is different, but the snapshot is %+v", s)
	}
}

// When a folder leaves the collection, the catalog forgets what no tape has. But what a snapshot
// has left out stays, or its numbers would be those of other files.
func TestPastOfAFolderThatHasLeft(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	c.take(map[string]then{"d/a.txt": {content: "a"}, "d/b.txt": {content: "b", leftOut: true}}, true)
	c.take(map[string]then{"d/a.txt": {content: "a"}, "d/b.txt": {content: "b", leftOut: true}, "d/c.txt": {content: "c", leftOut: true}}, false)
	c.write(func(tx catalog.Tx) error {
		scope, err := tx.FolderAsOf(c.collection, "d", catalog.Past{Snapshot: c.taken[0].ID})
		if err != nil {
			return err
		}
		return tx.Leave([]int64{scope.ID})
	})
	c.now = map[string]then{}
	c.check()
}

// A cursor of one list does not work in another one.
func TestPastCursors(t *testing.T) {
	t.Parallel()
	c := newChain(t)
	c.take(map[string]then{"d/a.txt": {content: "a"}, "d/b.txt": {content: "b"}, "d/c.txt": {content: "c"}}, true)
	c.take(map[string]then{"d/a.txt": {content: "a"}}, false)
	c.write(func(tx catalog.Tx) error {
		p := c.past(0, catalog.OnlyDeleted)
		page, err := tx.ListAsOf(c.collection, "d", p, paging.Request{Limit: 1})
		if err != nil || len(page.Items) != 1 || page.Next == "" {
			t.Fatalf("the first page is %+v, %v", page, err)
		}
		for what, other := range map[string]catalog.Past{"everything": c.past(0, ""), "another snapshot": c.past(1, "")} {
			if _, err := tx.ListAsOf(c.collection, "d", other, paging.Request{Limit: 1, Cursor: page.Next}); err == nil {
				t.Errorf("%s: the cursor works", what)
			}
		}
		if _, err := tx.ListAsOf(c.collection, "nothing", p, paging.Request{Limit: 1}); err == nil {
			t.Error("there is a list of a folder that the catalog does not know")
		}
		return nil
	})
}
