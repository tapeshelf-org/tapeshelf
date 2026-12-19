package fixture

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
)

func TestLabelSheets(t *testing.T) {
	tests := []struct {
		scenario Scenario
		request  printing.Request
		want     string
	}{
		// The places are those of the mockup.
		{Everyday, printing.Request{Select: printing.Unprinted, Kinds: printing.Kinds}, "cartridge 5:T004 6:T007 7:T008 8:T009 case 3:T004 4:T007 5:T008 6:T009"},
		{Everyday, printing.Request{Select: printing.Chosen, Tapes: []string{"T101", "T001"}, Kinds: []label.Kind{label.Case}}, "case 3:T101 4:T001"},
		// T010 and T011 are promised to jobs, but no cartridge has them yet.
		{Everyday, printing.Request{Select: printing.NextBlank, Count: 3, Kinds: []label.Kind{label.Cartridge}}, "cartridge 5:T010 6:T011 7:T012"},
		{FreshInstall, printing.Request{Select: printing.Unprinted, Kinds: printing.Kinds}, "cartridge 1:T001 case 1:T001"},
		{FreshInstall, printing.Request{Select: printing.All, Kinds: printing.Kinds}, "cartridge 1:T001 case 1:T001"},
	}
	for _, tt := range tests {
		sheets, err := Open(tt.scenario).LabelSheets(t.Context(), tt.request)
		if err != nil {
			t.Errorf("%s %+v: %v", tt.scenario, tt.request, err)
		}
		var got []string
		for _, s := range sheets {
			got = append(got, string(s.Layout.Kind))
			for _, c := range s.Cells {
				if c.State == label.Now {
					got = append(got, fmt.Sprintf("%d:%s", c.Index, c.Tape))
				}
			}
		}
		if text := strings.Join(got, " "); text != tt.want {
			t.Errorf("%s %+v: %s\nwant %s", tt.scenario, tt.request, text, tt.want)
		}
	}
	sheets, err := Open(Everyday).LabelSheets(t.Context(), printing.Request{Select: printing.Chosen, Tapes: []string{"T101"}, Kinds: []label.Kind{label.Case}})
	if err != nil {
		t.Fatal(err)
	}
	want := "[PS5 T101 Vol. 1 · LTO-5 T101 · copy 2 of T001] https://tapes.example.org/tapes/T101"
	if c := sheets[0].Cells[2]; fmt.Sprint(c.Lines, " ", c.URL) != want {
		t.Errorf("the case label is %q %s, want %s", c.Lines, c.URL, want)
	}
	for _, r := range []printing.Request{
		{Select: printing.NextBlank, Count: 999, Kinds: printing.Kinds}, {Select: printing.Chosen, Tapes: []string{"T099"}, Kinds: printing.Kinds},
	} {
		if _, err := Open(Everyday).LabelSheets(t.Context(), r); err == nil {
			t.Errorf("%+v has no error", r)
		}
	}
}
