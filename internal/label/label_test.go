package label

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

var (
	retro = Label{Number: "T007", Barcode: "T00007L5", Generation: 5, Collection: "Retro Games", Colour: "magenta", Volume: 1,
		Contents: "1,832 items · 2026", URL: "https://tapes.example.org/tapes/T007"}
	second = Label{Number: "T101", Barcode: "T00101L5", Generation: 5, Collection: "PS5", Colour: "blue", Volume: 1, CopyNumber: 2, CopyOf: "T001",
		Contents: "38 items · Dec 2025", URL: "https://tapes.example.org/tapes/T101"}
	blank = Label{Number: "T010", Barcode: "T00010L5", Generation: 5}
	long  = Label{Number: "AB0010", Barcode: "AB0010M8", Generation: 8, Collection: strings.Repeat("Zażółć gęślą jaźń ", 5), Colour: "orange", Volume: 12,
		CopyNumber: 3, CopyOf: "AB0009", Contents: strings.Repeat("Straße, śluby, ", 20), URL: "https://tapes.example.org/tapes/AB0010"}
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.001 }

func sameRect(a, b Rect) bool {
	return near(a.X, b.X) && near(a.Y, b.Y) && near(a.W, b.W) && near(a.H, b.H)
}

// with returns the default layout with a change.
func with(kind Kind, change func(*Layout)) Layout {
	l := Default(kind)
	change(&l)
	return l
}

func sheets(t *testing.T, l Layout, labels ...Label) []Sheet {
	t.Helper()
	all, err := l.Sheets(labels)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func TestCells(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		layout Layout
		index  int
		want   Rect
	}{
		{"first cartridge", Default(Cartridge), 1, Rect{0, 4.85, 70, 16.9}},
		{"last of the first row", Default(Cartridge), 3, Rect{140, 4.85, 70, 16.9}},
		{"second row", Default(Cartridge), 4, Rect{0, 21.75, 70, 16.9}},
		{"last cartridge", Default(Cartridge), 51, Rect{140, 275.25, 70, 16.9}},
		{"first case", Default(Case), 1, Rect{4.65, 13.1, 99.1, 67.7}},
		{"across the gap", Default(Case), 2, Rect{106.25, 13.1, 99.1, 67.7}},
		{"last case", Default(Case), 8, Rect{106.25, 216.2, 99.1, 67.7}},
		{"gap down", with(Case, func(l *Layout) { l.Rows, l.GapY = 3, 2 }), 5, Rect{4.65, 152.5, 99.1, 67.7}},
		// The preview shows the label where it is on the paper.
		{"shift", with(Case, func(l *Layout) { l.ShiftX, l.ShiftY = 1, -2 }), 1, Rect{4.65, 13.1, 99.1, 67.7}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := sheets(t, test.layout)[0]
			if c := s.Cells[test.index-1]; c.Index != test.index || !sameRect(c.Box, test.want) {
				t.Errorf("cell %d is at %v, want %v", c.Index, c.Box, test.want)
			}
		})
	}
	if c, k := Default(Cartridge).PerSheet(), Default(Case).PerSheet(); c != 51 || k != 8 {
		t.Errorf("%d cartridge and %d case labels on a sheet, want 51 and 8", c, k)
	}
}

// states describes the cells of sheets, such as "uuN.|N...".
func states(all []Sheet) string {
	var b strings.Builder
	for i, s := range all {
		if i > 0 {
			b.WriteByte('|')
		}
		for _, c := range s.Cells {
			b.WriteString(map[CellState]string{Used: "u", Now: "N", Free: "."}[c.State])
		}
	}
	return b.String()
}

func TestStartAt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		start, labels int
		want          string
		after         int
	}{
		{1, 0, "........", 1},
		{3, 0, "uu......", 3},
		{1, 8, "NNNNNNNN", 1},
		{3, 4, "uuNNNN..", 7},
		{3, 5, "uuNNNNN.", 8},
		{8, 1, "uuuuuuuN", 1},
		{7, 3, "uuuuuuNN|N.......", 2},
		{8, 10, "uuuuuuuN|NNNNNNNN|N.......", 2},
	}
	for _, test := range tests {
		l := with(Case, func(l *Layout) { l.NextFree = test.start })
		if got := states(sheets(t, l, slices.Repeat([]Label{retro}, test.labels)...)); got != test.want {
			t.Errorf("%d labels from %d on: %s, want %s", test.labels, test.start, got, test.want)
		}
		if got := l.After(test.labels); got != test.after {
			t.Errorf("after %d labels from %d on, the next one is %d, want %d", test.labels, test.start, got, test.after)
		}
	}
}

