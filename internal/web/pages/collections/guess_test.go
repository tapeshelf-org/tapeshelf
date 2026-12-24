package collections

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
)

// Every reason has its text, with the numbers of the folder in it.
func TestWhy(t *testing.T) {
	newest := time.Date(2025, time.January, 12, 18, 0, 0, 0, time.Local).Unix()
	hundred := catalog.Amount{Files: 100, Bytes: 1e9}
	for _, tt := range []struct {
		reason collection.Reason
		facts  collection.Facts
		want   string
	}{
		{collection.ShortLived, collection.Facts{Amount: hundred, LastQuarter: 96}, "96 % of the files are newer than 3 months"},
		{collection.Pictures, collection.Facts{Amount: hundred, Images: 90}, "90 % of the files are images."},
		{collection.Pictures, collection.Facts{Amount: hundred, Images: 70, Videos: 20}, "70 % of the files are images and 20 % are videos."},
		{collection.SmallFiles, collection.Facts{Amount: catalog.Amount{Files: 412_906}, Small: 400_000}, "412,906 files, 96 % of them below 1 MB"},
		{collection.GrowingItems, collection.Facts{Amount: hundred, Items: 50, NewItems: 9}, "9 items added in the last year, none of the old ones changed."},
		{collection.GrowingItems, collection.Facts{Amount: hundred, Items: 50, NewItems: 1, ChangedItems: 2}, "1 item added in the last year, only 2 of the 49 old ones changed."},
		{collection.Quiet, collection.Facts{Amount: hundred, Newest: newest}, "Nothing has changed since Jan 2025."},
		{collection.Quiet, collection.Facts{Amount: hundred, Newest: newest, LastYear: 1}, "Only 1 of 100 files changed in the last year."},
		{collection.Quiet, collection.Facts{Amount: hundred}, "Nothing has changed for a year."},
		{collection.OftenChanged, collection.Facts{Amount: hundred, LastQuarter: 60}, "60 % of the files changed in the last 3 months"},
		{collection.OftenChanged, collection.Facts{Amount: hundred, LastQuarter: 20, Items: 9, NewItems: 1, ChangedItems: 6, WorkedOn: 5}, "In 5 of 8 older folders"},
		{collection.Replaced, collection.Facts{Amount: hundred, LastQuarter: 70}, "70 % of the files are from the last 3 months, they are large"},
		{collection.PartlyChanging, collection.Facts{Amount: hundred, LastYear: 45}, "55 % of the files have not changed for a year"},
		{collection.SmallFolders, collection.Facts{Amount: hundred}, "would need one of its own"},
		{collection.FewFiles, collection.Facts{}, "too few files"},
		{collection.SameDate, collection.Facts{Amount: hundred}, "from the last month"},
		{collection.Mixed, collection.Facts{Amount: hundred}, "only holds the other folders"},
		{collection.Unclear, collection.Facts{Amount: hundred}, "don't say"},
		{collection.NotScanned, collection.Facts{}, "No scan"},
	} {
		if got := Why(tt.reason, tt.facts); !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.reason, got, tt.want)
		}
	}
}

