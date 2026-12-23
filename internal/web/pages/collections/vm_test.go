package collections

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// sample returns a collection of the sample data after a change, and all jobs.
func sample(t *testing.T, id string, change func(c *collection.Collection)) (collection.Collection, []job.Job) {
	t.Helper()
	a := fixture.Open(fixture.Everyday)
	c, err := a.Collection(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	c.Folders = slices.Clone(c.Folders)
	if change != nil {
		change(c)
	}
	jobs, err := a.Jobs(t.Context(), notEnded, paging.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return *c, jobs.Items
}

func TestStates(t *testing.T) {
	in := func(state job.State, kind string) func([]job.Job) []job.Job {
		return func(jobs []job.Job) []job.Job {
			jobs[0].State, jobs[0].Kind = state, kind
			return jobs
		}
	}
	none := func([]job.Job) []job.Job { return nil }
	tests := []struct {
		name, collection string
		change           func(c *collection.Collection)
		jobs             func([]job.Job) []job.Job
		want             string // state, tone, note, pill, links and actions
	}{
		{"writes", "ps5", nil, nil, "Writing now · 62%|info|2 new items → Vol. 3 · about 6 min left, then read-back||Open job"},
		{"pausing", "ps5", nil, in(job.Pausing, "write"), "Pausing · 62%|info|2 new items → Vol. 3||Open job"},
		{"copies", "ps5", nil, in(job.Running, "copy"), "Writing now · 62%|info|2 new items → Vol. 3 · about 6 min left, then read-back||Open job"},
		{"checks", "ps5", nil, in(job.Running, "check"), "Writing now · 62%|info|2 new items → Vol. 3 · about 6 min left, then read-back||Open job"},
		{"waits for the user", "ps5", nil, in(job.Waiting, "write"), "Waiting for your decision · 62%|warn|2 new items → Vol. 3||Open job"},
		{"paused", "ps5", nil, in(job.Paused, "write"), "Paused · 62%||2 new items → Vol. 3||Open job"},
		{"stopped by an error", "ps5", nil, in(job.Stopped, "write"), "Stopped with a problem · 62%|bad|2 new items → Vol. 3||Open job"},
		{"only a copy in the queue", "ps5", func(c *collection.Collection) { c.Statistics.WaitingBytes = 0 }, func(jobs []job.Job) []job.Job { return jobs[1:] },
			"Nothing new|ok|Copy 2 of PS5 Vol. 2 → new tape T106|Queued · 3rd|"},
		{"nothing new", "ps4", func(c *collection.Collection) { c.Statistics.LaterItems = 0 }, nil, "Nothing new|ok|||"},
		{"nothing is ticked", "ps4", nil, nil, "Nothing waiting|ok|||"},
		{"queued by itself", "retro-games", nil, nil, "630 GB waiting|warn|more than 200 GB, so it's queued|Queued · 2nd|"},
		{"next", "family-archive", nil, nil, "474 GB waiting|warn|starts when PS5 is done|Queued · next|"},
		{"next, and nothing runs", "family-archive", nil, func(jobs []job.Job) []job.Job { return jobs[1:] }, "474 GB waiting|warn||Queued · next|"},
		{"too little", "photos", nil, nil, "74 GB waiting|muted|a new volume starts at 200 GB||Browse, Start now anyway"},
		{"enough", "photos", func(c *collection.Collection) { c.Statistics.WaitingBytes = 201e9 }, nil, "201 GB waiting|muted|enough for a new volume||Browse"},
		{"enough, and no tape", "photos", func(c *collection.Collection) { c.Statistics.WaitingBytes = 201e9 }, nil,
			"201 GB waiting|muted|waits until you have a blank tape that isn't planned||Browse, Add to queue"},
		{"an open volume", "ps5", nil, none, "96 GB waiting|muted|goes to Vol. 3||Start now anyway"},
		{"its job was cancelled", "ps5", nil, none, "96 GB waiting|muted|job #57 was cancelled, so it doesn't come back by itself until 50 GB more are waiting||Add to queue"},
		{"no drive", "ps5", nil, none, "96 GB waiting|muted|no drive here can write a new tape for it||"},
		{"scheduled", "projects-docs", nil, nil, "31 GB changed|muted|next snapshot Dec 30||Open"},
		{"snapshot without a date", "projects-docs", nil, none, "31 GB changed|muted|||Open"},
		{"not seen by a scan", "retro-games", func(c *collection.Collection) { c.Statistics, c.Folders[0].Size = catalog.Statistics{}, nil }, none,
			"Not scanned yet|muted|the next scan counts its files||"},
		{"an empty folder", "retro-games", func(c *collection.Collection) { c.Statistics = catalog.Statistics{} }, none, "Nothing new|ok|||"},
		{"without a folder", "retro-games", func(c *collection.Collection) { c.Statistics, c.Folders = catalog.Statistics{}, nil }, none, "Nothing new|ok|||"},
		{"stopped", "photos", func(c *collection.Collection) { c.State = collection.Stopped }, nil, "Stopped|muted|nothing more is written, and its tapes stay||Browse"},
		{"later", "ps4", func(c *collection.Collection) { c.State = collection.Later }, nil, "Later|muted|starts when the other collections are done||"},
	}
	why := map[string]collection.NotQueued{
		"too little":            {Reason: collection.NotEnough, Missing: 126e9},
		"enough":                {Reason: collection.NotYet},
		"enough, and no tape":   {Reason: collection.NotBlank},
		"an open volume":        {Reason: collection.NotEnough, Missing: 1e9},
		"its job was cancelled": {Reason: collection.NotCancelled, Job: 57, Missing: 50e9},
		"no drive":              {Reason: collection.NotDrivable},
	}
	all, err := fixture.Open(fixture.Everyday).Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		c, jobs := sample(t, tt.collection, tt.change)
		if tt.jobs != nil {
			jobs = tt.jobs(jobs)
		}
		var waits []collection.NotQueued
		if n, ok := why[tt.name]; ok {
			n.Collection, n.Name, n.Waiting = c.ID, c.Name, c.Statistics.WaitingBytes
			waits = append(waits, n)
		}
		card := newCard(c, all, app.ItemChoice{}, jobs, waits, nil, listFacts{}, golden.Now)
		var buttons []string
		for _, l := range card.Links {
			buttons = append(buttons, l.Label)
		}
		for _, a := range card.Actions {
			buttons = append(buttons, a.Label)
		}
		if got := strings.Join([]string{card.State, string(card.Tone), card.Note, card.Pill, strings.Join(buttons, ", ")}, "|"); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

func TestSettingsLine(t *testing.T) {
	tests := []struct {
		collection, amounts, settings string
		change                        func(c *collection.Collection)
	}{
		{"ps5", "4.20 TB · 214 items", "items 1 level deep · keeps 2 copies", nil},
		{"photos", "3.02 TB · 217 items · 48,211 files", "items 2 levels deep · previews: last 10 years kept here · keeps 1 copy", nil},
		{"projects-docs", "322 GB", "every 3 months, only changes · keeps 1 copy", nil},
		{"projects-docs", "322 GB", "every month, a full copy each time · keeps 1 copy", func(c *collection.Collection) {
			c.Settings.Snapshot = &collection.SnapshotSettings{EveryMonths: 1, Mode: "full"}
		}},
		{"ps4", "", "items 1 level deep · small files not packed · keeps 2 copies", func(c *collection.Collection) {
			c.Statistics, c.Folders[0].Size = catalog.Statistics{}, nil
			c.Settings.Archive = &collection.ArchiveSettings{ItemDepth: 1}
		}},
	}
	for _, tt := range tests {
		c, _ := sample(t, tt.collection, tt.change)
		card := newCard(c, nil, app.ItemChoice{}, nil, nil, nil, listFacts{}, golden.Now)
		if card.Amounts != tt.amounts || card.Settings != tt.settings {
			t.Errorf("%s: %q, %q\nwant %q, %q", tt.collection, card.Amounts, card.Settings, tt.amounts, tt.settings)
		}
	}
}

// What is kept for later has a line of its own, whatever else the card says.
func TestCardWithLaterItems(t *testing.T) {
	since := golden.Now.AddDate(0, 0, -16)
	for _, tt := range []struct {
		name, collection string
		choice           app.ItemChoice
		newItems         string
		waiting          int64
		want             string // the line, the settings, and the volume that comes next
	}{
		{"nothing is kept", "ps4", app.ItemChoice{}, "now", 0, "||items 1 level deep · keeps 2 copies|starts at 50 GB waiting"},
		{"one item", "ps4", app.ItemChoice{Later: 1, LaterBytes: 38e9}, "now", 0, "1 item for later|38 GB|items 1 level deep · keeps 2 copies|starts at 50 GB waiting"},
		{"new ones wait for a tick", "ps4", app.ItemChoice{Later: 1200, LaterBytes: 5e12, Since: &since}, "later", 0,
			"1,200 items for later|5.00 TB, new since Dec 2|items 1 level deep · new items wait until you tick them · keeps 2 copies|starts with the next item you tick"},
		{"nothing to tick yet", "ps4", app.ItemChoice{}, "later", 0, "||items 1 level deep · new items wait until you tick them · keeps 2 copies|starts with the next item you tick"},
		{"others are ticked", "ps4", app.ItemChoice{Later: 2, LaterBytes: 3e9}, "later", 5e9,
			"2 items for later|3.0 GB|items 1 level deep · new items wait until you tick them · keeps 2 copies|starts at 50 GB waiting"},
	} {
		c, _ := sample(t, tt.collection, func(c *collection.Collection) {
			c.Settings.Archive.NewItems, c.Statistics.WaitingBytes = tt.newItems, tt.waiting
			c.Settings.Archive.StartVolumeAt = 50e9
		})
		card := newCard(c, nil, tt.choice, nil, nil, nil, listFacts{}, golden.Now)
		next := card.Volumes[len(card.Volumes)-1].Note
		if got := strings.Join([]string{card.Later, card.LaterAmount, card.Settings, next}, "|"); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
		if card.ItemsURL != "/collections/ps4/items" {
			t.Errorf("%s: the choice is at %q", tt.name, card.ItemsURL)
		}
	}
}

func TestProblemsOfFolders(t *testing.T) {
	c, _ := sample(t, "family-archive", nil)
	card := newCard(c, nil, app.ItemChoice{}, nil, nil, []scan.Problem{
		{Path: "/storage/home/scans", Message: "the folder"}, {Path: "/storage/movies/family/2012", Message: "inside"},
		{Path: "/storage/home/scans2", Message: "another"}, {Path: "/storage/games", Message: "not here"},
	}, listFacts{}, golden.Now)
	if !slices.Equal(card.Problems, []string{"the folder", "inside"}) {
		t.Errorf("the problems are %q", card.Problems)
	}
	if !slices.Equal(card.Folders, []string{"/storage/home/scans"}) || card.MoreFolders != "+ 2 more folders" {
		t.Errorf("the folders are %q %q", card.Folders, card.MoreFolders)
	}
}

func volume(number int, state library.VolumeState, copies ...library.CopyState) library.Volume {
	v := library.Volume{Number: number, State: state, Usage: tape.Usage{Capacity: 1500e9, Free: 40e9}}
	for i, s := range copies {
		one := library.Copy{Number: i + 1, State: s}
		if s != library.CopyPlanned {
			one.Tape = fmt.Sprintf("T%d%02d", i, number)
		}
		v.Copies = append(v.Copies, one)
	}
	return v
}

func TestVolumes(t *testing.T) {
	const written, queued, planned, lost = library.CopyWritten, library.CopyQueued, library.CopyPlanned, library.CopyLost
	tests := []struct {
		copies int
		volume library.Volume
		want   string // note, badge, tone, state and fill
	}{
		{1, volume(1, library.VolumeClosed, written), "1.46 TB · full · closed|1 copy|muted||grey"},
		{2, volume(1, library.VolumeClosed, written, written), "1.46 TB · full · closed|2 copies|ok||grey"},
		{1, volume(1, library.VolumeClosed, written, written), "1.46 TB · full · closed|2 copies|ok||grey"}, // the user wants fewer now
		{2, volume(1, library.VolumeClosed, written, queued), "1.46 TB · full · closed|copy 2 queued · T101|warn||grey"},
		{2, volume(1, library.VolumeClosed, written, planned), "1.46 TB · full · closed|copy 2 missing|bad||grey"},
		{3, volume(1, library.VolumeClosed, written, written, planned), "1.46 TB · full · closed|copy 3 missing|bad||grey"},
		{2, volume(1, library.VolumeClosed, lost, written), "1.46 TB · full · closed|copy 1 lost|bad||grey"},
		{2, volume(3, library.VolumeOpen, written, planned), "1.46 TB · open|copy 2 when full|muted||accent"},
		{1, volume(1, library.VolumeReplaced, written), "1.46 TB · replaced by another tape||||grey"},
		{1, volume(1, library.VolumePlanned, queued), "queued · new tape T001|||planned|"},
		{1, volume(1, library.VolumePlanned, planned), "queued|||planned|"},
		{1, library.Volume{Number: 1, State: library.VolumePlanned}, "queued|||planned|"},
	}
	// What a job has begun, and whether one goes on with it.
	begun := func(v library.Volume, copy int, empty, works bool) library.Volume {
		one := &v.Copies[copy-1]
		one.Incomplete, one.Empty, one.Works = true, empty, works
		return v
	}
	for _, more := range []struct {
		volume library.Volume
		want   string
	}{
		{begun(volume(1, library.VolumeOpen, written, planned), 1, true, true), "the first files are being written||muted||accent"},
		{begun(volume(1, library.VolumeOpen, written, planned), 1, true, false), "nothing on it yet||muted||accent"},
		{begun(volume(1, library.VolumeOpen, written, planned), 1, false, true), "1.46 TB · open|copy 2 when full|muted||accent"},
		{begun(volume(1, library.VolumeClosed, written, written), 2, true, true), "1.46 TB · full · closed|copy 2 being made|warn||grey"},
		{begun(volume(1, library.VolumeClosed, written, written), 2, false, false), "1.46 TB · full · closed|copy 2 not finished|warn||grey"},
	} {
		tests = append(tests, struct {
			copies int
			volume library.Volume
			want   string
		}{2, more.volume, more.want})
	}
	for _, tt := range tests {
		v := newVolume(collection.Collection{Copies: tt.copies}, tt.volume, nil, listFacts{})
		if got := strings.Join([]string{v.Note, v.Badge, string(v.BadgeTone), string(v.State), string(v.Fill)}, "|"); got != tt.want {
			t.Errorf("%+v:\n got %s\nwant %s", tt.volume, got, tt.want)
		}
	}
}

// A tape of snapshots says how many it has, and a copy that waits for a blank tape says so.
func TestVolumeFacts(t *testing.T) {
	chains := func(v library.Volume) library.Volume { v.Chains = true; return v }
	blank := []app.CopyDue{{NotQueued: copying.NotQueued{Collection: "c", From: library.Tape{ID: "T001"}, Copy: 2, Reason: collection.NotBlank}}}
	for _, tt := range []struct {
		name   string
		copies int
		volume library.Volume
		f      listFacts
		want   string // badge and tone
	}{
		{"snapshots", 1, chains(volume(1, library.VolumeOpen, library.CopyWritten)), listFacts{snapshots: map[string]int{"T001": 3}}, "1 copy · 3 snapshots|muted"},
		{"one snapshot", 1, chains(volume(1, library.VolumeOpen, library.CopyWritten)), listFacts{snapshots: map[string]int{"T001": 1}}, "1 copy · 1 snapshot|muted"},
		{"two copies", 2, chains(volume(1, library.VolumeClosed, library.CopyWritten, library.CopyWritten)), listFacts{snapshots: map[string]int{"T001": 5}}, "2 copies · 5 snapshots|ok"},
		{"nobody counted", 1, chains(volume(1, library.VolumeOpen, library.CopyWritten)), listFacts{}, "1 copy|muted"},
		{"not snapshots", 1, volume(1, library.VolumeOpen, library.CopyWritten), listFacts{snapshots: map[string]int{"T001": 3}}, "1 copy|muted"},
		{"a copy is missing", 2, chains(volume(1, library.VolumeClosed, library.CopyWritten, library.CopyPlanned)), listFacts{snapshots: map[string]int{"T001": 3}}, "copy 2 missing|bad"},
		{"needs a blank tape", 2, volume(1, library.VolumeClosed, library.CopyWritten, library.CopyPlanned), listFacts{copies: blank}, "copy 2 needs a blank tape|bad"},
	} {
		v := newVolume(collection.Collection{ID: "c", Copies: tt.copies}, tt.volume, nil, tt.f)
		if got := v.Badge + "|" + string(v.BadgeTone); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
		if strings.HasSuffix(v.Note, " · snapshots") != tt.volume.Chains {
			t.Errorf("%s: the note is %q", tt.name, v.Note)
		}
	}
}

// A volume names the tape of the first copy that counts, as Overview does, and not a lost one. Of
// a tape of snapshots, that is the only hint that the other one is lost.
func TestVolumeOfALostTape(t *testing.T) {
	chains := volume(1, library.VolumeOpen, library.CopyLost, library.CopyWritten)
	chains.Chains = true
	f := listFacts{snapshots: map[string]int{"T001": 3, "T101": 5}}
	if v := newVolume(collection.Collection{ID: "c", Copies: 2}, chains, nil, f); v.Code != "T101" || v.Badge != "1 copy · 5 snapshots" {
		t.Errorf("a chain whose first tape is lost: %s, %q", v.Code, v.Badge)
	}
	archive := volume(1, library.VolumeClosed, library.CopyLost, library.CopyWritten)
	if v := newVolume(collection.Collection{ID: "c", Copies: 2}, archive, nil, listFacts{}); v.Code != "T101" || v.Badge != "copy 1 lost" {
		t.Errorf("a volume whose copy 1 is lost: %s, %q", v.Code, v.Badge)
	}
}

// The settings say where the other copies are and how much the previews take here.
func TestSettingsFacts(t *testing.T) {
	f := listFacts{places: map[string]string{"family": "Family house", "office": "Office"}, previews: map[string]int64{"photos": 160e6}}
	for _, tt := range []struct {
		collection string
		change     func(c *collection.Collection)
		want       string
	}{
		{"ps5", func(c *collection.Collection) { c.CopyPlaces = []string{"family"} }, "items 1 level deep · keeps 2 copies, copy 2 at Family house"},
		{"ps5", func(c *collection.Collection) { c.Copies, c.CopyPlaces = 3, []string{"family", "office"} }, "items 1 level deep · keeps 3 copies, copy 2 at Family house, copy 3 at Office"},
		{"ps5", func(c *collection.Collection) { c.CopyPlaces = []string{"family", "office"} }, "items 1 level deep · keeps 2 copies, copy 2 at Family house"},
		{"ps5", func(c *collection.Collection) { c.CopyPlaces = []string{"gone"} }, "items 1 level deep · keeps 2 copies"},
		{"photos", nil, "items 2 levels deep · previews: last 10 years kept here, 160 MB · keeps 1 copy"},
		{"photos", func(c *collection.Collection) { c.Settings.Photos.KeepLocal = "none" }, "items 2 levels deep · previews: none kept here, read from tape, 160 MB · keeps 1 copy"},
		{"photos", func(c *collection.Collection) { c.ID = "other" }, "items 2 levels deep · previews: last 10 years kept here · keeps 1 copy"},
	} {
		c, _ := sample(t, tt.collection, tt.change)
		if got := settings(c, f); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.collection, got, tt.want)
		}
	}
}

func TestNextVolume(t *testing.T) {
	tests := []struct {
		name    string
		volumes []library.Volume
		waiting int64
		startAt int64
		state   collection.State
		want    string // "" for none
	}{
		{"the first", nil, 0, 50e9, collection.Active, "Vol. 1 starts at 50 GB waiting"},
		{"after a full one", []library.Volume{volume(1, library.VolumeClosed)}, 49e9, 50e9, collection.Active, "Vol. 2 starts at 50 GB waiting"},
		{"after an open one", []library.Volume{volume(1, library.VolumeClosed), volume(2, library.VolumeOpen)}, 60e9, 50e9, collection.Active, "Vol. 3 starts when Vol. 2 is full"},
		{"after a suspect one", []library.Volume{{Number: 1, State: library.VolumeOpen, Suspect: true}}, 49e9, 50e9, collection.Active, "Vol. 2 starts at 50 GB waiting"},
		{"in the queue", []library.Volume{volume(1, library.VolumePlanned)}, 60e9, 50e9, collection.Active, ""},
		{"enough", nil, 50e9, 50e9, collection.Active, "Vol. 1 enough is waiting"},
		{"any amount", nil, 0, 0, collection.Active, "Vol. 1 starts with the next new item"},
		{"stopped", nil, 60e9, 50e9, collection.Stopped, ""},
		{"later", nil, 60e9, 50e9, collection.Later, "Vol. 1 starts when the other collections are done"},
	}
	for _, tt := range tests {
		c := collection.Collection{State: tt.state, Volumes: tt.volumes, Folders: make([]collection.Folder, 1)}
		c.Settings.Archive = &collection.ArchiveSettings{StartVolumeAt: tt.startAt}
		c.Statistics.WaitingBytes = tt.waiting
		got, ok := nextVolume(c)
		if text := strings.TrimSpace(got.Title + " " + got.Note); text != tt.want || ok != (tt.want != "") {
			t.Errorf("%s: %q, want %q", tt.name, text, tt.want)
		}
	}
	if _, ok := nextVolume(collection.Collection{Folders: make([]collection.Folder, 1)}); ok {
		t.Error("a snapshot has a next volume, but no setting says when it begins")
	}
}

// What is left of a volume is on an old tape. No page calls that a copy.
func TestAVolumeWithOnlyAnOldTape(t *testing.T) {
	v := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, State: library.CopyLost, Tape: "T005"}}, OnlyOlder: true,
		Older: []library.OlderCopy{{Copy: library.Copy{Number: 1, State: library.CopyWritten, Tape: "T001"}}}, Usage: tape.Usage{Capacity: 1000e9, Free: 619e9}}
	c := collection.Collection{Copies: 1, Volumes: []library.Volume{v}}
	if p := newVolume(c, v, nil, listFacts{}); p.Code != "T001" || p.Note != "381 GB · left on an old tape" || p.Badge != "copy 1 lost" || p.BadgeTone != "bad" {
		t.Errorf("the card says %+v", p)
	}
	if got := newTape(c, v); got.Tape != "T001" || got.Text != "381 GB · left on an old tape · copy 1 lost" {
		t.Errorf("the settings say %+v", got)
	}
}

