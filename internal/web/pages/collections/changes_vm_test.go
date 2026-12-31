package collections

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

func TestNumbers(t *testing.T) {
	var problems []scan.Problem
	numbers := func(change func(n *collection.NASChanges)) NumbersVM {
		t.Helper()
		n, err := fixture.Open(fixture.Everyday).Changes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		change(n)
		return newNumbers(n, scan.Status{State: scan.Idle, Report: scan.Report{Problems: problems}}, jobspage.Known{Now: now()}, nil)
	}
	// What the sentences below the numbers say.
	for _, tt := range []struct {
		name   string
		change func(n *collection.NASChanges)
		value  func(vm NumbersVM) string
		want   string
	}{
		{"all on tape", func(n *collection.NASChanges) { n.NewOrChanged = catalog.Amount{} }, func(vm NumbersVM) string { return vm.New.Note }, "everything is on tape"},
		{"nothing seen", func(n *collection.NASChanges) { n.NewOrChanged, n.ScannedAt = catalog.Amount{}, nil }, func(vm NumbersVM) string { return vm.New.Note }, "nobody knows before the first scan"},
		{"a folder that was not scanned", func(n *collection.NASChanges) {
			n.NewOrChanged, n.Collections[0].NewOrChanged, n.Collections[0].ScannedAt = catalog.Amount{}, catalog.Amount{}, nil
		}, func(vm NumbersVM) string {
			return strings.Join([]string{vm.New.Value, vm.New.Note, vm.Rows[0].New, vm.Rows[0].Waits, string(vm.Rows[0].WaitsTone)}, " | ")
		}, "Not known | some folders were not scanned yet | not known | not known | " + string(ui.Muted)},
		{"a part was scanned", func(n *collection.NASChanges) {
			n.NewOrChanged, n.Collections[0].NewOrChanged, n.Collections[0].Items, n.Collections[0].ScannedAt = catalog.Amount{Files: 2, Bytes: 5e9}, catalog.Amount{Files: 2, Bytes: 5e9}, 0, nil
		}, func(vm NumbersVM) string {
			return strings.Join([]string{vm.New.Value, vm.New.Note, vm.Rows[0].New, vm.Rows[0].Waits}, " | ")
		}, "some folders were not scanned yet | at least 2 files · 5.0 GB | at least 5.0 GB"},
		{"no collection", func(n *collection.NASChanges) { n.NewOrChanged, n.Collections = catalog.Amount{}, nil }, func(vm NumbersVM) string { return vm.New.Note }, "there is no collection yet"},
		{"only a snapshot", func(n *collection.NASChanges) {
			n.Collections = slices.DeleteFunc(n.Collections, func(c collection.CollectionChanges) bool { return c.Collection.Kind != collection.Snapshot })
		}, func(vm NumbersVM) string { return vm.New.Note }, "846 files in snapshots"},
		{"deleted and safe", func(*collection.NASChanges) {}, func(vm NumbersVM) string { return vm.Deleted.Note }, "1.3 GB · still on tape, restore any time"},
		{"some not safe", func(n *collection.NASChanges) { n.Unsaved.Files = 2 }, func(vm NumbersVM) string { return vm.Deleted.Note }, "1.3 GB · still on tape, except 2 in the last version"},
		{"none safe", func(n *collection.NASChanges) { n.Unsaved.Files = n.Deleted.Files }, func(vm NumbersVM) string { return vm.Deleted.Note }, "1.3 GB · no tape has the last version of them"},
		{"none deleted", func(n *collection.NASChanges) { n.Deleted = catalog.Amount{} }, func(vm NumbersVM) string { return vm.Deleted.Note }, "nothing since the last tapes"},
		{"no scan", func(n *collection.NASChanges) { n.ScannedAt = nil }, func(vm NumbersVM) string { return vm.Intro }, "no scan has gone to its end yet"},
		{"every folder decided", func(n *collection.NASChanges) { n.NotInCollection = collection.Unassigned{} }, func(vm NumbersVM) string {
			return fmt.Sprint(vm.Undecided.Value, " ", vm.Undecided.Warn, " ", vm.UndecidedNote)
		}, "0 folders false Every folder is in a collection"},
		{"more folders than fit", func(n *collection.NASChanges) { n.NotInCollection.More = 3 }, func(vm NumbersVM) string {
			return vm.Undecided.Value + " " + vm.UndecidedNote
		}, "7 folders 1.27 TB · Downloads, cloud, home/shared, recordings, and 3 more"},
		{"not all folders counted", func(n *collection.NASChanges) { n.NotInCollection.Folders[0].Amount = nil }, func(vm NumbersVM) string { return vm.UndecidedNote }, "not all of them were scanned"},
		{"never scanned whole", func(n *collection.NASChanges) { n.Collections[0].ScannedAt = nil }, func(vm NumbersVM) string { return vm.Rows[0].Seen + vm.Rows[0].ProblemsURL + "." }, "Not all of its folders were scanned yet.."},
		{"not seen by the last scan", func(n *collection.NASChanges) { n.Collections[0].ScannedAt = new(n.ScannedAt.AddDate(0, 0, -2)) }, func(vm NumbersVM) string { return vm.Rows[0].Seen }, "All its folders were last seen "},
		{"unsaved in a collection", func(n *collection.NASChanges) { n.Collections[0].Unsaved.Files = 1 }, func(vm NumbersVM) string { return vm.Rows[0].Unsaved }, "1 of them on no tape"},
	} {
		if got := tt.value(numbers(tt.change)); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}

	// "See why" is there only if the last scan has reported something.
	problems = []scan.Problem{{Path: "/storage/games"}}
	if row := numbers(func(n *collection.NASChanges) { n.Collections[0].ScannedAt = nil }).Rows[0]; row.ProblemsURL != "/problems" {
		t.Errorf("with a problem, the row is %+v", row)
	}
	// An item for later is no number of what is new.
	n, err := fixture.Open(fixture.Everyday).Changes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	vm := newNumbers(n, scan.Status{}, jobspage.Known{Now: now()}, map[string]app.ItemChoice{"ps4": {Later: 1, LaterBytes: 38e9}})
	i := slices.IndexFunc(vm.Rows, func(r ChangesRowVM) bool { return r.Name == "PS4" })
	if r := vm.Rows[i]; r.New != "0" || r.Waits != "none" || r.Later != "1 item for later" || r.LaterSize != "38 GB" || r.LaterURL != "/collections/ps4/items" {
		t.Errorf("%+v", r)
	}
}

