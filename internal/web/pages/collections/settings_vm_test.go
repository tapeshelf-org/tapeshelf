package collections

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// settingsOf returns the form of a collection of the sample data after a change.
func settingsOf(t *testing.T, id string, choice *app.ItemChoice, change func(c *collection.Collection)) SettingsVM {
	t.Helper()
	c, _ := sample(t, id, change)
	places, err := fixture.Open(fixture.Everyday).Places(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return newSettings(known{collection: c, places: places, choice: choice}, nil, problem{})
}

// closed is a full volume with a first copy at home, and a second one in some state.
func closed(number int, second library.CopyState) library.Volume {
	v := library.Volume{Number: number, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, State: library.CopyWritten, Place: "home"}}}
	v.Usage = tape.Usage{Capacity: 1500e9, Free: 500e9}
	if second != "" {
		v.Copies = append(v.Copies, library.Copy{Number: 2, State: second, Place: "family-house"})
	}
	return v
}

// The levels of items have an example with the name of the folder. With several folders, it
// is each of them.
func TestDepthExample(t *testing.T) {
	for _, tt := range []struct {
		folders []string
		want    string
	}{
		{nil, "2 levels deep · …/<folder>/<item>"},
		{[]string{"/storage/games/ps5"}, "2 levels deep · ps5/<folder>/<item>"},
		{[]string{"/storage/home/scans", "/storage/movies/family"}, "2 levels deep · each folder/<folder>/<item>"},
	} {
		c := collection.Collection{Kind: collection.Archive}
		for _, f := range tt.folders {
			c.Folders = append(c.Folders, collection.Folder{Path: f})
		}
		vm := newSettings(known{collection: c}, nil, problem{})
		if got := vm.Fields.Depth.Options[1].Label; got != tt.want {
			t.Errorf("%v: %q, want %q", tt.folders, got, tt.want)
		}
	}
}

// What a second copy means for what is on tape already.
func TestWorkOfCopies(t *testing.T) {
	five := []library.Volume{closed(1, ""), closed(2, ""), closed(3, ""), closed(4, ""), closed(5, "")}
	begun := closed(1, library.CopyWritten)
	begun.Copies[1].Incomplete = true
	replaced := closed(2, library.CopyQueued)
	replaced.Copies[1].Incomplete = true
	for _, tt := range []struct {
		name, collection string
		copies           int
		volumes          []library.Volume
		at, work         string
	}{
		{"nothing is on tape", "retro-games", 1, nil, "", ""},
		{"one volume", "retro-games", 1, five[:1], "Only at Home.", "With 2 copies, the volume that is full already needs a second tape too: Vol. 1, 1.00 TB."},
		{"two", "retro-games", 1, five[:2], "Only at Home.", "With 2 copies, the volumes that are full already need a second tape each: Vol. 1, Vol. 2, 2.00 TB."},
		{"many", "retro-games", 1, five, "Only at Home.", "With 2 copies, the volumes that are full already need a second tape each: 5 volumes, 5.00 TB."},
		{"an open one waits until it is full", "retro-games", 1, []library.Volume{{Number: 1, State: library.VolumeOpen, Copies: five[0].Copies}}, "Only at Home.", ""},
		{"two copies, one is missing", "ps4", 2, []library.Volume{closed(1, library.CopyWritten), closed(2, library.CopyPlanned)}, "The tapes are at Home, Family house.", "Still without a second copy: Vol. 2, 1.00 TB."},
		{"a job makes it", "ps4", 2, []library.Volume{closed(1, library.CopyQueued)}, "Only at Home.", ""},
		{"a copy is not finished", "ps4", 2, []library.Volume{begun}, "Only at Home.", "Still without a second copy: Vol. 1, 1.00 TB."},
		{"one in place of a lost one is not finished", "ps4", 2, []library.Volume{replaced}, "Only at Home.", "Still without a second copy: Vol. 2, 1.00 TB."},
		{"one copy, and another one is not finished", "ps4", 1, []library.Volume{begun}, "Only at Home.", "With 2 copies, the volume that is full already needs a second tape too: Vol. 1, 1.00 TB."},
		{"a chain is written from the NAS", "projects-docs", 1, five[:1], "Only at Home.", ""},
	} {
		vm := settingsOf(t, tt.collection, nil, func(c *collection.Collection) { c.Copies, c.Volumes = tt.copies, tt.volumes })
		if vm.Fields.Copies.After != tt.at || vm.CopyWork != tt.work {
			t.Errorf("%s: %q %q, want %q %q", tt.name, vm.Fields.Copies.After, vm.CopyWork, tt.at, tt.work)
		}
	}
}