// many is a collection with 40 volumes, of which the third lacks a copy.
func many(c *collection.Collection) {
	c.Volumes = nil
	for n := 1; n <= 40; n++ {
		second := library.CopyWritten
		if n == 3 {
			second = library.CopyPlanned
		}
		c.Volumes = append(c.Volumes, volume(n, library.VolumeClosed, library.CopyWritten, second))
	}
}

func TestManyVolumes(t *testing.T) {
	c, _ := sample(t, "ps4", many)
	card := newCard(c, nil, app.ItemChoice{}, nil, nil, nil, listFacts{}, golden.Now)
	var shown []string
	for _, v := range card.Volumes {
		shown = append(shown, strings.TrimPrefix(v.Title, "Vol. "))
	}
	if got := strings.Join(shown, " "); got != "3 33 34 35 36 37 38 39 40 41" || len(card.Older) != 31 || card.OlderLabel != "31 older volumes, complete" {
		t.Errorf("shown are %s, and %q are %d", got, card.OlderLabel, len(card.Older))
	}
}

func TestGoldenList(t *testing.T) {
	longName, jobs := sample(t, "ps5", func(c *collection.Collection) {
		c.Name = strings.Repeat("Wszystkie nagrania ", 10)
		many(c)
	})
	for name, vm := range map[string]ListVM{
		"list-empty": newList(nil, nil, nil, nil, nil, listFacts{}, golden.Now),
		"list-long": newList([]collection.Collection{longName}, nil, jobs, nil, []scan.Problem{{
			Path: "/storage/games/ps5", Message: "/storage/games/ps5 does not answer. Check the server or the disk from which it comes.",
		}}, listFacts{}, golden.Now),
	} {
		golden.Check(t, name, List(vm))
	}
}