func TestGuess(t *testing.T) {
	ten := collection.Facts{Amount: catalog.Amount{Files: 100}, LastQuarter: 100}
	all := []collection.Collection{{ID: "family", Name: "Family archive"}}
	s := &collection.Suggestions{Folders: []collection.FolderGuess{
		{Path: "/s/a", Reason: collection.Quiet, Action: collection.GuessAdd, To: "family"},
		{Path: "/s/b", Reason: collection.ShortLived, Action: collection.GuessLeaveOut, Facts: ten},
		{Path: "/s/c", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive},
		{Path: "/s/d", Reason: collection.Unclear, Action: collection.GuessNothing},
		{Path: "/s/e", Reason: collection.NotScanned, Action: collection.GuessNothing},
		{Path: "/s/f", Reason: collection.Mixed, Action: collection.GuessNothing},
		{Path: "/s/f/1", Reason: collection.Quiet, Action: collection.GuessAdd, To: "family"},
		{Path: "/s/f/2", Reason: collection.ShortLived, Action: collection.GuessLeaveOut},
		{Path: "/s/f/x/3", Reason: collection.Pictures, Action: collection.GuessNew, Kind: collection.Photos},
		{Path: "/s/f/4", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive},
		{Path: "/s/g", Reason: collection.Unclear, Action: collection.GuessNew, Kind: collection.Archive, Suggestion: "1"},
		{Path: "/s/g/\uf021a", Reason: collection.Pictures, Action: collection.GuessNew, Kind: collection.Photos, Suggestion: "2"},
		{Path: "/s/g/b", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive, Suggestion: "1", With: "/s/g"},
		{Path: "/s/h", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive, Cloud: true},
		{Path: "/s/i", Reason: collection.Mixed, Action: collection.GuessNothing},
		{Path: "/s/ff/5", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive},
	}}
	for folder, want := range map[string]string{
		"/s/a":    "Our guess: Family archive.",
		"/s/b":    "Our guess: leave it out.",
		"/s/c":    "Our guess: a new collection, Archive.",
		"/s/d":    "The sizes and dates don't say what this is.",
		"/s/e":    "Our guess: decide after a scan.",
		"/s/f":    "so each of them is looked at on its own. Our guess: 1 to Family archive, leave out 2, x/3 as Photos, 1 more.",
		"/s/g":    "Our guess: a new collection, Archive. In it: *a as Photos.",
		"/s/g/b":  "Our guess: together with the rest of /s/g.",
		"/s/h":    "so we don't suggest it: everything would have to be downloaded.",
		"/s/i":    "so each of them is looked at on its own.",
		"/s/none": "",
	} {
		if got := NewGuesses(s).Text(folder, all); !strings.HasSuffix(got, want) || want == "" && got != "" {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}

// The card says what is only a guess, what somebody should think about, and what is in the
// folder besides. The names of folders are for people, and what the buttons send is not.
func TestSuggestionCard(t *testing.T) {
	const passing = "/s/atelier/\uf021in"
	large, small := collection.Facts{Amount: catalog.Amount{Files: 100, Bytes: 900e9}}, collection.Facts{Amount: catalog.Amount{Files: 100, Bytes: 3e9}}
	of := func(reason collection.Reason, facts collection.Facts, apart ...collection.Apart) SuggestionVM {
		s := collection.Suggestion{ID: "11", Name: "Atelier", Kind: collection.Archive, Settings: collection.Settings{Archive: &collection.ArchiveSettings{}}, Folders: []string{"/s/\uf021atelier"}, Reason: reason, Facts: facts, Apart: apart}
		return NewSuggestion(s, Guesses{}, "list")
	}
	const guess, own = "Archive is only our guess", "still needs a tape of its own"
	for _, tt := range []struct {
		vm                SuggestionVM
		guess, own, check bool
	}{
		{of(collection.Quiet, large), false, false, false},
		{of(collection.Quiet, small), false, true, false},
		{of(collection.Unclear, large), true, false, false},
		{of(collection.PartlyChanging, large), true, false, false},
		{of(collection.FewFiles, small), true, true, false},
		{of(collection.SameDate, small), true, true, false},
		{of(collection.Replaced, large), false, false, true},
	} {
		if strings.Contains(tt.vm.Why, guess) != tt.guess || strings.Contains(tt.vm.Why, own) != tt.own || (tt.vm.Check != "") != tt.check {
			t.Errorf("%+v, want %t, %t, %t", tt.vm, tt.guess, tt.own, tt.check)
		}
	}
	vm := of(collection.Unclear, large, collection.Apart{Path: "/s/atelier/a", Bytes: 300e9, Kind: collection.Photos}, collection.Apart{Path: passing, Bytes: 250e9})
	if len(vm.Folders) != 1 || vm.Folders[0].Name != "/s/*atelier" || vm.Folders[0].Label != "900 GB" {
		t.Errorf("the folders are %+v", vm.Folders)
	}
	if len(vm.Apart) != 2 || vm.Apart[0].LeaveOut != nil || vm.Apart[0].Text != "It also gets /s/atelier/a (300 GB), unless you add that folder on its own as Photos." {
		t.Fatalf("apart are %+v", vm.Apart)
	}
	many := collection.Suggestion{Kind: collection.Archive, Reason: collection.SmallFolders}
	for i := range shownFolders + 7 {
		many.Folders = append(many.Folders, fmt.Sprint("/s/", i))
	}
	if vm := NewSuggestion(many, Guesses{}, "list"); len(vm.Folders) != shownFolders || vm.More != "and 7 more" {
		t.Errorf("of very many folders, it shows %d %q", len(vm.Folders), vm.More)
	}
	if out := vm.Apart[1]; !strings.HasPrefix(out.Text, "In /s/atelier/*in (250 GB)") || out.LeaveOut == nil || out.LeaveOut.Value != passing {
		t.Errorf("to leave out is %+v", out)
	}
}
