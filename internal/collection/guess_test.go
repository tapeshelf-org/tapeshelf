package collection

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

var scanned = time.Date(2026, 12, 18, 3, 0, 0, 0, time.UTC)

// some are files of the same kind in one folder.
type some struct {
	path string // such as "games/*/.bin", where * is one folder for each file
	n    int64
	size int64
	days []int // how old they are, in turn
}

const (
	kb = 1 << 10
	mb = 1 << 20
)

// Several and StatsOf are for the tests outside the package.
func Several(path string, n, size int64, days ...int) some { return some{path, n, size, days} }

var StatsOf = statsOf

// statsOf counts files as a scan does.
func statsOf(all ...some) []catalog.FolderStats {
	folders := map[string]*catalog.FolderStats{}
	for _, s := range all {
		for i := range s.n {
			file := strings.ReplaceAll(s.path, "*", fmt.Sprintf("%04d", i))
			age := time.Duration(s.days[int(i)%len(s.days)]) * 24 * time.Hour
			one := catalog.Amount{Files: 1, Bytes: s.size}
			parts := strings.Split(path.Dir(file), "/")
			for depth := 0; depth <= min(len(parts), catalog.StatsDepth); depth++ {
				in := strings.Join(parts[:depth], "/")
				f := folders[in]
				if f == nil {
					f = &catalog.FolderStats{Path: in, ScannedAt: scanned}
					f.Kinds = map[string]catalog.Amount{}
					folders[in] = f
				}
				f.Amount.Add(one)
				f.Newest = max(f.Newest, scanned.Add(-age).Unix())
				group := slices.IndexFunc(catalog.AgeLimits[:], func(l time.Duration) bool { return age < l })
				if group < 0 {
					group = len(f.Ages) - 1
				}
				f.Ages[group].Add(one)
				size := slices.IndexFunc(catalog.SizeLimits[:], func(l int64) bool { return s.size < l })
				if size < 0 {
					size = len(f.Sizes) - 1
				}
				f.Sizes[size].Add(one)
				kind := f.Kinds[path.Ext(file)]
				kind.Add(one)
				f.Kinds[path.Ext(file)] = kind
			}
		}
	}
	var stats []catalog.FolderStats
	for _, in := range slices.Sorted(maps.Keys(folders)) {
		stats = append(stats, *folders[in])
	}
	return stats
}

var (
	old      = []int{800, 1200, 500}
	recently = []int{5, 20, 45, 80}
	mixed    = []int{10, 40, 200, 500, 900}
)