func TestUndecided(t *testing.T) {
	all, err := fixture.Open(fixture.Everyday).Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	all = all[:2]
	all[1].State = collection.Stopped
	vm := UndecidedOn(undecidedID, collection.Unassigned{More: 3, Loose: catalog.Amount{Files: 2, Bytes: 4e9}, Folders: []collection.UnassignedFolder{
		{Path: "/storage/a b", Whole: true, Amount: &catalog.Amount{Files: 1, Bytes: 5e9}},
		{Path: "/storage/cloud", Whole: true},
		{Path: "/storage/home", Amount: &catalog.Amount{Files: 2000, Bytes: 5e6}},
	}}, all, []string{"/storage/movies"})
	if n := len(vm.Rows[0].Add); n != 1 || vm.Rows[0].Add[0].Label != "PS5" {
		t.Errorf("a folder can go to %d collections, want only to the one that is not stopped", n)
	}
	for i, want := range []string{"5.0 GB · 1 file|", "not scanned yet|", "5.0 MB · 2,000 files|only what no collection has of it"} {
		if got := vm.Rows[i].Amounts + "|" + vm.Rows[i].Note; got != want {
			t.Errorf("%s: %s, want %s", vm.Rows[i].Path, got, want)
		}
	}
	if want := "4.0 GB · 2 files directly in /storage, next to the folders. No collection can have them there."; !strings.HasPrefix(vm.Loose, want) {
		t.Errorf("the loose files are %q, want %q", vm.Loose, want)
	}
	if want := "And 3 smaller folders, "; !strings.HasPrefix(vm.More, want) {
		t.Errorf("the rest is %q, want %q", vm.More, want)
	}
	golden.Check(t, "undecided", Undecided(vm))
	loose := UndecidedOn(undecidedID, collection.Unassigned{Loose: catalog.Amount{Files: 1, Bytes: 5}}, all, nil)
	golden.Check(t, "undecided-loose", Undecided(loose))
	golden.Check(t, "undecided-none", Undecided(UndecidedOn(undecidedID, collection.Unassigned{}, all, nil)))
}

