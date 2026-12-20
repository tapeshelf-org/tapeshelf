package collection_test

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	pages "github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// record does what a scan does with the files that it finds, each with 10 bytes, and with
// those that are gone. "new<old" is a file that was moved.
func (l *library) record(id string, found []string, gone ...string) {
	l.t.Helper()
	ctx := l.t.Context()
	scan, err := l.catalog.StartScan(ctx, catalogtest.Now)
	l.must(err)
	batch := catalog.Batch{Scan: scan, Collection: l.number(id), Belongs: collection.Owns(l.number(id))}
	for _, path := range found {
		path, from, moved := strings.Cut(path, "<")
		f := catalog.Found{Path: path, Size: 10, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)}
		if moved {
			f.MovedFrom, f.SHA256 = l.files(id)[from].ID, catalogtest.Hash(from)
		}
		batch.Found = append(batch.Found, f)
	}
	for _, path := range gone {
		batch.Gone = append(batch.Gone, l.files(id)[path].ID)
	}
	_, err = l.catalog.RecordScan(ctx, batch)
	l.must(err)
	l.must(l.catalog.FinishScan(ctx, scan, catalogtest.Now, nil))
}

// verified puts the files directly in a folder on a tape and reads them back.
func (l *library) verified(id, folder string) int64 {
	l.t.Helper()
	last := l.write(id, folder)
	for before := range last { // every file has an entry, and the first one is 1
		l.must(l.catalog.Verified(l.t.Context(), []int64{before + 1}, catalogtest.Now))
	}
	return last
}

// complete notes that a scan has gone through all folders of a collection.
func (l *library) complete(id string) {
	l.t.Helper()
	scan, err := l.catalog.StartScan(l.t.Context(), catalogtest.Now)
	l.must(err)
	var sources []int64
	for _, f := range l.get(id).Folders {
		sources = append(sources, f.ID)
	}
	l.must(l.catalog.FinishScan(l.t.Context(), scan, catalogtest.Now, sources))
}

// files returns all files that the catalog has of a collection, by path.
func (l *library) files(id string) map[string]catalog.File {
	l.t.Helper()
	all := map[string]catalog.File{}
	root, err := l.catalog.Folder(l.t.Context(), l.number(id), "")
	l.must(err)
	var visit func(folder int64)
	visit = func(folder int64) {
		for _, f := range catalogtest.All(l.t, 100, func(p paging) (files, error) { return l.catalog.Files(l.t.Context(), folder, p) }) {
			all[f.Path] = f
		}
		for _, sub := range catalogtest.All(l.t, 100, func(p paging) (pages.Page[catalog.Folder], error) {
			return l.catalog.Subfolders(l.t.Context(), folder, p)
		}) {
			visit(sub.ID)
		}
	}
	visit(root.ID)
	return all
}

// items returns the items with their files on the NAS: "ps5: ps5/a ps5/b*, snes: snes/x".
// A star is for a file that waits.
func (l *library) items(id string) string {
	l.t.Helper()
	in := map[string][]string{}
	for path, f := range l.files(id) {
		if f.NAS != catalog.Present {
			continue
		}
		name := "none"
		if f.Item != 0 {
			item, err := l.catalog.Item(l.t.Context(), f.Item)
			l.must(err)
			name = item.Path
		}
		if f.TapeStatus(false) == catalog.Waiting {
			path += "*"
		}
		in[name] = append(in[name], path)
	}
	var all []string
	for _, name := range slices.Sorted(maps.Keys(in)) {
		slices.Sort(in[name])
		all = append(all, name+": "+strings.Join(in[name], " "))
	}
	if got := l.get(id).Statistics.Items; got != int64(len(all)) {
		l.t.Errorf("the collection has %d items, want %d", got, len(all))
	}
	return strings.Join(all, ", ")
}

func (l *library) wantItems(when, want string) {
	l.t.Helper()
	if got := l.items("games"); got != want {
		l.t.Errorf("%s: the items are\n%s\nwant\n%s", when, got, want)
	}
}

func (l *library) arrange() {
	l.t.Helper()
	l.must(l.Arrange(l.t.Context()))
}

func (l *library) setDepth(depth int) {
	l.t.Helper()
	_, err := l.Update(l.t.Context(), "games", l.get("games").Version, collection.Changes{Archive: &collection.ArchiveChanges{ItemDepth: &depth}})
	l.must(err)
}