// The page offers two copies. A collection for which the API has set three keeps them.
func TestThreeCopies(t *testing.T) {
	for copies, want := range map[int]string{1: "1 copy*, 2 copies; 1 place", 2: "1 copy, 2 copies*; 1 place", 3: "1 copy, 2 copies, 3 copies*; 2 place"} {
		vm := settingsOf(t, "ps4", nil, func(c *collection.Collection) { c.Copies = copies })
		var options []string
		for _, o := range vm.Fields.Copies.Options {
			if o.Selected {
				o.Label += "*"
			}
			options = append(options, o.Label)
		}
		if got := fmt.Sprintf("%s; %d place", strings.Join(options, ", "), len(vm.Fields.Places)); got != want {
			t.Errorf("%d copies: %s, want %s", copies, got, want)
		}
	}
}

func TestNextLabel(t *testing.T) {
	planned := library.Volume{Number: 3, State: library.VolumePlanned, Copies: []library.Copy{{Number: 1, Tape: "T012"}}}
	for want, volumes := range map[string][]library.Volume{
		"Retro Games Vol. 1 ":     nil,
		"Retro Games Vol. 3 ":     {closed(1, ""), closed(2, "")},
		"Retro Games Vol. 3 T012": {closed(1, ""), closed(2, ""), planned},
	} {
		vm := settingsOf(t, "retro-games", nil, func(c *collection.Collection) { c.Volumes = volumes })
		if got := vm.NextLabel + " " + vm.NextTape; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestItemsForLater(t *testing.T) {
	for want, choice := range map[string]*app.ItemChoice{
		"":                       nil,
		"now: no item waits now": {},
		"now: the only one that waits is ticked, none is kept for later": {Waiting: 1},
		"now: all 1,200 that wait are ticked, none is kept for later":    {Waiting: 1200},
		"later: 1 kept for later, 38 GB":                                 {NewLater: true, Later: 1, LaterBytes: 38e9},
		"later: 2 that wait are ticked, 1 kept for later, 38 GB":         {NewLater: true, Waiting: 2, Later: 1, LaterBytes: 38e9},
	} {
		vm := settingsOf(t, "ps4", choice, func(c *collection.Collection) {
			if c.Settings.Archive.NewItems = collection.ItemsNow; choice != nil && choice.NewLater {
				c.Settings.Archive.NewItems = collection.ItemsLater
			}
		})
		got := ""
		if vm.Fields.NewItems.Name != "" {
			got = vm.Fields.NewItems.Value + ": " + vm.ItemsNote
		}
		if got != want {
			t.Errorf("%+v: %q, want %q", choice, got, want)
		}
	}
}

func TestCounts(t *testing.T) {
	n := func(n int64) *int64 { return &n }
	for _, tt := range []struct {
		preview app.CollectionPreview
		want    string
	}{
		{app.CollectionPreview{}, "unknown"},
		{app.CollectionPreview{Generation: 5, Preview: collection.Preview{Items: n(1), LargestItem: n(2e9), Waiting: n(2e9), TapesNeeded: n(1)}},
			"1 item · largest 2.0 GB; 2.0 GB not on tape yet, for which one copy takes 1 tape, LTO-5"},
		// Without a drive, nobody knows how much a tape holds.
		{app.CollectionPreview{Preview: collection.Preview{Items: n(2), Waiting: n(2e9)}}, "2 items"},
		{app.CollectionPreview{Preview: collection.Preview{Items: n(2), Marked: n(1), Packed: n(500), Packs: n(1)}},
			"2 items; +1; 500 small files → 1 pack · a pack never mixes items"},
		{app.CollectionPreview{Preview: collection.Preview{Items: n(1), Packed: n(1), Packs: n(1)}},
			"1 item; 1 small file → 1 pack · a pack never mixes items"},
		{app.CollectionPreview{Preview: collection.Preview{Items: n(2), TooLarge: n(1)}}, "2 items; 1 item is too large for every tape and is left out."},
		{app.CollectionPreview{Preview: collection.Preview{Items: n(9), TooLarge: n(3)}}, "9 items; 3 items are too large for every tape and are left out."},
	} {
		vm := newCounts("x", &tt.preview, false)
		parts := []string{vm.Items}
		if vm.Unknown {
			parts = []string{"unknown"}
		}
		if vm.Marked != "" {
			parts = append(parts, "+"+vm.Marked)
		}
		for _, text := range []string{vm.Packs, vm.Tapes, vm.TooLarge} {
			if text != "" {
				parts = append(parts, text)
			}
		}
		if got := strings.Join(parts, "; "); got != tt.want {
			t.Errorf("%+v: %q, want %q", tt.preview, got, tt.want)
		}
	}
}

func TestSide(t *testing.T) {
	var many []library.Volume
	for i := range shownVolumes + 2 {
		v := closed(i+1, "")
		v.Copies[0].Tape = fmt.Sprintf("T%03d", i+1)
		many = append(many, v)
	}
	many[shownVolumes].State = library.VolumeReplaced
	c, jobs := sample(t, "retro-games", func(c *collection.Collection) { c.Volumes, c.Copies = many, 1 })
	vm := newSide(c, jobspage.Known{Jobs: jobs})
	if vm.Older != "2 older volumes, and" || len(vm.Tapes) != shownVolumes || vm.Tapes[0].Volume != "Vol. 3" || vm.Tapes[0].Text != "1.00 TB · full · 1 copy" {
		t.Errorf("%q and %+v", vm.Older, vm.Tapes)
	}
	if got := vm.Tapes[shownVolumes-2].Text; !strings.Contains(got, "replaced") {
		t.Errorf("a replaced volume is %q", got)
	}
	if vm.Jobs != "Job #59 stays. If you don't want it, cancel it on" || vm.Delete != nil || vm.Stop.Confirm == "" {
		t.Errorf("%+v", vm)
	}
	// Only a tape keeps a collection from being deleted, not one that a job will write.
	c, _ = sample(t, "retro-games", func(c *collection.Collection) {
		c.Volumes = []library.Volume{{Number: 1, State: library.VolumePlanned}}
	})
	if vm := newSide(c, jobspage.Known{}); vm.Delete == nil || vm.Delete.Confirm == "" || vm.Jobs != "" {
		t.Errorf("without a tape: %+v", vm)
	}
}

// A new collection has 1 copy, and the pages suggest 2 for Archive and Photos, but not for
// Snapshot (the decision of the owner of 2026-12-21).
func TestSuggestsTwoCopies(t *testing.T) {
	if vm := newNew(nil, knownFolders{info: &collection.FoldersInfo{}}, nil, problem{}); vm.SuggestTwo == nil || vm.Fields.Copies.Value != "1" {
		t.Errorf("New collection suggests %+v, with %q copies chosen", vm.SuggestTwo, vm.Fields.Copies.Value)
	}
	if vm := newNew(url.Values{fieldCopies: {"2"}}, knownFolders{info: &collection.FoldersInfo{}}, nil, problem{}); vm.SuggestTwo != nil {
		t.Errorf("New collection suggests %+v although 2 copies are chosen", vm.SuggestTwo)
	}
	for _, tt := range []struct {
		collection string
		copies     int
		suggests   bool
	}{
		{"retro-games", 1, true}, // Archive
		{"photos", 1, true},
		{"retro-games", 2, false}, // it keeps two already
		{"projects-docs", 1, false},
	} {
		c, _ := sample(t, tt.collection, func(c *collection.Collection) { c.Copies = tt.copies })
		settings := settingsOf(t, tt.collection, nil, func(c *collection.Collection) { c.Copies = tt.copies })
		quick := NewQuick(c, quickContext(nil))
		card := newCard(c, jobspage.Known{Now: golden.Now}, app.ItemChoice{}, nil, listFacts{}) // on Collections
		if (settings.SuggestTwo != nil) != tt.suggests || (quick.SuggestTwo != nil) != tt.suggests || (card.SuggestTwo != nil) != tt.suggests {
			t.Errorf("%s with %d copies: the settings suggest %+v, the card of the setup %+v, the card on Collections %+v, want %v", tt.collection, tt.copies, settings.SuggestTwo, quick.SuggestTwo, card.SuggestTwo, tt.suggests)
		}
	}
}