// Every setting that a collection can have is in the form, also one that the API has set
// and that is on no list, and comes back unchanged.
func TestFieldsKeepTheSettings(t *testing.T) {
	for _, s := range []collection.Settings{
		app.DefaultSettings(collection.Archive), app.DefaultSettings(collection.Snapshot), app.DefaultSettings(collection.Photos),
		{Archive: &collection.ArchiveSettings{ItemDepth: 7, PackBelow: 5000, PackMax: 300 << 20, StartVolumeAt: 75e9, KeepOpenAbove: 1e9, NewItems: "later"}},
		{Archive: &collection.ArchiveSettings{ItemDepth: 2, FillGaps: true, NewItems: "now"}, Photos: &collection.PhotoSettings{PreviewPx: 96, KeepLocal: "none", SaveGPS: true}},
		{Snapshot: &collection.SnapshotSettings{EveryMonths: 6, Mode: "full", PreCommand: "pg_dump -f dump.sql"}},
	} {
		kind := collection.Archive
		if s.Photos != nil {
			kind = collection.Photos
		} else if s.Snapshot != nil {
			kind = collection.Snapshot
		}
		v := valuesOf(s)
		set := changes(v, kind)
		got := collection.Settings{}
		if a := set.Archive; a != nil {
			got.Archive = &collection.ArchiveSettings{ItemDepth: *a.ItemDepth, PackBelow: *a.PackBelow, PackMax: *a.PackMax, StartVolumeAt: *a.StartVolumeAt, KeepOpenAbove: *a.KeepOpenAbove, FillGaps: *a.FillGaps, NewItems: *a.NewItems}
		}
		if n := set.Snapshot; n != nil {
			got.Snapshot = &collection.SnapshotSettings{EveryMonths: *n.EveryMonths, Mode: *n.Mode, PreCommand: *n.PreCommand}
		}
		if p := set.Photos; p != nil {
			got.Photos = &collection.PhotoSettings{PreviewPx: *p.PreviewPx, KeepLocal: *p.KeepLocal, SaveGPS: *p.SaveGPS}
		}
		if !reflect.DeepEqual(got, s) {
			t.Errorf("%+v came back as %+v", s, got)
		}
		// A browser sends the selected option, so there must be one.
		vm := newFields("x", v, nil, problem{})
		for _, f := range []FieldVM{vm.Depth, vm.Pack, vm.PackMax, vm.Start, vm.KeepOpen, vm.Every, vm.Mode, vm.PreviewSize, vm.KeepPreviews} {
			if f.Value != "" && !slices.ContainsFunc(f.Options, func(o OptionVM) bool { return o.Selected && o.Value == f.Value }) {
				t.Errorf("%s is %s, which is no option of %+v", f.Name, f.Value, f.Options)
			}
		}
	}
}

