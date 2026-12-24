package fixture

import (
	"slices"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// Each file is in one place, and the files that the NAS does not have are those that the
// other pages count.
func TestRecoveryPlans(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		gone := map[string]int64{}
		for _, one := range a.home.tapes {
			p, err := a.RecoveryPlan(t.Context(), one.ID)
			if err != nil {
				t.Fatal(err)
			}
			sum := p.OnNAS
			sum.Add(p.OnTapes)
			sum.Add(p.Nowhere)
			if sum != p.Files || p.OnNAS.Files < 0 || p.OnNAS.Bytes < 0 {
				t.Errorf("%s: %s has %+v, but %+v", s, one.ID, p.Files, sum)
			}
			if one.Copy == 1 {
				gone[one.Collection] += p.OnTapes.Files + p.Nowhere.Files
			}
			var inFolders, listed catalog.Amount
			for _, f := range p.Folders {
				inFolders.Add(f.Amount)
			}
			files, err := a.OnlyOnTape(t.Context(), one.ID)
			for _, f := range files {
				listed.Add(catalog.Amount{Files: 1, Bytes: f.Size})
			}
			if err != nil || inFolders != p.Nowhere || listed != p.Nowhere {
				t.Errorf("%s: only %s has %+v, but the folders have %+v and the list %+v, %v", s, one.ID, p.Nowhere, inFolders, listed, err)
			}
			if d := p.Damage; d != nil {
				sum := d.OnNAS
				sum.Add(d.OnTapes)
				sum.Add(d.Nowhere)
				all := d.Readable
				all.Add(d.Unreadable)
				if sum != d.Unreadable || all != p.Files || d.OnNAS.Files < 0 {
					t.Errorf("%s: %+v of %s cannot be read, but %+v", s, d.Unreadable, one.ID, sum)
				}
			}
			if slices.ContainsFunc(a.home.tapes, func(t library.Tape) bool { return t.ID == p.Next }) {
				t.Errorf("%s: the new tape for %s would be %s, which exists", s, one.ID, p.Next)
			}
		}
		for _, c := range a.home.collections {
			want := c.gone
			if c.Kind == collection.Snapshot && s != FreshInstall {
				// Old versions too: of what is on tape, the NAS has what does not wait.
				want = c.waiting.files - c.onNAS.files
				for _, t := range a.home.tapes {
					if t.Collection == c.ID {
						want += a.home.contents[t.ID].files
					}
				}
			}
			if gone[c.ID] != want {
				t.Errorf("%s: the NAS does not have %d files of %s any more, want %d", s, gone[c.ID], c.ID, want)
			}
		}
	}
}

// TestRecoveryPlansOfTheMockups has the numbers on 25-TapeLost and 26-Rebuild.
func TestRecoveryPlansOfTheMockups(t *testing.T) {
	a := Open(Everyday)
	photos, err := a.RecoveryPlan(t.Context(), "T005")
	if err != nil || photos.OnNAS.Files != 24_201 || photos.Nowhere.Files != 109 || photos.Nowhere.Bytes/1e8 != 30 || photos.Folders[0].Path != "/storage/photos/2023/04" || photos.Damage != nil {
		t.Errorf("T005: %+v, %v", photos, err)
	}
	games, err := a.RecoveryPlan(t.Context(), "T001")
	if err != nil || games.Damage == nil {
		t.Fatalf("T001: %+v, %v", games, err)
	}
	if d := games.Damage; d.Unreadable.Files != 2140 || d.OnNAS.Files != 2131 || d.OnTapes.Files != 9 || games.Others[0].Tape.ID != "T101" || games.Next != "T012" {
		t.Errorf("T001: %+v, %+v", games, d)
	}
	for _, s := range []Scenario{FreshInstall, Migration} {
		if p, err := Open(s).RecoveryPlan(t.Context(), "T001"); err != nil || p.Next != "T012" || s == FreshInstall && (p.Files.Files != 0 || p.Job != 1 || !p.InDrive) {
			t.Errorf("%s: %+v, %v", s, p, err)
		}
	}
}

func TestCatalogRecovery(t *testing.T) {
	tests := map[Scenario]struct {
		read   string
		wanted []string
		found  app.FoundKind
	}{
		Everyday: {"T007", []string{"T008", "T009"}, app.FoundRead}, Migration: {"T008", []string{"T009"}, app.FoundOther}, FreshInstall: {},
	}
	for s, want := range tests {
		r, err := Open(s).CatalogRecovery(t.Context())
		if err != nil || !r.Needed || !r.Example {
			t.Errorf("%s: %+v, %v", s, r, err)
		}
		var read string
		if r.Read != nil {
			read = r.Read.Tape
			if r.Read.Tapes != len(r.Tapes) || r.Read.Files != 509_871 || r.Read.Collections != 6 {
				t.Errorf("%s: the catalog has %+v, and there are %d tapes", s, r.Read, len(r.Tapes))
			}
		}
		var wanted []string
		for _, one := range r.Tapes {
			if one.State == app.RecoveredWanted {
				wanted = append(wanted, one.ID)
			}
			if one.WrittenAt.After(r.Read.At) {
				t.Errorf("%s: the catalog of %s knows that %s was written at %s", s, r.Read.At, one.ID, one.WrittenAt)
			}
		}
		var found app.FoundKind
		if r.Found != nil {
			found = r.Found.Kind
		}
		if read != want.read || !slices.Equal(wanted, want.wanted) || found != want.found {
			t.Errorf("%s: read from %s, wants %v, found %s", s, read, wanted, found)
		}
	}
	if one, _ := Open(Everyday).Tape(t.Context(), "T008"); one.State != library.StateOpen {
		t.Error("the example has changed the household")
	}
}
