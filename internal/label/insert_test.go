package label

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// insertWith returns the default insert with another size.
func insertWith(change func(*Layout)) Layout { return with(Insert, change).Centred() }

func entries(n int, name, note string) []Entry {
	all := make([]Entry, n)
	for i := range all {
		all[i] = Entry{fmt.Sprintf(name, i+1), note}
	}
	return all
}

// inserted returns a label with a list.
func inserted(l Label, years string, lists ...[]Entry) Label {
	l.Inside = Inside{Years: years, State: l.Contents, Lists: lists}
	return l
}

var insertLabels = []Label{
	inserted(retro, "2026", entries(1832, "A game with quite a long name that goes on and on %d (USA)", "1.4 GB")),
	inserted(second, "2025–2026", entries(14, "PPSA%05d", "98 GB")),
	inserted(second, "2010–2021", entries(144, "Jan %d", "1,168"), entries(12, "%d", "14,016")),
	inserted(long, "2010–2021", entries(3, strings.Repeat("Архив семьи ", 20)+"%d", "98 GB")),
	retro, blank, long, {Number: "T010"},
}

// The numbers are written down, because somebody cuts and folds at them.
func TestMeasuresOfAnInsert(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		layout Layout
		x, y   []float64 // the edges and folds, and the edges
	}{
		"an HPE LTO-5 case":  {Default(Insert), []float64{36, 137.5, 159.5, 261}, []float64{51, 159}},
		"another case":       {insertWith(func(l *Layout) { l.Width, l.Height, l.Spine = 210, 100, 20 }), []float64{43.5, 138.5, 158.5, 253.5}, []float64{55, 155}},
		"a shift of 2 and 1": {insertWith(func(l *Layout) { l.ShiftX, l.ShiftY = 2, -1 }), []float64{38, 139.5, 161.5, 263}, []float64{50, 158}},
	} {
		pdf, err := PDF(sheets(t, tt.layout, insertLabels[0])...)
		if err != nil {
			t.Fatal(err)
		}
		if box := pageBoxes(pdf)[0]; box != [2]string{"841.89", "595.28"} {
			t.Errorf("%s: the page is %q, want A4 on its side: 297 × 210 mm are 841.89 × 595.28 points", name, box)
		}
		page := readPDF(t, pdf)[0]
		top, bottom := tt.y[0], tt.y[1]
		var x, y []float64
		add := func(to *[]float64, v float64) {
			if !slices.ContainsFunc(*to, func(o float64) bool { return math.Abs(o-v) < 0.05 }) {
				*to = append(*to, v)
			}
		}
		for _, r := range page.rects {
			above, below := r.bottom() < top, r.Y > bottom
			beside := r.right() < tt.x[0] || r.X > tt.x[3]
			switch {
			case (above || below) && r.H > r.W:
				add(&x, r.X+r.W/2)
			case beside && r.W > r.H:
				add(&y, r.Y+r.H/2)
			case above || below || beside:
				t.Errorf("%s: %v is outside the insert and no mark", name, r)
			}
		}
		slices.Sort(x)
		slices.Sort(y)
		same := func(a, b float64) bool { return math.Abs(a-b) < 0.01 }
		if !slices.EqualFunc(x, tt.x, same) || !slices.EqualFunc(y, tt.y, same) {
			t.Errorf("%s: the marks are at %.2f and %.2f, want %v and %v", name, x, y, tt.x, tt.y)
		}
	}
}

// The folds were measured by hand, and so is the cut. Text must stay 3 mm away from both.
func TestNothingIsPrintedAcrossAFold(t *testing.T) {
	t.Parallel()
	for name, l := range layouts {
		if l.Kind != Insert {
			continue
		}
		back, spine, front := l.panels(l.box(1))
		for _, label := range insertLabels {
			s := sheets(t, l, label)[0]
			for _, shape := range s.Shapes[s.Cells[0].from:s.Cells[0].to] {
				distance := bandInset
				if text, ok := shape.(Text); ok {
					distance = 3
					if text.Size < smallPrint-0.001 {
						t.Errorf("%s, %s: %q is only %.2f mm high", name, label.Number, text.Text, text.Size)
					}
				}
				if b := bounds(shape); !slices.ContainsFunc([]Rect{back, spine, front}, func(r Rect) bool { return contains(r.inset(distance, distance), b) }) {
					t.Errorf("%s, %s: %v of %v is not on one side", name, label.Number, b, shape)
				}
			}
		}
	}
}

