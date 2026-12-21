package collection_test

import (
	"fmt"
	"math/rand/v2"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	pages "github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// later and now are entries of a choice. path is "" for everything.
func (l *library) later(path string) collection.ItemChoice {
	return l.entry(path, collection.ItemsLater)
}

// itemAt returns the number of an item of "games".
func (l *library) itemAt(name string) int64 {
	l.t.Helper()
	list, err := l.Items(l.t.Context(), "games", collection.ItemFilter{Folder: l.path(path.Dir(name)), Show: catalog.ShowAll}, pages.Request{Limit: 100})
	l.must(err)
	for _, e := range list.Items {
		if e.Item != nil && e.Path == l.path(name) {
			return e.Item.ID
		}
	}
	l.t.Fatalf("there is no item %s", name)
	return 0
}

func (l *library) now(path string) collection.ItemChoice { return l.entry(path, collection.ItemsNow) }

func (l *library) entry(path, to string) collection.ItemChoice {
	if path == "" {
		return collection.ItemChoice{All: true, To: to}
	}
	return collection.ItemChoice{Path: new(l.path(path)), To: to}
}

// choose stores a choice for "games" and checks that a dry run has promised the same.
func (l *library) choose(choices ...collection.ItemChoice) *collection.Choice {
	l.t.Helper()
	ctx, before := l.t.Context(), l.get("games")
	request := collection.ChoiceRequest{Version: before.Version, Changes: choices}
	promised, err := l.Choose(ctx, "games", request, lto5, true)
	l.must(err)
	if after := l.get("games"); after.Version != before.Version || after.Statistics != before.Statistics {
		l.t.Errorf("a dry run has changed %+v to %+v", before, after)
	}
	got, err := l.Choose(ctx, "games", request, lto5, false)
	l.must(err)
	promised.Version = got.Version
	if a, b := shown(promised), shown(got); a != b {
		l.t.Errorf("%+v gives %s, but a dry run said %s", choices, b, a)
	}
	return got
}

func shown(c *collection.Choice) string {
	tapes := "?"
	if c.TapesNeeded != nil {
		tapes = fmt.Sprint(*c.TapesNeeded)
	}
	return fmt.Sprintf("now %d items %d, later %d items %d, was %d, tapes %s, jobs %v, removed %v",
		c.Now.Items, c.Now.Bytes, c.Later.Items, c.Later.Bytes, c.WasNow, tapes, c.Jobs, c.RemovedJobs)
}

// chosen returns the items of "games" with their choice, by path: "g/a now, g/b later, g/c -".
func (l *library) chosen() string {
	l.t.Helper()
	var all []string
	for _, e := range l.allItems(catalog.ShowAll) {
		choice := "-"
		if e.Item.Open() {
			if choice = collection.ItemsNow; e.Item.Later {
				choice = collection.ItemsLater
			}
		}
		all = append(all, strings.TrimPrefix(e.Path, l.storage+"/")+" "+choice)
	}
	slices.Sort(all)
	return strings.Join(all, ", ")
}

// allItems returns the items in all folders, as somebody finds them who opens each one.
func (l *library) allItems(show catalog.Show) (all []collection.ItemEntry) {
	l.t.Helper()
	folders := []string{""}
	for len(folders) > 0 {
		page, err := l.Items(l.t.Context(), "games", collection.ItemFilter{Folder: folders[0], Show: show}, paging{Limit: 1000})
		l.must(err)
		folders = folders[1:]
		for _, e := range page.Items {
			if e.Item != nil {
				all = append(all, e)
			} else if e.Folder.Items > 0 {
				folders = append(folders, e.Path)
			}
		}
	}
	return all
}

// list returns entries of the list of items, for a query of three in a page.
func (l *library) list(folder string, show catalog.Show, names string) []collection.ItemEntry {
	l.t.Helper()
	if folder != "" {
		folder = l.path(folder)
	}
	return catalogtest.All(l.t, 3, func(p paging) (pages.Page[collection.ItemEntry], error) {
		return l.Items(l.t.Context(), "games", collection.ItemFilter{Folder: folder, Show: show, Names: names}, p)
	})
}

func (l *library) wantChosen(when, want string) {
	l.t.Helper()
	if got := l.chosen(); got != want {
		l.t.Errorf("%s: the items are\n%s\nwant\n%s", when, got, want)
	}
}

func (l *library) setNewItems(to string) {
	l.t.Helper()
	_, err := l.Update(l.t.Context(), "games", l.get("games").Version, collection.Changes{Archive: &collection.ArchiveChanges{NewItems: &to}})
	l.must(err)
}

func TestChoose(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "h", "other")
	l.create("Games", collection.Archive, "g", "h")
	l.create("Other", collection.Archive, "other")
	l.find("games", "g/a/x", 30, "g/a/y", 10, "g/b/x", 1400, "h/c", 20)
	l.published()

	for _, test := range []struct {
		name    string
		choices []collection.ItemChoice
		want    string
		items   string
	}{
		{"everything, then one folder", []collection.ItemChoice{l.later(""), l.now("g")},
			"now 2 items 1440, later 1 items 20, was 1460, tapes 2, jobs [], removed []", "g/a now, g/b now, h/c later"},
		{"an item", []collection.ItemChoice{l.later("g/b")}, "now 1 items 40, later 2 items 1420, was 1440, tapes 1, jobs [], removed []", "g/a now, g/b later, h/c later"},
		{"a folder in an item", []collection.ItemChoice{l.later("g/a/deeper")}, "now 1 items 40, later 2 items 1420, was 40, tapes 1, jobs [], removed []", "g/a now, g/b later, h/c later"},
		{"everything", []collection.ItemChoice{l.later("")}, "now 0 items 0, later 3 items 1460, was 40, tapes 0, jobs [], removed []", "g/a later, g/b later, h/c later"},
		{"back, by name", []collection.ItemChoice{{All: true, Names: "B", To: collection.ItemsNow}}, "now 1 items 1400, later 2 items 60, was 0, tapes 1, jobs [], removed []", "g/a later, g/b now, h/c later"},
	} {
		version := l.get("games").Version
		c := l.choose(test.choices...)
		c.Now.Bytes, c.Later.Bytes, c.WasNow = c.Now.Bytes/gb, c.Later.Bytes/gb, c.WasNow/gb
		if got := shown(c); got != test.want {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
		l.wantChosen(test.name, test.items)
		changed := test.name != "a folder in an item"
		if got := l.get("games").Version; (got == version+1) != changed || got != c.Version {
			t.Errorf("%s: the version was %d and is %d, the answer says %d", test.name, version, got, c.Version)
		}
		if got := l.published(); (got == "games") != changed {
			t.Errorf("%s: events for %q", test.name, got)
		}
	}
	if got := l.plan("games", lto5, false); got != "V1 planned of 1425 +1400 enough" {
		t.Errorf("the plan is %s", got)
	}

	// What somebody asks for wrongly changes nothing, also not the entries before it.
	gone := int64(99)
	before := l.chosen()
	version := l.get("games").Version
	for name, test := range map[string]struct {
		choices []collection.ItemChoice
		code    fault.Code
		message string
	}{
		"too many":               {slices.Repeat([]collection.ItemChoice{l.later("")}, 1001), fault.BadRequest, "changes"},
		"no target":              {[]collection.ItemChoice{l.later(""), {To: "now"}}, fault.BadRequest, "changes[1]"},
		"two targets":            {[]collection.ItemChoice{{All: true, Item: &gone, To: "now"}}, fault.BadRequest, "changes[0]"},
		"no choice":              {[]collection.ItemChoice{l.entry("g", "never")}, fault.BadRequest, "changes[0].choice"},
		"names of an item":       {[]collection.ItemChoice{{Item: &gone, Names: "x", To: "now"}}, fault.BadRequest, "changes[0].q"},
		"outside of the storage": {[]collection.ItemChoice{{Path: new("/etc"), To: "now"}}, fault.BadRequest, "changes[0].path"},
		"the storage itself":     {[]collection.ItemChoice{{Path: new(l.storage), To: "now"}}, fault.BadRequest, "changes[0].path"},
		"an empty path":          {[]collection.ItemChoice{{Path: new(""), To: "now"}}, fault.BadRequest, "changes[0].path"},
		"another collection":     {[]collection.ItemChoice{l.later(""), l.later("other")}, fault.BadRequest, "changes[1].path"},
		"an item that is gone":   {[]collection.ItemChoice{l.later(""), {Item: &gone, To: "now"}}, fault.Conflict, "An item"},
	} {
		for _, dryRun := range []bool{true, false} {
			_, err := l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: version, Changes: test.choices}, lto5, dryRun)
			wantFault(t, err, test.code, "")
			if text := fmt.Sprintf("%v %+v", err, err); !strings.Contains(text, test.message) {
				t.Errorf("%s: %s, want %s in it", name, text, test.message)
			}
		}
	}
	_, err := l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: version}, lto5, false)
	wantFault(t, err, fault.BadRequest, "")
	l.wantChosen("after what was refused", before)
	_, err = l.Choose(t.Context(), "nobody", collection.ChoiceRequest{Version: 1, Changes: []collection.ItemChoice{l.later("")}}, lto5, false)
	wantFault(t, err, fault.NotFound, "nobody")
	l.create("Docs", collection.Snapshot)
	_, err = l.Choose(t.Context(), "docs", collection.ChoiceRequest{Version: 1, Changes: []collection.ItemChoice{l.later("")}}, lto5, false)
	wantFault(t, err, fault.BadRequest, "snapshot")
}

