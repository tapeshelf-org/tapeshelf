package catalog_test

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// choose stores choices for items, and returns whether anything has changed.
func (l *library) choose(choices ...catalog.Choice) (changed bool) {
	l.t.Helper()
	l.change(func(tx catalog.Tx) (err error) {
		changed, err = tx.Choose(l.collection, choices)
		return err
	})
	return changed
}

// anyChoices returns a few choices that overlap, for some of the items that files are in.
func (l *library) anyChoices(r *rand.Rand, files []catalog.File) []catalog.Choice {
	choices := make([]catalog.Choice, 1+r.IntN(4))
	for i := range choices {
		c := catalog.Choice{Later: r.IntN(2) == 0}
		if f := files[r.IntN(len(files))]; r.IntN(2) == 0 && f.NAS == catalog.Present && f.Item != 0 {
			c.Item = f.Item
		} else {
			parts := strings.Split(f.Path, "/")
			c.Folder = strings.Join(parts[:r.IntN(len(parts))], "/")
			c.Names = []string{"", "", "B", "1"}[r.IntN(4)]
		}
		choices[i] = c
	}
	return choices
}

// itself makes a file an item of its own, and in puts it into a folder that is one.
func itself(f catalog.Found) catalog.Found { return in(f.Path, f) }

func in(item string, f catalog.Found) catalog.Found {
	f.Item = item
	return f
}

func (l *library) later(path string) bool {
	l.t.Helper()
	item, err := l.Item(l.t.Context(), l.at(path).Item)
	l.must(err)
	return item.Later
}

// open returns the items of files that have something to choose.
func (l *library) open(files []catalog.File) map[int64]catalog.Item {
	l.t.Helper()
	items := map[int64]catalog.Item{}
	for _, f := range files {
		item, err := l.Item(l.t.Context(), f.Item)
		l.must(err)
		if item.Open() {
			items[f.Item] = item
		}
	}
	return items
}

// nested records files in items that lie in and beside each other, some of them on tape.
func (l *library) nested(r *rand.Rand, n int) (files []catalog.File) {
	var all []catalog.Found
	taken := map[string]bool{}
	for i := range n {
		path := fmt.Sprintf("%c/%c%d/%c/%d", 'a'+r.IntN(2), 'a'+r.IntN(2), r.IntN(2), 'a'+r.IntN(2), r.IntN(6))
		if taken[path] {
			continue
		}
		taken[path] = true
		f := found(path, strings.Repeat("x", 1+i), r.IntN(20))
		f.Item = path // by itself, in its folder, or in the one above
		if strings.HasPrefix(path, "a") {
			f.Item = path[:4]
			if path[5] == 'b' {
				f.Item = path[:6]
			}
		}
		all = append(all, f)
	}
	l.record(all...)
	for i, f := range all {
		if r.IntN(4) == 0 {
			l.archive(1, f.Path, strings.Repeat("x", int(f.Size)))
		}
		files = append(files, l.at(all[i].Path))
	}
	return files
}

// writing lets a job write some items. Its list is fixed.
func (l *library) writing(items ...int64) {
	l.t.Helper()
	ctx := l.t.Context()
	l.must(l.store.WriteTx(ctx, func(q *gen.Queries) error {
		id, err := q.AddJob(ctx, gen.AddJobParams{Kind: "write", Title: "Write", Tapes: "[]", Params: "{}", State: "queued", Access: "new"})
		for n, item := range items {
			err = errors.Join(err, q.AddJobItem(ctx, gen.AddJobItemParams{Job: id, N: int64(n), Item: item}))
		}
		return errors.Join(err, q.SetJobItemsFixed(ctx, gen.SetJobItemsFixedParams{ItemsFixed: 1, ID: id}))
	}))
}