func TestTheDepthChanges(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/rom", "g/ps5/a", "g/ps5/astro/x", "g/ps5/astro/y", "g/ps4/b/x", "g/ps4/c/x"})
	before := "g/ps4: g/ps4/b/x* g/ps4/c/x*, g/ps5: g/ps5/a* g/ps5/astro/x* g/ps5/astro/y*, g/rom: g/rom*"
	l.wantItems("at first", before)
	l.published()
	l.arrange()
	if got := l.published(); got != "" {
		t.Errorf("nothing has changed, and there are events for %q", got)
	}

	// With a part of ps5 on tape, all of it stays, also what waits.
	l.verified("games", "g/ps5/astro")
	l.setDepth(2)
	l.published()
	l.arrange()
	after := "g/ps4/b: g/ps4/b/x*, g/ps4/c: g/ps4/c/x*, g/ps5: g/ps5/a* g/ps5/astro/x g/ps5/astro/y, g/rom: g/rom*"
	l.wantItems("depth 2", after)
	if got := l.published(); got != "games" {
		t.Errorf("events for %q", got)
	}

	// New files follow the rules of now.
	l.record("games", []string{"g/ps5/b", "g/ps5/astro/z", "g/ps5/new/x"})
	l.wantItems("new files", "g/ps4/b: g/ps4/b/x*, g/ps4/c: g/ps4/c/x*, g/ps5: g/ps5/a* g/ps5/astro/x g/ps5/astro/y, "+
		"g/ps5/astro: g/ps5/astro/z*, g/ps5/b: g/ps5/b*, g/ps5/new: g/ps5/new/x*, g/rom: g/rom*")
	l.setDepth(1)
	l.arrange()
	l.wantItems("back to depth 1", "g/ps4: g/ps4/b/x* g/ps4/c/x*, g/ps5: g/ps5/a* g/ps5/astro/x g/ps5/astro/y g/ps5/astro/z* g/ps5/b* g/ps5/new/x*, g/rom: g/rom*")
}

// Arrange leaves out the files that are gone, so one that comes back needs its item anew.
func TestAFileComesBackAfterAChange(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/b/x", "g/a/b/y", "g/c/d/x", "g/c/d/y"})
	l.verified("games", "g/c/d")
	l.record("games", nil, "g/a/b/x", "g/c/d/x")
	l.setDepth(2)
	l.arrange()
	l.record("games", []string{"g/a/b/x", "g/c/d/x"})
	l.wantItems("both are back", "g/a/b: g/a/b/x* g/a/b/y*, g/c: g/c/d/x g/c/d/y")
}

// When nothing of the item is on a tape any more, it is like any other.
func TestAnItemThatIsForgotten(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/ps5/a/x", "g/ps5/b/x"})
	entry := l.verified("games", "g/ps5/a")
	l.setDepth(2)
	l.arrange()
	l.wantItems("on tape", "g/ps5: g/ps5/a/x g/ps5/b/x*")
	l.must(l.catalog.Forget(t.Context(), []int64{entry}))
	l.setDepth(3)
	l.setDepth(2)
	l.arrange()
	l.wantItems("forgotten", "g/ps5/a: g/ps5/a/x*, g/ps5/b: g/ps5/b/x*")
}

func TestMarkersComeAndGo(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	// The marker comes last, and counts for the others in the same batch.
	l.record("games", []string{"g/psx/ff7/cd1/x", "g/psx/ff7/y", "g/psx/z", "g/psx/ff7/.tapeshelf-item"})
	marked := "g/psx: g/psx/z*, g/psx/ff7: g/psx/ff7/.tapeshelf-item* g/psx/ff7/cd1/x* g/psx/ff7/y*"
	l.wantItems("with a marker", marked)
	l.record("games", nil, "g/psx/ff7/.tapeshelf-item")
	l.wantItems("the marker has gone, not arranged yet", strings.Replace(marked, " g/psx/ff7/.tapeshelf-item*", "", 1))
	l.arrange()
	l.wantItems("without it", "g/psx: g/psx/ff7/cd1/x* g/psx/ff7/y* g/psx/z*")
	l.record("games", []string{"g/psx/ff7/.tapeshelf-item"})
	l.arrange()
	l.wantItems("it is back", marked)

	// Nothing that a tape has changes its item.
	l.verified("games", "g/psx/ff7/cd1")
	l.record("games", nil, "g/psx/ff7/.tapeshelf-item")
	l.record("games", []string{"g/psx/.tapeshelf-item", "g/psx/ff7/new", "g/psx/ff7/cd1/.tapeshelf-item"})
	l.arrange()
	l.wantItems("written", "g/psx: g/psx/.tapeshelf-item* g/psx/ff7/new* g/psx/z*, g/psx/ff7: g/psx/ff7/cd1/x g/psx/ff7/y*, g/psx/ff7/cd1: g/psx/ff7/cd1/.tapeshelf-item*")

	// A marker in the folder of the collection makes it one item.
	l.record("games", []string{"g/.tapeshelf-item", "g/other/x"}, "g/psx/.tapeshelf-item")
	l.arrange()
	if got := l.items("games"); !strings.HasPrefix(got, "g: g/.tapeshelf-item* g/other/x* g/psx/ff7/new* g/psx/z*, ") {
		t.Errorf("with a marker at the top: %s", got)
	}
}