func TestRules(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []some
		want  Reason
	}{
		{"nothing to go by", []some{{"x/*.bin", 9, gb, old}}, FewFiles},
		{"ten files are enough", []some{{"x/*.bin", 10, gb, old}}, Quiet},

		{"new files come and go", []some{{"x/*.zip", 60, 50 * mb, recently}}, ShortLived},
		{"a few old ones do not matter", []some{{"x/*.zip", 95, 50 * mb, recently}, {"x/old/*.zip", 5, 50 * mb, old}}, ShortLived},
		{"too few files to leave them out", []some{{"x/*.zip", 40, 50 * mb, recently}}, Unclear},
		{"new files beside large old ones", []some{{"x/*.zip", 95, mb, recently}, {"x/*.iso", 5, 50 * gb, old}}, Unclear},

		{"all copied here last week", []some{{"x/*/a.bin", 300, 5 * mb, []int{3}}}, SameDate},
		{"all copied here in the spring", []some{{"x/*/a.bin", 300, 5 * mb, []int{200}}}, Unclear},

		{"photos of many years", []some{{"x/a*/*.jpg", 400, 4 * mb, mixed}, {"x/b*/*.xmp", 400, 4 * kb, mixed}}, Pictures},
		{"photos and short videos", []some{{"x/*.heic", 300, 2 * mb, mixed}, {"x/*.mov", 200, 60 * mb, mixed}}, Pictures},
		{"photos copied last week", []some{{"x/*.jpg", 300, 4 * mb, []int{2}}}, Pictures},
		{"mostly videos", []some{{"x/*.jpg", 100, 4 * mb, old}, {"x/*.mp4", 300, 900 * mb, old}}, Quiet},
		{"films with posters", []some{{"x/*/film.mkv", 100, 8 * gb, old}, {"x/*/poster.jpg", 100, 300 * kb, old}, {"x/*/back.jpg", 100, 300 * kb, old}}, Quiet},
		{"icons", []some{{"x/*.png", 3000, 3 * kb, old}}, Quiet},

		{"many small files", []some{{"x/*/a.rom", 12_000, 100 * kb, old}}, SmallFiles},
		{"not quite many", []some{{"x/*/a.rom", 9_999, 100 * kb, old}}, Quiet},
		{"many files that are not small", []some{{"x/*/a.rom", 12_000, 2 * mb, old}}, Quiet},

		{"a new item now and then", []some{{"x/a*/disc.pkg", 30, 40 * gb, old}, {"x/b*/disc.pkg", 4, 40 * gb, []int{100, 20}}}, GrowingItems},
		{"large files side by side", []some{{"x/*.pkg", 30, 40 * gb, old}, {"x/new*.pkg", 4, 40 * gb, []int{100, 20}}}, GrowingItems},
		{"small files side by side", []some{{"x/*.txt", 300, 40 * kb, old}, {"x/new*.txt", 100, 40 * kb, []int{100, 200}}}, PartlyChanging},
		{"too few old items", []some{{"x/a*/disc.pkg", 4, 40 * gb, old}, {"x/b*/disc.pkg", 14, 40 * gb, []int{100}}}, Unclear},
		{"the folder of this year", []some{{"x/a*/f.pkg", 6, gb, old}, {"x/a0001/g*.pkg", 5, gb, []int{50}}, {"x/b/*.pkg", 5, gb, []int{20}}}, GrowingItems},

		{"nothing new for a year", []some{{"x/*.avi", 200, 700 * mb, []int{366, 900}}}, Quiet},
		{"one new file in a hundred", []some{{"x/*.avi", 99, 700 * mb, old}, {"x/new.avi", 1, 700 * mb, []int{5}}}, GrowingItems},
		{"one new small file in a hundred", []some{{"x/*.avi", 99, mb, old}, {"x/new.avi", 1, mb, []int{5}}}, Quiet},

		{"documents that people edit", []some{{"x/*.odt", 100, 200 * kb, []int{5, 30, 80, 700}}}, OftenChanged},
		{"projects that are worked on", []some{{"x/*/old.c", 8, 20 * kb, old}, {"x/*/more.c", 8, 20 * kb, old}, {"x/*/new.c", 5, 20 * kb, []int{10}}}, OftenChanged},
		{"pictures of a web site", []some{{"x/*.png", 200, 200 * kb, []int{5, 30, 80, 700}}}, OftenChanged},
		{"disks of virtual machines", []some{{"x/*.vmdk", 100, 20 * mb, []int{5, 30, 80, 700}}}, PartlyChanging},
		{"too large for a chain", []some{{"x/*.odt", 100, 12 * gb, []int{5, 30, 80, 700}}}, PartlyChanging},

		{"one half changes", []some{{"x/a/*.bin", 50, 30 * mb, old}, {"x/b/*.bin", 50, 30 * mb, []int{100, 200}}}, PartlyChanging},
		{"nothing in particular", []some{{"x/*.bin", 100, 30 * mb, []int{100, 200, 300, 350, 500}}}, Unclear},
	} {
		got, facts := judge(treeOf(statsOf(c.files...))["x"])
		if got != c.want {
			t.Errorf("%s: %s, want %s\n%+v", c.name, got, c.want, facts)
		}
	}
}

// Nothing but the numbers counts: the same files in folders with other names and with
// other names of their own give the same answer.
func TestRulesIgnoreNames(t *testing.T) {
	for _, names := range []string{"photos/img*.bin", "downloads/*.bin", "x/*.bin"} {
		folder := path.Dir(names)
		if got, _ := judge(treeOf(statsOf(some{names, 100, 100 * mb, old}))[folder]); got != Quiet {
			t.Errorf("%s: %s", names, got)
		}
	}
}

func TestFacts(t *testing.T) {
	stats := statsOf(
		some{"x/a*/f.jpg", 3, 2 * mb, []int{500}},
		some{"x/a0000/new.mp4", 1, 2 * mb, []int{10}},
		some{"x/a0001/new.txt", 1, 2 * kb, []int{200}},
		some{"x/b*/f.txt", 2, 2 * kb, []int{60}},
	)
	_, got := judge(treeOf(stats)["x"])
	want := Facts{
		Amount: catalog.Amount{Files: 7, Bytes: 4*2*mb + 3*2*kb}, Newest: scanned.AddDate(0, 0, -10).Unix(),
		LastMonth: 1, LastQuarter: 3, LastYear: 4, Images: 3, Videos: 1, Small: 3,
		Items: 5, NewItems: 2, ChangedItems: 2, WorkedOn: 1,
	}
	if got != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got.OldItems() != 3 {
		t.Errorf("%d old items", got.OldItems())
	}
}

