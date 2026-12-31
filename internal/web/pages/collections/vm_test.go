package collections

import (
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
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

// The links of a kind are beside the button of what the collection waits for.
func TestButtonsOfACard(t *testing.T) {
	for _, tt := range []struct {
		collection string
		jobs       []job.Job
		why        collection.WhyNot
		want       string // links and actions
	}{
		{"photos", nil, collection.NotEnough, "Browse, Start now anyway"},
		{"photos", []job.Job{{Collection: "photos", State: job.Running}}, collection.NotEnough, "Open job"},
		{"projects-docs", nil, "", "Open, Snapshot now"},
		{"retro-games", nil, collection.NotBlank, "Add to queue"},
		{"ps4", nil, "", ""},
	} {
		c, _ := sample(t, tt.collection, nil)
		k := jobspage.Known{Jobs: tt.jobs, Waits: []collection.NotQueued{{Collection: c.ID, Reason: tt.why, Waiting: 1}}}
		card := newCard(c, k, app.ItemChoice{}, nil, listFacts{})
		var buttons []string
		for _, l := range card.Links {
			buttons = append(buttons, l.Label)
		}
		for _, a := range card.Actions {
			buttons = append(buttons, a.Label)
		}
		if got := strings.Join(buttons, ", "); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.collection, got, tt.want)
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
		{"projects-docs", "322 GB", "every 3 months, only changes, up to 3 tapes for a chain · keeps 1 copy", func(c *collection.Collection) {
			c.Settings.Snapshot = &collection.SnapshotSettings{EveryMonths: 3, Mode: "incremental", ChainTapes: 3}
		}},
		{"ps4", "", "items 1 level deep · small files not packed · keeps 2 copies", func(c *collection.Collection) {
			c.Statistics, c.Folders[0].Size = catalog.Statistics{}, nil
			c.Settings.Archive = &collection.ArchiveSettings{ItemDepth: 1}
		}},
	}
	for _, tt := range tests {
		c, _ := sample(t, tt.collection, tt.change)
		card := newCard(c, jobspage.Known{Now: golden.Now}, app.ItemChoice{}, nil, listFacts{})
		if card.Amounts != tt.amounts || card.Settings != tt.settings {
			t.Errorf("%s: %q, %q\nwant %q, %q", tt.collection, card.Amounts, card.Settings, tt.amounts, tt.settings)
		}
	}
}

