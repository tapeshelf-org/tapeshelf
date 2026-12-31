package itemchoice

import (
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

const gb = 1_000_000_000

// loaded returns the data of the page in its first state.
func loaded(t *testing.T, id string, query url.Values) data {
	t.Helper()
	v := visitAs(t, accesstest.Owner, everyday(), id, query)
	d, err := v.h.load(t.Context(), id, readState(query))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestFolderBox(t *testing.T) {
	for _, tt := range []struct {
		name          string
		f             catalog.Folder
		there         bool
		ticked, mixed bool
		amounts       string
	}{
		{"everything", catalog.Folder{Totals: catalog.Totals{WaitingBytes: 5 * gb}, ItemCounts: catalog.ItemCounts{Items: 2, WaitingItems: 2}}, true, true, false, "all 2 items · 5.0 GB"},
		{"a part", catalog.Folder{Totals: catalog.Totals{WaitingBytes: 168 * gb, LaterBytes: 12 * gb}, ItemCounts: catalog.ItemCounts{Items: 19, WaitingItems: 18, LaterItems: 1}}, true, false, true, "18 of 19 items · 168 of 180 GB"},
		{"nothing", catalog.Folder{Totals: catalog.Totals{LaterBytes: 12 * gb}, ItemCounts: catalog.ItemCounts{Items: 3, LaterItems: 1}}, true, false, false, "none of 1 item · 12 GB · 2 on tape"},
		{"on tape", catalog.Folder{ItemCounts: catalog.ItemCounts{Items: 3}}, false, false, false, "3 on tape"},
		{"empty", catalog.Folder{}, false, false, false, "no items"},
	} {
		box := folderBox("tree", "tree:/s/a b", collection.ItemEntry{Path: "/s/a b", Folder: &tt.f})
		if box.Key != "" != tt.there || box.Ticked != tt.ticked || box.Mixed != tt.mixed {
			t.Errorf("%s: %+v", tt.name, box)
		}
		if strings.Contains(box.ID, " ") {
			t.Errorf("%s: the id %q has a space", tt.name, box.ID)
		}
		if got := folderAmounts(&tt.f); got != tt.amounts {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.amounts)
		}
	}
}

func TestListTitle(t *testing.T) {
	for _, tt := range []struct{ root, folder, want string }{
		{"/storage", "/storage/games/retro", "games / retro /"},
		{"/storage", "/storage/games", "games /"},
		{"/Users/me/nas", "/Users/me/nas/games/retro", "games / retro /"},
		{"/srv/nas/", "/srv/nas/games", "games /"},
		{"/", "/games/retro", "games / retro /"},
		{"/storage", "/storage-old/games", "storage-old / games /"}, // not in it
		{"/storage", "/mnt/games", "mnt / games /"},
	} {
		d := data{root: tt.root, state: state{Folder: tt.folder}}
		if got := listTitle(d); got != tt.want {
			t.Errorf("%s in %s: %q, want %q", tt.folder, tt.root, got, tt.want)
		}
	}
}

func TestRow(t *testing.T) {
	queued := []job.Job{{ID: 58, Collection: "c", Kind: collection.WriteJob, State: job.Queued, Tapes: []string{"T010"}}}
	waiting := collection.Item{Item: catalog.Item{ID: 4, Totals: catalog.Totals{Bytes: 5 * gb, WaitingFiles: 1, WaitingBytes: 5 * gb}}}
	listed := waiting
	listed.Writer = &collection.Writer{Job: 58, Tape: "T010"}
	late := collection.Item{Item: catalog.Item{ID: 4, Totals: catalog.Totals{Bytes: 5 * gb, LaterFiles: 1, LaterBytes: 2 * gb}, Later: true}}
	for _, tt := range []struct {
		name    string
		e       collection.ItemEntry
		jobs    []job.Job
		volumes int
		want    RowVM
		box     BoxVM
	}{
		{"waiting", collection.ItemEntry{Item: &waiting}, nil, 1, RowVM{Status: "waiting"}, BoxVM{Ticked: true}},
		{"after the list of a job was made", collection.ItemEntry{Item: &waiting}, []job.Job{{Collection: "c", Kind: collection.WriteJob, State: job.Running, ItemsFixed: true, Tapes: []string{"T008"}}}, 1, RowVM{Status: "waiting"}, BoxVM{Ticked: true}},
		{"ticked while a job writes the others", collection.ItemEntry{Item: &waiting, Changed: true}, []job.Job{{Collection: "c", Kind: collection.WriteJob, State: job.Running, ItemsFixed: true, Tapes: []string{"T008"}}}, 1, RowVM{Status: "waiting", Unsaved: true}, BoxVM{Ticked: true}},
		{"on the list of a job", collection.ItemEntry{Item: &listed}, queued, 2, RowVM{Status: "queued", Tone: ui.Info, Tape: "T010"}, BoxVM{Ticked: true}},
		{"found after that", collection.ItemEntry{Item: &waiting}, queued, 1, RowVM{Status: "waiting"}, BoxVM{Ticked: true}},
		{"ticked", collection.ItemEntry{Item: &waiting, Changed: true}, queued, 1, RowVM{Status: "queued", Tone: ui.Info, Tape: "T010", Unsaved: true}, BoxVM{Ticked: true}},
		{"ticked, for one of two tapes", collection.ItemEntry{Item: &waiting, Changed: true}, queued, 2, RowVM{Status: "queued", Tone: ui.Info, Unsaved: true}, BoxVM{Ticked: true}},
		{"later, with a part on tape", collection.ItemEntry{Item: &late, Changed: true}, queued, 1, RowVM{Status: "later", Later: true, Unsaved: true, New: "2.0 GB of it not on tape"}, BoxVM{}},
		{"on tape", collection.ItemEntry{Item: &collection.Item{Item: catalog.Item{ID: 4, Totals: catalog.Totals{Bytes: 5 * gb}}}}, queued, 1, RowVM{Status: "on tape", Tone: ui.Ok}, BoxVM{}},
		{"being written", collection.ItemEntry{Item: &waiting, Tape: "T008"}, queued, 1, RowVM{Status: "being written", Tone: ui.Warn, Tape: "T008"}, BoxVM{Ticked: true, Fixed: true}},
		{"being written, unticked meanwhile", collection.ItemEntry{Item: &late, Tape: "T008", Changed: true}, queued, 1, RowVM{Status: "being written", Tone: ui.Warn, Tape: "T008", New: "2.0 GB of it not on tape"}, BoxVM{Ticked: true, Fixed: true}},
	} {
		tt.e.Path = "/s/a/2026"
		item := *tt.e.Item
		item.ChangedAt = golden.Now.Add(-48 * time.Hour)
		tt.e.Item = &item
		d := data{state: state{Folder: "/s/a"}, jobs: tt.jobs, collection: collection.Collection{ID: "c"}, choice: collection.Choice{Shares: make([]collection.Share, tt.volumes)}}
		tt.want.Name, tt.want.Folder, tt.want.Size, tt.want.Changed = "2026/", true, "5.0 GB", "Dec 16"
		if tt.want.Tone == "" {
			tt.want.Tone = ui.Muted
		}
		if item.Open() {
			tt.want.Box = tt.box
			tt.want.Box.ID, tt.want.Box.Key, tt.want.Box.Label = "collections-choose-4", "item:4:/s/a/2026", "2026/, 5.0 GB"
		}
		if got := d.row(tt.e, golden.Now); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", tt.name, got, tt.want)
		}
	}
}

