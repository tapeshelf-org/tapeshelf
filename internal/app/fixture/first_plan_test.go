package fixture

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// TestFirstPlan has the numbers of the mockups 05-SetupPlan and 07-FirstDay.
func TestFirstPlan(t *testing.T) {
	a := Open(FreshInstall)
	p, err := a.FirstPlan(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range p.Order {
		order = append(order, r.Collection)
	}
	if want := []string{docs, family, photos, ps5, ps4, retro}; !slices.Equal(order, want) || len(p.Later) != 0 {
		t.Errorf("the order is %q, want %q", order, want)
	}
	if p.Bytes() != 12_896*gb || p.Needed() != 11 || p.Blank != 6 || p.Begun != 0 || p.Missing() != 5 || p.Spare() != 1 {
		t.Errorf("%d bytes on %d tapes, %d of 6 to buy: %+v", p.Bytes(), p.Needed(), p.ToBuy(), p)
	}

	// One evening later, a tape is in the drive. Every other number is the same.
	o, err := a.Overview(t.Context())
	if err != nil || o.FirstDay == nil {
		t.Fatalf("there is no first day, %v", err)
	}
	d := o.FirstDay
	if d.Plan.Blank != o.Blank || d.Plan.Begun != 1 || d.Plan.ToBuy() != p.ToBuy() || d.Plan.Bytes() != o.Waiting || d.Plan.Needed() != o.Volumes+o.NewVolumes {
		t.Errorf("Overview has %+v, and the plan %+v", o.Totals, d.Plan)
	}
	if d.Tested != notify.Ntfy || d.Hidden || d.LabelsPrinted {
		t.Errorf("what is left to do: %+v", d)
	}
	// The last tape goes in before all of them are done.
	if last := o.TapeChanges[len(o.TapeChanges)-1].In; d.Left <= last || d.Left >= p.Time() {
		t.Errorf("%v left, with the last tape in %v, of %v in all", d.Left, last, p.Time())
	}
}

// After a year there is only one collection that has never been on tape.
func TestTheFirstDayEnds(t *testing.T) {
	for _, s := range []Scenario{Everyday, Migration} {
		a := Open(s)
		if o, err := a.Overview(t.Context()); err != nil || o.FirstDay != nil {
			t.Errorf("%s: it is the first day: %+v, %v", s, o.FirstDay, err)
		}
		p, err := a.FirstPlan(t.Context())
		if err != nil || len(p.Order) != 1 || p.Order[0].Collection != family || p.Needed() != 1 {
			t.Errorf("%s: the plan is %+v, %v", s, p, err)
		}
	}
	a := Open(FreshInstall)
	a.home.collection(docs).Statistics.OnTapeBytes = 1
	if o, err := a.Overview(t.Context()); err != nil || o.FirstDay != (*app.FirstDay)(nil) {
		t.Errorf("with something on tape, it is still the first day: %+v, %v", o.FirstDay, err)
	}
}

func TestLaterAndStoppedCollections(t *testing.T) {
	a := Open(FreshInstall)
	a.home.collection(ps5).State, a.home.collection(retro).State = collection.Later, collection.Stopped
	p, err := a.FirstPlan(t.Context())
	if err != nil || len(p.Order) != 4 || len(p.Later) != 1 || p.Later[0].Collection != ps5 || p.Needed() != 6 {
		t.Errorf("the plan is %+v, %v, want 4 collections on 6 tapes, and PS5 for later", p, err)
	}
}