// bounds returns the area of a shape. For text, it is from the top of the capital
// letters to the baseline.
func bounds(s Shape) Rect {
	switch s := s.(type) {
	case Text:
		width := s.Font.width(s.Text, s.Size)
		switch s.Turn {
		case Down:
			return Rect{s.X, s.Y, capHeight * s.Size, width}
		case Up:
			return Rect{s.X - capHeight*s.Size, s.Y - width, capHeight * s.Size, width}
		}
		return Rect{s.X, s.Y - capHeight*s.Size, s.Font.width(s.Text, s.Size), capHeight * s.Size}
	case Area:
		r := s[0]
		for _, o := range s {
			x, y := min(r.X, o.X), min(r.Y, o.Y)
			r = Rect{x, y, max(r.right(), o.right()) - x, max(r.bottom(), o.bottom()) - y}
		}
		return r
	case Band:
		return s.Rect
	}
	panic("unknown shape")
}

func contains(outer, inner Rect) bool {
	const e = 0.03 // bars and modules are moved to the next dot
	return inner.X >= outer.X-e && inner.Y >= outer.Y-e && inner.right() <= outer.right()+e && inner.bottom() <= outer.bottom()+e
}

// layouts are the sheets on which everything must fit.
var layouts = map[string]Layout{
	"cartridge":         Default(Cartridge),
	"barcode":           with(Cartridge, func(l *Layout) { l.Barcode = true }),
	"barcode, shifted":  with(Cartridge, func(l *Layout) { l.Barcode = true; l.ShiftX, l.ShiftY = 1.5, 0.5 }),
	"lowest barcode":    {Kind: Cartridge, Width: 68, Height: 15.9, Columns: 3, Rows: 18, Top: 5, NextFree: 1, Barcode: true},
	"largest cartridge": {Kind: Cartridge, Width: 79, Height: 17, Columns: 2, Rows: 17, Left: 26, Top: 4, NextFree: 1, Barcode: true},
	"small cartridge":   {Kind: Cartridge, Width: 50, Height: 12, Columns: 4, Rows: 24, NextFree: 1},
	"case":              Default(Case),
	"case, shifted":     with(Case, func(l *Layout) { l.ShiftX, l.ShiftY = -10, 10 }),
	"case at the edge":  {Kind: Case, Width: 105, Height: 74, Columns: 2, Rows: 4, NextFree: 1},
	"small case":        {Kind: Case, Width: 60, Height: 40, Columns: 3, Rows: 7, NextFree: 1},
	"whole sheet":       {Kind: Case, Width: 210, Height: 297, Columns: 1, Rows: 1, NextFree: 1},
	"insert":            Default(Insert),
	"insert, spine up":  insertWith(func(l *Layout) { l.SpineUp, l.ShiftX, l.ShiftY = true, -3, 2 }),
	"small insert":      insertWith(func(l *Layout) { l.Width, l.Height, l.Spine = 140+minSpine, 80, minSpine }),
	"large insert":      insertWith(func(l *Layout) { l.Width, l.Height, l.Spine = 278, 191, 60 }),
}

