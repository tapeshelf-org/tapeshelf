package label

import "testing"

func TestStocks(t *testing.T) {
	t.Parallel()
	for _, kind := range []Kind{Cartridge, Case, Insert, OldTape} {
		ids := map[string]bool{}
		for i, stock := range kind.Stocks() {
			l := stock.Layout
			if err := l.Validate(); err != nil || l.Kind != kind || l.NextFree != 1 {
				t.Errorf("%s %s: %+v, %v", kind, stock.ID, l, err)
			}
			if (i == 0) != (l == Default(kind)) {
				t.Errorf("%s %s is number %d, want the default first", kind, stock.ID, i)
			}
			// Nobody sees a label in the middle of the paper that is not in the middle.
			last := l.cell(l.PerSheet())
			if right, below := l.paper().W-last.right(), l.paper().H-last.bottom(); abs(right-l.Left) > tolerance || abs(below-l.Top) > tolerance {
				t.Errorf("%s %s has %.2f and %.2f mm on the left and on top, and %.2f and %.2f mm on the other side", kind, stock.ID, l.Left, l.Top, right, below)
			}
			if ids[stock.ID] {
				t.Errorf("%s has %s twice", kind, stock.ID)
			}
			ids[stock.ID] = true
		}
	}
}

func abs(x float64) float64 { return max(x, -x) }

func TestANewKindOfSheet(t *testing.T) {
	t.Parallel()
	was := with(Case, func(l *Layout) { l.NextFree, l.ShiftX, l.ShiftY, l.Version = 5, 0.3, -0.5, 7 })
	stocks := Case.Stocks()
	if !stocks[0].Is(was) || stocks[1].Is(was) {
		t.Error("the shift or the next free label decides which sheets these are")
	}
	now := stocks[1].Begin(was)
	want := stocks[1].Layout
	want.ShiftX, want.ShiftY, want.Version = 0.3, -0.5, 7
	if now != want || !stocks[1].Is(now) {
		t.Errorf("the new sheet is %+v, want %+v", now, want)
	}
	was.Top += 0.1
	if stocks[0].Is(was) {
		t.Error("a sheet with another margin is the same")
	}
}