// Two pages are open. What the first one saves is not overwritten, and the scans and the
// new items in between are no conflict.
func TestTheVersionOfAChoice(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/a/x", 30, "g/b/x", 10)
	seen := l.get("games").Version
	save := func(version int64, dryRun bool, choices ...collection.ItemChoice) error {
		_, err := l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: version, Changes: choices}, lto5, dryRun)
		return err
	}
	l.find("games", "g/c/x", 5, "g/a/y", 7)
	l.arrange()
	l.must(save(seen, true, l.later("g")))
	l.must(save(seen, false, l.later("g")))
	l.wantChosen("a new item in the meantime", "g/a later, g/b later, g/c later")
	for _, dryRun := range []bool{true, false} {
		wantFault(t, save(seen, dryRun, l.now("g/b")), fault.Conflict, "")
		wantFault(t, save(0, dryRun, l.now("g/b")), fault.BadRequest, "")
	}
	l.wantChosen("the second page", "g/a later, g/b later, g/c later")

	// Settings are the same thing: two pages can show both.
	l.setNewItems(collection.ItemsLater)
	wantFault(t, save(seen+1, false, l.now("g/b")), fault.Conflict, "")

	errs := atOnce(8, func(i int) error { return save(seen+2, false, l.now([]string{"g/a", "g/b"}[i%2])) })
	if n := failed(t, errs, fault.Conflict); n != 7 {
		t.Errorf("%d of 8 pages at the same time got a conflict", n)
	}
}

