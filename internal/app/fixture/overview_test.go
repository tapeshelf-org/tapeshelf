package fixture

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
)

// TestOverview compares the facts of Overview with each other and with its mockup.
func TestOverview(t *testing.T) {
	for s, want := range map[Scenario]struct {
		changes, missing, checks, newDrives int
		copyPlaces                          []string
	}{
		Everyday:     {changes: 3, missing: 1, checks: 1, copyPlaces: []string{"Family house"}},
		FreshInstall: {changes: 10},
		Migration:    {changes: 3, missing: 1, checks: 1, newDrives: 1, copyPlaces: []string{"Family house"}},
	} {
		o, err := Open(s).Overview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(o.TapeChanges) != want.changes || len(o.MissingCopies) != want.missing || len(o.ChecksDue) != want.checks || len(o.NewDrives) != want.newDrives || !slices.Equal(o.CopyPlaces, want.copyPlaces) {
			t.Errorf("%s: %+v", s, o)
		}
		if len(o.Undecided.Folders) != 4 || o.Undecided.Bytes != 1_268*gb {
			t.Errorf("%s: the undecided folders are %+v", s, o.Undecided)
		}
		if len(o.MissingCopies) != o.ForCopies {
			t.Errorf("%s: %d copies are missing, and Totals has %d", s, len(o.MissingCopies), o.ForCopies)
		}
		// There is one drive that writes, so the changes are one after the other.
		blank := 0
		for i, c := range o.TapeChanges {
			if c.Blank {
				blank++
			}
			if c.In <= 0 || i > 0 && c.In <= o.TapeChanges[i-1].In {
				t.Errorf("%s: the estimate for %s is %v", s, c.Tape, c.In)
			}
		}
		if blank != o.Planned {
			t.Errorf("%s: the jobs need %d blank tapes, and Totals has %d", s, blank, o.Planned)
		}
	}

	o, _ := Open(Everyday).Overview(t.Context())
	if c := o.TapeChanges[2]; c.Tape != "T106" || c.From != "T006" || c.Copy != 2 || c.Trip == nil {
		t.Errorf("the copy for the trip: %+v", c)
	}
	if want := (app.MissingCopy{Name: "PS4 Vol. 2", Copy: 2, From: "T004"}); o.MissingCopies[0] != want {
		t.Errorf("missing: %+v, want %+v", o.MissingCopies[0], want)
	}
	m, _ := Open(Migration).Overview(t.Context())
	if d := m.NewDrives[0]; len(d.Others) != 1 || len(d.Tapes) != 1 || !d.Tapes[0].Reads || d.Tapes[0].Writes {
		t.Errorf("the new drive: %+v", d)
	}
}
