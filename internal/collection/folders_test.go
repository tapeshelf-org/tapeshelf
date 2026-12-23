package collection_test

import (
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	pages "github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

type (
	paging = pages.Request
	files  = pages.Page[catalog.File]
)

func TestWhichFoldersCanBeAdded(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/snes", "games/retro/nes", "games2", "Games/new", "left/inside", "plain/sub")
	a, b := l.create("A", collection.Archive, "games").ID, l.create("B", collection.Archive).ID
	_, err := l.SetExclusions(t.Context(), []string{l.path("left")})
	l.must(err)
	for _, step := range []struct {
		id, folder string
		subfolders bool
		refused    string // "" when it is accepted
	}{
		{b, "games", true, "belongs to A"},
		{a, "games", false, "already in A"},
		{a, "games/retro", true, "as a part of " + l.path("games")},
		{a, "games/retro/snes", false, "as a part of"},
		{b, "games/retro", true, ""},      // moves it
		{a, "games/retro/snes", true, ""}, // and a part of it back
		{a, "games/retro/nes", true, ""},  // B is nearer than games
		{b, "games2", true, ""},           // not inside games
		{b, "Games", true, ""},            // another name on Linux
		{a, "left", true, "left out on purpose"},
		{a, "left/inside", true, ""},
		{a, "plain", false, ""},
		{a, "plain/sub", true, ""}, // plain is there without its subfolders
	} {
		if step.folder == "Games" {
			if sameFile(t, l.path("games"), l.path("Games")) {
				continue // the file system of this machine does not know the difference
			}
		}
		info, err := l.FoldersInfo(t.Context(), []collection.NewFolder{{Path: l.path(step.folder), IncludeSubfolders: step.subfolders}})
		l.must(err)
		_, err = l.add(step.id, step.folder, step.subfolders)
		// Who asks before gets the same answer.
		if said := info.Refused[step.id]; (said == "") != (err == nil) || err != nil && said != err.Error() {
			t.Errorf("%s in %s: FoldersInfo says %q, and AddFolder %v", step.folder, step.id, said, err)
		}
		if step.refused == "" {
			if err != nil {
				t.Errorf("%s in %s: %v", step.folder, step.id, err)
			}
			continue
		}
		wantFault(t, err, fault.Conflict, step.refused)
	}
	// The folder around one that the collection has.
	c := l.create("C", collection.Archive).ID
	for _, f := range l.get(b).Folders {
		if f.Path == l.path("games/retro") {
			l.must(l.RemoveFolder(t.Context(), b, f.ID))
		}
	}
	_, err = l.add(a, "games/retro", true)
	wantFault(t, err, fault.Conflict, "as a part of")
	_, err = l.add(c, "games/retro", true)
	l.must(err)
	l.must(os.MkdirAll(l.path("x/y"), 0o755))
	_, err = l.add(c, "x/y", true)
	l.must(err)
	_, err = l.add(c, "x", true)
	wantFault(t, err, fault.Conflict, l.path("x/y")+" is already in C")
	if _, err = l.add(c, "x", false); err != nil {
		t.Errorf("x without its subfolders: %v", err)
	}
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	first, err1 := os.Stat(a)
	second, err2 := os.Stat(b)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return os.SameFile(first, second)
}

func TestPathsThatAreRefused(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro")
	id := l.create("A", collection.Archive).ID
	l.must(os.Symlink(l.path("games"), l.path("link")))
	for _, path := range []string{
		"", "/", "games", "/etc", l.storage, l.storage + "/", l.storage + "2/games", l.path("../games"), l.path("games/../games"),
		l.path("nothing"), l.path("games/retro/f"), l.path("games/retro/f/x"), l.path("link"), l.path("link/retro"), l.path("a\x00b"),
	} {
		_, err := l.AddFolder(t.Context(), id, collection.NewFolder{Path: path, IncludeSubfolders: true})
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.BadRequest || f.Details["field"] != "path" {
			t.Errorf("%q: %v", path, err)
		}
	}
	if folders := l.get(id).Folders; len(folders) != 0 {
		t.Errorf("added %+v", folders)
	}
	_, err := l.AddFolder(t.Context(), id, collection.NewFolder{Path: l.path("./games//retro/")})
	l.must(err)
	_, err = l.add(id, "games/retro", false)
	wantFault(t, err, fault.Conflict, "already in A") // the same folder
	if os.Getuid() != 0 {
		l.must(os.Mkdir(l.path("closed"), 0))
		_, err = l.add(id, "closed/inside", true)
		wantFault(t, err, fault.SourceUnreachable, "closed")
	}
}

// Requests at the same time must not give a folder to two collections, or twice
// to one.
func TestFoldersAtTheSameTime(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/snes")
	for _, name := range []string{"a", "b", "c"} {
		l.create(name, collection.Archive)
	}
	errs := atOnce(9, func(i int) error {
		_, err := l.add([]string{"a", "b", "c"}[i%3], "games", true)
		return err
	})
	if n := failed(t, errs, fault.Conflict); n != 8 {
		t.Errorf("%d of 9 were refused", n)
	}
	l.create("d", collection.Archive)
	for _, c := range []string{"a", "b", "c"} {
		for _, f := range l.get(c).Folders {
			l.must(l.RemoveFolder(t.Context(), c, f.ID))
		}
	}
	nested := []string{"games", "games/retro", "games/retro/snes"}
	errs = atOnce(3, func(i int) error {
		_, err := l.add("d", nested[i], true)
		return err
	})
	if n := failed(t, errs, fault.Conflict); n != 2 {
		t.Errorf("%d of 3 folders inside each other were refused", n)
	}
}

// statistics are what TestFilesFollowTheirFolder compares.
type statistics struct{ files, waiting, gone, items, onTape int64 }

func (l *library) statistics(id string) statistics {
	l.t.Helper()
	s := l.get(id).Statistics
	return statistics{s.Files, s.WaitingFiles, s.Gone, s.Items, s.OnTapeBytes}
}

func TestFilesFollowTheirFolder(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/old", "games/new", "games/vm", "music")
	a := l.create("A", collection.Archive, "games", "music").ID
	b := l.create("B", collection.Archive).ID
	l.scan(a, "games/retro", "games/retro/old", "games/new", "games/vm", "music")
	entry := l.write(a, "games/retro/old")
	l.must(l.catalog.Verified(t.Context(), []int64{entry}, catalogtest.Now))
	want := func(when, id string, s statistics) {
		t.Helper()
		if got := l.statistics(id); got != s {
			t.Errorf("%s: %s has %+v, want %+v", when, id, got, s)
		}
	}
	want("at first", a, statistics{files: 5, waiting: 4, items: 5, onTape: 10})
	l.published()

	retro, err := l.add(b, "games/retro", true)
	l.must(err)
	want("retro went to B", a, statistics{files: 3, waiting: 3, gone: 1, items: 3, onTape: 10})
	want("retro went to B, not scanned yet", b, statistics{})
	if got := l.published(); got != "a b" {
		t.Errorf("events for %q, want both", got)
	}
	l.scan(b, "games/retro", "games/retro/old")
	want("retro went to B", b, statistics{files: 2, waiting: 2, items: 2})

	if _, err := l.SetExclusions(t.Context(), []string{l.path("games/vm")}); err != nil {
		t.Fatal(err)
	}
	want("vm is left out", a, statistics{files: 2, waiting: 2, gone: 1, items: 2, onTape: 10})
	if got := l.published(); got != "a" {
		t.Errorf("events for %q, want only A", got)
	}

	folders := l.get(a).Folders
	if len(folders) != 2 || *folders[0].Size != 10 || *folders[1].Size != 10 {
		t.Errorf("the folders are %+v", folders)
	}
	l.must(l.RemoveFolder(t.Context(), a, folders[0].ID))
	want("without games", a, statistics{files: 1, waiting: 1, gone: 1, items: 1, onTape: 10})
	want("A lost games", b, statistics{files: 2, waiting: 2, items: 2})

	l.must(l.RemoveFolder(t.Context(), b, retro.ID))
	want("without folders", b, statistics{})
	wantFault(t, l.RemoveFolder(t.Context(), b, retro.ID), fault.NotFound, "folder")
	wantFault(t, l.RemoveFolder(t.Context(), b, folders[1].ID), fault.NotFound, "folder")
}

// A job has listed the files that it writes, so they must stay.
func TestAFolderStaysWhileAJobRuns(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro", "music")
	games := l.create("Games", collection.Archive, "games")
	l.create("Other", collection.Archive)
	l.scan("games", "games/retro")
	end := l.job("games", true)

	remove := func() error { return l.RemoveFolder(t.Context(), "games", games.Folders[0].ID) }
	_, moved := l.add("other", "games/retro", true)
	_, excluded := l.SetExclusions(t.Context(), []string{l.path("games/retro")})
	for _, err := range []error{remove(), moved, excluded} {
		wantFault(t, err, fault.Conflict, "Job #1 for Games")
	}
	if list, err := l.Exclusions(t.Context()); err != nil || len(list) != 0 || len(l.get("other").Folders) != 0 || len(l.get("games").Folders) != 1 {
		t.Errorf("a refused change was stored: %v, %v", list, err)
	}
	if _, err := l.add("games", "music", true); err != nil {
		t.Errorf("a folder of nobody: %v", err)
	}
	end()
	l.job("games", false)
	if err := remove(); err != nil {
		t.Errorf("a job that has not started: %v", err)
	}
}

func TestExclusions(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro", "games/vm/keep")
	l.create("Games", collection.Archive, "games")
	set := func(folders ...string) ([]string, error) {
		for i := range folders {
			folders[i] = l.path(folders[i])
		}
		return l.SetExclusions(t.Context(), folders)
	}
	got, err := set("nothing/here/", "games/vm", "nothing/here")
	if want := []string{l.path("games/vm"), l.path("nothing/here")}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the exclusions are %v, %v, want %v", got, err, want)
	}
	for _, wrong := range []string{"", "..", "a/../b"} {
		_, err := set("other", wrong)
		wantFault(t, err, fault.BadRequest, "paths")
	}
	_, err = set("games")
	wantFault(t, err, fault.Conflict, "belongs to Games")
	if after, err := l.Exclusions(t.Context()); err != nil || !slices.Equal(after, got) {
		t.Errorf("after refused changes, the exclusions are %v, %v", after, err)
	}
	// A folder of the same collection inside an exclusion is archived again.
	if _, err := l.add("games", "games/vm/keep", true); err != nil {
		t.Error(err)
	}
	for len(l.events.C) > 0 {
		<-l.events.C
	}
	if got, err := set(); err != nil || len(got) != 0 {
		t.Errorf("the exclusions are %v, %v, want none", got, err)
	}
	// No collection has changed, and still there is another list to show.
	if _, ok := (<-l.events.C).Event.(events.SetupUpdated); !ok {
		t.Error("the pages do not learn that the exclusions are others")
	}
}

