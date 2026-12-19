package collection

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
)

// itemOf goes from the folder of a collection to a file, as the scan and the arranger do.
func itemOf(source, file string, depth int, markers ...string) string {
	folder := parent(file)
	marked := func(folder string) bool { return slices.Contains(markers, folder) }
	l := enter(nil, source, marked(source), depth)
	for at := source; at != folder; {
		rest := strings.TrimPrefix(strings.TrimPrefix(folder, at), "/")
		name, _, _ := strings.Cut(rest, "/")
		at = join(at, name)
		l = enter(&l, at, marked(at), depth)
	}
	if l.item == nil {
		return file
	}
	return *l.item
}

func TestItemOfAFile(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		file    string
		markers string // folders, with a space between them
		want    [3]string
	}{
		{"g/rom", "", [3]string{"g/rom", "g/rom", "g/rom"}},
		{"g/psx/rom", "", [3]string{"g/psx", "g/psx/rom", "g/psx/rom"}},
		{"g/psx/ff7/rom", "", [3]string{"g/psx", "g/psx/ff7", "g/psx/ff7/rom"}},
		{"g/psx/ff7/cd1/rom", "", [3]string{"g/psx", "g/psx/ff7", "g/psx/ff7/cd1"}},
		{"g/psx/ff7/cd1/a/b/rom", "", [3]string{"g/psx", "g/psx/ff7", "g/psx/ff7/cd1"}},
		// A marker above the depth, at it and below it.
		{"g/psx/ff7/cd1/rom", "g/psx", [3]string{"g/psx", "g/psx", "g/psx"}},
		{"g/psx/ff7/cd1/rom", "g/psx/ff7/cd1", [3]string{"g/psx/ff7/cd1", "g/psx/ff7/cd1", "g/psx/ff7/cd1"}},
		{"g/psx/ff7/rom", "g/psx/ff7/cd1", [3]string{"g/psx", "g/psx/ff7", "g/psx/ff7/rom"}},
		// The nearest one counts, and one elsewhere does not.
		{"g/psx/ff7/cd1/rom", "g g/psx g/psx/ff7", [3]string{"g/psx/ff7", "g/psx/ff7", "g/psx/ff7"}},
		{"g/psx/ff7/rom", "g/snes g/psx/ff8", [3]string{"g/psx", "g/psx/ff7", "g/psx/ff7/rom"}},
		// One in the folder of the collection makes it one item.
		{"g/rom", "g", [3]string{"g", "g", "g"}},
		{"g/psx/ff7/rom", "g", [3]string{"g", "g", "g"}},
	} {
		for i, want := range test.want {
			if got := itemOf("g", test.file, i+1, strings.Fields(test.markers)...); got != want {
				t.Errorf("depth %d, markers %q: %s is in %s, want %s", i+1, test.markers, test.file, got, want)
			}
		}
	}
	if got := itemOf("", "psx/ff7/rom", 1); got != "psx" {
		t.Errorf("in the storage folder itself, the item is %q", got)
	}
}

func TestSnapshotsHaveTheDefaultItems(t *testing.T) {
	t.Parallel()
	if got, want := defaults(Snapshot).Items(), (ItemRules{Depth: 1, PackBelow: 1 << 20, PackMax: 1 << 30}); got != want {
		t.Errorf("the rules are %+v, want %+v", got, want)
	}
}