// Everything must be on its label and where the printer reaches it, also on the
// labels that touch the edge of the paper, and nothing may cover anything else.
func TestEverythingFits(t *testing.T) {
	t.Parallel()
	for name, l := range layouts {
		t.Run(name, func(t *testing.T) {
			labels := []Label{retro, second, blank, long}
			if l.Kind == Insert {
				labels = insertLabels
			}
			for _, label := range labels {
				for i := 1; i <= l.PerSheet(); i++ {
					at := l
					at.NextFree = i
					var taken []Rect
					var band Rect // only white text stands on it
					sheet := sheets(t, at, label)[0]
					for j, s := range sheet.Shapes {
						b := bounds(s)
						// The marks of an insert are around it.
						mark := l.Kind == Insert && j >= sheet.Cells[0].to
						if !contains(l.printable(), b) || !mark && !contains(l.box(i), b) {
							t.Fatalf("%s at %d: %v of %v is outside the label %v or the printable area", label.Number, i, b, s, l.box(i))
						}
						if area, ok := s.(Area); mark && ok {
							if slices.ContainsFunc(area, func(r Rect) bool { c := r.within(l.box(i)); return c.W > 0 && c.H > 0 }) {
								t.Fatalf("%s: a mark is on the insert: %v", label.Number, s)
							}
							continue
						}
						for _, o := range taken {
							if text, ok := s.(Text); ok && text.White && o == band {
								continue
							}
							if c := b.within(o); c.W > 0.03 && c.H > 0.03 {
								t.Fatalf("%s at %d: %v covers something at %v", label.Number, i, s, o)
							}
						}
						if _, ok := s.(Band); ok {
							band = b
						} else if text, ok := s.(Text); ok && text.White != contains(band.inset(1, 0.5), b) {
							t.Fatalf("%s at %d: %v is on the wrong ground, the band is %v", label.Number, i, s, band)
						}
						taken = append(taken, b)
					}
				}
			}
		})
	}
}

func TestShiftMovesEverything(t *testing.T) {
	t.Parallel()
	for _, kind := range []Kind{Cartridge, Case, Insert} {
		// Label 5 does not touch the edge of the paper. A dot is 0.042 mm, so a
		// shift of 12 dots does not change the rounding.
		here := with(kind, func(l *Layout) {
			if kind != Insert {
				l.NextFree, l.Barcode = 5, kind == Cartridge
			}
		})
		there := here
		there.ShiftX, there.ShiftY = 12*dot, -24*dot
		a, b := sheets(t, here, retro)[0], sheets(t, there, retro)[0]
		if len(a.Shapes) != len(b.Shapes) || len(a.Shapes) < 5 {
			t.Fatalf("%d and %d shapes", len(a.Shapes), len(b.Shapes))
		}
		for i := range a.Shapes {
			want := bounds(a.Shapes[i])
			want.X += there.ShiftX
			want.Y += there.ShiftY
			if got := bounds(b.Shapes[i]); !sameRect(got, want) {
				t.Errorf("%s: shape %d is at %v, want %v", kind, i, got, want)
			}
		}
	}
}

func TestTextOnLabels(t *testing.T) {
	t.Parallel()
	barcode := layouts["barcode"]
	tests := []struct {
		name   string
		layout Layout
		label  Label
		want   []string
	}{
		{"cartridge", Default(Cartridge), retro, []string{"T007", "Retro Games", "Vol. 1 · LTO-5"}},
		{"cartridge of a copy", Default(Cartridge), second, []string{"T101", "PS5", "Vol. 1 · LTO-5", "T101 · copy 2 of T001"}},
		{"blank cartridge", Default(Cartridge), Label{Number: "T010"}, []string{"T010"}},
		{"barcode", barcode, retro, []string{"T007", "Retro Games", "Vol. 1 · LTO-5", "T00007L5"}},
		{"barcode of a copy", barcode, second, []string{"T101", "PS5", "Vol. 1 · T101 · copy 2 of T001", "T00101L5"}},
		{"case", Default(Case), retro, []string{"Retro Games", "T007", "Vol. 1 · LTO-5", "1,832 items · 2026"}},
		{"case of a copy", Default(Case), second, []string{"PS5", "T101", "Vol. 1 · LTO-5", "T101 · copy 2 of T001", "38 items · Dec 2025"}},
		{"case of a blank tape", Default(Case), blank, []string{"T010", "LTO-5"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := sheets(t, test.layout, test.label)[0]
			var drawn []string
			for _, shape := range s.Shapes {
				if text, ok := shape.(Text); ok {
					drawn = append(drawn, text.Text)
				}
			}
			if c := s.Cells[0]; c.Tape != test.label.Number || !slices.Equal(c.Lines, test.want) || !slices.Equal(drawn, test.want) {
				t.Errorf("the label has %q and says %q, want %q", drawn, c.Lines, test.want)
			}
		})
	}
}

