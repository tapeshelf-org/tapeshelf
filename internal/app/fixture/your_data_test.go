package fixture

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
)

// The sample of FoldersInfo has the rules of the package collection, with its words.
func TestFoldersInfo(t *testing.T) {
	a := Open(FreshInstall)
	for folder, want := range map[string]struct{ owner, leftOut, inside, newOne, inFamily string }{
		recordings:             {},
		cloud:                  {},
		"/storage/games":       {inside: "ps5 ps4 retro-games"},
		"/storage/games/ps5":   {owner: ps5, newOne: "belongs to PS5", inFamily: "belongs to PS5"},
		"/storage/home/scans":  {owner: family, newOne: "belongs to Family archive", inFamily: "already in Family archive."},
		"/storage/home":        {inside: family, inFamily: "Remove it before you add the folder around it"},
		movies:                 {leftOut: movies, inside: family, newOne: "left out on purpose", inFamily: "left out on purpose"},
		"/storage/projects":    {owner: docs, inside: family, newOne: "belongs to Projects & docs", inFamily: "belongs to Projects & docs"},
		movies + "/family":     {owner: family, newOne: "belongs to", inFamily: "already in"},
		recordings + "/2019":   {},
		"/storage/home/shared": {},
	} {
		all, err := a.FoldersInfo(t.Context(), []collection.NewFolder{{Path: folder, IncludeSubfolders: true}})
		if err != nil || len(all.Folders) != 1 {
			t.Errorf("%s: %+v, %v", folder, all, err)
			continue
		}
		got := all.Folders[0]
		if got.Owner != want.owner || got.LeftOut != want.leftOut || strings.Join(got.Inside, " ") != want.inside {
			t.Errorf("%s: %+v, want %+v", folder, got, want)
		}
		for id, text := range map[string]string{"": want.newOne, family: want.inFamily} {
			if said := got.Refused[id]; (said == "") != (text == "") || !strings.Contains(said, text) {
				t.Errorf("%s in %q: %q, want %q", folder, id, said, text)
			}
		}
	}
	for _, wrong := range []string{"", storageDir, "/storage/none", "/etc"} {
		if all, err := a.FoldersInfo(t.Context(), []collection.NewFolder{{Path: wrong}}); err != nil || all.Folders[0].Gone == "" {
			t.Errorf("there is a folder %q", wrong)
		}
	}
}

func TestSuggestionsAreAboutTheHousehold(t *testing.T) {
	for _, scenario := range Scenarios {
		a := Open(scenario)
		all, err := a.Suggestions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range all.Accepted {
			c := a.home.collection(s.Collection) // panics without one
			if s.Facts.Files != c.Statistics.Files || s.Facts.NewItems > s.Facts.Items || s.Facts.Small > s.Facts.Files {
				t.Errorf("%s: %s has %d files, and its suggestion says %+v", scenario, c.ID, c.Statistics.Files, s.Facts)
			}
		}
		changes, err := a.Changes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		folders := changes.NotInCollection.Folders
		if len(folders) != len(all.Folders) {
			t.Fatalf("%s: %d guesses for %d folders", scenario, len(all.Folders), len(folders))
		}
		for i, s := range all.Folders {
			if folders[i].Path != s.Path {
				t.Errorf("%s: there is a guess for %s, which is not undecided", scenario, s.Path)
			}
			if s.To != "" {
				a.home.collection(s.To)
			}
		}
	}
}