// FoldersInfo is what somebody reads before choosing a folder.
func TestFoldersInfo(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/snes", "left/keep/deep", "docs/2026", "a/b/c/d")
	l.create("A", collection.Archive, "games", "left/keep", "a")
	l.create("B", collection.Archive, "games/retro")
	_, err := l.SetExclusions(t.Context(), []string{l.path("left")})
	l.must(err)
	l.scan("a", "a/b/c/d")
	newest := catalog.FolderDetails{Newest: 1_700_000_000, Kinds: map[string]catalog.Amount{".wav": {Files: 9, Bytes: 90}}}
	l.must(l.catalog.SetFolderStats(t.Context(), 1, []catalog.FolderStats{
		{Path: "games", Amount: catalog.Amount{Files: 9, Bytes: 90}, FolderDetails: newest},
	}, nil))

	belongs := func(folder, name string) string {
		return l.path(folder) + " belongs to " + name + ". Remove it there first."
	}
	out := l.path("left") + " is left out on purpose. Take it off the list of those folders first."
	for folder, want := range map[string]collection.FolderInfo{
		"games": {
			Amount: &catalog.Amount{Files: 9, Bytes: 90}, Details: &newest, Owner: "a", Of: l.path("games"), Inside: []string{"b"},
			Refused: map[string]string{"": belongs("games", "A"), "a": l.path("games") + " is already in A.", "b": belongs("games", "A")},
		},
		"games/retro/snes": {Owner: "b", Of: l.path("games/retro"), Refused: map[string]string{
			"b": l.path("games/retro/snes") + " is already in B, as a part of " + l.path("games/retro") + ".",
		}},
		"left":           {LeftOut: l.path("left"), Inside: []string{"a"}, Refused: map[string]string{"": out, "a": out, "b": out}},
		"left/keep/deep": {Owner: "a", Of: l.path("left/keep"), Refused: map[string]string{"a": l.path("left/keep/deep") + " is already in A, as a part of " + l.path("left/keep") + "."}},
		"docs":           {Refused: map[string]string{}},
		"a/b/c/d": {Amount: &catalog.Amount{Files: 1, Bytes: 10}, Deep: true, Owner: "a", Of: l.path("a"), Refused: map[string]string{
			"a": l.path("a/b/c/d") + " is already in A, as a part of " + l.path("a") + ".",
		}},
	} {
		all, err := l.FoldersInfo(t.Context(), []collection.NewFolder{{Path: l.path(folder), IncludeSubfolders: true}})
		if err != nil || len(all.Folders) != 1 {
			t.Errorf("%s: %+v, %v", folder, all, err)
			continue
		}
		got := &all.Folders[0]
		if got.Details != nil && got.ScannedAt == nil {
			t.Errorf("%s: nobody knows from when the details are", folder)
		}
		want.Path, want.MountKind, want.ScannedAt = l.path(folder), got.MountKind, got.ScannedAt
		if name := map[string]string{"games": "Games", "games/retro/snes": "Snes", "left": "Left", "left/keep/deep": "Deep", "docs": "Docs", "a/b/c/d": "D"}[folder]; all.Name != name {
			t.Errorf("%s: the name is %q, want %q", folder, all.Name, name)
		}
		if !reflect.DeepEqual(all.Refused, want.Refused) {
			t.Errorf("%s: together it is refused for %v, want %v", folder, all.Refused, want.Refused)
		}
		if !reflect.DeepEqual(*got, want) {
			t.Errorf("%s: %+v, want %+v", folder, *got, want)
		}
	}
	for _, wrong := range []string{"none", "", "../x"} {
		all, err := l.FoldersInfo(t.Context(), []collection.NewFolder{{Path: l.path(wrong), IncludeSubfolders: true}, {Path: l.path("docs"), IncludeSubfolders: true}})
		if err != nil || len(all.Folders) != 2 {
			t.Fatalf("%q: %+v, %v", wrong, all, err)
		}
		for _, f := range all.Folders {
			if (f.Gone == "") != (f.Path == l.path("docs")) {
				t.Errorf("%q: %s says %q", wrong, f.Path, f.Gone)
			}
		}
	}
}