func TestTextOnTheSpine(t *testing.T) {
	t.Parallel()
	for _, up := range []bool{false, true} {
		l := insertWith(func(l *Layout) { l.SpineUp = up })
		s := sheets(t, l, insertLabels[1])[0]
		var got []Text
		for _, shape := range s.Shapes {
			if text, ok := shape.(Text); ok && text.Turn != 0 {
				got = append(got, text)
			}
		}
		texts := make([]string, len(got))
		for i, text := range got {
			texts[i] = text.Text
			if want := map[bool]Turn{false: Down, true: Up}[up]; text.Turn != want {
				t.Errorf("%q is turned by %d", text.Text, text.Turn)
			}
		}
		if want := []string{"T101", "PS5", "Vol. 1 · 2025–2026", "copy 2 of T001"}; !slices.Equal(texts, want) {
			t.Fatalf("the spine says %q, want %q", texts, want)
		}
		// The number begins where somebody begins to read.
		if up != (got[0].Y > got[1].Y) {
			t.Errorf("with up %t, the number is at %.1f and the name at %.1f", up, got[0].Y, got[1].Y)
		}
		// A shelf is read from a distance: the letters are at least 10 mm high.
		if got[0].Size*capHeight < 10 {
			t.Errorf("the number is %.1f mm high", got[0].Size*capHeight)
		}
	}
}

// listOf returns the names in the list on the back, and how large they are.
func listOf(t *testing.T, label Label) (names []string, size float64) {
	t.Helper()
	s := sheets(t, Default(Insert), label)[0]
	lines := s.Cells[0].Lines
	var notes, all []string
	for _, e := range slices.Concat(label.Inside.Lists...) {
		notes = append(notes, e.Note)
	}
	// The list is behind the contents of the tape and before the line about LTFS.
	for i, at := slices.Index(lines[4:], label.Inside.State)+4+1, 0; i < len(lines) && at >= 0; i++ {
		if strings.HasPrefix(lines[i], "Without tapeshelf") {
			break
		}
		all = append(all, lines[i])
	}
	for _, text := range all {
		if !slices.Contains(notes, text) {
			names = append(names, text)
		}
	}
	for _, shape := range s.Shapes {
		if text, ok := shape.(Text); ok && len(names) > 0 && text.Text == names[0] {
			size = text.Size
		}
	}
	return names, size
}

func TestListOnTheBack(t *testing.T) {
	t.Parallel()
	label := func(lists ...[]Entry) Label {
		l := inserted(retro, "", lists...)
		l.Inside.State = "On 18 Dec 2026: a list."
		return l
	}
	long := "A name that is much too long for a third of the width %d"
	for name, tt := range map[string]struct {
		label       Label
		names       int
		first, last string
		size        float64
	}{
		"a few are large":                {label(entries(14, "Game %d", "98 GB")), 14, "Game 1", "Game 14", 3.4},
		"more are in columns":            {label(entries(40, "Game %d", "98 GB")), 40, "Game 1", "Game 40", smallPrint},
		"three columns for short names":  {label(entries(60, "Game %d", "98 GB")), 60, "Game 1", "Game 60", smallPrint},
		"the first ones of many":         {label(entries(1832, "Game %d", "98 GB")), 63, "Game 1", "and 1,770 more", smallPrint},
		"two columns for long names":     {label(entries(1832, long, "98 GB")), 42, "", "and 1,791 more", smallPrint},
		"years instead of months":        {label(entries(144, "Month %d", "9"), entries(12, "Year %d", "8")), 12, "Year 1", "Year 12", 3.4},
		"the beginning of the last list": {label(entries(900, "Month %d", "9"), entries(75, "Year %d", "8")), 63, "Year 1", "and 13 more", smallPrint},
	} {
		names, size := listOf(t, tt.label)
		if len(names) != tt.names || tt.first != "" && names[0] != tt.first || names[len(names)-1] != tt.last || !near(size, tt.size) {
			t.Errorf("%s: %d names with %.2f mm, from %q to %q\nwant %d with %.2f, from %q to %q",
				name, len(names), size, names[0], names[len(names)-1], tt.names, tt.size, tt.first, tt.last)
		}
	}
}

func TestDrivesForATape(t *testing.T) {
	t.Parallel()
	for generation, want := range map[int]string{
		0: "a drive that reads it", 5: "an LTO-5, 6 or 7 drive", 6: "an LTO-6 or 7 drive", 8: "an LTO-8 or 9 drive",
	} {
		label := retro
		label.Generation = tape.Generation(generation)
		if got := label.without(); !strings.HasPrefix(got, "Without tapeshelf: "+want+" and ") {
			t.Errorf("LTO-%d: %s, want %s", generation, got, want)
		}
	}
}

