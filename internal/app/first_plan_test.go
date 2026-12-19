package app

import (
	"testing"
	"time"
)

func TestFirstPlan(t *testing.T) {
	row := func(id string, tapes int) FirstPlanRow {
		return FirstPlanRow{Collection: id, Bytes: int64(tapes) * 100, Tapes: tapes, Write: time.Duration(tapes) * time.Hour, Read: time.Minute}
	}
	p := FirstPlan{
		Order: []FirstPlanRow{row("docs", 1), row("empty", 0), row("photos", 2), row("ps5", 3)},
		Later: []FirstPlanRow{row("films", 40)}, Blank: 3, Begun: 1,
	}
	if p.Bytes() != 600 || p.Needed() != 6 || p.Time() != 6*time.Hour+4*time.Minute {
		t.Errorf("%d bytes on %d tapes in %v", p.Bytes(), p.Needed(), p.Time())
	}
	for i, want := range [][2]int{{1, 1}, {0, 0}, {2, 3}, {4, 6}} {
		if first, last := p.Tapes(i); first != want[0] || last != want[1] {
			t.Errorf("%s gets the tapes %d to %d, want %v", p.Order[i].Collection, first, last, want)
		}
	}
	for _, tt := range []struct{ blank, missing, spare, buy int }{
		{0, 5, 1, 6}, {3, 2, 1, 3}, {5, 0, 1, 1}, {6, 0, 0, 0}, {9, 0, 0, 0},
	} {
		p.Blank = tt.blank
		if p.Missing() != tt.missing || p.Spare() != tt.spare || p.ToBuy() != tt.buy {
			t.Errorf("with %d blank tapes: %d missing, %d spare, %d to buy, want %+v", tt.blank, p.Missing(), p.Spare(), p.ToBuy(), tt)
		}
	}
	p.Order = nil
	if p.ToBuy() != 0 || p.Spare() != 0 || p.Needed() != 0 {
		t.Errorf("a plan without collections: %d to buy", p.ToBuy())
	}
}