// A line break in the name of a folder does not hide a part of it.
func TestCardWithAnOddFolder(t *testing.T) {
	c := collection.Collection{ID: "a", Folders: []collection.Folder{{Path: "/s/a\nb"}}}
	if got := newCard(c, jobspage.Known{Now: golden.Now}, app.ItemChoice{}, nil, listFacts{}).Folders; len(got) != 1 || got[0] != "/s/a␊b" {
		t.Errorf("the folders are %q", got)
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
		{"nothing is kept", "ps4", app.ItemChoice{}, "now", 0, "||items 1 level deep · keeps 2 copies|starts at 50 GB"},
		{"one item", "ps4", app.ItemChoice{Later: 1, LaterBytes: 38e9}, "now", 0, "1 item for later|38 GB|items 1 level deep · keeps 2 copies|starts at 50 GB"},
		{"new ones wait for a tick", "ps4", app.ItemChoice{Later: 1200, LaterBytes: 5e12, Since: &since}, "later", 0,
			"1,200 items for later|5.00 TB, new since Dec 2|items 1 level deep · new items wait until you tick them · keeps 2 copies|starts with the next item you tick"},
		{"nothing to tick yet", "ps4", app.ItemChoice{}, "later", 0, "||items 1 level deep · new items wait until you tick them · keeps 2 copies|starts with the next item you tick"},
		{"others are ticked", "ps4", app.ItemChoice{Later: 2, LaterBytes: 3e9}, "later", 5e9,
			"2 items for later|3.0 GB|items 1 level deep · new items wait until you tick them · keeps 2 copies|starts at 50 GB"},
	} {
		c, _ := sample(t, tt.collection, func(c *collection.Collection) {
			c.Settings.Archive.NewItems, c.Statistics.WaitingBytes = tt.newItems, tt.waiting
			c.Settings.Archive.StartVolumeAt = 50e9
		})
		card := newCard(c, jobspage.Known{Now: golden.Now}, tt.choice, nil, listFacts{})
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
	card := newCard(c, jobspage.Known{Now: golden.Now}, app.ItemChoice{}, []scan.Problem{
		{Path: "/storage/home/scans", Message: "the folder"}, {Path: "/storage/movies/family/2012", Message: "inside"},
		{Path: "/storage/home/scans2", Message: "another"}, {Path: "/storage/games", Message: "not here"},
	}, listFacts{})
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

// The chip has the size, the state with more room, and what becomes of each copy.
func TestVolumes(t *testing.T) {
	const written, queued, planned = library.CopyWritten, library.CopyQueued, library.CopyPlanned
	for _, tt := range []struct {
		copies int
		volume library.Volume
		want   string // note, badge, tone, state and fill
	}{
		{1, volume(1, library.VolumeClosed, written), "1.46 TB · full · closed|1 copy|muted||grey"},
		{2, volume(1, library.VolumeClosed, written, written), "1.46 TB · full · closed|2 copies|ok||grey"},
		{2, volume(1, library.VolumeClosed, written, queued), "1.46 TB · full · closed|copy 2 queued · T101|warn||grey"},
		{2, volume(1, library.VolumeClosed, written, planned), "1.46 TB · full · closed|copy 2 missing|bad||grey"},
		{2, volume(3, library.VolumeOpen, written, planned), "1.46 TB · open|copy 2 when full|muted||accent"},
		{1, volume(1, library.VolumeReplaced, written), "1.46 TB · replaced by another tape||||grey"},
		{1, volume(1, library.VolumePlanned, queued), "queued · new tape T001|||planned|"},
	} {
		v := newVolume(collection.Collection{Copies: tt.copies}, tt.volume, jobspage.Known{}, listFacts{})
		if got := strings.Join([]string{v.Note, v.Badge, string(v.BadgeTone), string(v.State), string(v.Fill)}, "|"); got != tt.want {
			t.Errorf("%+v:\n got %s\nwant %s", tt.volume, got, tt.want)
		}
	}
	empty := volume(1, library.VolumeOpen, written, planned)
	empty.Copies[0].Incomplete, empty.Copies[0].Empty, empty.Copies[0].Works = true, true, true
	if v := newVolume(collection.Collection{Copies: 2}, empty, jobspage.Known{}, listFacts{}); v.Note != "the first files are being written" || v.Badge != "" {
		t.Errorf("a tape without a file: %+v", v)
	}
}

// A tape of snapshots says how many it has, unless a copy is missing.
func TestVolumeFacts(t *testing.T) {
	chains := func(v library.Volume) library.Volume { v.Chains = true; return v }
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
		{"a copy is missing", 2, chains(volume(1, library.VolumeClosed, library.CopyWritten, library.CopyQueued)), listFacts{snapshots: map[string]int{"T001": 3}}, "copy 2 queued · T101|warn"},
	} {
		v := newVolume(collection.Collection{ID: "c", Copies: tt.copies}, tt.volume, jobspage.Known{}, tt.f)
		if got := v.Badge + "|" + string(v.BadgeTone); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
		if strings.HasSuffix(v.Note, " · snapshots") != tt.volume.Chains {
			t.Errorf("%s: the note is %q", tt.name, v.Note)
		}
	}
}

// A tape that goes on with a chain says so, and which one it is.
func TestVolumeOfALongChain(t *testing.T) {
	v := volume(2, library.VolumeClosed, library.CopyWritten)
	v.Chains, v.Continues = true, "T001"
	if got := newVolume(collection.Collection{ID: "c", Copies: 1}, v, jobspage.Known{}, listFacts{}).Note; !strings.HasSuffix(got, " · snapshots, chain of T001") {
		t.Errorf("the note is %q", got)
	}
}

// A volume names the tape of the first copy that counts, as Overview does, and not a lost one. Of
// a tape of snapshots, that is the only hint that the other one is lost.
func TestVolumeOfALostTape(t *testing.T) {
	chains := volume(1, library.VolumeOpen, library.CopyLost, library.CopyWritten)
	chains.Chains = true
	f := listFacts{snapshots: map[string]int{"T001": 3, "T101": 5}}
	if v := newVolume(collection.Collection{ID: "c", Copies: 2}, chains, jobspage.Known{}, f); v.Code != "T101" || v.Badge != "copy 1 comes with the next snapshot · 5 snapshots" {
		t.Errorf("a chain whose first tape is lost: %s, %q", v.Code, v.Badge)
	}
	archive := volume(1, library.VolumeClosed, library.CopyLost, library.CopyWritten)
	if v := newVolume(collection.Collection{ID: "c", Copies: 2}, archive, jobspage.Known{}, listFacts{}); v.Code != "T101" || v.Badge != "copy 1 lost" {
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

// What is left of a volume is on an old tape. No page calls that a copy.
func TestAVolumeWithOnlyAnOldTape(t *testing.T) {
	v := library.Volume{Number: 1, State: library.VolumeClosed, Copies: []library.Copy{{Number: 1, State: library.CopyLost, Tape: "T005"}}, OnlyOlder: true,
		Older: []library.OlderCopy{{Copy: library.Copy{Number: 1, State: library.CopyWritten, Tape: "T001"}}}, Usage: tape.Usage{Capacity: 1000e9, Free: 619e9}}
	c := collection.Collection{Copies: 1, Volumes: []library.Volume{v}}
	if p := newVolume(c, v, jobspage.Known{}, listFacts{}); p.Code != "T001" || p.Note != "381 GB · left on an old tape" || p.Badge != "copy 1 lost" || p.BadgeTone != "bad" {
		t.Errorf("the card says %+v", p)
	}
	if got := newTape(c, v, jobspage.Known{}); got.Tape != "T001" || got.Text != "381 GB · left on an old tape · copy 1 lost" {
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
	card := newCard(c, jobspage.Known{Now: golden.Now}, app.ItemChoice{}, nil, listFacts{})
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
		"list-empty": newList(jobspage.Known{Now: golden.Now}, nil, nil, listFacts{}),
		"list-long": newList(jobspage.Known{All: []collection.Collection{longName}, Jobs: jobs, Now: golden.Now}, nil, []scan.Problem{{
			Path: "/storage/games/ps5", Message: "/storage/games/ps5 does not answer. Check the server or the disk from which it comes.",
		}}, listFacts{}),
	} {
		golden.Check(t, name, List(vm))
	}
}

func TestUndecided(t *testing.T) {
	vm := UndecidedOn(routes.Collections(), undecidedID, collection.Unassigned{More: 3, Loose: catalog.Amount{Files: 2, Bytes: 4e9}, Folders: []collection.UnassignedFolder{
		{Path: "/storage/a b", Whole: true, Amount: &catalog.Amount{Files: 1, Bytes: 5e9}},
		{Path: "/storage/cloud", Whole: true},
		{Path: "/storage/home", Amount: &catalog.Amount{Files: 2000, Bytes: 5e6}},
	}}, []string{"/storage/movies"})
	if got, want := vm.Rows[0].Choose.URL, "/collections?choose=&folder=%2Fstorage%2Fa+b"; got != want {
		t.Errorf("a folder leads to %s, want the dialog with it at %s", got, want)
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
	loose := UndecidedOn(routes.Collections(), undecidedID, collection.Unassigned{Loose: catalog.Amount{Files: 1, Bytes: 5}}, nil)
	golden.Check(t, "undecided-loose", Undecided(loose))
	golden.Check(t, "undecided-none", Undecided(UndecidedOn(routes.Collections(), undecidedID, collection.Unassigned{}, nil)))
}

// What the last scan could not read in no collection is beside the folder, with the time. It goes as
// soon as somebody leaves the folder out or gives it to a collection.
func TestNotRead(t *testing.T) {
	night := time.Date(golden.Now.Year(), golden.Now.Month(), golden.Now.Day(), 3, 13, 0, 0, golden.Now.Location())
	last := scan.Status{State: scan.Idle, Report: scan.Report{Result: scan.Complete, MoreNotRead: 4, NotRead: []scan.NotRead{
		{Path: "/storage/closed", Reason: scan.Forbidden, At: night},
		{Path: "/storage/films", Reason: scan.Unreachable, At: night},
		{Path: "/storage/films/2020", Reason: scan.Forbidden, At: night.AddDate(0, 0, -1)},
		{Path: "/storage/mine/new", Reason: scan.Forbidden, At: night},
		{Path: "/storage/top/below", Reason: scan.Forbidden, At: night},
		{Path: "/storage/home/node_modules", Reason: scan.Forbidden, At: night, Pattern: "node_modules/"},
		{Path: "/storage/backups/host", Reason: scan.Forbidden, At: night},
		{Path: "/storage/old", Reason: scan.Unreachable, At: night},
	}}}
	all := []collection.Collection{{Folders: []collection.Folder{{Path: "/storage/mine", IncludeSubfolders: true}, {Path: "/storage/top"}}}}
	list := func(excluded ...string) UndecidedVM {
		vm := UndecidedOn(routes.Collections(), undecidedID, collection.Unassigned{Folders: []collection.UnassignedFolder{{Path: "/storage/films", Whole: true}}}, excluded)
		vm.AddNotRead(last, all, excluded, golden.Now)
		return vm
	}
	paths := func(vm UndecidedVM) (all []string) {
		for _, n := range vm.NotRead {
			all = append(all, n.Path)
		}
		return all
	}
	vm := list("/storage/backups", "/storage/movies", "/storage/old")
	if got, want := paths(vm), []string{"/storage/closed", "/storage/films/2020", "/storage/top/below"}; !slices.Equal(got, want) || vm.NotReadLabel != "7 folders could not be read" {
		t.Errorf("%s: %q, want %q", vm.NotReadLabel, got, want)
	}
	if got, want := vm.Rows[0].Unread, "could not be reached at 03:13"; got != want {
		t.Errorf("the folder of the list says %q, want %q", got, want)
	}
	if got, want := vm.NotRead[1].Note, "could not be read on Dec 17, 03:13, because tapeshelf has no right to it"; got != want {
		t.Errorf("a folder says %q, want %q", got, want)
	}
	for i, want := range []string{"a part of it could not be read at 03:13, because tapeshelf has no right to it. So its size is not known.", "", "could not be reached at 03:13. So its size is not known."} {
		if got := vm.LeftOut[i].Note; got != want {
			t.Errorf("%s, which is left out, says %q, want %q", vm.LeftOut[i].Path, got, want)
		}
	}
	golden.Check(t, "undecided-unread", Undecided(vm))

	// The button takes the folder off the list at once, before another scan.
	if b := vm.NotRead[0].LeaveOut; b.Name != fieldLeaveOut || b.Value != "/storage/closed" || b.Target != "#"+undecidedID {
		t.Errorf("the button is %+v", b)
	}
	if got := paths(list("/storage/closed", "/storage/films")); !slices.Equal(got, []string{"/storage/top/below", "/storage/backups/host", "/storage/old"}) {
		t.Errorf("after they are left out, the list has %q", got)
	}
	last.MoreNotRead = 0
	if vm := list("/storage"); vm.NotReadLabel != "" || vm.Scan != nil || vm.None != copy.CollectionUndecidedNone {
		t.Errorf("without such a folder: %+v", vm)
	}
	// A scan that runs has not found out yet what it cannot read.
	last = scan.Status{State: scan.Walking}
	if vm := list("/storage"); vm.None != copy.CollectionUndecidedScanning {
		t.Errorf("during a scan: %q", vm.None)
	}
}

// Every setting that a collection can have is in the form, also one that the API has set
// and that is on no list, and comes back unchanged.
func TestFieldsKeepTheSettings(t *testing.T) {
	for _, s := range []collection.Settings{
		app.DefaultSettings(collection.Archive), app.DefaultSettings(collection.Snapshot), app.DefaultSettings(collection.Photos),
		{Archive: &collection.ArchiveSettings{ItemDepth: 7, PackBelow: 5000, PackMax: 300 << 20, StartVolumeAt: 75e9, KeepOpenAbove: 1e9, NewItems: "later"}},
		{Archive: &collection.ArchiveSettings{ItemDepth: 2, FillGaps: true, NewItems: "now"}, Photos: &collection.PhotoSettings{PreviewPx: 96, KeepLocal: "none", SaveGPS: true}},
		{Snapshot: &collection.SnapshotSettings{EveryMonths: 6, Mode: "full", PreCommand: "pg_dump -f dump.sql", ChainTapes: 4}},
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
			got.Snapshot = &collection.SnapshotSettings{EveryMonths: *n.EveryMonths, Mode: *n.Mode, PreCommand: *n.PreCommand, ChainTapes: *n.ChainTapes}
		}
		if p := set.Photos; p != nil {
			got.Photos = &collection.PhotoSettings{PreviewPx: *p.PreviewPx, KeepLocal: *p.KeepLocal, SaveGPS: *p.SaveGPS}
		}
		if !reflect.DeepEqual(got, s) {
			t.Errorf("%+v came back as %+v", s, got)
		}
		// A browser sends the selected option, so there must be one.
		vm := newFields("x", v, around{}, problem{})
		for _, f := range []FieldVM{vm.Depth, vm.Pack, vm.PackMax, vm.Start, vm.KeepOpen, vm.NewItems, vm.Every, vm.Mode, vm.PreviewSize, vm.KeepPreviews} {
			if f.Value != "" && !slices.ContainsFunc(f.Options, func(o OptionVM) bool { return o.Selected && o.Value == f.Value }) {
				t.Errorf("%s is %s, which is no option of %+v", f.Name, f.Value, f.Options)
			}
		}
	}
}

func TestOptions(t *testing.T) {
	v := defaults()
	v.Set(fieldStart, "75000000000")
	vm := newFields("x", v, around{}, problem{})
	for _, tt := range []struct {
		field FieldVM
		want  string
	}{
		{vm.Copies, "[1 copy] 2 copies"},
		{vm.Depth, "[1 level deep · …/<item>] 2 levels deep · …/<folder>/<item>, 3 levels deep · …/<folder>/<folder>/<item>"},
		{vm.Pack, "Do not pack, 64 KB, [1 MB] 16 MB"},
		{vm.PackMax, "256 MB, [1 GB] 4 GB"},
		{vm.Start, "Any amount, 10 GB, 50 GB, [75 GB] 200 GB, 500 GB"},
		{vm.NewItems, "[go on tape by themselves] wait until I tick them"},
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

func TestThePillOfAPausedJob(t *testing.T) {
	jobs := []job.Job{{Collection: "ps5", State: job.Queued}, {Collection: "ps5", State: job.Paused}}
	if got := newJob(collection.Collection{ID: "ps5"}, jobs).StateClass(); got != "soft" {
		t.Errorf("a paused job has the class %q", got)
	}
}
