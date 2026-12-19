package collection

import "testing"

func TestTapeState(t *testing.T) {
	for _, c := range []struct {
		copies, wanted                 int
		lastCounts, written, anyCounts bool
		want                           TapeState
	}{
		{0, 1, false, false, false, Never},
		{0, 2, false, true, false, Lost},
		{0, 1, false, true, true, OlderVersion},
		{0, 1, true, true, true, Unverified},
		{1, 2, true, true, true, CopiesMissing},
		{2, 3, true, true, true, CopiesMissing},
		{1, 1, true, true, true, Saved},
		{2, 2, true, true, true, Saved},
		{3, 2, true, true, true, Saved}, // the collection wanted more before
	} {
		if got := tapeState(c.copies, c.wanted, c.lastCounts, c.written, c.anyCounts); got != c.want {
			t.Errorf("%+v is %s", c, got)
		}
	}
}