// What says that a tape is a copy must be whole and legible on every label.
func TestCopiesAreNeverCut(t *testing.T) {
	t.Parallel()
	for name, l := range layouts {
		for label, want := range map[*Label]string{&second: "T101 · copy 2 of T001", &long: "AB0010 · copy 3 of AB0009"} {
			found := false
			for _, s := range sheets(t, l, *label)[0].Shapes {
				if text, ok := s.(Text); ok && strings.HasSuffix(text.Text, want) {
					found = true
					if text.Size < 1.4 { // 4 points
						t.Errorf("%s: %q is only %.2f mm high", name, text.Text, text.Size)
					}
				}
			}
			if !found {
				t.Errorf("%s: no line ends with %q", name, want)
			}
		}
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		kind   Kind
		change func(*Layout)
		field  string // "" if the layout is right
	}{
		{"default cartridge", Cartridge, func(*Layout) {}, ""},
		{"default case", Case, func(*Layout) {}, ""},
		{"largest cartridge", Cartridge, func(l *Layout) { l.Width, l.Height, l.Columns = 79, 17, 2 }, ""},
		{"too wide for a cartridge", Cartridge, func(l *Layout) { l.Width, l.Columns = 79.1, 2 }, "width_mm"},
		{"too high for a cartridge", Cartridge, func(l *Layout) { l.Height = 17.1 }, "height_mm"},
		{"too narrow", Cartridge, func(l *Layout) { l.Width = 49 }, "width_mm"},
		{"too low", Case, func(l *Layout) { l.Height = 39 }, "height_mm"},
		{"cases may be larger", Case, func(l *Layout) { l.Width, l.Height, l.Columns, l.Rows = 190, 130, 1, 2 }, ""},
		{"not a number", Cartridge, func(l *Layout) { l.Width = math.NaN() }, "width_mm"},
		{"infinite", Case, func(l *Layout) { l.GapX = math.Inf(1) }, "gap_x_mm"},
		{"barcode", Cartridge, func(l *Layout) { l.Barcode = true }, ""},
		{"barcode on 68 mm", Cartridge, func(l *Layout) { l.Barcode, l.Width = true, 68 }, ""},
		{"barcode under 68 mm", Cartridge, func(l *Layout) { l.Barcode, l.Width = true, 67.9 }, "barcode"},
		{"barcode on 15.9 mm", Cartridge, func(l *Layout) { l.Barcode, l.Height = true, 15.9 }, ""},
		{"too low for a barcode", Cartridge, func(l *Layout) { l.Barcode, l.Height = true, 15.8 }, "barcode"},
		{"barcode at the edge of the paper", Cartridge, func(l *Layout) { l.Barcode, l.Top = true, 0 }, "barcode"},
		{"barcode shifted off the label", Cartridge, func(l *Layout) { l.Barcode, l.ShiftX = true, 5 }, "barcode"},
		{"barcode on a case", Case, func(l *Layout) { l.Barcode = true }, "barcode"},
		{"barcode on an old tape sticker", OldTape, func(l *Layout) { l.Barcode = true }, "barcode"},
		{"too many columns", Cartridge, func(l *Layout) { l.Left = 1 }, "columns"},
		{"too many rows", Case, func(l *Layout) { l.GapY = 5 }, "rows"},
		{"no columns", Case, func(l *Layout) { l.Columns = 0 }, "columns"},
		{"no rows", Case, func(l *Layout) { l.Rows = -1 }, "rows"},
		{"negative margin", Case, func(l *Layout) { l.Top = -1 }, "top_mm"},
		{"shift too far", Case, func(l *Layout) { l.ShiftY = 11 }, "shift_y_mm"},
		{"start before the sheet", Case, func(l *Layout) { l.NextFree = 0 }, "next_free"},
		{"start after the sheet", Case, func(l *Layout) { l.NextFree = 9 }, "next_free"},
		{"unknown kind", "box", func(*Layout) {}, "kind"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			l := with(test.kind, test.change)
			l.Kind = test.kind
			err := l.Validate()
			if _, sheetsErr := l.Sheets([]Label{retro}); !reflect.DeepEqual(sheetsErr, err) {
				t.Errorf("Sheets: %v, Validate: %v", sheetsErr, err)
			}
			if test.field == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			var f *fault.Error
			if !errors.As(err, &f) || f.Details["field"] != test.field {
				t.Errorf("got %v, want an error about %s", err, test.field)
			}
		})
	}
}

