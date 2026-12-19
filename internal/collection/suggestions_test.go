package collection_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

const (
	kb = int64(1) << 10
	mb = int64(1) << 20
)

// seen stores the statistics of a complete scan.
func (l *library) seen(stats []catalog.FolderStats) {
	l.t.Helper()
	ctx := l.t.Context()
	scan, err := l.catalog.StartScan(ctx, catalogtest.Now)
	l.must(err)
	before, err := l.catalog.FolderStats(ctx)
	l.must(err)
	var gone []string
	for _, f := range before {
		gone = append(gone, f.Path)
	}
	l.must(l.catalog.SetFolderStats(ctx, scan, stats, gone))
	l.must(l.catalog.FinishScan(ctx, scan, catalogtest.Now, nil))
}

func (l *library) suggestions() *collection.Suggestions {
	l.t.Helper()
	s, err := l.Suggestions(l.t.Context())
	l.must(err)
	return s
}

// only returns the only new suggestion.
func (l *library) only() collection.Suggestion {
	l.t.Helper()
	s := l.suggestions()
	if len(s.New) != 1 {
		l.t.Fatalf("%d suggestions: %s", len(s.New), l.summary())
	}
	return s.New[0]
}

// summary has one line for each suggestion and each guess, with paths from the storage
// folder on.
func (l *library) summary() string {
	s := l.suggestions()
	rel := func(path string) string { return strings.TrimPrefix(path, l.storage+"/") }
	var lines []string
	for _, n := range s.New {
		var folders []string
		for _, f := range n.Folders {
			folders = append(folders, rel(f))
		}
		lines = append(lines, fmt.Sprintf("%s (%s, %s): %s", n.Name, n.Kind, n.Reason, strings.Join(folders, " ")))
	}
	for _, f := range s.Folders {
		line := fmt.Sprintf("%s is %s: %s", rel(f.Path), f.Reason, f.Action)
		if f.Kind != "" || f.To != "" {
			line += " " + string(f.Kind) + f.To
		}
		if f.Suggestion != "" {
			i := slices.IndexFunc(s.New, func(n collection.Suggestion) bool { return n.ID == f.Suggestion })
			line += " in " + s.New[i].Name
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func TestSuggestions(t *testing.T) {
	for _, c := range []struct {
		name string
		make func(l *library) []catalog.FolderStats
		want string
	}{
		{"nothing scanned", nil, ""},
		{"nothing there", func(*library) []catalog.FolderStats { return []catalog.FolderStats{{}} }, ""},
		{"each large folder has a collection of its own", func(*library) []catalog.FolderStats {
			return collection.StatsOf(collection.Several("games/*/a.bin", 30, 40*gb, 800, 500), collection.Several("films/*/a.bin", 30, 20*gb, 800))
		}, `Games (archive, quiet): games
Films (archive, quiet): films
games is quiet: create archive in Games
films is quiet: create archive in Films`},
		{"small ones of the same kind share one", func(*library) []catalog.FolderStats {
			return collection.StatsOf(collection.Several("Letters/*.odt", 100, 200*kb, 5, 30, 80, 700), collection.Several("code/*.c", 50, 20*kb, 5, 30, 80, 700),
				collection.Several("notes/*.txt", 50, 10*kb, 5, 30, 80, 700), collection.Several("scans/*.tif", 50, 10*mb, 700))
		}, `Scans (photos, pictures): scans
Letters, code & more (snapshot, small_folders): Letters code notes
scans is pictures: create photos in Scans
Letters is often_changed: create snapshot in Letters, code & more
code is often_changed: create snapshot in Letters, code & more
notes is often_changed: create snapshot in Letters, code & more`},
		{"what is inside differs", func(*library) []catalog.FolderStats {
			return collection.StatsOf(collection.Several("home/docs/*.odt", 100, 200*kb, 5, 30, 80, 700), collection.Several("home/Downloads/*.zip", 60, 50*mb, 5, 20, 45, 80),
				collection.Several("home/old/*.avi", 60, 700*mb, 700))
		}, `Old (archive, quiet): home/old
Docs (snapshot, often_changed): home/docs
home is mixed: none
home/Downloads is short_lived: leave_out
home/docs is often_changed: create snapshot in Docs
home/old is quiet: create archive in Old`},
		{"the numbers say little", func(*library) []catalog.FolderStats {
			return collection.StatsOf(collection.Several("a/*.bin", 5, gb, 700), collection.Several("b/*.bin", 100, 30*mb, 100, 200, 300, 350, 500), collection.Several("c/*/x.bin", 100, mb, 3),
				collection.Several("d/*.bin", 100, 10*mb, 100, 700))
		}, `a is few_files: none
b is unclear: none
d is partly_changing: create archive
c is same_date: none`},
		{"it fits into a collection", func(l *library) []catalog.FolderStats {
			l.must(os.MkdirAll(l.path("docs"), 0o755))
			l.create("Papers", collection.Snapshot, "docs")
			return collection.StatsOf(collection.Several("docs/*.odt", 100, 200*kb, 700), collection.Several("code/*.c", 50, 20*kb, 5, 30, 80, 700))
		}, `code is often_changed: add papers`},
		{"a stopped collection gets nothing", func(l *library) []catalog.FolderStats {
			l.must(os.MkdirAll(l.path("docs"), 0o755))
			l.must(l.Stop(l.t.Context(), l.create("Papers", collection.Snapshot, "docs").ID))
			return collection.StatsOf(collection.Several("docs/*.odt", 100, 200*kb, 700), collection.Several("code/*.c", 50, 20*kb, 5, 30, 80, 700))
		}, `Code (snapshot, often_changed): code
code is often_changed: create snapshot in Code`},
		{"a collection for something large gets nothing small", func(l *library) []catalog.FolderStats {
			l.must(os.MkdirAll(l.path("games"), 0o755))
			l.create("Games", collection.Archive, "games")
			return collection.StatsOf(collection.Several("games/*/a.bin", 30, 40*gb, 800), collection.Several("tapes/*.wav", 50, 600*mb, 800))
		}, `Tapes (archive, quiet): tapes
tapes is quiet: create archive in Tapes`},
		{"names that are taken", func(l *library) []catalog.FolderStats {
			l.must(os.MkdirAll(l.path("z"), 0o755))
			l.must(os.MkdirAll(l.path("y"), 0o755))
			l.create("games", collection.Archive, "z")
			l.create("Ann games", collection.Archive, "y")
			return collection.StatsOf(collection.Several("ann/games/*/a.bin", 30, 40*gb, 800), collection.Several("ann/x/*.zip", 60, 10*gb, 5, 20, 45, 80),
				collection.Several("bob/games/*/a.bin", 30, 20*gb, 800), collection.Several("bob/x/*.zip", 60, 5*gb, 5, 20, 45, 80))
		}, `Ann games 2 (archive, quiet): ann/games
Bob games (archive, quiet): bob/games
ann is mixed: none
ann/games is quiet: create archive in Ann games 2
ann/x is short_lived: leave_out
bob is mixed: none
bob/games is quiet: create archive in Bob games
bob/x is short_lived: leave_out`},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLibrary(t)
			if c.make != nil {
				l.seen(c.make(l))
			}
			if got := l.summary(); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
			if at := l.suggestions().ScannedAt; (at == nil) != (c.make == nil) {
				t.Errorf("scanned at %v", at)
			}
		})
	}
}

// Ten are enough to read, and ten folders to have together.
func TestManyFolders(t *testing.T) {
	l := newLibrary(t)
	var all []catalog.FolderStats
	for i := range 12 {
		all = append(all, collection.StatsOf(collection.Several(fmt.Sprintf("large%02d/*/a.bin", i), 30, 20*gb, 800), collection.Several(fmt.Sprintf("small%02d/*.bin", i), 30, gb, 800))...)
	}
	// Each call has made a folder above its own ones.
	all = slices.DeleteFunc(all, func(f catalog.FolderStats) bool { return f.Path == "" })
	l.seen(append([]catalog.FolderStats{{ScannedAt: all[0].ScannedAt}}, all...))
	s := l.suggestions()
	if len(s.New) != 10 || len(s.Folders) != 24 {
		t.Errorf("%d suggestions and %d guesses", len(s.New), len(s.Folders))
	}
	// The small ones have less than any large one, so they are among those that are left.
	for _, n := range s.New {
		if len(n.Folders) != 1 {
			t.Errorf("%s has %d folders", n.Name, len(n.Folders))
		}
	}
	for _, f := range s.Folders {
		if strings.Contains(f.Path, "small") && (f.Action != collection.GuessNew || f.Suggestion != "") {
			t.Errorf("%+v", f)
		}
	}
}

// A snapshot collection has to fit on one tape, so its folders together have at most 1 TB,
// also after adding one to a collection that exists.
func TestSnapshotsFitOnATape(t *testing.T) {
	l := newLibrary(t)
	large := func(folder string) catalog.FolderStats { // 190 GB
		return collection.StatsOf(collection.Several(folder+"/*.odt", 100, 200*kb, 5, 30, 80, 700), collection.Several(folder+"/*.psd", 12_000, 15_800_000, 5, 30, 80, 700))[1]
	}
	stats := []catalog.FolderStats{{ScannedAt: large("a").ScannedAt}}
	for _, folder := range []string{"a", "b", "c", "d", "e", "f"} {
		stats = append(stats, large(folder))
		l.must(os.MkdirAll(l.path(folder), 0o755))
	}
	l.seen(stats)
	one := l.only()
	if one.Kind != collection.Snapshot || len(one.Folders) != 5 {
		t.Fatalf("%s", l.summary())
	}
	l.accept(one.ID)
	if got, want := l.summary(), "F (snapshot, often_changed): f\nf is often_changed: create snapshot in F"; got != want {
		t.Errorf("then there is\n%s\nwant\n%s", got, want)
	}
}

// games puts a folder with 30 games on the disk and into the statistics.
func games(t *testing.T) *library {
	l := newLibrary(t, "games", "other")
	l.seen(collection.StatsOf(collection.Several("games/*/a.bin", 30, 40*gb, 800, 500)))
	return l
}

func (l *library) accept(id string) (*collection.Collection, bool) {
	l.t.Helper()
	c, created, err := l.AcceptSuggestion(l.t.Context(), id)
	l.must(err)
	return c, created
}

func TestAcceptAndUndo(t *testing.T) {
	l := games(t)
	ctx := t.Context()
	one := l.only()
	c, created := l.accept(one.ID)
	if !created || c.Name != "Games" || c.LabelName != "Games" || c.Kind != one.Kind || *c.Settings.Archive != *one.Settings.Archive || c.State != collection.Active ||
		len(c.Folders) != 1 || c.Folders[0].Path != l.path("games") || !c.Folders[0].IncludeSubfolders || c.Copies != 1 {
		t.Errorf("accepting %+v made %+v", one, c)
	}
	if got := l.published(); got != "games" {
		t.Errorf("published %q", got)
	}
	s := l.suggestions()
	if len(s.New) != 0 || len(s.Folders) != 0 || len(s.Accepted) != 1 {
		t.Fatalf("then there are %+v", s)
	}
	a := s.Accepted[0]
	if a.Collection != c.ID || !a.CanUndo || a.ID != one.ID || a.Reason != one.Reason || a.Facts != one.Facts || !slices.Equal(a.Folders, one.Folders) || a.Name != one.Name {
		t.Errorf("accepted %+v, want %+v", a, one)
	}

	// A second click, or another tab, gets the same collection.
	if again, created := l.accept(one.ID); created || again.ID != c.ID {
		t.Errorf("the second time made %+v", again)
	}
	if got := l.published(); got != "" {
		t.Errorf("the second time published %q", got)
	}

	l.must(l.UndoSuggestion(ctx, one.ID))
	if got := l.published(); got != "games" {
		t.Errorf("undo published %q", got)
	}
	if all, err := l.List(ctx); err != nil || len(all) != 0 {
		t.Errorf("undo left %+v, %v", all, err)
	}
	wantFault(t, l.UndoSuggestion(ctx, one.ID), fault.NotFound, "nothing to undo")

	// It is a suggestion again, the same one, and can be accepted again.
	if now := l.only(); now.ID != one.ID {
		t.Errorf("after undo it is %+v", now)
	}
	if _, created := l.accept(one.ID); !created {
		t.Error("accepting again made nothing")
	}
}

// Two tabs at the same moment make one collection and remove it once.
func TestAcceptAndUndoAtOnce(t *testing.T) {
	l := games(t)
	id := l.only().ID
	made := make([]bool, 8)
	for i, err := range atOnce(len(made), func(i int) (err error) {
		_, made[i], err = l.AcceptSuggestion(t.Context(), id)
		return err
	}) {
		if err != nil {
			t.Errorf("%d: %v", i, err)
		}
	}
	if n := len(slices.DeleteFunc(made, func(created bool) bool { return !created })); n != 1 {
		t.Errorf("created %d times", n)
	}
	if all, err := l.List(t.Context()); err != nil || len(all) != 1 {
		t.Errorf("%d collections, %v", len(all), err)
	}
	if n := failed(t, atOnce(8, func(int) error { return l.UndoSuggestion(t.Context(), id) }), fault.NotFound); n != 7 {
		t.Errorf("undo failed %d times, want 7", n)
	}
}

func TestAcceptWhatIsNotThere(t *testing.T) {
	l := games(t)
	for id, code := range map[string]fault.Code{
		"": fault.NotFound, "games": fault.NotFound, "0011": fault.NotFound,
		"0011223344556677": fault.Conflict, // as of yesterday
	} {
		_, _, err := l.AcceptSuggestion(t.Context(), id)
		wantFault(t, err, code, "")
		wantFault(t, l.UndoSuggestion(t.Context(), id), fault.NotFound, "")
	}
	if all, err := l.List(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("%+v, %v", all, err)
	}
}

// What somebody has seen a while ago is not created in another way.
func TestAcceptAfterAChange(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(l *library)
		want   string
	}{
		{"somebody has taken the name", func(l *library) { l.create("Games", collection.Archive, "other") }, "have changed"},
		{"the folder has a collection", func(l *library) { l.create("Mine", collection.Archive, "games") }, "have changed"},
		{"the folder is left out", func(l *library) {
			_, err := l.SetExclusions(l.t.Context(), []string{l.path("games")})
			l.must(err)
		}, "have changed"},
		{"a scan has found something else", func(l *library) {
			l.seen(collection.StatsOf(collection.Several("games/*/a.bin", 30, 40*gb, 100, 500)))
		}, "have changed"},
		{"the folder is gone", func(l *library) { l.must(os.RemoveAll(l.path("games"))) }, "Nothing was created"},
	} {
		l := games(t)
		id := l.only().ID
		c.change(l)
		before, err := l.List(t.Context())
		l.must(err)
		_, _, err = l.AcceptSuggestion(t.Context(), id)
		wantFault(t, err, fault.Conflict, c.want)
		if after, err := l.List(t.Context()); err != nil || len(after) != len(before) {
			t.Errorf("%s: %d collections, %v", c.name, len(after), err)
		}
	}

	// A scan with other numbers that lead to the same collection is no change.
	l := games(t)
	id := l.only().ID
	l.seen(collection.StatsOf(collection.Several("games/*/a.bin", 31, 40*gb, 800, 500)))
	if _, created := l.accept(id); !created {
		t.Error("one more game, and nothing was created")
	}
}

