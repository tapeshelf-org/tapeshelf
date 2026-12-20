package label

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// decode39 reads bars as a scanner does, from their widths alone. It does not use
// the table of the encoder but the rule behind Code 39: the two wide bars of five
// say which of ten characters it is, and the one wide space says in which of four
// groups. It returns the text with the start and stop characters.
func decode39(bars []Rect) (string, error) {
	groups := []string{"1234567890", "ABCDEFGHIJ", "KLMNOPQRST", "UVWXYZ-. *"}
	spaceOf := []int{1, 2, 3, 0} // which space is wide in each group
	barsOf := []string{"10001", "01001", "11000", "00101", "10100", "01100", "00011", "10010", "01010", "00110"}

	isWide := func(width float64) string {
		if width > 2*narrow*dot {
			return "1"
		}
		return "0"
	}
	if len(bars)%5 != 0 {
		return "", fmt.Errorf("%d bars", len(bars))
	}
	var text strings.Builder
	for c := range slices.Chunk(bars, 5) {
		pattern, spaces := "", ""
		for i, b := range c {
			pattern += isWide(b.W)
			if i > 0 {
				spaces += isWide(b.X - c[i-1].right())
			}
		}
		position := slices.Index(barsOf, pattern)
		group := slices.Index(spaceOf, strings.Index(spaces, "1"))
		if position < 0 || group < 0 || strings.Count(spaces, "1") != 1 {
			return "", fmt.Errorf("no character has the bars %s and the spaces %s", pattern, spaces)
		}
		text.WriteByte(groups[group][position])
	}
	return text.String(), nil
}

func barsOf(t *testing.T, s Sheet) []Rect {
	t.Helper()
	for _, shape := range s.Shapes {
		if area, ok := shape.(Area); ok {
			return area
		}
	}
	t.Fatal("the label has no bars")
	return nil
}

func TestCode39Pattern(t *testing.T) {
	t.Parallel()
	bars, err := code39("T00007L5")
	if err != nil {
		t.Fatal(err)
	}
	// The elements of *T00007L5*, black and white in turn, with the gaps between
	// the characters. From the table in ISO/IEC 16388.
	want := strings.Join([]string{"121121211", "111121221", "111221211", "111221211", "111221211", "111221211", "111211212", "112111122", "211221111", "121121211"}, "1")
	var got strings.Builder
	end := 0
	for _, b := range bars {
		for _, w := range []int{b.start - end, b.width} {
			switch w {
			case 9:
				got.WriteByte('1')
			case 25:
				got.WriteByte('2')
			case 0: // before the first bar
			default:
				t.Fatalf("an element is %d dots wide", w)
			}
		}
		end = b.start + b.width
	}
	if got.String() != want {
		t.Errorf("the pattern is\n%s, want\n%s", got.String(), want)
	}
	if end != code39Width {
		t.Errorf("the code is %d dots wide, want %d", end, code39Width)
	}
	if _, err := code39("t"); err == nil {
		t.Error("a small letter is accepted")
	}
}

// Every character must come out of the decoder again.
func TestCode39RoundTrip(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"01234567", "89ABCDEF", "GHIJKLMN", "OPQRSTUV", "WXYZT7M8"} {
		l := retro
		l.Barcode = text
		got, err := decode39(barsOf(t, sheets(t, layouts["barcode"], l)[0]))
		if err != nil || got != "*"+text+"*" {
			t.Errorf("%s is read as %s (%v)", text, got, err)
		}
	}
}

// The numbers are from the specification that label.go names.
func TestBarcodeFollowsTheSpecification(t *testing.T) {
	t.Parallel()
	// 10 characters and 9 gaps, with two quiet zones of ten narrow bars.
	if full := (code39Width + 2*quietZone) * dot; math.Abs(full-65.7) > 0.05 {
		t.Errorf("the full code is %.2f mm wide, want about 65.7", full)
	}
	if n := narrow * dot; n < 0.432-0.076 || n > 0.432+0.03 {
		t.Errorf("narrow bars are %.3f mm wide", n)
	}
	for name, l := range layouts {
		if !l.Barcode {
			continue
		}
		for i := 1; i <= l.PerSheet(); i++ {
			l.NextFree = i
			s := sheets(t, l, retro)[0]
			bars, box := barsOf(t, s), l.box(i)
			whole := bounds(Area(bars))
			if whole.H < 11.1 {
				t.Errorf("%s, label %d: the bars are %.2f mm high", name, i, whole.H)
			}
			// Nothing may be printed in the quiet zones, and they end on the label.
			quiet := Rect{whole.X - 10*narrow*dot, whole.Y, whole.W + 20*narrow*dot, whole.H}
			if quiet.X < box.X || quiet.right() > box.right() {
				t.Errorf("%s, label %d: the quiet zones %v are not on the label %v", name, i, quiet, box)
			}
			for _, shape := range s.Shapes {
				// In red light a blue strip is as black as a bar. It also stays away from
				// the code of the label above.
				if band, ok := shape.(Band); ok {
					above := quiet
					above.Y -= l.Height + l.GapY
					for _, code := range []Rect{quiet, above} {
						if o := band.Rect.inset(-0.9, -0.9).within(code); o.W > 0 && o.H > 0 {
							t.Errorf("%s, label %d: the colour at %v is too close to the code at %v", name, i, band.Rect, code)
						}
					}
				}
				if text, ok := shape.(Text); ok {
					b := bounds(text)
					if text.Font != Mono { // numbers have no letters such as y
						b.H += 0.25 * text.Size
					}
					if o := b.within(quiet); o.W > 0 && o.H > 0 {
						t.Errorf("%s, label %d: %q is in the area of the code", name, i, text.Text)
					}
				}
			}
			for _, b := range bars {
				for _, x := range []float64{b.X, b.right(), b.Y, b.bottom()} {
					if dots := x / dot; math.Abs(dots-math.Round(dots)) > 1e-6 {
						t.Fatalf("%s, label %d: a bar ends between two dots: %v", name, i, b)
					}
				}
			}
		}
	}
}
