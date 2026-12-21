package fixture

import (
	"fmt"
	"slices"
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
		{Everyday, printing.Request{Select: printing.Unprinted, Kinds: printing.Kinds}, "cartridge 5:T004 6:T007 7:T008 8:T009 case 3:T004 4:T007 5:T008 6:T009 insert 1:T004 insert 1:T007 insert 1:T008 insert 1:T009"},
		{Everyday, printing.Request{Select: printing.Chosen, Tapes: []string{"T101", "T001"}, Kinds: []label.Kind{label.Case}}, "case 3:T101 4:T001"},
		// T010 and T011 are promised to jobs, but no cartridge has them yet.
		{Everyday, printing.Request{Select: printing.NextBlank, Count: 3, Kinds: []label.Kind{label.Cartridge}}, "cartridge 5:T010 6:T011 7:T012"},
		{FreshInstall, printing.Request{Select: printing.Unprinted, Kinds: printing.Kinds}, "cartridge 1:T001 case 1:T001 insert 1:T001"},
		{FreshInstall, printing.Request{Select: printing.All, Kinds: printing.Kinds[:2]}, "cartridge 1:T001 case 1:T001"},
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
	// A full tape says what is on it in the words of its insert (the decision of the owner of 2026-12-21).
	want := "[PS5 T101 Vol. 1 · LTO-5 T101 · copy 2 of T001 96 items · 1.46 TB · 2026] https://tapes.example.org/tapes/T101"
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

// The inserts must say the same as the pages Tapes, Photos and Snapshots.
func TestInsertsOfTheHousehold(t *testing.T) {
	a := Open(Everyday)
	for tape, want := range map[string][]string{
		"T001": {"96 items · 1.46 TB · 2025", "and 34 more"},
		"T101": {"T101 · copy 2 of T001", "96 items · 1.46 TB · 2026", "PPSA00001"},
		"T003": {"23,692 photos and videos · 1.47 TB · 2010–2021", "2010", "2021"},
		"T005": {"24,310 photos and videos · 1.48 TB · 2022–2026", "Jan 2022", "Sep 2026"},
		"T007": {"1,832 items · 1.47 TB · 2026", "and 1,791 more", "Amber Acorn (USA)"},
		"T008": {"On 18 Dec 2026: 34 items · 1.15 TB. More can follow."},
		"T009": {"On 30 Sep 2026: 3 snapshots · 381 GB. More can follow.", "31 Mar 2026 · full copy"},
	} {
		sheets, err := a.LabelSheets(t.Context(), printing.Request{Select: printing.Chosen, Tapes: []string{tape}, Kinds: []label.Kind{label.Insert}})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range want {
			if lines := sheets[0].Cells[0].Lines; !slices.Contains(lines, text) {
				t.Errorf("the insert of %s does not say %q: %q", tape, text, lines)
			}
		}
	}
	for scenario, want := range map[Scenario]string{Everyday: "insert, 4 without labels", FreshInstall: "case, 1 without labels"} {
		a := Open(scenario)
		form, err1 := a.LabelCaseForm(t.Context())
		numbers, err2 := a.UnprintedLabels(t.Context(), []label.Kind{label.Cartridge, form})
		if got := fmt.Sprintf("%s, %d without labels", form, len(numbers)); err1 != nil || err2 != nil || got != want {
			t.Errorf("%s: %s, %v, %v, want %s", scenario, got, err1, err2, want)
		}
	}
}