func TestOptions(t *testing.T) {
	v := defaults()
	v.Set(fieldStart, "75000000000")
	vm := newFields("x", v, nil, problem{})
	for _, tt := range []struct {
		field FieldVM
		want  string
	}{
		{vm.Copies, "[1 copy] 2 copies"},
		{vm.Depth, "[1 level deep] 2 levels deep, 3 levels deep"},
		{vm.Pack, "Do not pack, 64 KB, [1 MB] 16 MB"},
		{vm.PackMax, "256 MB, [1 GB] 4 GB"},
		{vm.Start, "Any amount, 10 GB, 50 GB, [75 GB] 200 GB, 500 GB"},
		{vm.KeepOpen, "10 GB, [50 GB] 100 GB"},
		{vm.Every, "Every month, [Every 3 months] Every 6 months"},
		{vm.Mode, "[Only what changed] Everything"},
		{vm.PreviewSize, "96 px · about 2.0 KB each, 160 px · about 5.0 KB each, [256 px · about 12 KB each] 400 px · about 30 KB each"},
		{vm.KeepPreviews, "[All] Last 10 years, Last 5 years, Last year, None, read from tape"},
	} {
		var options []string
		for _, o := range tt.field.Options {
			if o.Selected {
				o.Label = "[" + o.Label + "]"
			}
			options = append(options, o.Label)
		}
		if got := strings.ReplaceAll(strings.Join(options, ", "), "],", "]"); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.field.Name, got, tt.want)
		}
	}
}