// New items follow the setting, and the ones that are there keep their choice.
func TestNewItems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "g/films")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/x"})
	l.setNewItems(collection.ItemsLater)
	l.wantChosen("the setting is for new ones", "g/a now")
	l.record("games", []string{"g/b/x", "g/a/y"})
	l.arrange()
	l.wantChosen("a new one", "g/a now, g/b later")
	l.record("games", []string{"g/e/x<g/b/x", "g/b/y", "g/d/x<g/a/x"}, "g/a/y")
	l.arrange()
	l.wantChosen("a new name for both", "g/b later, g/d now, g/e later")
	l.choose(l.now("g/e"))
	l.setNewItems(collection.ItemsNow)
	l.record("games", []string{"g/f/x"}, "g/e/x")
	l.record("games", []string{"g/e/x"})
	l.wantChosen("one that was away", "g/b later, g/d now, g/e now, g/f now")

	// Old catalogs have files without an item. The rules give them one, which is new.
	l.setNewItems(collection.ItemsLater)
	_, err := l.catalog.RecordScan(t.Context(), catalog.Batch{Scan: 1, Collection: l.number("games"), Found: []catalog.Found{{Path: "g/old/x", Size: 10, ModTime: catalogtest.Now}}})
	l.must(err)
	l.setDepth(2)
	l.setDepth(1)
	l.arrange()
	l.wantChosen("a file without an item", "g/b later, g/d now, g/e now, g/f now, g/old later")

	later := collection.ItemsLater
	all, err := l.Create(t.Context(), collection.Changes{Name: new("Films"), Kind: new(collection.Photos), Archive: &collection.ArchiveChanges{NewItems: &later}}, nil)
	l.must(err)
	if _, err := l.add(all.ID, "g/films", true); err != nil {
		t.Fatal(err)
	}
	l.record("films", []string{"g/films/one", "g/films/two/x"})
	if s := l.get("films").Statistics; s.Items != 2 || s.LaterItems != 2 || s.WaitingBytes != 0 || s.LaterBytes != 20 {
		t.Errorf("a collection that begins with later has %+v", s)
	}
}

// docs/product.md: a folder can be ticked as a whole. Afterwards the items in it have the
// choice, not the folder, so a new item follows the setting of the collection.
func TestANewItemInAFolderThatWasChosenAsAWhole(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.setDepth(2)
	l.record("games", []string{"g/ps5/a/x", "g/ps5/b/x", "g/ps4/a/x"})
	l.arrange()
	l.choose(l.later("g/ps5"))
	l.wantChosen("the folder is later", "g/ps4/a now, g/ps5/a later, g/ps5/b later")
	if s := l.get("games").Settings.Archive.NewItems; s != collection.ItemsNow {
		t.Fatalf("new items are %s, want %s, the default", s, collection.ItemsNow)
	}
	l.record("games", []string{"g/ps5/c/x", "g/ps5/a/y"})
	l.arrange()
	l.wantChosen("a new item in the later folder", "g/ps4/a now, g/ps5/a later, g/ps5/b later, g/ps5/c now")

	// The other way round: the folder goes on tape, and new items are kept for later.
	l.setNewItems(collection.ItemsLater)
	l.choose(l.now("g/ps5"))
	l.record("games", []string{"g/ps5/d/x"})
	l.arrange()
	l.wantChosen("a new item in the folder that goes on tape", "g/ps4/a now, g/ps5/a now, g/ps5/b now, g/ps5/c now, g/ps5/d later")
}