// The page has no buttons, so what waits leads to the card on Collections, and a missing copy to
// where its job can be added.
func TestWhereARowLeads(t *testing.T) {
	a := fixture.Open(fixture.Everyday)
	n, err := a.Changes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	k := jobspage.Known{All: collectionsOf(n), Now: now()}
	if k.Waits, err = a.NotQueued(t.Context()); err == nil {
		err = k.WhyNoCopies(t.Context(), a)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range newNumbers(n, scan.Status{}, k, nil).Rows {
		switch row.Name {
		case "Photos":
			if row.Waits != "74 GB" || row.Why != (ui.Link{Label: "waits for 200 GB", Href: "/collections#collections-list-photos"}) {
				t.Errorf("Photos: %q, %+v", row.Waits, row.Why)
			}
		case "PS4":
			if want := []jobspage.CopyNote{{Volumes: "Vol. 2", Copy: "copy 2 needs a blank tape", Tone: ui.Bad, URL: "/jobs#jobs-not-queued"}}; !slices.Equal(row.Copies, want) {
				t.Errorf("PS4: %+v", row.Copies)
			}
		}
	}
}

// If no volume lacks a copy, the column says how many there are.
func TestCopiesOf(t *testing.T) {
	volume := func(state library.VolumeState) []library.Volume {
		return []library.Volume{{Number: 1, State: state, Copies: []library.Copy{{Number: 1, State: library.CopyWritten}, {Number: 2, State: library.CopyWritten}}}}
	}
	for _, tt := range []struct {
		copies  int
		kind    collection.Kind
		volumes []library.Volume
		want    string
	}{
		{1, collection.Archive, volume(library.VolumeClosed), "muted keeps 1 copy"},
		{2, collection.Archive, nil, "muted no volume yet"},
		{2, collection.Archive, volume(library.VolumePlanned), "muted no volume yet"},
		{2, collection.Archive, volume(library.VolumeClosed), "ok every volume has 2 copies"},
		{2, collection.Snapshot, volume(library.VolumeOpen), "ok the last snapshot has 2 copies"},
	} {
		got := copiesOf(collection.Collection{Kind: tt.kind, Copies: tt.copies, Volumes: tt.volumes}, jobspage.Known{})
		if len(got) != 1 || string(got[0].Tone)+" "+got[0].Copy != tt.want {
			t.Errorf("%d copies: %+v, want %q", tt.copies, got, tt.want)
		}
	}
}

// Files that are in no folder are named after the folders, and are a reason to look even if
// every folder has a place.
func TestUndecidedTile(t *testing.T) {
	folders := []collection.UnassignedFolder{{Path: "/storage/a"}, {Path: "/storage/b"}}
	for _, tt := range []struct {
		u    collection.Unassigned
		want string
		warn bool
	}{
		{collection.Unassigned{}, "", false},
		{collection.Unassigned{Storage: "/storage", Loose: catalog.Amount{Files: 1}}, "1 file directly in /storage", true},
		{collection.Unassigned{Storage: "/srv/nas", Folders: []collection.UnassignedFolder{{Path: "/srv/nas/a/b"}}, Loose: catalog.Amount{Files: 1}}, "a/b, 1 file directly in /srv/nas", true},
		{collection.Unassigned{Folders: folders, Loose: catalog.Amount{Files: 2}}, "a, b, 2 files directly in the storage folder", true},
		{collection.Unassigned{Storage: "/storage", Folders: []collection.UnassignedFolder{{Path: "/storage/home/shared"}, {Path: "/storage/a/b/c"}}}, "home/shared, c", true},
	} {
		tile := newUndecidedTile(tt.u)
		if !strings.Contains(tile.Note, tt.want) || tile.Warn != tt.warn {
			t.Errorf("%+v: %+v, want %q", tt.u, tile, tt.want)
		}
	}
}

// changedFile is a file of which some versions are on T001.
func changedFile(kind catalog.ChangeKind, path string, n int64, state collection.TapeState, versions ...int64) collection.ChangedFile {
	f := collection.ChangedFile{Path: path, Collection: "x", TapeState: state, Changed: n > 1}
	f.Kind, f.Version = kind, catalog.Version{N: n, Size: 1e9}
	for _, v := range versions {
		f.OnTapes = append(f.OnTapes, collection.OnTape{Version: v, Tape: library.Tape{ID: "T001", Condition: library.OK}})
	}
	return f
}

func TestChangedRow(t *testing.T) {
	moved := changedFile(catalog.MovedAway, "/s/a/x", 1, collection.Saved, 1)
	moved.MovedTo = "/s/b/x"
	odd := changedFile(catalog.MovedAway, "/s/a/x\ny", 1, collection.Saved, 1)
	odd.MovedTo = "/s/b/x\ny"
	movedUnsaved := changedFile(catalog.MovedAway, "/s/a/x", 1, collection.Never)
	movedUnsaved.MovedTo = "/s/b/x"
	lost := changedFile(catalog.Gone, "/s/a/x", 1, collection.Lost, 1)
	lost.OnTapes[0].Tape.Condition = "lost"
	for _, tt := range []struct {
		files  []collection.ChangedFile
		goesOn bool
		want   string // path, change, size and tape
		back   bool   // whether it can be restored
		waits  *waiting
	}{
		{files: []collection.ChangedFile{changedFile(catalog.NewOrChanged, "/s/a/x", 1, collection.Never)}, want: "/s/a/x|New|1.0 GB|writing now · T008, job #57",
			waits: &waiting{text: "writing now · T008, job #57", writing: true}},
		{files: []collection.ChangedFile{changedFile(catalog.Gone, "/s/a/x", 1, collection.Saved, 1)}, want: "/s/a/x|Deleted from NAS|1.0 GB|still in snapshot Sep 30", back: true,
			waits: &waiting{text: "soon", newest: "Sep 30"}},
		{files: []collection.ChangedFile{changedFile(catalog.NewOrChanged, "/s/a/x", 1, collection.Never)}, want: "/s/a/x|New|1.0 GB|not yet · soon"},
		{files: []collection.ChangedFile{changedFile(catalog.NewOrChanged, "/s/a/x", 3, collection.OlderVersion, 1, 2)}, want: "/s/a/x|Changed · v3|1.0 GB|v1, v2 on T001 · soon"},
		{files: []collection.ChangedFile{changedFile(catalog.NewOrChanged, "/s/a/x", 1, collection.Unverified, 1)}, want: "/s/a/x|New|1.0 GB|written, but not read back yet"},
		{files: []collection.ChangedFile{changedFile(catalog.NewOrChanged, "/s/a/x", 1, collection.Lost)}, want: "/s/a/x|New|1.0 GB|its tape is lost, so it is written again"},
		{files: []collection.ChangedFile{moved}, want: "/s/a/x|Moved|1.0 GB|now /s/b/x · already on T001 · catalog only"},
		{files: []collection.ChangedFile{movedUnsaved}, want: "/s/a/x|Moved|1.0 GB|now /s/b/x · on no tape yet; it is new in its new place"},
		{files: []collection.ChangedFile{changedFile(catalog.Gone, "/s/a/x", 1, collection.Saved, 1)}, want: "/s/a/x|Deleted from NAS|1.0 GB|still on T001", back: true},
		{files: []collection.ChangedFile{changedFile(catalog.Gone, "/s/a/x", 2, collection.OlderVersion, 1)}, want: "/s/a/x|Deleted from NAS|1.0 GB|v1 on T001", back: true},
		{files: []collection.ChangedFile{changedFile(catalog.Gone, "/s/a/x", 1, collection.Never)}, want: "/s/a/x|Deleted from NAS|1.0 GB|was never on a tape"},
		{files: []collection.ChangedFile{lost}, want: "/s/a/x|Deleted from NAS|1.0 GB|its tape is lost"},
		{files: []collection.ChangedFile{
			changedFile(catalog.NewOrChanged, "/s/a/x", 1, collection.Never), changedFile(catalog.NewOrChanged, "/s/a/y", 2, collection.OlderVersion, 1),
		}, goesOn: true, want: "/s/a/|New and changed · 2 files or more|2.0 GB or more|not the same for all; open the folder to see each"},
		{files: []collection.ChangedFile{
			changedFile(catalog.Gone, "/s/a/x", 1, collection.Saved, 1), changedFile(catalog.Gone, "/s/a/y", 1, collection.Never),
		}, want: "/s/a/|Deleted from NAS · 2 files|2.0 GB|not the same for all; open the folder to see each"},
		{files: []collection.ChangedFile{odd}, want: "/s/a/x␊y|Moved|1.0 GB|now /s/b/x␊y · already on T001 · catalog only"},
		{files: []collection.ChangedFile{odd, odd}, want: "/s/a/|Moved · 2 files|2.0 GB|now /s/b/ · already on T001 · catalog only"},
		{files: []collection.ChangedFile{moved, moved}, want: "/s/a/|Moved · 2 files|2.0 GB|now /s/b/ · already on T001 · catalog only"},
	} {
		waits := waiting{text: "soon"}
		if tt.waits != nil {
			waits = *tt.waits
		}
		row := newChangedRow(tt.files, tt.goesOn, routes.ChangesView{}, waits)
		if got := strings.Join([]string{row.Path, row.Change, row.Size, row.OnTape}, "|"); got != tt.want || (row.RestoreURL != "") != tt.back {
			t.Errorf("%q, restore %q, want %q, %v", got, row.RestoreURL, tt.want, tt.back)
		}
	}
}

func TestRestoreOfDeletedFiles(t *testing.T) {
	saved, older := changedFile(catalog.Gone, "/s/a/x", 1, collection.Saved, 1), changedFile(catalog.Gone, "/s/a/y", 4, collection.OlderVersion, 1, 2, 3)
	saved.ID, older.ID = 7, 8
	older.OnTapes[2].Tape.Condition = library.Lost
	for _, tt := range []struct {
		files  []collection.ChangedFile
		goesOn bool
		want   string
	}{
		{[]collection.ChangedFile{saved}, false, "&file=7"},
		{[]collection.ChangedFile{saved, older}, false, "&file=7&file=8%3A2"},
		{[]collection.ChangedFile{saved, older}, true, ""},
		{slices.Repeat([]collection.ChangedFile{saved}, routes.MaxSelected+1), false, ""},
	} {
		if got, want := newChangedRow(tt.files, tt.goesOn, routes.ChangesView{}, waiting{}).RestoreURL, "/restore?collection=x&path=%2Fs%2Fa"+tt.want; got != want {
			t.Errorf("%d files lead to %s, want %s", len(tt.files), got, want)
		}
	}
}

// Files of one folder share a line if there are many. Those of the folder that is open do
// not, or nobody could see them.
func TestChangedRows(t *testing.T) {
	var files []collection.ChangedFile
	for _, path := range []string{"/s/a/1", "/s/a/2", "/s/a/3", "/s/a/4", "/s/b/1", "/s/b/2", "/s/b/3", "/s/c/1", "/s/c/2", "/s/c/3", "/s/c/4"} {
		files = append(files, changedFile(catalog.NewOrChanged, path, 1, collection.Never))
	}
	paths := func(v routes.ChangesView, next string) string {
		var all []string
		for _, r := range newChangedRows(paging.Page[collection.ChangedFile]{Items: files, Next: next}, v, nil) {
			all = append(all, strings.TrimPrefix(r.Path, "/s/")+strings.TrimPrefix(r.Change, "New"))
		}
		return strings.Join(all, ", ")
	}
	if got, want := paths(routes.ChangesView{}, ""), "a/ · 4 files, b/1, b/2, b/3, c/ · 4 files"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	if got, want := paths(routes.ChangesView{Path: "/s/a"}, "more"), "a/1, a/2, a/3, a/4, b/1, b/2, b/3, c/ · 4 files or more"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