// What somebody sees before saving is what is stored then. A job writes some of the items,
// and no choice is for those.
func TestIfChosenIsWhatChooseGives(t *testing.T) {
	t.Parallel()
	for seed := range uint64(6) {
		l := newLibrary(t)
		folders := []string{"", "a", "a/a0", "a/b1", "a/b1/b", "b", "b/a0", "nothing/here"}
		r := rand.New(rand.NewPCG(seed, 7))
		files := l.nested(r, 40)
		var writing []int64
		if seed%2 == 1 {
			for _, f := range files[:8] {
				if f.TapeStatus(false) == catalog.Waiting && !slices.Contains(writing, f.Item) {
					writing = append(writing, f.Item)
				}
			}
			l.writing(writing...)
		}
		for step := range 12 {
			choices := l.anyChoices(r, files)
			var before, got catalog.Chosen
			var promised catalog.Outcome
			was := l.open(files)
			l.read(func(tx catalog.Tx) (err error) {
				if before, err = tx.Chosen(l.collection); err == nil {
					promised, err = tx.IfChosen(l.collection, choices, folders...)
				}
				return err
			})
			changed := l.choose(choices...)
			l.read(func(tx catalog.Tx) (err error) {
				got, err = tx.Chosen(l.collection)
				return err
			})
			if got != promised.Chosen || got != before && !changed {
				t.Fatalf("seed %d, step %d: %+v gives %+v (changed %v), but %+v was promised", seed, step, choices, got, changed, promised)
			}
			var others int64
			in := make([]catalog.Chosen, len(folders))
			for id, item := range l.open(files) {
				if item.Later != was[id].Later {
					others++
				}
				wanted := was[id].Later
				for _, c := range choices {
					if c.Covers(id, item.Path) && !slices.Contains(writing, id) {
						wanted = c.Later
					}
				}
				if wanted != item.Later {
					t.Errorf("seed %d, step %d: Covers says that %s is later: %v, after %+v", seed, step, item.Path, wanted, choices)
				}
				for i, folder := range folders {
					if folder != "" && item.Path != folder && !strings.HasPrefix(item.Path, folder+"/") {
						continue
					}
					amount := &in[i].Waiting
					if item.Later {
						amount = &in[i].Later
					}
					amount.Items++
					amount.Bytes += item.WaitingBytes + item.LaterBytes
				}
			}
			if promised.Changed != others || !slices.Equal(promised.Folders, in) {
				t.Fatalf("seed %d, step %d: %+v changes %d items and gives %+v, but %+v was promised", seed, step, choices, others, in, promised)
			}
		}
		l.checkTotals(true)
	}
}

func TestChoose(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(
		in("a/one", found("a/one/1", "1", 0)), in("a/one", found("a/one/deep/2", "22", 0)),
		in("a/two", found("a/two/3", "333", 0)), itself(found("a/Łódź.zip", "4444", 0)),
		in("b", found("b/5", "55555", 0)), in("b/own", found("b/own/6", "666666", 0)),
		in("done", found("done/7", "7", 0)),
	)
	l.archive(1, "a/one/1", "1")
	l.archive(1, "done/7", "7")
	all := catalog.Choice{Later: true}
	for _, tt := range []struct {
		name          string
		choices       []catalog.Choice
		waiting, left catalog.ItemAmount
	}{
		{"nothing", nil, catalog.ItemAmount{Items: 5, Bytes: 20}, catalog.ItemAmount{}},
		{"all", []catalog.Choice{all}, catalog.ItemAmount{}, catalog.ItemAmount{Items: 5, Bytes: 20}},
		{"all, then one", []catalog.Choice{all, {Item: l.at("a/two/3").Item}}, catalog.ItemAmount{Items: 1, Bytes: 3}, catalog.ItemAmount{Items: 4, Bytes: 17}},
		{"one, then all", []catalog.Choice{{Item: l.at("a/two/3").Item}, all}, catalog.ItemAmount{}, catalog.ItemAmount{Items: 5, Bytes: 20}},
		{"a folder", []catalog.Choice{{Later: true, Folder: "a"}}, catalog.ItemAmount{Items: 2, Bytes: 11}, catalog.ItemAmount{Items: 3, Bytes: 9}},
		{"a folder that is an item and has one", []catalog.Choice{{Later: true, Folder: "b"}}, catalog.ItemAmount{Items: 3, Bytes: 9}, catalog.ItemAmount{Items: 2, Bytes: 11}},
		{"a folder inside an item", []catalog.Choice{{Later: true, Folder: "a/one/deep"}}, catalog.ItemAmount{Items: 5, Bytes: 20}, catalog.ItemAmount{}},
		{"a folder that nobody knows", []catalog.Choice{{Later: true, Folder: "none"}}, catalog.ItemAmount{Items: 5, Bytes: 20}, catalog.ItemAmount{}},
		{"names", []catalog.Choice{{Later: true, Names: "łÓd"}}, catalog.ItemAmount{Items: 4, Bytes: 16}, catalog.ItemAmount{Items: 1, Bytes: 4}},
		{"the name is that of the item", []catalog.Choice{{Later: true, Names: "a"}}, catalog.ItemAmount{Items: 5, Bytes: 20}, catalog.ItemAmount{}},
		{"names in a folder", []catalog.Choice{all, {Folder: "b", Names: "o"}}, catalog.ItemAmount{Items: 1, Bytes: 6}, catalog.ItemAmount{Items: 4, Bytes: 14}},
	} {
		var got catalog.Chosen
		var promised catalog.Outcome
		l.read(func(tx catalog.Tx) (err error) {
			promised, err = tx.IfChosen(l.collection, tt.choices)
			return err
		})
		l.choose(tt.choices...)
		l.read(func(tx catalog.Tx) (err error) {
			got, err = tx.Chosen(l.collection)
			return err
		})
		if want := (catalog.Chosen{Waiting: tt.waiting, Later: tt.left}); got != want || promised.Chosen != want {
			t.Errorf("%s: %+v, promised was %+v, want %+v", tt.name, got, promised, want)
		}
		l.checkTotals(true)
		l.choose(catalog.Choice{})
	}
	l.choose(all)
	if l.later("done/7") {
		t.Error("an item that is completely on tape has got a choice")
	}
	if l.choose(all) {
		t.Error("the same choice again has changed something")
	}
	if got := l.at("a/one/1").TapeStatus(false); got != catalog.OnTape {
		t.Errorf("what is on tape of a later item is %s", got)
	}
	if got := l.at("a/one/deep/2").TapeStatus(false); got != catalog.Later {
		t.Errorf("what is new in a later item is %s", got)
	}
}