// Folders below catalog.StatsDepth are not counted one by one.
func TestFactsFarDown(t *testing.T) {
	_, got := judge(treeOf(statsOf(some{"a/b/c/*/f.bin", 20, gb, old}))["a/b/c"])
	if got.Items != 0 || got.Files != 20 {
		t.Errorf("%+v", got)
	}
}

func TestSuggestedSettings(t *testing.T) {
	for _, c := range []struct {
		name              string
		files             []some
		depth             int
		packBelow, volume int64
	}{
		{"large items", []some{{"x/*/disc.pkg", 30, 40 * gb, old}}, 1, 0, 10 * gb},
		{"they come quickly", []some{{"x/*/disc.pkg", 30, 40 * gb, []int{100, 900}}}, 1, 0, 200 * gb},
		{"they come slowly", []some{{"x/*/disc.pkg", 30, 10 * gb, []int{100, 900}}}, 1, 0, 50 * gb},
		{"next to nothing", []some{{"x/*/a.bin", 20, 100 * mb, old}}, 1, 0, 0},
		{"items inside groups", []some{{"x/ps4/*/disc.pkg", 30, 40 * gb, old}, {"x/ps5/*/disc.pkg", 30, 40 * gb, old}}, 2, 0, 10 * gb},
		{"groups inside groups", []some{{"x/a/ps4/*/disc.pkg", 30, 40 * gb, old}}, 3, 0, 10 * gb},
		{"a large group of small files", []some{{"x/a/*.txt", 2000, 500 * kb, old}, {"x/a/*.bin", 10, 30 * gb, old}}, 1, 1 * mb, 10 * gb},
		{"small files", []some{{"x/*/a.rom", 5000, 300 * kb, old}}, 1, 1 * mb, 0},
		{"very many files", []some{{"x/*/a.rom", 110_000, 3 * mb, old}}, 1, 16 * mb, 10 * gb},
	} {
		got := suggestedSettings(Archive, []*measured{treeOf(statsOf(c.files...))["x"]})
		a := got.Archive
		if a.ItemDepth != c.depth || a.PackBelow != c.packBelow || a.StartVolumeAt != c.volume {
			t.Errorf("%s: depth %d, packs below %d, starts at %d, want %d, %d, %d", c.name, a.ItemDepth, a.PackBelow, a.StartVolumeAt, c.depth, c.packBelow, c.volume)
		}
		// AcceptSuggestion does not check them again.
		if err := a.check(); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A snapshot has nothing that a measurement could answer, and previews have their
	// defaults.
	pictures := []*measured{treeOf(statsOf(some{"x/*.jpg", 5000, mb, old}))["x"]}
	if got := suggestedSettings(Snapshot, pictures); got.encode() != defaults(Snapshot).encode() {
		t.Error(got.encode())
	}
	if got := suggestedSettings(Photos, pictures); *got.Photos != *defaults(Photos).Photos || got.Archive.PackBelow != 0 {
		t.Error(got.encode())
	}
	// Of several folders, the one with the smallest items decides about the depth.
	two := treeOf(statsOf(some{"x/a/*/disc.pkg", 30, 40 * gb, old}, some{"y/*/disc.pkg", 30, gb, old}))
	if got := suggestedSettings(Archive, []*measured{two["x"], two["y"]}); got.Archive.ItemDepth != 1 {
		t.Errorf("depth %d", got.Archive.ItemDepth)
	}
}

func TestSuggestedName(t *testing.T) {
	long := strings.Repeat("ż", 60)
	for _, c := range []struct {
		paths, taken []string
		want         string
	}{
		{[]string{"home/ann/scans"}, nil, "Scans"},
		{[]string{"łąka"}, nil, "Łąka"},
		{[]string{"ps4", "PS5"}, nil, "Ps4 & PS5"},
		{[]string{"Docs", "Work"}, nil, "Docs & work"},
		{[]string{"docs", "work", "x"}, nil, "Docs, work & more"},
		{[]string{"ann/docs"}, []string{"DOCS"}, "Ann docs"},
		{[]string{"ann/docs"}, []string{"Docs", "Ann docs"}, "Ann docs 2"},
		{[]string{"docs"}, []string{"Docs", "Docs 2"}, "Docs 3"},
		{[]string{"docs", "work"}, []string{"Docs & work"}, "Docs & work 2"},
		{[]string{"a\nb\x00\xffc"}, nil, "Abc"},
		{[]string{"\x01"}, nil, "Folder"},
		{[]string{long}, nil, strings.Repeat("Ż", 1) + strings.Repeat("ż", 23)},
		{[]string{"a/" + long, long + "/x"}, []string{"x"}, strings.Repeat("Ż", 1) + strings.Repeat("ż", 23) + " & x"},
	} {
		got := suggestedName(c.paths, c.taken)
		if got != c.want {
			t.Errorf("%q: %q, want %q", c.paths, got, c.want)
		}
		if checked, err := checkName("name", got); err != nil || checked != got {
			t.Errorf("%q would not be accepted: %v", got, err)
		}
	}
}

// A folder that would have to be downloaded has a guess if somebody has looked into it, but
// nobody gets it suggested.
func TestNothingFromTheCloudIsSuggested(t *testing.T) {
	for _, c := range []struct {
		mounts []storage.Place
		want   int
	}{
		{[]storage.Place{{Path: "", Kind: storage.Local}}, 1},
		{[]storage.Place{{Path: ""}, {Path: "other", Kind: storage.Cloud}}, 1},
		{[]storage.Place{{Path: ""}, {Path: "x", Kind: storage.Cloud}}, 0},
		{[]storage.Place{{Path: ""}, {Path: "x/y/z", Kind: storage.Cloud}}, 0},
		{[]storage.Place{{Path: "", Kind: storage.Cloud}}, 0},
		{[]storage.Place{{Path: "", Kind: storage.Cloud}, {Path: "x", Kind: storage.Local}}, 1},
	} {
		s, all := &state{storage: "/storage"}, &Suggestions{}
		if err := s.suggest(all, look(treeOf(statsOf(some{"x/*.bin", 100, gb, old}))["x"]), c.mounts, nil); err != nil {
			t.Fatal(err)
		}
		if len(all.New) != c.want || len(all.Folders) != 1 || all.Folders[0].Reason != Quiet {
			t.Errorf("%+v: %+v", c.mounts, all)
		}
	}
}

// look goes down only where that says more.
func TestLook(t *testing.T) {
	for _, c := range []struct {
		name  string
		files []some
		want  string
	}{
		{"one answer for all", []some{{"x/a/*.bin", 100, gb, old}, {"x/b/*.bin", 100, gb, old}}, "x=quiet"},
		{"a large part is something else", []some{{"x/a/*.bin", 1000, gb, old}, {"x/b/*.jpg", 400, 3 * mb, old}}, "x=mixed x/a=quiet x/b=pictures"},
		{"a small part is something else", []some{{"x/a/*.bin", 1000, gb, old}, {"x/b/*.jpg", 100, 3 * mb, old}}, "x=quiet"},
		{"an old project among new ones", []some{{"x/a/*.c", 100, kb, []int{5, 30, 80, 700}}, {"x/b/*.c", 100, kb, []int{5, 30, 80, 700}}, {"x/c/*.c", 100, kb, old}}, "x=often_changed"},
		{"nothing is clear further down", []some{{"x/a/*.bin", 100, 10 * mb, []int{100, 700}}, {"x/b/*.bin", 5, mb, old}}, "x=partly_changing"},
		{"two levels down", []some{{"x/a/ok/*.bin", 100, gb, old}, {"x/a/no/*.bin", 100, gb, recently}, {"x/b/*.bin", 5, mb, old}}, "x=mixed x/a/no=short_lived x/a/ok=quiet"},
	} {
		var got []string
		for _, j := range look(treeOf(statsOf(c.files...))["x"]) {
			got = append(got, j.Path+"="+string(j.reason))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// A folder that the last scan did not see is not in the sums of the one above, so it does
// not count there either.
func TestAFolderThatWasNotSeen(t *testing.T) {
	stats := statsOf(some{"x/*/a.bin", 20, gb, old})
	stats[2].ScannedAt = scanned.AddDate(0, 0, -1)
	if got := len(treeOf(stats)["x"].inside); got != 19 {
		t.Errorf("%d folders inside, want 19", got)
	}
}