// An item that other rules make is later if any item was that it takes files from.
func TestTheChoiceAfterOtherRules(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/ps5/a/x", "g/ps5/b/x", "g/ps4/a/x", "g/ps4/b/x"})
	l.choose(l.later("g/ps5"))
	l.setDepth(2)
	l.arrange()
	l.wantChosen("split", "g/ps4/a now, g/ps4/b now, g/ps5/a later, g/ps5/b later")
	l.choose(l.now("g/ps5/a"))
	l.setDepth(1)
	l.arrange()
	l.wantChosen("one of two was later", "g/ps4 now, g/ps5 later")

	l.choose(l.now(""), l.later("g/ps4"))
	l.record("games", []string{"g/ps4/b/.tapeshelf-item", "g/ps5/b/.tapeshelf-item"})
	l.arrange()
	l.wantChosen("markers", "g/ps4 later, g/ps4/b later, g/ps5 now, g/ps5/b now")
	l.choose(l.now("g/ps4/b"))
	l.record("games", nil, "g/ps4/b/.tapeshelf-item", "g/ps5/b/.tapeshelf-item")
	l.arrange()
	l.wantChosen("the markers are gone", "g/ps4 later, g/ps5 now")
}

// A part of an item is on tape. Later holds back the rest, and everything on tape has no choice.
func TestAnItemThatIsPartlyOnTape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/one/x", "g/a/two/x", "g/b/x"})
	l.verified("games", "g/a/one")
	if got := shown(l.choose(l.later("g/a"))); got != "now 1 items 10, later 1 items 10, was 20, tapes 1, jobs [], removed []" {
		t.Errorf("the choice gives %s", got)
	}
	l.wantChosen("a part", "g/a later, g/b now")
	l.tape = 0
	l.record("games", nil, "g/a/two/x")
	l.wantChosen("the rest is gone", "g/a -, g/b now")
	if s := l.get("games").Statistics; s.LaterItems != 0 || s.LaterBytes != 0 || s.OnTapeBytes != 10 {
		t.Errorf("the collection has %+v", s)
	}
	l.record("games", []string{"g/a/three"})
	l.wantChosen("and something new comes", "g/a later, g/b now")
}

func TestASnapshotHasNoChoice(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/x", "g/b/x", "g/c/d/x"})
	l.setNewItems(collection.ItemsLater)
	l.choose(l.later(""))
	kind := func(k collection.Kind) collection.Collection {
		t.Helper()
		c, err := l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{Kind: &k})
		l.must(err)
		return *c
	}
	if c := kind(collection.Snapshot); c.Statistics.LaterItems != 0 || c.Statistics.WaitingBytes != 30 {
		t.Errorf("as a snapshot, it has %+v", c.Statistics)
	}
	l.record("games", []string{"g/new/x"})
	kind(collection.Archive)
	l.record("games", []string{"g/e/x"})
	l.wantChosen("an archive again", "g/a now, g/b now, g/c now, g/e now, g/new now")

	// Archive and Photos have the same choice.
	l.choose(l.later("g/a"))
	kind(collection.Photos)
	l.wantChosen("as photos", "g/a later, g/b now, g/c now, g/e now, g/new now")
}

// A collection that plans nothing keeps its choice for the day when it starts.
func TestTheChoiceOfACollectionThatWaits(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/a/x", 200, "g/b/x", 300)
	for _, state := range []collection.State{collection.Later, collection.Stopped, collection.Active} {
		_, err := l.Update(t.Context(), "games", l.get("games").Version, collection.Changes{State: &state})
		l.must(err)
		if state == collection.Later {
			l.choose(l.later("g/a"))
		}
		want := " nothing"
		if state == collection.Active {
			want = "V1 planned of 1425 +300 enough"
		}
		if got := l.plan("games", lto5, false); got != want {
			t.Errorf("%s: the plan is %q, want %q", state, got, want)
		}
		l.wantChosen(string(state), "g/a later, g/b now")
	}
	// By hand, too, only what is ticked is written.
	l.choose(l.later(""))
	if got := l.plan("games", lto5, true); got != " nothing" {
		t.Errorf("by hand, the plan is %s", got)
	}
}

func TestJobsFollowAChoice(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/x", "g/b/x"})
	l.writes("games", true)
	l.addJob("games", collection.WriteJob, false)
	l.addJob("games", "copy", false)
	l.addJob("other", collection.WriteJob, false)
	if got := shown(l.choose(l.later("g/a"))); got != "now 1 items 10, later 1 items 10, was 20, tapes 1, jobs [2], removed []" {
		t.Errorf("a job that shrinks: %s", got)
	}
	if got := shown(l.choose(l.later("g/b"))); got != "now 0 items 0, later 2 items 20, was 10, tapes 0, jobs [], removed [2]" {
		t.Errorf("a job that has nothing left: %s", got)
	}
}

