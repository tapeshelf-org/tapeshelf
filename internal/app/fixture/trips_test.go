package fixture

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TestExposure has the numbers of the mockup of Places & trips, which the tiles of
// Overview show too.
func TestExposure(t *testing.T) {
	for _, s := range Scenarios {
		a := Open(s)
		e, err := a.Exposure(t.Context())
		totals := a.Totals()
		if err != nil || e.Bytes != totals.OnlyAtHome || e.Volumes != totals.OnlyAtHomeVolumes || e.Of.Volumes != totals.Volumes || e.Of.Bytes != totals.OnTape {
			t.Errorf("%s: %+v, %v does not fit to %+v", s, e, err, totals)
		}
		if s == FreshInstall {
			if len(e.Places) != 0 { // the first files are still being written
				t.Errorf("%s: something is at risk: %+v", s, e.Places)
			}
			continue
		}
		if len(e.Places) != 1 || e.Places[0].Place != home || e.Places[0].Amount != e.Amount {
			t.Errorf("%s: by place it is %+v, want everything at home", s, e.Places)
		}
	}
	e, _ := Open(Everyday).Exposure(t.Context())
	if want := (library.Amount{Volumes: 6, Bytes: 7_401 * gb}); e.AfterNextTrip != want {
		t.Errorf("after the trip it is %+v, want %+v", e.AfterNextTrip, want)
	}
}

func TestNextTrip(t *testing.T) {
	next, err := Open(Everyday).NextTrip(t.Context())
	if err != nil || next.ID != 2 || next.Proposed || len(next.Tapes) != 1 {
		t.Errorf("the next trip is %+v, %v", next, err)
	}
	next, err = Open(FreshInstall).NextTrip(t.Context())
	if err != nil || next.ID != 1 || !next.Proposed || next.From != home || next.To != familyHouse || len(next.Tapes) != 0 {
		t.Errorf("in a fresh install, the next trip is %+v, %v", next, err)
	}
	if one, err := Open(Everyday).Trip(t.Context(), 1); err != nil || one.State != library.TripArrived {
		t.Errorf("trip 1 is %+v, %v", one, err)
	}
}