func TestProblemOf(t *testing.T) {
	tests := []struct {
		err   error
		field string // "" if the error is not about a field
		want  string
	}{
		{fault.Invalid("name", "is required."), fieldName, "Name is required."},
		{fault.Invalid("archive.item_depth", "must be from 1 to 10."), fieldDepth, "Depth must be from 1 to 10."},
		{fault.Invalid("path", "must be a folder in /storage."), fieldFolder, "The folder must be a folder in /storage."},
		{fault.Invalid("folders", "has /storage/a twice."), fieldFolder, "The folder has /storage/a twice."},
		{fault.New(fault.Conflict, "/storage/a belongs to PS5. Remove it there first."), fieldFolder, "/storage/a belongs to PS5. Remove it there first."},
		{fixture.Refused(), "", ""},
		{fault.Invalid("kind", "must be archive, snapshot or photos."), "", ""},
	}
	for _, tt := range tests {
		p, ok := problemOf(tt.err, []string{"/storage/a"})
		label := "Name"
		if tt.field == fieldDepth {
			label = "Depth"
		}
		if ok != (tt.field != "") || p.field != tt.field || ok && p.in(tt.field, label) != tt.want {
			t.Errorf("%v: %q %q, want %q %q", tt.err, p.field, p.in(p.field, label), tt.field, tt.want)
		}
	}
}