func TestWrongLabels(t *testing.T) {
	t.Parallel()
	for name, label := range map[string]Label{
		"no number":       {Barcode: "T00007L5"},
		"a name":          {Number: "Retro Games", Barcode: "T00007L5"},
		"no barcode":      {Number: "T007"},
		"seven":           {Number: "T007", Barcode: "T0007L5"},
		"small letters":   {Number: "T007", Barcode: "t00007l5"},
		"wrong original":  {Number: "T101", Barcode: "T00101L5", CopyOf: "original"},
		"no colour":       {Number: "T007", Barcode: "T00007L5", Collection: "Retro Games"},
		"only a colour":   {Number: "T007", Barcode: "T00007L5", Colour: "blue"},
		"unknown colour":  {Number: "T007", Barcode: "T00007L5", Collection: "Retro Games", Colour: "pink"},
		"start character": {Number: "T007", Barcode: "*0007*L5"},
	} {
		if _, err := layouts["barcode"].Sheets([]Label{label}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// The limit of QR codes is an address that is too long to be scanned.
	far := retro
	far.URL = "https://example.org/" + strings.Repeat("x", 1000)
	_, err := Default(Case).Sheets([]Label{far})
	var f *fault.Error
	if !errors.As(err, &f) || f.Code != fault.BadRequest {
		t.Errorf("a long address: %v", err)
	}
}

func TestTestSheet(t *testing.T) {
	t.Parallel()
	for _, l := range []Layout{Default(Cartridge), Default(Case), Default(OldTape), layouts["whole sheet"], layouts["barcode, shifted"]} {
		l.NextFree = l.PerSheet()
		s, err := l.TestSheet()
		if err != nil {
			t.Fatal(err)
		}
		// The heading names the kind in words.
		title := map[Kind]string{Cartridge: "cartridge", Case: "case", OldTape: "old tape"}[l.Kind]
		if !slices.ContainsFunc(s.Shapes, func(shape Shape) bool {
			text, _ := shape.(Text)
			return strings.HasPrefix(text.Text, "Test print: "+title+" labels, ")
		}) {
			t.Errorf("the test sheet of %s does not say Test print: %s labels", l.Kind, title)
		}
		if strings.Trim(states([]Sheet{s}), ".") != "" {
			t.Errorf("the test sheet of %s uses labels", l.Kind)
		}
		// hasLine looks for a line, or for the part of it that the printer reaches.
		hasLine := func(r Rect) bool {
			r = r.within(printable)
			return r.W == 0 || r.H == 0 || slices.ContainsFunc(s.Shapes, func(shape Shape) bool {
				area, _ := shape.(Area)
				return slices.ContainsFunc(area, func(o Rect) bool { return sameRect(o, r) })
			})
		}
		for i := 1; i <= l.PerSheet(); i++ {
			if b := l.box(i); !hasLine(Rect{b.X, b.Y - lineWidth/2, b.W, lineWidth}) || !hasLine(Rect{b.right() - lineWidth/2, b.Y, lineWidth, b.H}) {
				t.Errorf("%s: label %d has no outline where it is printed", l.Kind, i)
			}
		}
		ruler := false
		for _, shape := range s.Shapes {
			if !contains(printable, bounds(shape)) {
				t.Errorf("%v is outside the printable area", shape)
			}
			area, _ := shape.(Area)
			ruler = ruler || slices.ContainsFunc(area, func(r Rect) bool { return near(r.W, 100) && near(r.H, lineWidth) })
		}
		if !ruler {
			t.Error("there is no line of 100 mm")
		}
	}
	if _, err := (Layout{Kind: Case}).TestSheet(); err == nil {
		t.Error("a test sheet for a layout that does not work")
	}
}

func ExampleLayout_Sheets() {
	l := Default(Case)
	l.NextFree = 8 // seven labels of the sheet are used
	all, err := l.Sheets([]Label{
		{Number: "T001", Generation: 5, Collection: "PS5", Colour: "blue", Volume: 1},
		{Number: "T101", Generation: 5, Collection: "PS5", Colour: "blue", Volume: 1, CopyNumber: 2, CopyOf: "T001"},
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(len(all), "sheets, then start at label", l.After(2))
	fmt.Printf("%q\n", all[1].Cells[0].Lines)
	// Output:
	// 2 sheets, then start at label 2
	// ["PS5" "T101" "Vol. 1 · LTO-5" "T101 · copy 2 of T001"]
}