func TestSizesOfInserts(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change  func(*Layout)
		field   string
		message string
	}{
		"the largest":         {func(l *Layout) { l.Width, l.Height = 278.4, 191.4 }, "", ""},
		"the smallest":        {func(l *Layout) { l.Width, l.Height, l.Spine = 140+minSpine, 80, minSpine }, "", ""},
		"wider than the page": {func(l *Layout) { l.Width = 300 }, "width_mm", "must be at most 278.4 mm. An insert that is 300 mm wide does not fit on an A4 sheet with the marks around it."},
		"too high":            {func(l *Layout) { l.Height = 192 }, "height_mm", "must be at most 191.4 mm. An insert that is 192 mm high does not fit on an A4 sheet with the marks around it."},
		"shifted too far":     {func(l *Layout) { l.Width, l.ShiftX = 278, 1 }, "width_mm", "must be at most 276.4 mm."},
		"narrow sides":        {func(l *Layout) { l.Width, l.Spine = 170, 40 }, "width_mm", "must be at least 180 mm"},
		"low":                 {func(l *Layout) { l.Height = 60 }, "height_mm", "must be at least 80 mm"},
		"a spine of nothing":  {func(l *Layout) { l.Spine = 0 }, "spine_mm", "must be between"},
		"no number":           {func(l *Layout) { l.Spine = math.NaN() }, "spine_mm", "must be between"},
		"no number either":    {func(l *Layout) { l.Width = math.NaN() }, "width_mm", "must be"},
		"an endless shift":    {func(l *Layout) { l.ShiftY = math.Inf(1) }, "shift_y_mm", "must be between"},
	} {
		err := insertWith(tt.change).Validate()
		if tt.field == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		var f *fault.Error
		if !errors.As(err, &f) || f.Details["field"] != tt.field || !strings.Contains(f.Message, tt.message) {
			t.Errorf("%s: %v, want an error about %s with %q", name, err, tt.field, tt.message)
		}
	}
	two := Default(Insert)
	two.Columns = 2
	if two.Validate() == nil || with(Case, func(l *Layout) { l.Spine = 22 }).Validate() == nil {
		t.Error("two inserts on a sheet, or a sticker with a spine")
	}
}

// Somebody reads the place of a fold from the scale and types it in. So its lines must be
// where they say, counted from the edge of the insert.
func TestScalesOfATestInsert(t *testing.T) {
	t.Parallel()
	for _, l := range []Layout{Default(Insert), insertWith(func(l *Layout) { l.Width, l.Height, l.Spine, l.ShiftX = 260, 170, 30, 1 })} {
		s, err := l.TestSheet()
		if err != nil {
			t.Fatal(err)
		}
		box := l.box(1)
		var lines Area
		for _, shape := range s.Shapes {
			if !contains(l.printable(), bounds(shape)) {
				t.Errorf("%v is outside the printable area", shape)
			}
			if area, ok := shape.(Area); ok {
				lines = append(lines, area...)
			}
		}
		has := func(x, y float64, what string) {
			t.Helper()
			if !slices.ContainsFunc(lines, func(r Rect) bool {
				return (x == 0 || near(r.X+r.W/2, x) && r.W < 1) && (y == 0 || near(r.Y+r.H/2, y) && r.H < 1)
			}) {
				t.Errorf("there is no line %s", what)
			}
		}
		for mm := range int(l.Width) + 5 {
			has(box.X+float64(mm), 0, fmt.Sprintf("for %d mm across", mm))
		}
		for mm := range int(l.Height) + 5 {
			has(0, box.Y+float64(mm), fmt.Sprintf("for %d mm down", mm))
		}
		for _, x := range []float64{0, (l.Width - l.Spine) / 2, (l.Width + l.Spine) / 2, l.Width} {
			has(box.X+x, 0, fmt.Sprintf("at the edge or fold at %g mm", x))
		}
	}
}

// The answer to a request with an Idempotency-Key is kept up to 1 MB, and a request may have
// 200 tapes. This is the most that the backs can have: short names that are all different.
func TestManyInsertsAreASmallDocument(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	var all []Label
	for i := range 200 {
		list := make([]Entry, 100)
		for j := range list {
			for range 12 {
				list[j].Name += string('a' + rune(r.IntN(26)))
			}
			list[j].Note = fmt.Sprintf("%d GB", r.IntN(1000))
		}
		one := inserted(retro, "2026", list)
		one.Number = fmt.Sprintf("T%03d", i)
		all = append(all, one)
	}
	pdf, err := PDF(sheets(t, Default(Insert), all...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d bytes", len(pdf))
	if len(pdf) > 1<<20 {
		t.Errorf("200 inserts have %d bytes", len(pdf))
	}
}

// Who cannot see the picture hears the front, and not a hundred entries of the list.
func TestNameOfThePictureOfAnInsert(t *testing.T) {
	t.Parallel()
	svg := string(sheets(t, Default(Insert), inserted(retro, "2026", entries(100, "Amber Acorn", "288 MB")))[0].LabelSVG(1, 225))
	if want := `aria-label="insert of the case: Retro Games, T007, Vol. 1 · LTO-5, 1,832 items · 2026">`; !strings.Contains(svg, want) {
		t.Errorf("there is no %s in %.400s", want, svg)
	}
}
