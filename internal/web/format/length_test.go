package format

import (
	"math"
	"testing"
)

func TestLengths(t *testing.T) {
	for _, tt := range []struct{ got, want string }{
		{Millimetres(70), "70 mm"}, {Millimetres(16.9), "16.9 mm"}, {Millimetres(4.85), "4.85 mm"}, {Millimetres(0.1234567), "0.1234567 mm"},
		{Millimetres(math.Copysign(0, -1)), "0 mm"},
		{Shift(0.3), "+0.3 mm"}, {Shift(-0.5), "−0.5 mm"}, {Shift(0), "0 mm"},
		{Size(99.1, 67.7), "99.1 × 67.7 mm"},
	} {
		if tt.got != tt.want {
			t.Errorf("%q, want %q", tt.got, tt.want)
		}
	}
}

func TestParseMillimetres(t *testing.T) {
	for text, want := range map[string]float64{
		"70": 70, "16.9 mm": 16.9, " 16,9 MM ": 16.9, "+0.3mm": 0.3, "−0.5 mm": -0.5, "-0.5": -0.5, "–0.5": -0.5, "0": 0, ".5": 0.5,
	} {
		if got, ok := ParseMillimetres(text); !ok || got != want {
			t.Errorf("%q is %v, %t, want %v", text, got, ok, want)
		}
	}
	for _, text := range []string{"", "mm", "wide", "1.2.3", "7 cm", "inf", "nan", "1e3", "0x10", "1_0", "5 5", "--1"} {
		if got, ok := ParseMillimetres(text); ok {
			t.Errorf("%q is %v, want no length", text, got)
		}
	}
	// What the page writes must come back unchanged, or a form would change a layout
	// by itself.
	for _, mm := range []float64{0, 70, 16.9, 4.85, 0.1 + 0.2, -0.5, 1.0 / 3, 99.1} {
		for _, text := range []string{Millimetres(mm), Shift(mm)} {
			if got, ok := ParseMillimetres(text); !ok || got != mm {
				t.Errorf("%v comes back from %q as %v, %t", mm, text, got, ok)
			}
		}
	}
}