// Several folders together: what comes with another one does not count twice, and one that
// lies behind the folder of somebody else does not come with it.
func TestFoldersInfoTogether(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/cps1/roms", "games/cps2", "games/snes", "games/other/mine", "games/out/keep", "docs")
	l.create("Other", collection.Archive, "games/other")
	l.create("Games", collection.Archive)
	_, err := l.SetExclusions(t.Context(), []string{l.path("games/out")})
	l.must(err)
	for _, tt := range []struct {
		folders, want string
		top           bool
		name, refused string // for a new collection
	}{
		{folders: "", want: ""},
		{folders: "games/snes games/cps1 games/cps2", want: "games/cps1 games/cps2 games/snes", name: "Games 2"},
		{folders: "games/cps1/roms games/cps1 games/cps1", want: "games/cps1", name: "Cps1"},
		{folders: "games games/cps1 games/other/mine games/out/keep", want: "games games/other/mine games/out/keep"},
		{folders: "games games/cps1", top: true, want: "games games/cps1"},
		{folders: "games/cps1 docs", want: "docs games/cps1"},
		{folders: "games docs", want: "docs games"}, // the storage folder is no name
		{folders: "games games/other", want: "games games/other", refused: "belongs to Other"},
	} {
		var ask []collection.NewFolder
		for folder := range strings.FieldsSeq(tt.folders) {
			ask = append(ask, collection.NewFolder{Path: l.path(folder), IncludeSubfolders: !tt.top})
		}
		got, err := l.FoldersInfo(t.Context(), ask)
		l.must(err)
		var paths []string
		for _, f := range got.Folders {
			paths = append(paths, strings.TrimPrefix(f.Path, l.path("")))
		}
		if has := strings.Join(paths, " "); strings.ReplaceAll(has, "/games", "games") != tt.want && has != tt.want {
			t.Errorf("%s: %q, want %q", tt.folders, has, tt.want)
		}
		if got.Name != tt.name || (got.Refused[""] == "") != (tt.refused == "") || !strings.Contains(got.Refused[""], tt.refused) {
			t.Errorf("%s: the name %q, refused %q; want %q and %q", tt.folders, got.Name, got.Refused[""], tt.name, tt.refused)
		}
		// What it says can be created, all at once.
		if len(got.Folders) > 0 {
			ask = nil
			for _, f := range got.Folders {
				ask = append(ask, collection.NewFolder{Path: f.Path, IncludeSubfolders: !tt.top})
			}
			_, err := l.Create(t.Context(), collection.Changes{Name: new("Try"), Kind: new(collection.Archive)}, ask)
			if (err == nil) != (tt.refused == "") {
				t.Errorf("%s: creating it says %v", tt.folders, err)
			}
			if err == nil {
				l.must(l.Delete(t.Context(), "try"))
			}
		}
	}
}