func TestAChoiceForAnItemThatIsGone(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(itself(found("a", "a", 0)), itself(found("b", "bb", 0)))
	gone := l.at("a").Item
	l.gone(l.at("a").ID)
	other := l.addCollection("other")
	for _, id := range []int64{gone, 999} {
		l.read(func(tx catalog.Tx) error {
			_, err := tx.IfChosen(l.collection, []catalog.Choice{{Later: true}, {Item: id}})
			fault, ok := err.(*fault.Error)
			if !ok || fault.Code != "conflict" || !slices.Equal(fault.Details["items"].([]int64), []int64{id}) {
				t.Errorf("item %d: %v", id, err)
			}
			return nil
		})
	}
	l.read(func(tx catalog.Tx) error {
		if _, err := tx.IfChosen(other, []catalog.Choice{{Item: l.at("b").Item}}); err == nil {
			t.Error("a collection can choose an item of another one")
		}
		return nil
	})
}

// The choice goes with the files: also when a scan finds them at another path, in any
// order of its batches.
func TestAMovedItemKeepsItsChoice(t *testing.T) {
	t.Parallel()
	for _, setting := range []bool{false, true} { // what a new item is
		for _, tt := range []struct {
			name         string
			first, other bool // what the items were from which the files come
			want         bool
		}{{"both now", false, false, false}, {"both later", true, true, true}, {"now and later", false, true, true}, {"later and now", true, false, true}} {
			l := newLibrary(t)
			l.record(in("one", found("one/1", "1", 0)), in("two", found("two/2", "2", 0)), in("stays", found("stays/3", "3", 0)), in("stays", found("stays/4", "4", 0)))
			l.choose(catalog.Choice{Later: tt.first, Folder: "one"}, catalog.Choice{Later: tt.other, Folder: "two"}, catalog.Choice{Later: !tt.first, Folder: "stays"})
			l.nextScan()
			record := func(f catalog.Found, from string) {
				t.Helper()
				if from != "" {
					f.MovedFrom = l.at(from).ID
				}
				_, err := l.RecordScan(t.Context(), catalog.Batch{Scan: l.scan, Collection: l.collection, Found: []catalog.Found{f}, Belongs: owns(setting, f.Item)})
				l.must(err)
			}
			record(in("new", found("new/x", "x", 0)), "")
			if got := l.later("new/x"); got != setting {
				t.Errorf("a new item is later %v, want %v", got, setting)
			}
			record(in("new", found("new/1", "1", 0)), "one/1")
			if got := l.later("new/x"); got != tt.first {
				t.Errorf("%s, setting %v: after one file later is %v", tt.name, setting, got)
			}
			record(in("new", found("new/2", "2", 0)), "two/2")
			if got := l.later("new/x"); got != tt.want {
				t.Errorf("%s, setting %v: later is %v, want %v", tt.name, setting, got, tt.want)
			}
			// The scan has not made this one, so the file takes the choice of its new place.
			l.nextScan()
			record(in("new", found("new/3", "3", 0)), "stays/3")
			if got := l.later("new/x"); got != tt.want {
				t.Errorf("%s, setting %v: a file from elsewhere has made later %v", tt.name, setting, got)
			}
			l.checkTotals(true)
		}
	}
}

// owns is for a batch in which every file belongs to one item.
func owns(later bool, item string) func(catalog.Tx) (catalog.Belongs, bool, error) {
	return func(catalog.Tx) (catalog.Belongs, bool, error) {
		return func(string) (func(string) (string, error), error) {
			return func(string) (string, error) { return item, nil }, nil
		}, later, nil
	}
}