func TestChosenFolders(t *testing.T) {
	v := url.Values{fieldFolder: {" /storage/a/ ", "", "/storage/b", "/storage/a", "/"}}
	if got := foldersOf(v); !slices.Equal(got, []string{"/storage/a", "/storage/b", "/"}) {
		t.Errorf("the folders are %q", got)
	}
	names := map[string]string{"ps5": "PS5"}
	for _, tt := range []struct {
		folder folder
		want   string
		bad    bool
	}{
		{folder{missing: true}, "there is no such folder", true},
		{folder{}, "", false},
		{folder{node: &storage.Node{}}, "not scanned yet · is in no collection", false},
		{folder{node: &storage.Node{Facts: storage.Facts{Totals: &storage.Totals{Bytes: 48e9, Files: 2140}}}}, "48 GB · 2,140 files · is in no collection", false},
		{folder{node: &storage.Node{Facts: storage.Facts{Totals: &storage.Totals{}, Collection: "ps5"}}}, "0 B · 0 files · belongs to PS5", true},
		{folder{node: &storage.Node{Facts: storage.Facts{Totals: &storage.Totals{Bytes: 1e9}, CollectionsInside: []string{"ps5", "new"}}}},
			"1.0 GB · parts of it belong to PS5, new and stay there", false},
	} {
		if got := newFolder(tt.folder, names); got.Note != tt.want || got.Bad != tt.bad {
			t.Errorf("%+v: %q %t, want %q", tt.folder, got.Note, got.Bad, tt.want)
		}
	}
}