func TestSummary(t *testing.T) {
	share := func(volume int, tape string, used, added int64) collection.Share {
		return collection.Share{Volume: volume, Tape: tape, Capacity: 1000 * gb, Used: used * gb, Added: added * gb}
	}
	queued := job.Job{ID: 58, Collection: "family-archive", Kind: collection.WriteJob, State: job.Queued, Tapes: []string{"T010"}}
	for _, tt := range []struct {
		name   string
		change func(*data)
		want   func(*SummaryVM)
	}{
		{"nothing changed", func(d *data) { d.choice.WasNow = 378 * gb; d.choice.Changed = 0 }, func(vm *SummaryVM) {
			vm.Now.Items, vm.Unsaved = "18 items", ""
			vm.Status = "378 GB goes on tape, 96 GB is for later."
		}},
		{"new items and the choice", func(d *data) { d.NewItems = later }, func(vm *SummaryVM) {
			vm.Unsaved = "1 item changed · new items changed · not saved yet"
			vm.Status = "378 GB goes on tape, 96 GB is for later. 1 item changed, new items changed, not saved yet."
		}},
		{"nothing ticked", func(d *data) {
			d.choice.Now, d.choice.Shares, d.choice.TapesNeeded = catalog.ItemAmount{}, nil, new(int64(0))
			d.choice.Jobs, d.choice.RemovedJobs, d.choice.Freed = nil, []int64{58}, []string{"T010"}
		}, func(vm *SummaryVM) {
			vm.Nothing, vm.Now, vm.Volumes = copy.ChooseNothing, AmountVM{"0 items · it was 474 GB", "0 B"}, nil
			vm.Job = &JobVM{"Job #58 has nothing left to write and leaves the ", ". The number T010 is free again."}
			vm.Status = copy.ChooseNothing + " 1 item changed, not saved yet."
		}},
		{"nothing ticked, and the job has no new tape", func(d *data) {
			d.choice.Now, d.choice.Shares, d.choice.TapesNeeded = catalog.ItemAmount{}, nil, new(int64(0))
			d.choice.Jobs, d.choice.RemovedJobs = nil, []int64{58}
		}, func(vm *SummaryVM) {
			vm.Nothing, vm.Now, vm.Volumes = copy.ChooseNothing, AmountVM{"0 items · it was 474 GB", "0 B"}, nil
			vm.Job = &JobVM{"Job #58 has nothing left to write and leaves the ", "."}
			vm.Status = copy.ChooseNothing + " 1 item changed, not saved yet."
		}},
		{"the job waits for its tape", func(d *data) { d.jobs[0].State = job.Waiting }, func(vm *SummaryVM) {
			vm.Job.Before = "Job #58 ahead of the "
		}},
		{"everything on tape", func(d *data) {
			d.choice = collection.Choice{TapesNeeded: new(int64(0))}
		}, func(vm *SummaryVM) {
			*vm = SummaryVM{Nothing: copy.ChooseEverythingOnTape, Status: copy.ChooseEverythingOnTape, Now: AmountVM{"0 items", "0 B"}, Late: AmountVM{"0 items", "0 B"}}
		}},
		{"nothing waits, but a folder was not scanned", func(d *data) {
			d.jobs, d.choice = nil, collection.Choice{TapesNeeded: new(int64(0))}
			d.collection.Folders = []collection.Folder{{Path: "/s/a"}}
		}, func(vm *SummaryVM) {
			*vm = SummaryVM{Nothing: copy.ChooseUnscanned, Status: copy.ChooseUnscanned, Now: AmountVM{"0 items", "0 B"}, Late: AmountVM{"0 items", "0 B"}}
		}},
		{"a folder was not scanned", func(d *data) { d.collection.Folders = []collection.Folder{{Path: "/s/a"}} }, func(vm *SummaryVM) {
			vm.Now.Bytes, vm.Notes = "at least 378 GB", []string{copy.ChooseUnscanned}
			vm.Status = copy.ChooseUnscanned + " " + vm.Status
		}},
		{"no drive", func(d *data) { d.choice.Shares, d.choice.TapesNeeded, d.choice.TapesWere, d.rate = nil, nil, nil, 0 }, func(vm *SummaryVM) {
			vm.Volumes, vm.Notes = nil, []string{copy.ChooseNoDrive}
			vm.Job.After = " has not begun, so it follows the choice: 378 GB."
		}},
		{"an open volume and new ones", func(d *data) {
			d.choice.Shares = []collection.Share{share(2, "T004", 700, 300), share(3, "", 0, 1000), share(4, "", 0, 1000), share(5, "", 0, 1000), share(6, "", 0, 1000), share(7, "", 0, 10)}
			d.choice.TapesNeeded, d.choice.TapesWere = new(int64(5)), new(int64(6))
		}, func(vm *SummaryVM) {
			vm.Volumes = []VolumeVM{
				{"Vol. 2", "T004", "300 GB goes there · 0 B of it stays free", 100}, {"Vol. 3", "", "5 blank tapes and not 6 · 0 B of it stays free", 100},
				{"Vol. 4", "", "0 B of it stays free", 100}, {"Vol. 5", "", "0 B of it stays free", 100},
			}
			vm.More = "and 2 more tapes"
		}},
		{"no job yet", func(d *data) { d.jobs, d.choice.Jobs = nil, nil }, func(vm *SummaryVM) {
			vm.Job, vm.Volumes[0].Tape = nil, ""
			vm.Notes = []string{"A new volume begins by itself when 1.00 TB are waiting."}
		}},
		{"a collection that does not start", func(d *data) { d.collection.State, d.jobs, d.choice.Jobs = collection.Later, nil, nil }, func(vm *SummaryVM) {
			vm.Job, vm.Volumes[0].Tape, vm.Notes = nil, "", []string{copy.ChooseNoPlan}
		}},
		{"two jobs, not the next ones", func(d *data) {
			d.jobs, d.choice.Jobs = []job.Job{{ID: 3, State: job.Running}, {ID: 4, State: job.Queued}, queued, {ID: 59}}, []int64{58, 59}
		}, func(vm *SummaryVM) {
			vm.Job = &JobVM{"The job that is 2nd in the ", " has not begun, and neither has another one, so they follow the choice: 378 GB, about 1 h plus read-back."}
		}},
	} {
		d := data{
			state: state{NewItems: now, NewWere: now}, jobs: []job.Job{queued}, rate: 105_000_000,
			collection: collection.Collection{ID: "family-archive", State: collection.Active, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 20}}, Settings: collection.Settings{Archive: &collection.ArchiveSettings{StartVolumeAt: 1000 * gb}}},
			choice: collection.Choice{
				Now: catalog.ItemAmount{Items: 18, Bytes: 378 * gb}, Later: catalog.ItemAmount{Items: 2, Bytes: 96 * gb}, WasNow: 474 * gb, Changed: 1,
				Shares: []collection.Share{share(1, "", 0, 378)}, TapesNeeded: new(int64(1)), TapesWere: new(int64(1)), Jobs: []int64{58},
			},
		}
		want := SummaryVM{
			Status: "378 GB goes on tape, 96 GB is for later. 1 item changed, not saved yet.",
			Now:    AmountVM{"18 items · it was 474 GB", "378 GB"}, Late: AmountVM{"2 items", "96 GB"},
			Volumes: []VolumeVM{{"Vol. 1", "T010", "1 blank tape, as before · 622 GB of it stays free", 37}},
			Job:     &JobVM{copy.ChooseJobNext, " has not begun, so it follows the choice: 378 GB, about 1 h plus read-back."},
			Unsaved: "1 item changed · not saved yet",
		}
		tt.change(&d)
		tt.want(&want)
		if got := newSummary(d); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %+v %+v\nwant %+v %+v", tt.name, got, got.Job, want, want.Job)
		}
	}
}