// A job finishes with the items that it has begun with, so no choice is for them.
func TestAChoiceLeavesAloneWhatAJobWrites(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a/x", "g/b/x", "g/c/x"})
	end := l.writes("games", true, "g/a")
	l.addJob("games", collection.WriteJob, false)
	if got := shown(l.choose(l.later(""))); got != "now 1 items 10, later 2 items 20, was 30, tapes 1, jobs [], removed [2]" {
		t.Errorf("all for later: %s", got)
	}
	l.choose(collection.ItemChoice{Item: new(l.itemAt("g/a")), To: collection.ItemsLater}, l.later("g/a"))
	l.wantChosen("while the job writes", "g/a now, g/b later, g/c later")
	end()
	l.choose(l.later("g/a"))
	l.wantChosen("after it", "g/a later, g/b later, g/c later")

	l.choose(l.now("g/a"))
	l.writes("games", false, "g/a")
	if got := shown(l.choose(l.later("g/a"))); got != "now 0 items 0, later 3 items 30, was 10, tapes 0, jobs [], removed [2 3]" {
		t.Errorf("a job that waits for its tape: %s", got)
	}
}

// The status says queued for what a job is going to write, and for nothing else.
// What somebody has not saved yet does not change an item that a job is writing either. One
// that a job would take if it began now follows.
func TestItemsThatAJobWritesAsTheyWouldBe(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.setDepth(2)
	l.record("games", []string{"g/x/a/f", "g/x/b/f", "g/x/c/f", "g/y/d/f"})
	l.choose(collection.ItemChoice{Item: new(l.itemAt("g/x/c")), To: collection.ItemsLater})
	everything := []collection.ItemChoice{l.later(""), {Item: new(l.itemAt("g/x/a")), To: collection.ItemsLater}}
	want := func(when, folders, items string, changes ...collection.ItemChoice) {
		t.Helper()
		for folder, want := range map[string]string{"g": folders, "g/x": items} {
			page, err := l.Items(t.Context(), "games", collection.ItemFilter{Folder: l.path(folder), Show: catalog.ShowAll, If: changes}, paging{Limit: 10})
			l.must(err)
			var got []string
			for _, e := range page.Items {
				line := path.Base(e.Path)
				if f := e.Folder; f != nil {
					got = append(got, fmt.Sprintf("%s %d %d", line, f.WaitingItems, f.LaterItems))
					continue
				}
				if e.Item.Later {
					line += " later"
				}
				if e.Changed {
					line += "!"
				}
				if w := e.Item.Writer; w != nil {
					line += fmt.Sprintf(" by %d", w.Job)
				}
				if e.Tape != "" {
					line += " to " + e.Tape
				}
				got = append(got, line)
			}
			slices.Sort(got)
			if text := strings.Join(got, ", "); text != want {
				t.Errorf("%s, %s: %s, want %s", when, folder, text, want)
			}
		}
	}
	end := l.writes("games", false, "g/x/a", "g/x/b")
	want("in the queue", "x 2 1, y 1 0", "a by 1, b by 1, c later")
	want("in the queue, with changes", "x 0 3, y 0 1", "a later!, b later!, c later", everything...)
	end()
	end = l.writes("games", true, "g/x/a")
	want("at work", "x 2 1, y 1 0", "a by 2 to T009, b, c later")
	want("at work, with changes", "x 1 2, y 0 1", "a by 2 to T009, b later!, c later", everything...)
	l.verified("games", "g/x/a")
	want("after the item was read back", "x 1 1, y 1 0", "a by 2, b, c later")
	end()
}

func TestQueuedItems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "o")
	l.create("Games", collection.Archive, "g")
	l.create("Other", collection.Archive, "o")
	l.record("games", []string{"g/a/x", "g/a/done", "g/b/x", "g/done/x"})
	l.record("other", []string{"o/a/x"})
	l.verified("games", "g/done")
	want := func(when, want string) {
		t.Helper()
		ctx := t.Context()
		var got []string
		list, err := l.Files(ctx, "games", collection.FolderFilter{Folder: l.path("g")}, pages.Request{Limit: 10})
		l.must(err)
		for _, e := range list.Items {
			item, err := l.Item(ctx, e.Folder.Item)
			l.must(err)
			inside, err := l.Files(ctx, "games", collection.FolderFilter{Folder: e.Folder.Path}, pages.Request{Limit: 10})
			l.must(err)
			one := fmt.Sprintf("%s %s", e.Folder.Name, e.Folder.Status())
			if item.Status() != e.Folder.Status() {
				one += fmt.Sprintf(" but as an item %s", item.Status())
			}
			if folder, err := l.Folder(ctx, "games", e.Folder.Path); err != nil || folder.Status() != e.Folder.Status() {
				one += fmt.Sprintf(" but alone %s, %v", folder.Status(), err)
			}
			if w := item.Writer; w != nil {
				one += fmt.Sprintf(" by job %d to %s, begun %t", w.Job, w.Tape, w.Begun)
			}
			for _, f := range inside.Items {
				alone, err := l.File(ctx, f.File.ID)
				l.must(err)
				one += fmt.Sprintf(", %s %s", path.Base(f.File.Path), f.File.TapeStatus)
				if w := f.File.Writer; w != nil {
					one += " to " + w.Tape
				}
				if alone.TapeStatus != f.File.TapeStatus || (alone.Writer == nil) != (f.File.Writer == nil) {
					one += fmt.Sprintf(" but alone %s", alone.TapeStatus)
				}
			}
			got = append(got, one)
		}
		if text := strings.Join(got, "; "); text != want {
			t.Errorf("%s:\n%s, want\n%s", when, text, want)
		}
	}
	want("nothing is queued", "a waiting, done waiting, x waiting; b waiting, x waiting; done on_tape, x on_tape")
	l.writes("other", true, "g/b") // the number of an item that is gone can belong to another one
	end := l.writes("games", false, "g/a", "g/done")
	want("in the queue", "a queued by job 2 to T009, begun false, done queued to T009, x queued to T009; b waiting, x waiting; done on_tape by job 2 to T009, begun false, x on_tape")
	end()
	end = l.writes("games", true, "g/a")
	want("at work", "a queued by job 3 to T009, begun true, done queued to T009, x queued to T009; b waiting, x waiting; done on_tape, x on_tape")
	end()
	want("the job has ended", "a waiting, done waiting, x waiting; b waiting, x waiting; done on_tape, x on_tape")

	// What has left the NAS is not going to be written, also if another file has its content.
	l.record("games", []string{"g/b/moved<g/a/x"}, "g/a/x")
	l.writes("games", false, "g/a")
	want("after x was moved", "a queued by job 4 to T009, begun false, done queued to T009, x waiting; b waiting, moved waiting, x waiting; done on_tape, x on_tape")
}