// All folders are added, or none.
func TestAddFolders(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/cps1", "games/cps2", "games/snes")
	l.create("Taken", collection.Archive, "games/snes")
	l.create("Retro", collection.Archive)
	add := func(folders ...string) error {
		var all []collection.NewFolder
		for _, f := range folders {
			all = append(all, collection.NewFolder{Path: l.path(f), IncludeSubfolders: true})
		}
		added, err := l.AddFolders(t.Context(), "retro", all)
		if err == nil && len(added) != len(folders) {
			t.Errorf("added %+v, want %q", added, folders)
		}
		return err
	}
	wantFault(t, add("games/cps1", "games/snes", "games/cps2"), fault.Conflict, l.path("games/snes")+" belongs to Taken.")
	wantFault(t, add("games/cps1", "games/none"), fault.BadRequest, "")
	wantFault(t, add(), fault.BadRequest, "")
	if f := l.get("retro").Folders; len(f) != 0 {
		t.Errorf("a refused request has added %+v", f)
	}
	l.must(add("games/cps1", "games/cps2"))
	if f := l.get("retro").Folders; len(f) != 2 {
		t.Errorf("the collection has %+v", f)
	}
}

// The dialog proposes a name that the new collection can get.
func TestFoldersInfoProposesAFreeName(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "old/games", "new/games")
	l.create("GAMES", collection.Archive, "old/games")
	info, err := l.FoldersInfo(t.Context(), []collection.NewFolder{{Path: l.path("new/games"), IncludeSubfolders: true}})
	l.must(err)
	if info.Name == "" || strings.EqualFold(info.Name, "games") {
		t.Errorf("the name is %q", info.Name)
	}
	l.create(info.Name, collection.Archive, "new/games")
}

// Known is what the dialog with the folders shows.
func TestKnown(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/retro/snes", "games2", "plain/sub", "left")
	l.create("A", collection.Archive, "games")
	l.create("B", collection.Archive, "games/retro")
	l.create("C", collection.Archive, "games2")
	if _, err := l.add("b", "plain", false); err != nil {
		t.Fatal(err)
	}
	_, err := l.SetExclusions(t.Context(), []string{l.path("left"), l.path("games/retro/snes")})
	l.must(err)
	for folder, want := range map[string]map[string]storage.Facts{
		"":            {"games": {Collection: "a", CollectionsInside: []string{"b"}}, "games2": {Collection: "c"}, "plain": {Collection: "b"}, "left": {}},
		"games":       {"retro": {Collection: "b"}, "new": {Collection: "a"}},
		"games/retro": {"snes": {}, "nes": {Collection: "b"}},
		"plain":       {"sub": {}},
	} {
		got, err := l.Known(t.Context(), folder, slices.Collect(maps.Keys(want)))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("in %q: %+v, %v, want %+v", folder, got, err, want)
		}
	}
}