// What was moved has the item of its new place, and its content is still on tape.
func TestMovedFilesChangeTheirItem(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/old/x", "g/old/y", "g/ps5/z"})
	l.verified("games", "g/old")
	l.record("games", []string{"g/new/x<g/old/x", "g/ps5/y<g/old/y"}, "g/old/x", "g/old/y")
	l.arrange()
	l.wantItems("moved", "g/new: g/new/x, g/ps5: g/ps5/y g/ps5/z*")
	// They are in no entry of a tape themselves, so they follow a change.
	l.setDepth(3)
	l.arrange()
	l.wantItems("depth 3", "g/new/x: g/new/x, g/ps5/y: g/ps5/y, g/ps5/z: g/ps5/z*")
}

// The files of another collection inside are not a part of the item, and the item begins
// at the nearest folder of the collection.
func TestItemsOfFoldersInsideEachOther(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g/a/vm/keep", "g/a/retro/deep")
	l.create("Games", collection.Archive, "g")
	l.create("Retro", collection.Archive, "g/a/retro")
	_, err := l.add("games", "g/a/retro/deep", true)
	l.must(err)
	_, err = l.SetExclusions(t.Context(), []string{l.path("g/a/vm")})
	l.must(err)
	all := []string{"g/a/x", "g/a/vm/x", "g/a/retro/r/x", "g/a/retro/deep/d/x", "g/a/retro/deep/e"}
	l.record("games", all)
	l.record("retro", all)
	first := "g/a: g/a/x*, g/a/retro/deep/d: g/a/retro/deep/d/x*, g/a/retro/deep/e: g/a/retro/deep/e*"
	l.wantItems("at first", first)
	l.setDepth(2)
	l.arrange()
	l.wantItems("depth 2", "g/a/retro/deep/d/x: g/a/retro/deep/d/x*, g/a/retro/deep/e: g/a/retro/deep/e*, g/a/x: g/a/x*")
	l.setDepth(1)
	l.arrange()
	l.wantItems("back to depth 1", first)
	if got := l.items("retro"); got != "g/a/retro/r: g/a/retro/r/x*" {
		t.Errorf("the items of Retro are %s", got)
	}
	l.must(l.RemoveFolder(t.Context(), "retro", l.get("retro").Folders[0].ID))
	l.must(l.RemoveFolder(t.Context(), "games", l.get("games").Folders[1].ID))
	l.arrange()
	l.wantItems("without the folder in between", "g/a: g/a/retro/deep/d/x* g/a/retro/deep/e* g/a/x*")
}

// A job has a list of its items.
func TestItemsStayWhileAJobRuns(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/b/x"})
	l.job("games", false)
	end := l.job("games", true)
	l.setDepth(2)
	l.arrange()
	l.wantItems("while the job runs", "g/a: g/a/b/x*")
	arrangeFor := func(id string, job, want int64) {
		t.Helper()
		if inTheWay, err := l.ArrangeFor(t.Context(), id, job); err != nil || inTheWay != want {
			t.Errorf("job %d is in the way of job %d for %s, %v, want job %d", inTheWay, job, id, err, want)
		}
	}
	l.create("Other", collection.Archive)
	arrangeFor("games", 3, 2)
	arrangeFor("other", 3, 0)
	arrangeFor("games", 2, 0)
	l.wantItems("the job has asked itself", "g/a/b: g/a/b/x*")
	l.setDepth(1)
	l.arrange()
	end()
	l.arrange()
	l.wantItems("after the job", "g/a: g/a/b/x*")
}