func TestSplit(t *testing.T) {
	t.Parallel()
	const mega = 1 << 20
	rules := ItemRules{Depth: 1, PackBelow: mega, PackMax: 4 * mega}
	bad := "i/" + strings.Repeat("x", 256)
	names := func(files []ItemFile) string {
		var all []string
		for _, f := range files {
			all = append(all, strings.TrimPrefix(f.Path, "i/"))
		}
		return strings.Join(all, " ")
	}
	for _, test := range []struct {
		name   string
		rules  ItemRules
		item   string
		files  map[string]int64
		packs  []string
		single string
	}{
		{"nothing", rules, "i", nil, nil, ""},
		{"one small file", rules, "i", map[string]int64{"i/a": 1}, []string{"a"}, ""},
		{"the limit itself is large", rules, "i", map[string]int64{"i/a": mega - 1, "i/b": mega}, []string{"a"}, "b"},
		{"files before folders", rules, "i", map[string]int64{"i/b/x": 1, "i/z": 1, "i/b.c/x": 1, "i/b/a/x": 1}, []string{"z b/x b/a/x b.c/x"}, ""},
		{"a full pack", rules, "i", map[string]int64{"i/a": mega - 1, "i/b": mega - 1, "i/c": mega - 1, "i/d": mega - 1}, []string{"a b c", "d"}, ""},
		{"a file is the item", rules, "i/a", map[string]int64{"i/a": 1}, nil, "a"},
		{"packs are off", ItemRules{PackMax: mega}, "i", map[string]int64{"i/a": 0, "i/b": 1}, nil, "a b"},
		{"a name that LTFS does not take", rules, "i", map[string]int64{bad: 9 * mega, "i/b": 2 * mega}, []string{strings.Repeat("x", 256)}, "b"},
		{"a user's file with the name of a pack", rules, "i", map[string]int64{"i/pack-0007.tar": 2 * mega, "i/pack-7.tar": 2 * mega}, []string{"pack-0007.tar"}, "pack-7.tar"},
		{"a large one is alone", ItemRules{PackBelow: mega, PackMax: 64 * mega}, "i", map[string]int64{"i/a": 1, "i/b\n": 16 * mega, "i/c": 1, "i/d\n": 16*mega - 1}, []string{"a", "b\n", "c d\n"}, ""},
		{"the same with packs off", ItemRules{PackMax: mega}, bad, map[string]int64{bad: 1}, []string{strings.Repeat("x", 256)}, ""},
	} {
		var files []ItemFile
		for path, size := range test.files {
			files = append(files, ItemFile{Path: path, Size: size})
		}
		packs, single := test.rules.Split(test.item, files)
		var got []string
		for _, p := range packs {
			got = append(got, names(p))
		}
		if !slices.Equal(got, test.packs) || names(single) != test.single {
			t.Errorf("%s: packs %q and single %q, want %q and %q", test.name, got, names(single), test.packs, test.single)
		}
	}
}

// Any files give packs that keep to the limits, and the same ones in any order.
func TestSplitProperties(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(6, 12))
	for range 300 {
		rules := ItemRules{PackBelow: r.Int64N(20_000), PackMax: 30_000 + r.Int64N(300_000)}
		var files []ItemFile
		unit := []int64{1, 512}[r.IntN(2)] // with 512, every file wastes a block in its pack
		long := r.IntN(2)
		for i := range r.IntN(300) {
			path := "i"
			for range r.IntN(3) {
				path += fmt.Sprint("/", r.IntN(4))
			}
			path += strings.Repeat("/long", long*r.IntN(2)*r.IntN(300))
			files = append(files, ItemFile{ID: int64(i), Path: fmt.Sprintf("%s/f%d", path, i), Size: r.Int64N(25_000)/unit*unit + unit/512})
			if long > 0 && i%3 == 0 {
				files[i].Extra = pack.ExtraSize(files[i].Path, withAttributes)
			}
		}
		packs, single := rules.Split("i", files)
		checkSplit(t, rules, files, packs, single)
		checkEstimate(t, rules, files, packs, single)

		shuffled := slices.Clone(files)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		packs2, single2 := rules.Split("i", shuffled)
		if !reflect.DeepEqual(packs, packs2) || !reflect.DeepEqual(single, single2) {
			t.Fatal("another order gives other packs")
		}
	}
}

// The planner of volumes estimates what Split does, and never too low, as long as no path
// is longer than 384 bytes and no file has long extended attributes.
func checkEstimate(t *testing.T, rules ItemRules, files []ItemFile, packs [][]ItemFile, single []ItemFile) {
	t.Helper()
	if slices.ContainsFunc(files, func(f ItemFile) bool { return len(f.Path) > 384 || f.Extra > 0 }) {
		return
	}
	var bytes, actual int64
	for _, f := range files {
		bytes += f.Size
	}
	for _, members := range packs {
		actual += pack.EndSize
		for _, f := range members {
			actual += pack.EntrySize(f.Path, f.Size) - f.Size
		}
	}
	extra, entries := rules.onTape(int64(len(files)), bytes, false)
	if made := int64(len(packs) + len(single)); extra < actual || entries < made {
		t.Fatalf("%d files with %d bytes: the estimate is %d bytes more in %d files, and it is %d in %d", len(files), bytes, extra, entries, actual, made)
	}
}

var withAttributes = filemeta.Attributes{List: []filemeta.Attribute{{Name: "user.a", Value: make([]byte, 2000)}}}

