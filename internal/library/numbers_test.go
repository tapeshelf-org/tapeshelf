package library

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestBarcode(t *testing.T) {
	for _, tt := range []struct {
		prefix     string
		number     int64
		generation tape.Generation
		want       string // "" is refused
	}{
		{"T", 7, 5, "T00007L5"},
		{"T", 7, 6, "T00007L6"},
		{"T", 106, 7, "T00106L7"},
		{"T", 1001, 8, "T01001L8"},
		{"AB", 12, 9, "AB0012L9"},
		{"AB", 9999, 5, "AB9999L5"},
		{"T", 7, 0, ""},
		{"T", 7, 4, ""},
		{"T", 7, 10, "T00007LA"},
		{"T", 7, 11, ""},
	} {
		got, err := barcode(tt.prefix, tt.number, tt.generation, tape.Ordinary)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%s %d on LTO-%d: %q, %v, want %q", tt.prefix, tt.number, tt.generation, got, err, tt.want)
		}
		if got == "" {
			continue
		}
		if err := (tape.FormatOptions{Name: "x", Barcode: got}).Validate(); err != nil {
			t.Errorf("%s cannot be written to a tape: %v", got, err)
		}
	}
}

// The two tapes of LTO-10 have different media IDs. Nobody can tell from the number which one
// a tape is, so the barcode says it.
func TestBarcodeOfVariants(t *testing.T) {
	if got, err := barcode("T", 7, 10, tape.VariantP); got != "T00007PA" || err != nil {
		t.Errorf("the LTO-10 tape with 40 TB gets %q, %v", got, err)
	}
}

// with returns a registry in which all numbers below one are used.
func with(prefix string, digits, below int64) *Tx {
	t := &Tx{}
	t.settings.Numbering.Prefix.Value, t.settings.Numbering.Digits.Value = prefix, int(digits)
	t.settings.Numbering.CopyScheme.Value = config.CopyPlus100
	for n := int64(1); n < below; n++ {
		t.tapes = append(t.tapes, &gen.Tape{Prefix: prefix, Number: n})
	}
	return t
}

func TestNumbersInALargeLibrary(t *testing.T) {
	for _, tt := range []struct {
		prefix        string
		digits, below int64
		want          string // "" is refused
	}{
		{"T", 3, 1, "T001"},
		{"T", 3, 100, "T100"},
		{"T", 3, 101, "T301"}, // T101 to T300 are for copies
		{"T", 3, 401, "T601"},
		{"T", 3, 701, "T901"},
		{"T", 3, 1000, "T1000"}, // more digits than the setting
		{"T", 4, 1000, "T1000"},
		{"T", 3, 1001, "T1201"},
		{"AB", 4, 9701, "AB9901"},
		{"AB", 4, 10000, ""}, // six characters are all that a barcode has
	} {
		got, err := with(tt.prefix, tt.digits, tt.below).choose(1, 1)
		if text := got.String(); err == nil && text != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%s with %d digits after %d: %s, %v, want %q", tt.prefix, tt.digits, tt.below-1, text, err, tt.want)
		}
	}
}

// A copy with +100 never has a number that a new tape could get.
func TestCopiesAndNewTapesNeverMeet(t *testing.T) {
	for n := int64(1); n < 5000; n++ {
		if forNew(n) && (forNew(n+block) || forNew(n+2*block)) {
			t.Fatalf("the copies of %d have a number for new tapes", n)
		}
	}
}
