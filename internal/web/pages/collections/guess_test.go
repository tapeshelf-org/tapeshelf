package collections

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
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
		{collection.PartlyChanging, collection.Facts{Amount: hundred, LastYear: 45}, "55 % of the files have not changed for a year"},
		{collection.SmallFolders, collection.Facts{Amount: hundred}, "too small"},
		{collection.FewFiles, collection.Facts{}, "too few files"},
		{collection.SameDate, collection.Facts{Amount: hundred}, "from the last month"},
		{collection.Mixed, collection.Facts{Amount: hundred}, "say more"},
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
		{Path: "/s/ff/5", Reason: collection.Quiet, Action: collection.GuessNew, Kind: collection.Archive},
	}}
	for folder, want := range map[string]string{
		"/s/a":    "Our guess: Family archive.",
		"/s/b":    "Our guess: leave it out.",
		"/s/c":    "Our guess: a new collection, Archive.",
		"/s/d":    "The sizes and dates don't say what this is.",
		"/s/e":    "Our guess: decide after a scan.",
		"/s/f":    "The folders inside say more than all of it together. Our guess: 1 to Family archive, leave out 2, x/3 as Photos, 1 more.",
		"/s/none": "",
	} {
		if got := Guess(folder, s, all); !strings.HasSuffix(got, want) || want == "" && got != "" {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}