func checkSplit(t *testing.T, rules ItemRules, files []ItemFile, packs [][]ItemFile, single []ItemFile) {
	t.Helper()
	seen := map[int64]int{}
	for _, files := range packs {
		var members []pack.Member
		for _, f := range files {
			seen[f.ID]++
			m := pack.Member{Name: f.Path, Size: f.Size}
			if f.Extra > 0 {
				m.Attributes = withAttributes
			}
			members = append(members, m)
			if f.Size >= rules.PackBelow {
				t.Fatalf("%+v is packed, and the limit is %d", f, rules.PackBelow)
			}
		}
		made, err := pack.New(members)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) > maxMembers || made.Size() > rules.PackMax {
			t.Fatalf("a pack has %d files and %d bytes, and the limit is %d", len(files), made.Size(), rules.PackMax)
		}
	}
	for _, f := range single {
		seen[f.ID]++
		if f.Size < rules.PackBelow {
			t.Fatalf("%+v is not packed, and the limit is %d", f, rules.PackBelow)
		}
	}
	for _, f := range files {
		if seen[f.ID] != 1 {
			t.Fatalf("%+v is written %d times", f, seen[f.ID])
		}
	}
}

func TestAPackHasAtMost20000Files(t *testing.T) {
	t.Parallel()
	files := make([]ItemFile, 2*maxMembers+1)
	for i := range files {
		files[i] = ItemFile{ID: int64(i), Path: fmt.Sprintf("i/%05d", i)}
	}
	rules := defaults(Archive).Items()
	packs, single := rules.Split("i", files)
	checkSplit(t, rules, files, packs, single)
	if len(packs) != 3 || len(packs[0]) != maxMembers || len(packs[2]) != 1 {
		t.Errorf("%d packs, the first with %d files", len(packs), len(packs[0]))
	}
}

// The preview counts as Split divides, also when a folder comes in several parts.
func TestTallyCountsWhatSplitMakes(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(3, 4))
	rules := ItemRules{Depth: 1, PackBelow: 10_000, PackMax: 100_000}
	tally, packed, packs, entries := newTally(rules, false), 0, 0, 0
	for item := range 20 {
		var files []ItemFile
		for i := range 200 {
			name := fmt.Sprintf("f%d", i)
			if i%50 == 0 {
				name += strings.Repeat("x", 300)
			}
			files = append(files, ItemFile{Path: fmt.Sprintf("%d/%s", item, name), Size: r.Int64N(12_000)})
		}
		slices.SortFunc(files, func(a, b ItemFile) int { return strings.Compare(a.Path, b.Path) })
		for _, f := range files {
			_, name, _ := strings.Cut(f.Path, "/")
			tally.add(int64(item+1), fmt.Sprint(item), catalog.PreviewFile{Name: name, Size: f.Size, Unsaved: true})
		}
		made, single := rules.Split(fmt.Sprint(item), files)
		entries += len(single)
		var bytes, size int64
		for _, f := range files {
			bytes += f.Size
			size += f.Size
		}
		for _, p := range made {
			size += pack.EndSize
			for _, f := range p {
				size += pack.EntrySize(f.Path, f.Size) - f.Size
			}
		}
		if w := tally.waits[item]; w.Bytes != bytes || w.Bytes+w.Extra != size || int(w.Entries) != len(made)+len(single) || w.Files != 200 || w.Single {
			t.Errorf("item %d waits as %+v, want %d bytes in %d, and %d files on tape", item, w, bytes, size, len(made)+len(single))
		}
		packs += len(made)
		for _, p := range made {
			packed += len(p)
		}
	}
	if entries == 0 {
		t.Error("all files are in packs")
	}
	if tally.packs != int64(packs) || tally.packed != int64(packed) || tally.items != 20 {
		t.Errorf("counted %d files in %d packs of %d items, want %d in %d", tally.packed, tally.packs, tally.items, packed, packs)
	}
}

// The numbers of the mockup CollectionEdit, without a catalog. The tier scale has the same
// with one.
func TestTheNumbersOfTheMockup(t *testing.T) {
	t.Parallel()
	var markers []string
	for f := range catalogtest.RetroGames() {
		if folder, marker := strings.CutSuffix(f.Path, "/"+catalog.Marker); marker {
			markers = append(markers, folder)
		}
	}
	tally, items := newTally(defaults(Archive).Items(), false), map[string]int64{}
	for f := range catalogtest.RetroGames() {
		item := itemOf("games/retro", f.Path, tally.rules.Depth, markers...)
		if items[item] == 0 {
			items[item] = int64(len(items) + 1)
		}
		folder := parent(f.Path)
		tally.add(items[item], folder, catalog.PreviewFile{Name: strings.TrimPrefix(f.Path, folder+"/"), Size: f.Size})
	}
	got := []int64{tally.items, tally.largest, int64(len(markers)), tally.packed, tally.packs}
	want := []int64{catalogtest.RetroItems, catalogtest.RetroLargest, catalogtest.RetroMarked, catalogtest.RetroSmallFiles, catalogtest.RetroPacks}
	if !slices.Equal(got, want) {
		t.Errorf("items, largest, marked, small files and packs are %d, want %d", got, want)
	}
}
