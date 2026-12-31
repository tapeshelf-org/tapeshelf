package collections

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	jobspage "github.com/tapeshelf-org/tapeshelf/internal/web/pages/jobs"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// A folder that was added after the last scan is missing in all numbers, which must not look
// as if it were empty.
func TestUnscanned(t *testing.T) {
	size := int64(0)
	one := func(name string, folders ...collection.Folder) collection.Collection {
		return collection.Collection{Name: name, State: collection.Active, Folders: folders}
	}
	scanned, missing := collection.Folder{Size: &size}, collection.Folder{}
	stopped := one("Old", missing)
	stopped.State = collection.Stopped
	for _, tt := range []struct {
		name   string
		all    []collection.Collection
		state  scan.State
		want   string
		button bool
	}{
		{"nothing", nil, scan.Idle, "", false},
		{"all scanned", []collection.Collection{one("A", scanned), one("B")}, scan.Idle, "", false},
		{"a stopped one", []collection.Collection{stopped}, scan.Idle, "", false},
		{"the cloud, which the scan lists for a collection", []collection.Collection{one("C", collection.Folder{MountKind: storage.Cloud})}, scan.Idle, "No scan has gone through all folders of C yet", true},
		{"one of two folders", []collection.Collection{one("A", scanned, missing), one("B", scanned)}, scan.Idle, "No scan has gone through all folders of A yet", true},
		{"a scan runs", []collection.Collection{one("A", missing)}, scan.Walking, "", false},
		{"many", []collection.Collection{one("A", missing), one("B", missing), one("C", missing), one("D", missing), one("E", missing)}, scan.Idle, "of A, B, C, D and 1 other yet", true},
	} {
		got := NewUnscanned(tt.all, scan.Status{State: tt.state}, "x")
		if !strings.HasPrefix(got.Text, tt.want) && !strings.Contains(got.Text, tt.want) || (got.Text == "") != (tt.want == "") || (got.Scan != nil) != tt.button {
			t.Errorf("%s: %+v, want %q", tt.name, got, tt.want)
		}
	}
}

// What a running scan says: how much it has found, where it is and since when. Only a later scan is
// compared with the one before, and nobody gets a percentage of an unknown sum.
func TestRunningScan(t *testing.T) {
	at := now().Add(-4 * time.Minute)
	size := int64(5)
	films := collection.Collection{Name: "Films", State: collection.Active, Folders: []collection.Folder{{Path: "/storage/films"}, {Size: &size}}}
	found := catalog.Amount{Files: 41_200, Bytes: 12e11}
	for _, tt := range []struct {
		name, amount string
		status       scan.Status
		unknown      bool
		pct          int
	}{
		{"begins", "Counting…", scan.Status{State: scan.Walking}, true, 0},
		{"first", "41,200 files · 1.20 TB so far", scan.Status{State: scan.Walking, Folder: "/storage/films/2019", Report: scan.Report{Found: found}}, true, 0},
		{"later", "41,200 of about 82,400 files · 1.20 TB so far", scan.Status{State: scan.Walking, Folder: "/storage/films", Report: scan.Report{Found: found, Expected: 82_400}}, false, 50},
		{"more than before", "41,200 files · 1.20 TB so far, more than the 40,000 of the last scan", scan.Status{State: scan.Walking, Report: scan.Report{Found: found, Expected: 40_000}}, true, 0},
		{"quiet", "41,200 files · 1.20 TB so far", scan.Status{State: scan.Walking, Folder: "/storage/films/2019", QuietSince: new(now().Add(-2 * time.Minute)), Report: scan.Report{Found: found}}, true, 0},
		{"once more", "41,200 files · 1.20 TB so far", scan.Status{State: scan.Walking, Again: true, Folder: "/storage/films", Report: scan.Report{Found: found, Expected: 82_400}}, true, 0},
		{"reading", "3 of 12 files", scan.Status{State: scan.Reading, Folder: "/storage/films", WaitsForJob: 0, Report: scan.Report{Found: found, ToRead: catalog.Amount{Files: 12, Bytes: 100}, Read: catalog.Amount{Files: 3, Bytes: 40}}}, false, 40},
		{"waits", "3 of 12 files", scan.Status{State: scan.Reading, WaitsForJob: 57, Report: scan.Report{ToRead: catalog.Amount{Files: 12, Bytes: 100}, Read: catalog.Amount{Files: 3, Bytes: 40}}}, false, 40},
	} {
		tt.status.StartedAt = &at
		vm := NewScan([]collection.Collection{films}, tt.status, now())
		r := vm.Running
		if r == nil || r.Bar.Amount != tt.amount || r.Bar.Unknown != tt.unknown || !tt.unknown && r.Bar.Parts[0].Pct != tt.pct {
			t.Fatalf("%s: %+v", tt.name, r)
		}
		if (r.Quiet != "") != (tt.name == "quiet") || (r.Waits != "") != (tt.name == "waits") || (r.Again != "") != (tt.name == "once more") {
			t.Errorf("%s: %+v", tt.name, r)
		}
		golden.Check(t, "scan-"+strings.ReplaceAll(tt.name, " ", "-"), Scan(vm))
		var html strings.Builder
		if err := Scan(vm).Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		if status, _, _ := strings.Cut(html.String(), "</div>"); strings.Contains(status, "41,200") {
			t.Errorf("%s: a screen reader reads out every number", tt.name)
		}
	}
	if vm := NewScan([]collection.Collection{films}, scan.Status{State: scan.Idle}, now()); vm.Running != nil || vm.Unscanned.Scan == nil || vm.Unscanned.Scan.Target != "#"+ScanID {
		t.Errorf("without a scan: %+v", vm)
	}
}

