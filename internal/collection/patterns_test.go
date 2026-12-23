package collection_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

func TestCheckPatterns(t *testing.T) {
	t.Parallel()
	got, err := collection.CheckPatterns([]string{" *.iso ", "cache/", "*.iso", "[a]\\b", "ż?", ".Trash*/"})
	if want := []string{"*.iso", "cache/", "[a]\\b", "ż?", ".Trash*/"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
	if got, err := collection.CheckPatterns(nil); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no patterns are %#v, %v", got, err)
	}
	for _, wrong := range []string{"", " ", "/", "a/b", "a/b/", "/a", ".", "..", "../", "*", "*/", "?*?", "a\x00", "a\tb", strings.Repeat("a", 256), "\xff"} {
		if _, err := collection.CheckPatterns([]string{"ok", wrong}); err == nil {
			t.Errorf("%q is a pattern", wrong)
		} else {
			wantFault(t, err, fault.BadRequest, "")
		}
	}
	many := make([]string, collection.MaxPatterns+1)
	for i := range many {
		many[i] = fmt.Sprint(i, ".x")
	}
	if _, err := collection.CheckPatterns(many[:collection.MaxPatterns]); err != nil {
		t.Errorf("%d patterns are refused: %v", collection.MaxPatterns, err)
	}
	if _, err := collection.CheckPatterns(append(many, many[0])); err == nil {
		t.Errorf("%d patterns are allowed", len(many))
	}
}

// What a pattern matches, by itself and next to the folders of the collections.
func TestPatternsInTheLayout(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/a/node_modules/keep", "work/.cache", "vm/node_modules")
	if got, err := l.Patterns(t.Context()); err != nil || len(got) != 22 || got[0] != "node_modules/" || got[21] != "lost+found/" {
		t.Errorf("a new catalog has %q, %v", got, err)
	}
	l.create("A", collection.Archive, "games")
	l.create("B", collection.Archive, "games/a/node_modules/keep")
	l.create("C", collection.Archive, "work/.cache")
	_, err := l.SetExclusions(t.Context(), []string{l.path("vm")})
	l.must(err)
	before, err := l.Layout(t.Context())
	l.must(err)
	drain(l.events.C)
	patterns, err := l.SetPatterns(t.Context(), []string{"node_modules/", ".cache/", "*.tmp", "a*b*c", "?.txt", "[x].log", ".tapeshelf-*", "Thumbs.db"})
	l.must(err)
	if len(patterns) != 8 {
		t.Errorf("the patterns are %q", patterns)
	}
	if !published[events.SetupUpdated](l.events.C) {
		t.Error("no event says that the list has changed")
	}
	layout, err := l.Layout(t.Context())
	l.must(err)
	if layout.SameIn("work", &before) || before.SameIn("music", &layout) {
		t.Error("other patterns are the same layout")
	}
	if !slices.Equal(layout.Patterns(), patterns) {
		t.Errorf("the layout has %q", layout.Patterns())
	}

	for name, want := range map[string]string{
		"x.tmp": "*.tmp", ".tmp": "*.tmp", "x.TMP": "", "x.tmp.gz": "", "Thumbs.db": "Thumbs.db", "thumbs.db": "",
		"axbxc": "a*b*c", "abc": "a*b*c", "abcb": "", "aXbYcZ": "", "a.txt": "?.txt", "ż.txt": "?.txt", "ab.txt": "", ".txt": "",
		"x.log": "", "[x].log": "[x].log", "node_modules": "", catalog.Marker: "", ".tapeshelf-other": ".tapeshelf-*",
	} {
		if got := layout.FileLeftOut(name); got != want {
			t.Errorf("the file %q is left out by %q, want %q", name, got, want)
		}
	}

	a, b, c := l.number("a"), l.number("b"), l.number("c")
	for _, tt := range []struct {
		folder  string
		owner   int64
		pattern string // LeftOutBy
	}{
		{"games/a", a, ""},
		{"games/a/node_modules", 0, "node_modules/"},
		{"games/a/node_modules/x/y", 0, "node_modules/"},
		{"games/a/node_modules/keep", b, ""}, // chosen by its path
		{"games/a/node_modules/keep/node_modules", 0, "node_modules/"},
		{"games/a/node_modules_old", a, ""},
		{"games/.cache", 0, ".cache/"},
		{"work/.cache", c, ""},
		{"work/.cache/sub", c, ""},
		{"vm/node_modules", 0, "node_modules/"}, // in a folder that is left out on purpose, see Excluded
		{"music/node_modules", 0, "node_modules/"},
	} {
		if source, ok := layout.Owner(tt.folder); source.Collection != tt.owner || ok != (tt.owner != 0) {
			t.Errorf("%q belongs to %d, want %d", tt.folder, source.Collection, tt.owner)
		}
		if got := layout.LeftOutBy(tt.folder); got != tt.pattern {
			t.Errorf("%q is left out by %q, want %q", tt.folder, got, tt.pattern)
		}
		if left := layout.LeftOut(tt.folder); left != (tt.owner == 0 && (tt.pattern != "" || strings.HasPrefix(tt.folder, "vm/"))) {
			t.Errorf("%q is left out: %t", tt.folder, left)
		}
	}
	if !layout.Excluded("vm/node_modules") || layout.Excluded("music/node_modules") {
		t.Error("only vm is left out on purpose")
	}

	// A scan records nothing that a pattern matches.
	scan, err := l.catalog.StartScan(t.Context(), catalogtest.Now)
	l.must(err)
	changes, err := l.catalog.RecordScan(t.Context(), catalog.Batch{
		Scan: scan, Collection: a, Belongs: collection.Owns(a),
		Found: []catalog.Found{{Path: "games/a/f", Size: 1}, {Path: "games/a/x.tmp", Size: 1}, {Path: "games/a/node_modules/f", Size: 1}, {Path: "games/a/" + catalog.Marker, Size: 1}},
	})
	l.must(err)
	if changes.New != 2 {
		t.Errorf("recorded %+v, want the file and the marker", changes)
	}
}