func TestEmptyList(t *testing.T) {
	folder := []collection.Folder{{Path: "/s/a", Size: new(int64(9))}}
	partly := append(slices.Clone(folder), collection.Folder{Path: "/s/b"})
	three := catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3}}
	other := catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3, LaterItems: 1}}
	for _, tt := range []struct {
		name string
		d    data
		want []string
	}{
		{"a name", data{state: state{Names: "x"}}, []string{"Nothing here has “x” in its name."}},
		{"no folder", data{}, []string{copy.ChooseNoFolders}},
		{"nothing waits", data{state: state{Show: catalog.ShowOpen}, collection: collection.Collection{Folders: folder, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3}}}},
			[]string{"Everything in this collection is on tape.", "New items appear here after the next scan."}},
		{"nothing waits here", data{state: state{Show: catalog.ShowOpen}, collection: collection.Collection{Folders: folder, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3, LaterItems: 1}}}}, []string{copy.ChooseFolderOnTape}},
		{"a folder that was not scanned", data{state: state{Show: catalog.ShowOpen}, collection: collection.Collection{Folders: partly, Statistics: three}}, []string{copy.ChooseUnscanned, copy.ChooseNewAppear}},
		{"in that folder", data{state: state{Show: catalog.ShowOpen, Folder: "/s/b/x"}, collection: collection.Collection{Folders: partly, Statistics: other}}, []string{copy.ChooseFolderUnscanned, copy.ChooseNewAppear}},
		{"in the folder beside it", data{state: state{Show: catalog.ShowOpen, Folder: "/s/a"}, collection: collection.Collection{Folders: partly, Statistics: other}}, []string{copy.ChooseFolderOnTape}},
		{"later", data{state: state{Show: catalog.ShowLater}, collection: collection.Collection{Folders: folder, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3}}}}, []string{copy.ChooseNoneLater}},
		{"on tape", data{state: state{Show: catalog.ShowOnTape}, collection: collection.Collection{Folders: folder, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3}}}}, []string{copy.ChooseNoneOnTape}},
		{"everything", data{state: state{Show: catalog.ShowAll}, collection: collection.Collection{Folders: folder, Statistics: catalog.Statistics{ItemCounts: catalog.ItemCounts{Items: 3}}}}, []string{copy.ChooseEmpty}},
	} {
		if got := whyEmpty(tt.d); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q", tt.name, got)
		}
	}
}