func TestPreviewNumbers(t *testing.T) {
	exact := collection.Preview{
		Folders: []collection.PreviewFolder{{Known: collection.KnowsFiles}}, Files: new(int64(413_125)), Bytes: new(int64(2100e9)), Waiting: new(int64(630e9)),
		Items: new(int64(2046)), Marked: new(int64(3)), LargestItem: new(int64(74e9)), Packed: new(int64(400_000)), Packs: new(int64(1)),
	}
	guess := collection.Preview{Folders: []collection.PreviewFolder{{Known: collection.KnowsTotals}}, Files: new(int64(1)), Bytes: new(int64(5e9)), Waiting: new(int64(5e9))}
	unknown := collection.Preview{Folders: []collection.PreviewFolder{{Known: collection.KnowsNothing}}}
	needs := func(p collection.Preview, tapes int64) collection.Preview { p.TapesNeeded = &tapes; return p }
	for _, tt := range []struct {
		name    string
		preview *app.CollectionPreview
		kind    collection.Kind
		want    string
	}{
		{"none", nil, collection.Archive, "Choose a folder, and tapeshelf counts what is in it, with the settings of this form."},
		{"no folder", &app.CollectionPreview{}, collection.Archive, "Choose a folder, and tapeshelf counts what is in it, with the settings of this form."},
		{"all", &app.CollectionPreview{Preview: needs(exact, 1), Generation: 5}, collection.Archive,
			"Files: 413,125 files · 2.10 TB; Not on tape yet: 630 GB; Items: 2,046, 3 of them marked; Largest item: 74 GB; Packed: 400,000 files in 1 pack; For one copy: 1 tape, LTO-5; "},
		{"a snapshot", &app.CollectionPreview{Preview: exact}, collection.Snapshot, "Files: 413,125 files · 2.10 TB; Not on tape yet: 630 GB; "},
		{"a guess", &app.CollectionPreview{Preview: needs(guess, 2), Generation: 5}, collection.Photos,
			"Files: 1 file · 5.0 GB; For one copy: 2 tapes, LTO-5; Estimated, because no scan has looked at each file yet."},
		{"nothing", &app.CollectionPreview{Preview: unknown}, collection.Archive, "No scan has seen all of these folders yet, so nobody knows how much is in them."},
	} {
		vm, got := newPreview(tt.preview, tt.kind), ""
		for _, f := range vm.Facts {
			got += f.Label + ": " + f.Value + "; "
		}
		if got += vm.Text; got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}
}

// Of two jobs of a collection that have begun, the card shows the one that runs, as Overview does.
func TestTheCardShowsTheJobThatRuns(t *testing.T) {
	jobs := []job.Job{
		{ID: 1, Collection: "ps5", State: job.Queued}, {ID: 2, Collection: "ps5", State: job.Paused},
		{ID: 3, Collection: "ps5", State: job.Stopped}, {ID: 4, Collection: "ps5", State: job.Running},
	}
	for n, want := range []int64{1, 2, 2, 4} {
		if got := jobOf("ps5", jobs[:n+1]); got.ID != want {
			t.Errorf("of the first %d jobs it is #%d, want #%d", n+1, got.ID, want)
		}
	}
	if got := newJob(collection.Collection{ID: "ps5"}, jobs[:2]).StateClass(); got != "soft" {
		t.Errorf("a paused job has the class %q", got)
	}
}