func TestItemsList(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "h", "empty")
	l.create("Games", collection.Archive, "g", "h", "empty")
	l.setDepth(2)
	l.record("games", []string{"g/ps5/a/x", "g/ps5/b/x", "g/ps4/done/x", "h/c"})
	l.verified("games", "g/ps4/done")
	l.choose(l.later("g/ps5/b"))
	show := func(entries []collection.ItemEntry) string {
		var all []string
		for _, e := range entries {
			line := strings.TrimPrefix(e.Path, l.storage+"/")
			if f := e.Folder; f != nil {
				line = fmt.Sprintf("[%s %d: %d %d, %d %d]", line, f.Items, f.WaitingItems, f.WaitingBytes, f.LaterItems, f.LaterBytes)
			}
			all = append(all, line)
		}
		slices.Sort(all) // all were changed at the same time
		return strings.Join(all, " ")
	}
	for _, test := range []struct {
		folder string
		show   catalog.Show
		names  string
		want   string
	}{
		{"", "", "", "[empty 0: 0 0, 0 0] [g 3: 1 10, 1 10] [h 1: 1 10, 0 0]"},
		{"", catalog.ShowOnTape, "", "[empty 0: 0 0, 0 0] [g 3: 1 10, 1 10] [h 1: 1 10, 0 0]"},
		{"g", "", "", "[g/ps5 2: 1 10, 1 10]"},
		{"g", catalog.ShowOnTape, "", "[g/ps4 1: 0 0, 0 0]"},
		{"g/ps5", "", "", "g/ps5/a g/ps5/b"},
		{"g/ps5", catalog.ShowLater, "", "g/ps5/b"},
		{"g/ps5/a", "", "", ""},
		{"empty", "", "", ""},
		{"", "", "C", "h/c"},
		{"", catalog.ShowAll, "d", "g/ps4/done"},
	} {
		if got := show(l.list(test.folder, test.show, test.names)); got != test.want {
			t.Errorf("%q, %q, %q: %s, want %s", test.folder, test.show, test.names, got, test.want)
		}
	}
	for field, filter := range map[string]collection.ItemFilter{"show": {Show: "nothing"}, "path": {Folder: "/etc"}} {
		_, err := l.Items(t.Context(), "games", filter, paging{Limit: 10})
		wantFault(t, err, fault.BadRequest, field)
	}
	_, err := l.Items(t.Context(), "games", collection.ItemFilter{Folder: l.path("x")}, paging{Limit: 10})
	wantFault(t, err, fault.NotFound, "Games")
}