func TestAnItemThatComesBackKeepsItsChoice(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(in("a", found("a/1", "1", 0)), in("b", found("b/2", "2", 0)))
	l.choose(catalog.Choice{Later: true, Folder: "a"})
	l.gone(l.at("a/1").ID, l.at("b/2").ID)
	l.nextScan()
	l.record(in("a", found("a/1", "1", 0)), in("b", found("b/2", "other", 0)))
	if !l.later("a/1") || l.later("b/2") {
		t.Errorf("later is %v and %v", l.later("a/1"), l.later("b/2"))
	}
	l.checkTotals(true)
}

// What ItemsIn shows is compared with all items, one by one.
func TestItemsIn(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	r := rand.New(rand.NewPCG(5, 6))
	files := l.nested(r, 40)
	l.choose(catalog.Choice{Later: true, Names: "1"}, catalog.Choice{Later: true, Folder: "a/a1"})
	items := map[int64]catalog.Item{}
	for _, f := range files {
		item, err := l.Item(t.Context(), f.Item)
		l.must(err)
		items[item.ID] = item
	}
	status := map[catalog.Show][]catalog.FolderStatus{
		catalog.ShowOpen: {catalog.SomeWaiting, catalog.SomeLater}, catalog.ShowWaiting: {catalog.SomeWaiting}, catalog.ShowLater: {catalog.SomeLater},
		catalog.ShowOnTape: {catalog.AllOnTape}, catalog.ShowAll: {catalog.SomeWaiting, catalog.SomeLater, catalog.AllOnTape},
	}
	for _, folder := range []string{"", "a", "a/a1", "b", "b/a0", "b/a0/a", "none"} {
		for _, show := range catalog.Shows {
			for _, names := range []string{"", "A", "5"} {
				var above, want []string
				for _, i := range items {
					if !slices.Contains(status[show], i.Status()) {
						continue
					}
					parent, name := i.Path[:max(strings.LastIndexByte(i.Path, '/'), 0)], i.Path[strings.LastIndexByte(i.Path, '/')+1:]
					below := folder == "" || strings.HasPrefix(i.Path+"/", folder+"/")
					switch {
					case names != "":
						if below && strings.Contains(name, strings.ToLower(names)) {
							want = append(want, i.Path)
						}
					case parent == folder:
						want = append(want, i.Path)
					case below && i.Path != folder:
						sub, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(i.Path, folder), "/"), "/")
						if sub = strings.TrimPrefix(folder+"/"+sub, "/"); !slices.Contains(above, sub) {
							above = append(above, sub)
						}
					}
				}
				byPath := map[string]catalog.Item{}
				for _, i := range items {
					byPath[i.Path] = i
				}
				slices.SortFunc(want, func(a, b string) int {
					return cmp.Or(byPath[b].ChangedAt.Compare(byPath[a].ChangedAt), cmp.Compare(byPath[b].ID, byPath[a].ID))
				})
				slices.Sort(above)
				for _, limit := range []int{2, 100} {
					var gotAbove, got []string
					for _, e := range catalogtest.All(t, limit, func(p paging.Request) (page paging.Page[catalog.ItemEntry], err error) {
						l.read(func(tx catalog.Tx) error {
							page, err = tx.ItemsIn(l.collection, folder, show, names, p)
							return err
						})
						return page, err
					}) {
						if e.Folder != nil {
							gotAbove = append(gotAbove, e.Folder.Path)
						} else {
							got = append(got, e.Item.Path)
						}
					}
					if !slices.Equal(got, want) {
						t.Errorf("%q %s %q, %d at once: items\n%q, want\n%q", folder, show, names, limit, got, want)
					}
					// A folder that is an item and has others inside may be there only for itself.
					gotAbove = slices.DeleteFunc(gotAbove, func(p string) bool { _, item := byPath[p]; return item && !slices.Contains(above, p) })
					if !slices.Equal(gotAbove, above) {
						t.Errorf("%q %s %q, %d at once: folders\n%q, want\n%q", folder, show, names, limit, gotAbove, above)
					}
				}
			}
		}
	}
	l.read(func(tx catalog.Tx) error {
		page, err := tx.ItemsIn(l.collection, "a", catalog.ShowAll, "", paging.Request{Limit: 1})
		l.must(err)
		if _, err := tx.ItemsIn(l.collection, "a", catalog.ShowLater, "", paging.Request{Limit: 1, Cursor: page.Next}); err == nil {
			t.Error("a cursor is accepted in a list with another filter")
		}
		return nil
	})
}