// A check has no list of items. One that writes a snapshot to another chain has one, and only what is
// on it stays: that can be somewhere else only if the first chain has lost its tape.
func TestItemsMoveWhileAJobRests(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/b/x", "g/c/d/y"})
	l.addJob("games", checking.Name, true)
	l.setDepth(2)
	l.arrange()
	l.wantItems("while a check waits", "g/a/b: g/a/b/x*, g/c/d: g/c/d/y*")
	l.setDepth(1)
	l.arrange()
	end := l.writesAs(collection.SnapshotCopyJob, "games", true, "g/a")
	l.setDepth(2)
	if other, err := l.ArrangeFor(t.Context(), "games", 0); err != nil || other != 2 {
		t.Errorf("job %d is in the way: %v", other, err)
	}
	l.wantItems("while a job has one of them", "g/a: g/a/b/x*, g/c: g/c/d/y*")
	end()
	l.writesAs(collection.SnapshotCopyJob, "games", true)
	l.arrange()
	l.wantItems("while a job has others", "g/a/b: g/a/b/x*, g/c/d: g/c/d/y*")
}

func TestRunArrangesAfterAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLibrary(t, "g")
		l.create("Games", collection.Archive, "g")
		l.record("games", []string{"g/a/b/x"})
		stopped := make(chan struct{})
		defer func() { <-stopped }()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go func() { defer close(stopped); l.Run(ctx, slog.New(slog.DiscardHandler)) }()
		l.setDepth(2)
		synctest.Wait()
		l.wantItems("at once", "g/a/b: g/a/b/x*")
		end := l.job("games", true)
		l.setDepth(1)
		time.Sleep(time.Hour)
		l.wantItems("while a job runs", "g/a/b: g/a/b/x*")
		end()
		time.Sleep(2 * time.Minute)
		l.wantItems("after the job", "g/a: g/a/b/x*")
	})
}

// More files than one transaction changes, in folders and as loose files.
func TestArrangeManyFiles(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	var found []string
	for i := range 1300 {
		found = append(found, fmt.Sprintf("g/a/%04d", i), fmt.Sprintf("g/a/%02d/x%04d", i%90, i))
	}
	l.record("games", found)
	l.setDepth(2)
	l.arrange()
	if got := l.get("games").Statistics.Items; got != 1300+90 {
		t.Errorf("depth 2 gives %d items", got)
	}
	l.setDepth(1)
	l.arrange()
	if got := l.get("games").Statistics; got.Items != 1 || got.Files != 2600 {
		t.Errorf("depth 1 gives %+v", got)
	}
}

// The preview says what Arrange does, and leaves out what a tape has.
func TestPreviewOfAnotherDepth(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/rom", "g/ps5/a", "g/ps5/astro/x", "g/ps5/astro/y", "g/ps4/b/x", "g/ps4/c/x", "g/ps4/c/.tapeshelf-item"})
	l.complete("games")
	l.verified("games", "g/ps5/astro")
	for _, depth := range []int{1, 2, 3} {
		p := l.preview(collection.PreviewRequest{Collection: "games", Archive: &collection.ArchiveChanges{ItemDepth: &depth}})
		l.setDepth(depth)
		l.arrange()
		if got := l.get("games").Statistics; *p.Items != got.Items || *p.Waiting != got.WaitingBytes || *p.Files != got.Files || *p.Bytes != got.Bytes || *p.Marked != 1 || !p.Exact() {
			t.Errorf("depth %d: the preview was %s, and now there are %+v", depth, show(p), got)
		}
	}
}

func (l *library) preview(r collection.PreviewRequest) *collection.Preview {
	l.t.Helper()
	p, err := l.Preview(l.t.Context(), r)
	l.must(err)
	return p
}

// show returns the numbers of a preview, with a question mark for one that is not known.
func show(p *collection.Preview) string {
	var all []string
	for _, f := range p.Folders {
		all = append(all, string(f.Known))
	}
	for _, n := range []struct {
		name string
		n    *int64
	}{{"files", p.Files}, {"bytes", p.Bytes}, {"waiting", p.Waiting}, {"items", p.Items}, {"marked", p.Marked}, {"largest", p.LargestItem}, {"packed", p.Packed}, {"packs", p.Packs}} {
		if n.n == nil {
			all = append(all, n.name+"=?")
		} else {
			all = append(all, fmt.Sprintf("%s=%d", n.name, *n.n))
		}
	}
	return strings.Join(all, " ")
}