// The buttons say how many items they take, if that is sure.
func TestTickAll(t *testing.T) {
	scans := "/storage/home/scans"
	for _, tt := range []struct {
		name, id  string
		query     url.Values
		all, none string
	}{
		{"a folder", "family-archive", url.Values{fieldFolder: {scans}}, "Tick all 6,460", "Untick all"},
		{"names on one page", "family-archive", url.Values{fieldFolder: {scans}, fieldNames: {"scan-000"}}, "Tick all 9", "Untick all"},
		{"names on many pages", "family-archive", url.Values{fieldFolder: {scans}, fieldNames: {"scan"}}, "Tick all", "Untick all"},
		{"what is for later", "ps4", url.Values{fieldShow: {"later"}}, "Tick all", ""},
		{"what is on tape", "ps4", url.Values{fieldShow: {"on_tape"}}, "", ""},
		{"what is being written", "ps5", nil, "", ""},
	} {
		list := newList(loaded(t, tt.id, tt.query), golden.Now)
		label := func(a *ui.Action) string {
			if a == nil {
				return ""
			}
			return a.Label
		}
		if a, n := label(list.All), label(list.None); a != tt.all || n != tt.none {
			t.Errorf("%s: %q and %q", tt.name, a, n)
		}
	}
}

// A name can have a line break or a mark that turns the text around it. The page shows that, and the form
// keeps the name as it is.
func TestOddNames(t *testing.T) {
	d := data{root: "/s", state: state{Folder: "/s/a\nb"}}
	if a := d.openFolder("tree", d.Folder, 0); strings.Contains(a.Label, "\n") || !strings.Contains(a.Label, "a␊b") {
		t.Errorf("the button is %q", a.Label)
	}
	if got := listTitle(d); got != "a␊b /" {
		t.Errorf("the title is %q", got)
	}
	box := folderBox("tree", treeKey(d.Folder), collection.ItemEntry{Path: d.Folder, Folder: &catalog.Folder{Totals: catalog.Totals{WaitingBytes: 5}, ItemCounts: catalog.ItemCounts{Items: 1, WaitingItems: 1}}})
	if strings.Contains(box.Label, "\n") || box.Key != treeKey(d.Folder) {
		t.Errorf("the box is %+v", box)
	}
}