// Only a folder with the snapshots of a NAS that is left out as a whole is skipped.
func TestSkippedFolders(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games", "work/@Recently-Snapshot/daily/work", "free/one/two/three", "free/one/two/#snapshot")
	_, err := l.SetPatterns(t.Context(), []string{"node_modules/", "@Recently-Snapshot/", "#*/", "*.tmp"})
	l.must(err)
	l.create("A", collection.Archive, "games")
	l.create("B", collection.Archive, "work/@Recently-Snapshot/daily/work")
	_, err = l.SetExclusions(t.Context(), []string{l.path("vm"), l.path("music/.zfs")})
	l.must(err)
	layout, err := l.Layout(t.Context())
	l.must(err)
	for folder, want := range map[string]bool{
		"": false, "games": false, "games/x": false, "free": false,
		"games/@Recently-Snapshot": true, "games/@Recently-Snapshot/daily/x": true, "games/x/y/z/#snapshot": true, "free/#snapshot": true,
		"games/@Recently-Snapshots": false, "games/snapshot": false, "games/#recycle": false, "games/node_modules": false,
		"games/.zfs": false, "games/.zfs/snapshot/x": false, // no pattern leaves it out
		"music/.zfs": true, "music/.zfs/snapshot": true, // left out on purpose
		"vm": false, "vm/x": false, "vm/#snapshot": true,
		"games/node_modules/#snapshot": true,
		// They lead to the folder of a collection, or are in one.
		"work/@Recently-Snapshot": false, "work/@Recently-Snapshot/daily": false, "work/@Recently-Snapshot/daily/work": false, "work/@Recently-Snapshot/daily/work/x": false,
		"work/@Recently-Snapshot/daily/work2": true, "work/@Recently-Snapshot/weekly": true,
	} {
		if got := layout.Skipped(folder); got != want {
			t.Errorf("%q is skipped: %t, want %t", folder, got, want)
		}
	}
	// So its files are not counted together with the folder around it.
	for folder, want := range map[string]bool{"free/one/two/three": true, "free/one/two/#snapshot": false} {
		info, err := l.FoldersInfo(t.Context(), []collection.NewFolder{{Path: l.path(folder)}})
		l.must(err)
		if info.Folders[0].Deep != want {
			t.Errorf("%q is counted with the folder around it: %t, want %t", folder, info.Folders[0].Deep, want)
		}
	}
}

// drain empties a channel.
func drain[T any](c <-chan T) {
	for {
		select {
		case <-c:
		default:
			return
		}
	}
}

func published[E any](c <-chan events.Message) bool {
	for {
		select {
		case m := <-c:
			if _, ok := m.Event.(E); ok {
				return true
			}
		default:
			return false
		}
	}
}

// LeaveOut takes out what a scan has found, as long as the patterns still match it.
func TestLeaveOut(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "games/a/node_modules", "games/b/.cache")
	l.create("Games", collection.Archive, "games")
	_, err := l.SetPatterns(t.Context(), []string{}) // the files were there before the patterns
	l.must(err)
	l.record("games", []string{"games/a/f", "games/a/x.tmp", "games/a/node_modules/f", "games/a/node_modules/written", "games/b/.cache/f", "games/b/y.tmp"})
	l.verified("games", "games/a/node_modules")
	files := l.files("games")
	ids := []int64{files["games/a/x.tmp"].ID, files["games/b/y.tmp"].ID, files["games/a/f"].ID}
	before := l.statistics("games")

	// The list alone changes nothing.
	_, err = l.SetPatterns(t.Context(), []string{"node_modules/", "*.tmp"})
	l.must(err)
	if got := l.statistics("games"); got != before {
		t.Errorf("after the patterns, the collection has %+v, want %+v", got, before)
	}
	l.published()

	// Not while a job of the collection runs.
	end := l.job("games", true)
	done, err := l.LeaveOut(t.Context(), l.number("games"), []string{"games/a/node_modules", "games/b/.cache"}, ids)
	if err != nil || done {
		t.Errorf("while a job runs: %t, %v", done, err)
	}
	if got := l.statistics("games"); got != before {
		t.Errorf("while a job runs, the collection has %+v, want %+v", got, before)
	}
	end()

	done, err = l.LeaveOut(t.Context(), l.number("games"), []string{"games/a/node_modules", "games/b/.cache"}, ids)
	if err != nil || !done {
		t.Fatalf("%t, %v", done, err)
	}
	var got []string
	for path, f := range l.files("games") {
		got = append(got, path+" "+string(f.NAS))
	}
	slices.Sort(got)
	// .cache/ is no pattern now, and games/a/f does not match one.
	want := []string{"games/a/f present", "games/a/node_modules/f left", "games/a/node_modules/written left", "games/b/.cache/f present"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := l.published(); got != "games" {
		t.Errorf("events for %q", got)
	}
	// Once more is nothing more, and a collection that is gone is no error.
	if done, err := l.LeaveOut(t.Context(), l.number("games"), []string{"games/a/node_modules"}, ids); err != nil || !done || l.published() != "" {
		t.Errorf("again: %t, %v", done, err)
	}
	if done, err := l.LeaveOut(t.Context(), 999, []string{"games/a/node_modules"}, ids); err != nil || !done {
		t.Errorf("without the collection: %t, %v", done, err)
	}
}