func TestPreviewOfFolders(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "new", "part", "flat")
	l.create("Games", collection.Archive, "g")
	l.create("Other", collection.Archive, "part")
	l.record("games", []string{"g/a/b/x", "g/a/b/y", "g/a/.tapeshelf-item", "g/c/x"})
	l.verified("games", "g/c")
	l.complete("games")
	l.record("other", []string{"part/x"})
	l.create("Flat", collection.Archive)
	if _, err := l.add("flat", "flat", false); err != nil {
		t.Fatal(err)
	}
	l.record("flat", []string{"flat/x"})
	l.complete("flat")

	const mega = 1 << 20
	stats := func(path string, small, large int64) catalog.FolderStats {
		s := catalog.FolderStats{Path: path, Amount: catalog.Amount{Files: small + large, Bytes: small*1000 + large*10*mega}}
		s.Sizes[0], s.Sizes[2] = catalog.Amount{Files: small, Bytes: small * 1000}, catalog.Amount{Files: large, Bytes: large * 10 * mega}
		return s
	}
	l.must(l.catalog.SetFolderStats(t.Context(), 1, []catalog.FolderStats{
		stats("", 90, 9), stats("new", 50, 5), stats("new/a", 30, 2), stats("new/a/deep", 10, 1), stats("new/b", 10, 2),
	}, nil))

	archive := collection.Archive
	folders := func(paths ...string) *[]collection.NewFolder {
		var all []collection.NewFolder
		for _, path := range paths {
			all = append(all, collection.NewFolder{Path: l.path(path), IncludeSubfolders: true})
		}
		return &all
	}
	for _, test := range []struct {
		name string
		r    collection.PreviewRequest
		want string
	}{
		{"as it is", collection.PreviewRequest{Collection: "games"}, "files files=4 bytes=40 waiting=30 items=2 marked=1 largest=30 packed=4 packs=2"},
		{"no packs", collection.PreviewRequest{Collection: "games", Archive: &collection.ArchiveChanges{PackBelow: new(int64(0))}}, "files files=4 bytes=40 waiting=30 items=2 marked=1 largest=30 packed=0 packs=0"},
		{"a folder of it for a new collection", collection.PreviewRequest{Kind: &archive, Folders: folders("g/a/b")}, "files files=2 bytes=20 waiting=20 items=2 marked=0 largest=10 packed=0 packs=0"},
		{"a folder on tape for a new collection", collection.PreviewRequest{Kind: &archive, Folders: folders("g/c")}, "files files=1 bytes=10 waiting=10 items=1 marked=0 largest=10 packed=0 packs=0"},
		{"scanned without its subfolders", collection.PreviewRequest{Kind: &archive, Folders: folders("flat")}, "nothing files=? bytes=? waiting=? items=? marked=? largest=? packed=? packs=?"},
		{"no folder", collection.PreviewRequest{Kind: &archive, Folders: folders()}, "files=0 bytes=0 waiting=0 items=0 marked=0 largest=0 packed=0 packs=0"},
		{"never scanned", collection.PreviewRequest{Kind: &archive, Folders: folders("g", "never")}, "files nothing files=? bytes=? waiting=? items=? marked=? largest=? packed=? packs=?"},
		{"scanned in part", collection.PreviewRequest{Collection: "other"}, "part files=1 bytes=10 waiting=10 items=1 marked=0 largest=10 packed=0 packs=0"},
		// 10 loose small files and 1 large one, and the items a and b.
		{"totals", collection.PreviewRequest{Kind: &archive, Folders: folders("new")}, "totals files=55 bytes=52478800 waiting=52478800 items=13 marked=? largest=21001520 packed=40 packs=2"},
		{"totals with another limit", collection.PreviewRequest{Kind: &archive, Folders: folders("new"), Archive: &collection.ArchiveChanges{PackBelow: new(int64(5000))}}, "totals files=55 bytes=52478800 waiting=52478800 items=13 marked=? largest=21001520 packed=? packs=?"},
		{"too deep", collection.PreviewRequest{Kind: &archive, Folders: folders("new/a/deep")}, "totals files=11 bytes=10495760 waiting=10495760 items=? marked=? largest=? packed=? packs=?"},
	} {
		if got := show(l.preview(test.r)); got != test.want {
			t.Errorf("%s:\n%s, want\n%s", test.name, got, test.want)
		}
	}

	for field, r := range map[string]collection.PreviewRequest{
		"kind":               {Folders: folders("g")},
		"folders":            {Kind: &archive},
		"path":               {Kind: &archive, Folders: &[]collection.NewFolder{{Path: "/elsewhere"}}},
		"archive.item_depth": {Collection: "games", Archive: &collection.ArchiveChanges{ItemDepth: new(4)}},
		"has " + l.path("g"): {Kind: &archive, Folders: folders("g", "g")},
	} {
		_, err := l.Preview(t.Context(), r)
		if _, details := err, fmt.Sprintf("%+v", err); err == nil || !strings.Contains(details, strings.Split(field, ".")[0]) {
			t.Errorf("%s: %v", field, err)
		}
	}
	_, err := l.Preview(t.Context(), collection.PreviewRequest{Collection: "nobody"})
	wantFault(t, err, fault.NotFound, "")
}
