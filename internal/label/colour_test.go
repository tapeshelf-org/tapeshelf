package label

import (
	"math"
	"slices"
	"testing"
)

// The limit of WCAG 2 for text of normal size. A printer without colours prints a
// grey of the same lightness.
func TestWhiteTextIsReadable(t *testing.T) {
	t.Parallel()
	light := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	for _, c := range Colours() {
		r, g, b := c.rgb()
		if contrast := 1.05 / (0.2126*light(r) + 0.7152*light(g) + 0.0722*light(b) + 0.05); contrast < 4.5 || contrast > 12 {
			t.Errorf("white on %s has a contrast of %.2f, want at least 4.5, and not black", c, contrast)
		}
	}
	if got := Colour("magenta").Hex(); got != "#a23c7a" {
		t.Errorf("magenta is %s", got)
	}
}

// The catalog has these names, and the migration add_collection_color gives them to
// old collections. Others can come after them.
func TestNamesOfColoursStay(t *testing.T) {
	t.Parallel()
	stored := []Colour{"magenta", "blue", "orange", "violet", "green", "teal", "red", "gray"}
	all := Colours()
	if len(all) < len(stored) || !slices.Equal(all[:len(stored)], stored) {
		t.Errorf("the palette is %v, want it to begin with %v", all, stored)
	}
	slices.Sort(all)
	if n := len(all); len(slices.Compact(all)) != n {
		t.Errorf("a name is twice in the palette")
	}
}

// Every label of a collection shows its colour so that it can be seen on a shelf,
// also where the printer does not reach the edge, and a blank tape has none.
func TestColourOnLabels(t *testing.T) {
	t.Parallel()
	bands := func(l Layout, label Label) (all []Band) {
		for _, s := range sheets(t, l, label)[0].Shapes {
			if b, ok := s.(Band); ok {
				all = append(all, b)
			}
		}
		return all
	}
	for name, l := range layouts {
		if l.Kind == Insert {
			// One on the front, and one along the spine, next to the number.
			got := bands(l, second)
			_, spine, front := l.panels(l.box(1))
			if len(got) != 2 || !contains(front, got[0].Rect) || !contains(spine, got[1].Rect) || got[1].W < 5 || got[1].H < 0.35*l.Height || got[0].Colour != "blue" || got[1].Colour != "blue" {
				t.Errorf("%s has the colours %v", name, got)
			}
			if got := bands(l, blank); got != nil {
				t.Errorf("%s: a blank tape has the colours %v", name, got)
			}
			continue
		}
		for i := 1; i <= l.PerSheet(); i++ {
			l.NextFree = i
			if got := bands(l, blank); got != nil {
				t.Fatalf("%s, label %d: a blank tape has the colours %v", name, i, got)
			}
			got := bands(l, second)
			if len(got) != 1 || got[0].Colour != second.Colour {
				t.Fatalf("%s, label %d has the colours %v, want one in %s", name, i, got, second.Colour)
			}
			box, b := l.box(i), got[0].Rect
			edge := Rect{box.X, box.Y, 0, 0}.within(Rect{printable.X, printable.Y, SheetWidth, SheetHeight}) // what is reached of the corner
			wantWidth, wantHeight := 2.8, 0.0
			if l.Kind == Case {
				wantWidth, wantHeight = 0.75*box.W, 4
			} else if l.Barcode {
				edge.Y = max(edge.Y, box.Y+0.5)
				wantHeight = 2.7
			} else {
				wantHeight = 0.6 * box.H
			}
			if !near(b.X, edge.X) || !near(b.Y, edge.Y) || b.W < wantWidth || b.H < wantHeight {
				t.Errorf("%s, label %d: the colour is at %v, want it at %v and at least %.1f × %.1f mm", name, i, b, edge, wantWidth, wantHeight)
			}
		}
	}
}