// Whatever happens to a collection, everything that says what waits says the same: the
// counters, the list of changes, the preview, the plan, the folders and the items.
func TestEverythingAgreesOnWhatWaits(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(15, 12))
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	_, err := l.Update(t.Context(), "games", 1, collection.Changes{Archive: &collection.ArchiveChanges{PackBelow: new(int64(0))}})
	l.must(err)
	path := func() string {
		parts := []string{"g"}
		for range 1 + r.IntN(3) {
			parts = append(parts, string(rune('a'+r.IntN(3))))
		}
		return strings.Join(parts, "/")
	}
	l.record("games", []string{"g/a/x"})
	l.verified("games", "g/a")
	l.complete("games")
	mixed := 0 // steps after which something waits and something does not
	for step := range 40 {
		switch r.IntN(6) {
		case 0, 1:
			name := path() + fmt.Sprintf("/f%d", r.IntN(3))
			if f, ok := l.files("games")[name]; !ok || f.NAS != catalog.Present {
				l.record("games", []string{name})
			} else {
				l.record("games", nil, name)
			}
		case 2:
			l.setDepth(1 + r.IntN(3))
			l.arrange()
		case 3:
			l.setNewItems([]string{collection.ItemsNow, collection.ItemsLater}[r.IntN(2)])
		case 4:
			if marker := path() + "/.tapeshelf-item"; l.files("games")[marker].NAS != catalog.Present {
				l.record("games", []string{marker})
				l.arrange()
			}
		default:
			var choices []collection.ItemChoice
			for range 1 + r.IntN(3) {
				choices = append(choices, l.entry([]string{"", path(), path()}[r.IntN(3)], []string{collection.ItemsNow, collection.ItemsLater}[r.IntN(2)]))
			}
			l.choose(choices...)
		}

		s := l.get("games").Statistics
		changes, err := l.Changes(t.Context())
		l.must(err)
		planned, err := l.Plan(t.Context(), "games", lto5, true)
		l.must(err)
		p := l.preview(collection.PreviewRequest{Collection: "games"})
		var adds int64
		for _, v := range planned.Volumes {
			adds += v.Adds
		}
		var listed, kept, files, inLater catalog.ItemAmount
		for _, e := range l.allItems(catalog.ShowOpen) {
			listed.Bytes, kept.Bytes = listed.Bytes+e.Item.WaitingBytes, kept.Bytes+e.Item.LaterBytes
			if e.Item.Later {
				kept.Items++
			} else {
				listed.Items++
			}
		}
		for _, f := range l.files("games") {
			switch {
			case f.NAS != catalog.Present:
			case f.TapeStatus(false) == catalog.Waiting:
				files.Bytes += f.Size
			case f.TapeStatus(false) == catalog.Later:
				inLater.Bytes += f.Size
			}
		}
		// The page Files, by opening every folder that it shows for a filter.
		opened := func(filter catalog.Filter) (bytes int64) {
			for folders := []string{""}; len(folders) > 0; folders = folders[1:] {
				list, err := l.Files(t.Context(), "games", collection.FolderFilter{Folder: folders[0], Status: filter}, paging{Limit: 1000})
				l.must(err)
				for _, e := range list.Items {
					if e.Folder != nil {
						folders = append(folders, e.Folder.Path)
					} else {
						bytes += e.File.Size
					}
				}
			}
			return bytes
		}
		if step%4 == 0 { // it takes as long as everything else
			if all, kept := opened(catalog.NotOnTape), opened(catalog.KeptForLater); all != s.WaitingBytes+s.LaterBytes || kept != s.LaterBytes {
				t.Fatalf("step %d: Files shows %d bytes that are not on tape and %d for later, the counters are %+v", step, all, kept, s)
			}
		}
		top := l.list("", "", "")[0].Folder
		c := changes.Collections[0]
		for what, got := range map[string][4]int64{
			"GET /changes":        {c.Items, c.NewOrChanged.Bytes, c.Later.Items, c.Later.Bytes},
			"the sums of changes": {changes.Items, changes.NewOrChanged.Bytes, s.LaterItems, s.LaterBytes},
			"the items":           {listed.Items, listed.Bytes, kept.Items, kept.Bytes},
			"the files":           {s.WaitingItems, files.Bytes, s.LaterItems, inLater.Bytes},
			"the folder":          {top.WaitingItems, top.WaitingBytes, top.LaterItems, top.LaterBytes},
			"the plan":            {s.WaitingItems, adds, s.LaterItems, s.LaterBytes},
			"the preview":         {s.WaitingItems, *p.Waiting, s.LaterItems, *p.Later},
		} {
			if want := [4]int64{s.WaitingItems, s.WaitingBytes, s.LaterItems, s.LaterBytes}; got != want {
				t.Fatalf("step %d: %s has %v, the counters %v", step, what, got, want)
			}
		}
		if s.WaitingItems > 0 && s.LaterItems > 0 {
			mixed++
		}
	}
	if mixed < 10 {
		t.Errorf("only %d steps had items of both kinds, which proves little", mixed)
	}
}