func TestWhatStopsUndo(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(l *library, c *collection.Collection)
		want   string
	}{
		{"a setting", func(l *library, c *collection.Collection) {
			_, err := l.Update(l.t.Context(), c.ID, c.Version, collection.Changes{Copies: new(2)})
			l.must(err)
		}, "changed the settings"},
		{"one more folder", func(l *library, c *collection.Collection) {
			_, err := l.add(c.ID, "other", true)
			l.must(err)
		}, "changed the folders of Games"},
		{"a folder less", func(l *library, c *collection.Collection) {
			l.must(l.RemoveFolder(l.t.Context(), c.ID, c.Folders[0].ID))
		}, "changed the folders of Games"},
		{"a job", func(l *library, c *collection.Collection) { l.job(c.ID, false) }, ""},
		{"a tape", func(l *library, c *collection.Collection) {
			l.scan(c.ID, "games")
			l.write(c.ID, "games")
		}, "has a tape"},
		{"an item for later", func(l *library, c *collection.Collection) {
			l.find(c.ID, "games/a/x", 30)
			l.choose(l.later("games/a"))
		}, "or the choice of items"},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := games(t)
			id := l.only().ID
			made, _ := l.accept(id)
			c.change(l, made)
			if l.suggestions().Accepted[0].CanUndo {
				t.Error("the suggestions offer to undo it")
			}
			wantFault(t, l.UndoSuggestion(t.Context(), id), fault.Conflict, c.want)
			if _, err := l.Get(t.Context(), made.ID); err != nil {
				t.Error(err)
			}
		})
	}
	// A scan alone uses nothing.
	l := games(t)
	id := l.only().ID
	made, _ := l.accept(id)
	l.scan(made.ID, "games")
	l.must(l.UndoSuggestion(t.Context(), id))

	// Only collections from a suggestion can be undone.
	if l.create("Mine", collection.Archive, "other"); len(l.suggestions().Accepted) != 0 {
		t.Error("a collection of the user is among the accepted ones")
	}
}

func TestSuggestionsStopWithTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := games(t).Suggestions(ctx); err == nil {
		t.Error("there is an answer after the end of the request")
	}
}
