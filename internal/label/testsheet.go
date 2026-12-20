package label

import (
	"fmt"
	"strings"
)

const (
	lineWidth = 0.2 // of the lines on the test sheet
	markArm   = 5   // length of each arm of an alignment mark
	ruler     = 100 // length of the line that shows the scale
)

// TestSheet returns a sheet to print on plain paper and to hold against the
// labels. It has the outline of every label as the printer will hit it with the
// shift of the layout, marks with millimetres to read how far it is off, and a
// line of 100 mm to check the scale.
func (l Layout) TestSheet() (Sheet, error) {
	// Where the next label goes and whether it has a barcode does not matter here.
	l.NextFree, l.Barcode = 1, false
	if err := l.Validate(); err != nil {
		return Sheet{}, err
	}
	if l.Kind == Insert {
		return l.testInsert(), nil
	}
	sheet, err := l.sheet(1, nil)
	if err != nil {
		return Sheet{}, err
	}
	p := &pen{}
	var lines Area
	rect := func(r Rect) {
		// An outline on the edge of the paper is left out where the printer does
		// not reach it. Moving it would give a wrong picture of the labels.
		if r = r.within(printable); r.W > 0 && r.H > 0 {
			lines = append(lines, r)
		}
	}
	horizontal := func(x, y, length float64) { rect(Rect{x, y - lineWidth/2, length, lineWidth}) }
	vertical := func(x, y, length float64) { rect(Rect{x - lineWidth/2, y, lineWidth, length}) }

	for i := 1; i <= l.PerSheet(); i++ {
		b := l.box(i)
		horizontal(b.X, b.Y, b.W)
		horizontal(b.X, b.bottom(), b.W)
		vertical(b.X, b.Y, b.H)
		vertical(b.right(), b.Y, b.H)
		content := b.inset(2, 2).within(printable)
		p.text(content.X, content.Y, fitted{Mono, 2.6, fmt.Sprint(i)})
	}

	// Two marks far from each other also show a sheet that is fed at an angle.
	middle := l.Columns / 2
	for _, position := range []int{min(2, l.Rows), l.Rows} {
		b := l.box((position-1)*l.Columns + middle + 1)
		horizontal(b.X-markArm, b.Y, 2*markArm)
		vertical(b.X, b.Y-markArm, 2*markArm)
		for mm := -markArm; mm <= markArm; mm++ {
			horizontal(b.X-0.6, b.Y+float64(mm), 1.2)
			vertical(b.X+float64(mm), b.Y-0.6, 1.2)
		}
	}

	row := l.box(l.Rows/2*l.Columns + 1)
	x, y := (SheetWidth-ruler)/2, row.Y+row.H*0.75
	horizontal(x, y, ruler)
	for mm := 0; mm <= ruler; mm += 10 {
		height := 1.5
		if mm%ruler == 0 {
			height = 4
		}
		vertical(x+float64(mm), y-height/2, height)
	}
	p.shapes = append(p.shapes, lines)

	b := l.box(middle + 1)
	text := b.inset(9, 1).within(printable)
	text.H = min(text.H, 12)
	p.block(text, []line{
		{Bold, 2.6, fmt.Sprintf("Test print: %s labels, %g × %g mm", strings.ReplaceAll(string(l.Kind), "_", " "), l.Width, l.Height), false},
		{Regular, 2.2, fmt.Sprintf("Shift right %g mm, down %g mm", l.ShiftX, l.ShiftY), false},
		{Regular, 2.2, fmt.Sprintf("Print at 100 %%. The line with ticks must be %d mm long.", ruler), false},
	})
	sheet.Shapes = p.shapes
	return sheet, nil
}