// The list shows what somebody has not saved yet, and it is the same list: what is unticked
// stays in sight.
func TestItemsAsTheyWouldBe(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g", "h")
	l.create("Games", collection.Archive, "g", "h")
	l.setDepth(2)
	l.record("games", []string{"g/ps5/a", "g/ps5/b", "g/ps4/done/x", "h/c"})
	l.verified("games", "g/ps4/done")
	l.choose(collection.ItemChoice{Path: new(l.path("g/ps5")), Names: "B", To: collection.ItemsLater})
	before := l.chosen()
	changes := []collection.ItemChoice{l.later(""), {Path: new(l.path("g")), Names: "b", To: collection.ItemsNow}}
	for _, test := range []struct {
		folder string
		show   catalog.Show
		names  string
		want   string
	}{
		{"", "", "", "[g 1 1] [h 0 1]"},
		{"g", "", "", "[g/ps5 1 1]"},
		{"g/ps5", "", "", "g/ps5/a later!, g/ps5/b now!"},
		{"g/ps5", catalog.ShowLater, "", "g/ps5/b now!"},
		{"g/ps4", catalog.ShowAll, "", "g/ps4/done now"},
		{"", catalog.ShowAll, "c", "h/c later!"},
	} {
		filter := collection.ItemFilter{Show: test.show, Names: test.names, If: changes}
		if test.folder != "" {
			filter.Folder = l.path(test.folder)
		}
		page, err := l.Items(t.Context(), "games", filter, paging{Limit: 10})
		l.must(err)
		var got []string
		for _, e := range page.Items {
			path := strings.TrimPrefix(e.Path, l.storage+"/")
			if f := e.Folder; f != nil {
				if f.WaitingBytes != 10*f.WaitingItems || f.LaterBytes != 10*f.LaterItems {
					t.Errorf("the folder %s is %+v", path, f)
				}
				got = append(got, fmt.Sprintf("[%s %d %d]", path, f.WaitingItems, f.LaterItems))
				continue
			}
			line := path + " now"
			if e.Item.Later {
				line = path + " later"
			}
			if e.Item.Open() && (e.Item.LaterBytes == 10) != e.Item.Later {
				t.Errorf("the item %s is %+v", path, e.Item)
			}
			if e.Changed {
				line += "!"
			}
			got = append(got, line)
		}
		slices.Sort(got)
		separator := ", "
		if strings.HasPrefix(test.want, "[") {
			separator = " "
		}
		if got := strings.Join(got, separator); got != test.want {
			t.Errorf("%q, show %q, names %q: %s, want %s", test.folder, test.show, test.names, got, test.want)
		}
	}
	l.wantChosen("after looking", before)
	_, err := l.Items(t.Context(), "games", collection.ItemFilter{If: []collection.ItemChoice{{To: "now"}}}, paging{Limit: 10})
	wantFault(t, err, fault.BadRequest, "")
}

func TestAChoiceWithNewItems(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.record("games", []string{"g/a"})
	l.published()
	choose := func(to string, dryRun bool, choices ...collection.ItemChoice) (*collection.Choice, error) {
		return l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: l.get("games").Version, Changes: choices, NewItems: to}, lto5, dryRun)
	}
	before := l.get("games")
	_, err := choose(collection.ItemsLater, true, l.later(""))
	l.must(err)
	if after := l.get("games"); after.Version != before.Version || after.Settings.Archive.NewItems != collection.ItemsNow || l.published() != "" {
		t.Errorf("a dry run has changed the collection to %+v", after)
	}
	for _, to := range []string{collection.ItemsLater, collection.ItemsLater, collection.ItemsNow} {
		before := l.get("games")
		c, err := choose(to, false)
		l.must(err)
		after := l.get("games")
		changed := before.Settings.Archive.NewItems != to
		if after.Settings.Archive.NewItems != to || (after.Version > before.Version) != changed || c.Version != after.Version || (l.published() != "") != changed {
			t.Errorf("%s: %+v gave version %d after %d", to, after.Settings.Archive, after.Version, before.Version)
		}
	}
	_, err = choose("never", false, l.later(""))
	wantFault(t, err, fault.BadRequest, "")
	l.wantChosen("a wrong setting changes nothing", "g/a now")
}

func TestWhereAChoiceGoes(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "g")
	l.create("Games", collection.Archive, "g")
	l.find("games", "g/a/x", 500, "g/b/x", 1600, "g/c/x", 900)
	shares := func(tapes collection.Tapes, choices ...collection.ItemChoice) string {
		t.Helper()
		c, err := l.Choose(t.Context(), "games", collection.ChoiceRequest{Version: l.get("games").Version, Changes: choices}, tapes, true)
		l.must(err)
		var all []string
		for _, s := range c.Shares {
			all = append(all, fmt.Sprintf("V%d %s %d+%d of %d", s.Volume, s.Tape, s.Used/gb, s.Added/gb, s.Capacity/gb))
		}
		needed := func(n *int64) string {
			if n == nil {
				return "?"
			}
			return fmt.Sprint(*n)
		}
		return strings.Join(all, ", ") + " needs " + needed(c.TapesNeeded) + " after " + needed(c.TapesWere)
	}
	want := func(when, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, want %s", when, got, want)
		}
	}
	want("new volumes", shares(lto5), "V1  0+1417 of 1425, V2  0+1417 of 1425, V3  0+164 of 1425 needs 3 after 3")
	want("less", shares(lto5, l.later("g/b")), "V1  0+1400 of 1425 needs 1 after 3")
	want("nothing", shares(lto5, l.later("")), " needs 0 after 3")
	want("no drive", shares(collection.Tapes{}), " needs ? after ?")
	l.addTape("games", 5, 600)
	tape := l.get("games").Volumes[0].Copies[0].Tape
	want("an open volume", shares(lto5, l.later("g/b")), "V1 "+tape+" 825+600 of 1425, V2  0+800 of 1425 needs 1 after 2")
	want("only the open volume", shares(lto5, l.later(""), l.now("g/a")), "V1 "+tape+" 825+500 of 1425 needs 0 after 2")
}
