package app

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
)

// Nobody may read that the NAS has everything if a scan could not look.
func TestNotSeen(t *testing.T) {
	all := []collection.Collection{
		{ID: "ps5", Folders: []collection.Folder{{Path: "/storage/games/ps5"}, {Path: "/storage/more"}}},
		{ID: "games", Folders: []collection.Folder{{Path: "/storage/games"}}},
		{ID: "new", Folders: []collection.Folder{{Path: "/storage/new", Unseen: true}}},
	}
	problems := func(paths ...string) (r scan.Report) {
		for _, path := range paths {
			r.Problems = append(r.Problems, scan.Problem{Path: path})
		}
		return r
	}
	tooMany := problems("/storage/films")
	tooMany.MoreProblems = 3
	for _, tt := range []struct {
		name, collection string
		last             scan.Report
		want             []string
	}{
		{"all is well", "ps5", scan.Report{}, nil},
		{"one of its folders", "ps5", problems("/storage/games/ps5"), []string{"/storage/games/ps5"}},
		{"a folder in one of them", "ps5", problems("/storage/games/ps5/a", "/storage/games/ps5/b"), []string{"/storage/games/ps5/a", "/storage/games/ps5/b"}},
		{"in the folder of another one", "games", problems("/storage/games/ps5/a"), nil},
		{"the same beginning", "ps5", problems("/storage/games/ps5-old", "/storage/mor"), nil},
		{"all of the storage", "ps5", problems("/storage"), []string{"/storage/games/ps5", "/storage/more"}},
		{"the folder above", "ps5", problems("/storage/games"), []string{"/storage/games/ps5"}},
		{"not found since the recovery", "new", scan.Report{}, []string{"/storage/new"}},
		{"not found and a problem", "new", problems("/storage/new"), []string{"/storage/new"}},
		{"more than the list has", "ps5", tooMany, []string{"/storage/games/ps5", "/storage/more"}},
	} {
		if got := notSeen(all, tt.collection, tt.last); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
