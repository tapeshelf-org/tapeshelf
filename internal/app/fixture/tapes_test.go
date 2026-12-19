package fixture

import (
	"math"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TestTapeContents has the numbers on the mockup of Tapes.
func TestTapeContents(t *testing.T) {
	a := Open(Everyday)
	all, err := a.TapeContents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := all["T007"]; got.Files != 371_540 || got.Items != 1832 || got.Packs != 1384 || got.Loads != 9 || got.CatalogTapes != 11 || !got.CatalogAt.Equal(at(2026, time.December, 12, 22, 40)) {
		t.Errorf("T007 has %+v", got)
	}
	for _, s := range Scenarios {
		a := Open(s)
		all, _ := a.TapeContents(t.Context())
		tapes, _ := a.Tapes(t.Context())
		for _, one := range tapes {
			c, ok := all[one.ID]
			if !ok || c.Oldest != nil && (c.Oldest.Year() < 1990 || !c.Oldest.Before(*c.Newest) || c.Newest.After(Now)) || c.Packed > c.Files {
				t.Errorf("%s: %s has %+v", s, one.ID, c)
			}
		}
	}
	if original, copied := all["T001"], all["T101"]; original.Files != copied.Files || original.Files == 0 || original.Loads == copied.Loads {
		t.Errorf("T101 has %+v, but T001 %+v", copied, original)
	}
}

func TestTapeCopyPlan(t *testing.T) {
	a := Open(Everyday)
	h := a.home
	plan := func(id string) app.TapeCopyPlan {
		t.Helper()
		p, err := a.TapeCopyPlan(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// The numbers of the mockup CopyTape.
	p := plan("T006")
	if p.Job == nil || p.Job.ID != 60 || p.Job.Position != 3 || p.To != "T106" || p.Copy != 2 || p.Place != familyHouse || !p.PlaceIsSet || !p.Wanted || p.Items != 82 ||
		p.After != "Retro Games Vol. 2" || math.Round(p.In.Hours()) != 5 || math.Round(p.Read.Hours()) != 3 || p.Trip.Day() != 24 ||
		p.Staging != (app.Staging{Dir: "/staging", Needed: 1490 * gb, Free: 1800 * gb}) || p.Blank != 3 || p.BlankPlanned != 3 {
		t.Errorf("T006: %+v", p)
	}
	if p := plan("T004"); p.Job != nil || !p.Wanted || p.To != "T104" || p.Has != 1 || p.Keeps != 2 || p.Place != familyHouse {
		t.Errorf("T004: %+v", p)
	}
	if p := plan("T007"); p.Job != nil || p.Wanted || p.To != "T107" || p.Place != familyHouse || p.PlaceIsSet {
		t.Errorf("T007: %+v", p)
	}
	if p := plan("T001"); p.Wanted || p.To != "T201" || p.Copy != 3 || p.Has != 2 {
		t.Errorf("T001: %+v", p)
	}
	if p := plan("T101"); p.To != "T201" || p.Copy != 3 {
		t.Errorf("T101: %+v", p)
	}
	for id, want := range map[string]app.TapeCopyBlock{"T008": app.CopyWhenFull, "T009": app.CopyOwnChain} {
		if got := plan(id).Block; got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	h.tape("T005").Condition = library.Lost
	if got := plan("T005").Block; got != app.CopyNotCounted {
		t.Errorf("a lost tape: %q", got)
	}
	fill(h.write("T201", ps5, 1, 3, home, 1460*gb, Now), Now)
	if got := plan("T001").Block; got != app.CopyEnough {
		t.Errorf("with three copies: %q", got)
	}
	h.drives = append(h.drives, lto5Drive(1, 1))
	if p := plan("T006"); !p.Direct || p.Read != 0 || p.Staging != (app.Staging{}) {
		t.Errorf("with two drives: %+v", p)
	}
}