// Nobody may read "Nothing new" while a scan of the folders runs, or before one has looked into
// all of them.
func TestTheCardDuringAScan(t *testing.T) {
	size := int64(12e11)
	seen, added := collection.Folder{Path: "/storage/a", Size: &size}, collection.Folder{Path: "/storage/b", IncludeSubfolders: true}
	old := catalog.Statistics{Totals: catalog.Totals{Files: 40_000, Bytes: 12e11}, ItemCounts: catalog.ItemCounts{Items: 2_046}}
	waits := old
	waits.WaitingBytes = 630e9
	for _, tt := range []struct {
		name                 string
		folders              []collection.Folder
		numbers              catalog.Statistics
		scanning             bool
		state, note, amounts string
	}{
		{"a scan of all", []collection.Folder{seen}, old, true, "Being scanned", "1.20 TB · 2,046 items so far", ""},
		{"a new folder", []collection.Folder{seen, added}, old, true, "Being scanned", "1.20 TB · 2,046 items so far", ""},
		{"a new collection", []collection.Folder{added}, catalog.Statistics{}, true, "Being scanned", "Counting…", ""},
		{"with files", []collection.Folder{added}, catalog.Statistics{Totals: catalog.Totals{Files: 12, Bytes: 5e9}}, true, "Being scanned", "5.0 GB · 12 files so far", ""},
		{"something waits", []collection.Folder{seen}, waits, true, "Being scanned", "1.20 TB · 2,046 items so far", ""},
		{"no scan runs", []collection.Folder{seen, added}, old, false, "Not all scanned yet", "the next scan counts its files", "1.20 TB · 2,046 items so far"},
		{"never scanned", []collection.Folder{added}, catalog.Statistics{}, false, "Not scanned yet", "the next scan counts its files", ""},
		{"all seen", []collection.Folder{seen}, old, false, "Nothing new", "", "1.20 TB · 2,046 items"},
	} {
		c := collection.Collection{ID: "a", Name: "A", Kind: collection.Archive, State: collection.Active, Folders: tt.folders, Statistics: tt.numbers, Settings: collection.Settings{Archive: &collection.ArchiveSettings{}}}
		card := newCard(c, jobspage.Known{All: []collection.Collection{c}, Now: now(), Scanning: tt.scanning}, app.ItemChoice{}, nil, listFacts{})
		if card.State != tt.state || card.Note != tt.note || card.Amounts != tt.amounts {
			t.Errorf("%s: %q, %q, %q", tt.name, card.State, card.Note, card.Amounts)
		}
	}
	for scanning, want := range map[bool]string{true: "being scanned", false: "not scanned yet"} {
		if got := newFolderList(collection.Collection{ID: "a", Folders: []collection.Folder{added}}, scanning).Folders[0].Note; got != want {
			t.Errorf("the folder in the settings says %q, want %q", got, want)
		}
	}
}
