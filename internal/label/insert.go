package label

import (
	"fmt"
	"math"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The insert is one sheet of paper that goes around a case. As it lies on the table with
// the print up, its back is on the left, the spine in the middle and the front on the
// right. It is cut out of plain A4, one on each sheet.
//
// Its sizes were measured by hand, and so are the folds. So text stays away from every
// fold and every cut, and colours nearly as far: an error of 2 mm does no harm.

// Limits for an insert in millimetres.
const (
	minSide         = 70.0 // of the front and the back
	minInsertHeight = 80.0
	minSpine        = 18.0 // a cartridge alone has 21.5
	maxSpine        = 60.0
	// markRoom is the space around the insert for the marks that say where to cut and fold.
	markGap, markLength = 1.0, 4.0
	markRoom            = markGap + markLength
)

// What stays free along each edge and each fold.
const (
	textInset = 3.5
	bandInset = 2.0
)

// smallPrint is the size of the smallest text on an insert. Its capital letters are 2 mm
// high. Nothing on the back is ever smaller, however long a list is.
const smallPrint = 2.75

// Inside is what an insert says about the contents of a tape.
type Inside struct {
	// Years is when the contents are from, such as "2010–2021". It is on the spine, so it
	// is empty until the tape is full.
	Years string
	// State is above the list. For a full tape it is the same as Label.Contents, and for
	// another one it says of which day the list is.
	State string
	// Lists are the same contents in different detail, such as months and years. The first
	// one that fits is printed, or else the beginning of the last one.
	Lists [][]Entry
}

// Entry is one line of a list.
type Entry struct{ Name, Note string }

// Centred returns l with everything that follows from the size of an insert, which lies in
// the middle of its sheet.
func (l Layout) Centred() Layout {
	l.Columns, l.Rows, l.NextFree, l.GapX, l.GapY, l.Barcode = 1, 1, 1, 0, 0, false
	l.Left, l.Top = (l.paper().W-l.Width)/2, (l.paper().H-l.Height)/2
	return l
}

func (l Layout) validateInsert() error {
	for name, shift := range map[string]float64{"shift_x_mm": l.ShiftX, "shift_y_mm": l.ShiftY} {
		if !(math.Abs(shift) <= maxShift) {
			return fault.Invalid(name, fmt.Sprintf("must be between %g and %g mm for an insert.", -maxShift, maxShift))
		}
	}
	if !(l.Spine >= minSpine && l.Spine <= maxSpine) {
		return fault.Invalid("spine_mm", fmt.Sprintf("must be between %g and %g mm.", minSpine, maxSpine))
	}
	reach := l.printable()
	for _, f := range []struct {
		name, side      string
		value, min, max float64
	}{
		{"width_mm", "wide", l.Width, 2*minSide + l.Spine, reach.W - 2*(markRoom+math.Abs(l.ShiftX))},
		{"height_mm", "high", l.Height, minInsertHeight, reach.H - 2*(markRoom+math.Abs(l.ShiftY))},
	} {
		if !(f.value >= f.min-tolerance) {
			return fault.Invalid(f.name, fmt.Sprintf("must be at least %.4g mm, so that the front, the spine and the back have room for their text.", f.min))
		}
		if f.value > f.max+tolerance {
			return fault.Invalid(f.name, fmt.Sprintf("must be at most %.4g mm. An insert that is %.4g mm %s does not fit on an A4 sheet with the marks around it.", f.max, f.value, f.side))
		}
	}
	if l != l.Centred() {
		return fault.Invalid("columns", "does not fit: there is one insert in the middle of each sheet.")
	}
	return nil
}

// panels divides the place of an insert where it is folded.
func (l Layout) panels(box Rect) (back, spine, front Rect) {
	side := (box.W - l.Spine) / 2
	back, spine, front = box, box, box
	back.W, front.W = side, side
	spine.X, spine.W = box.X+side, l.Spine
	front.X = spine.right()
	return back, spine, front
}

func (l Layout) drawInsert(p *pen, box Rect, label Label) error {
	back, spine, front := l.panels(box)
	if err := drawFront(p, front, label); err != nil {
		return err
	}
	drawBack(p, back, label)

	// The spine is drawn as it is read, and then turned into its place.
	from := len(p.shapes)
	drawSpine(p, spine.H, spine.W, label)
	for i, s := range p.shapes[from:] {
		p.shapes[from+i] = turned(s, spine, l.SpineUp)
	}
	return nil
}

// drawSpine draws what is seen on a shelf in a field whose corner is at 0: the number as
// large as possible, and next to it the collection on its colour.
func drawSpine(p *pen, length, width float64, label Label) {
	k := min(width/22, length/108, 1.6) // the sizes are for the default insert
	number := fitWhole(Mono, min(20*k, (width-2*textInset)/capHeight), (length-2*textInset)*0.48, label.Number)
	p.text(textInset, (width-capHeight*number.size)/2, number)

	left := textInset + number.width() + 5*k
	right := length - textInset
	lines := Rect{left, textInset, right - left, width - 2*textInset}
	if label.Collection != "" {
		band := Rect{left - 2, bandInset, length - bandInset - left + 2, 7 * k}
		p.shapes = append(p.shapes, Band{band, label.Colour})
		name := fit(Bold, 5*k, lines.W, label.Collection)
		if name.size < smallPrint {
			name = fitted{Bold, smallPrint, Bold.clean(label.Collection)}.cut(lines.W)
		}
		p.write(left, band.Y+(band.H-capHeight*name.size)/2, name, true)
		lines.H, lines.Y = lines.bottom()-band.bottom()-1.2*k, band.bottom()+1.2*k
	}
	about, copy := join(label.volume(), label.Inside.Years), label.copyOf()
	size := 5.2 * k
	if copy != "" {
		size = 4.3 * k
	}
	p.block(lines, []line{{Bold, size, about, false}, {Regular, 4 * k, copy, false}})
}

// turned moves a shape of the spine to where it is on the paper.
func turned(s Shape, spine Rect, up bool) Shape {
	point := func(x, y float64) (float64, float64) {
		if up {
			return spine.X + y, spine.bottom() - x
		}
		return spine.right() - y, spine.Y + x
	}
	switch s := s.(type) {
	case Band:
		// The corner that is at the top left after the turn.
		x, y := point(s.X, s.bottom())
		if up {
			x, y = point(s.right(), s.Y)
		}
		s.Rect = Rect{x, y, s.H, s.W}
		return s
	case Text:
		s.X, s.Y = point(s.X, s.Y)
		s.Turn = Down
		if up {
			s.Turn = Up
		}
		return s
	}
	panic(fmt.Sprintf("label: a spine has no %T", s))
}

// drawFront draws what a sticker has, larger.
func drawFront(p *pen, box Rect, label Label) error {
	k := min(box.W/101.5, box.H/108, 1.6)
	content := box.inset(max(4*k, textInset), max(4*k, textInset))
	y := content.Y
	if label.Collection != "" {
		band := box.inset(bandInset, bandInset)
		band.H = 14 * k
		names := []fitted{fit(Bold, 7.5*k, content.W, label.Collection)}
		if strings.HasSuffix(names[0].text, "…") {
			names = wrap(Bold, 5.4*k, content.W, 2, label.Collection) // there is room for a second line
		}
		p.shapes = append(p.shapes, Band{band, label.Colour})
		step := (capHeight + lineGap) * names[0].size
		top := band.Y + (band.H-capHeight*names[0].size-step*float64(len(names)-1))/2
		for i, name := range names {
			p.write(content.X, top+float64(i)*step, name, true)
		}
		y = band.bottom() + 6*k
	}
	number := fitWhole(Mono, 36*k, content.W, label.Number)
	p.text(content.X, y, number)
	y += capHeight*number.size + 6*k

	width := content.W // next to the QR code
	if label.URL != "" {
		code, err := qrCode(label.URL, max(30*k, 16), 1.2*k)
		if err != nil {
			return err
		}
		p.shapes = append(p.shapes, code.at(content.right()-code.size(), content.bottom()-code.size()))
		width -= code.size() + 5*k
	}
	for _, t := range []line{
		{Bold, 6.5 * k, join(label.volume(), label.generation()), false},
		{Regular, 5 * k, label.copy(), false},
	} {
		if f := t.fit(width); f.text != "" {
			p.text(content.X, y, f)
			y += (capHeight + 0.55) * t.size
		}
	}
	size := 4.4 * k
	for _, f := range wrap(Regular, size, width, 3, label.Contents) {
		p.text(content.X, y, f)
		y += (capHeight + lineGap) * size
	}
	return nil
}

// drawBack lists the contents, and says how to read the tape without tapeshelf. Its sizes
// do not depend on that of the insert: a larger one has more lines.
func drawBack(p *pen, box Rect, label Label) {
	content := box.inset(4.5, 4.5)
	const step = capHeight + lineGap
	number := fitWhole(Mono, 6, content.W/2, label.Number)
	p.text(content.X, content.Y, number)
	if label.Generation == 0 { // a number printed before a tape has taken it
		return
	}
	// The volume is never cut, so it comes first.
	left := content.X + number.width() + 3
	volume := fitted{Bold, 4, label.volume()}
	p.text(left, content.Y+capHeight*(number.size-volume.size), volume)
	if volume.text != "" {
		left += volume.width() + 3
	}
	p.text(left, content.Y+capHeight*(number.size-4), fitted{Bold, 4, Bold.clean(label.Collection)}.cut(content.right()-left))
	y := content.Y + step*number.size

	for _, text := range []string{label.copy(), label.Inside.State} {
		for _, f := range wrap(Regular, 3.1, content.W, 2, text) {
			p.text(content.X, y, f)
			y += step * 3.1
		}
	}

	hint := wrap(Regular, smallPrint, content.W, 3, label.without())
	bottom := content.bottom() - step*smallPrint*float64(len(hint)-1) - capHeight*smallPrint
	const rule = 0.2 // two thin lines, with the list between them
	p.shapes = append(p.shapes, Area{{content.X, y, content.W, rule}}, Area{{content.X, bottom - 2.2, content.W, rule}})
	p.list(Rect{content.X, y + 2.2, content.W, bottom - 5.4 - y}, label.Inside.Lists)
	for i, f := range hint {
		p.text(content.X, bottom+step*smallPrint*float64(i), f)
	}
}

// listForms are the ways to print a list, the most readable first. One with three columns is
// only for entries that are short enough, because half of a name says nothing.
var listForms = []struct {
	size    float64
	columns int
	whole   bool // only if no entry is cut
}{{3.4, 1, false}, {smallPrint, 1, false}, {3.1, 2, true}, {smallPrint, 2, false}, {smallPrint, 3, true}}

const (
	columnGap = 4.0
	noteGap   = 1.5 // at least, between a name and its note
	rowStep   = capHeight + 0.6
)

// list prints the first of the lists that fits, or the beginning of the last one and how
// many entries it has besides.
func (p *pen) list(box Rect, lists [][]Entry) {
	for _, entries := range lists {
		for _, form := range listForms {
			rows := int((box.H-capHeight*form.size)/(rowStep*form.size)) + 1
			width := (box.W - columnGap*float64(form.columns-1)) / float64(form.columns)
			if len(entries) == 0 || len(entries) > rows*form.columns {
				continue
			}
			if form.whole && !fits(entries, form.size, width) {
				continue
			}
			p.entries(box, entries, form.size, width, (len(entries)+form.columns-1)/form.columns)
			return
		}
	}
	if len(lists) == 0 || len(lists[len(lists)-1]) == 0 {
		return
	}
	entries, size := lists[len(lists)-1], smallPrint
	rows := int((box.H-capHeight*size)/(rowStep*size)) + 1
	for _, columns := range []int{3, 2} {
		shown, width := columns*rows-1, (box.W-columnGap*float64(columns-1))/float64(columns)
		if columns == 3 && (shown > len(entries) || !fits(entries[:shown], size, width)) {
			continue
		}
		more := Entry{Name: "and " + Thousands(len(entries)-shown) + " more"}
		p.entries(box, append(entries[:shown:shown], more), size, width, rows)
		return
	}
}

func fits(entries []Entry, size, width float64) bool {
	for _, e := range entries {
		if Regular.width(Regular.clean(e.Name), size)+noteGap+Regular.width(e.Note, size) > width {
			return false
		}
	}
	return true
}

// entries prints one column after the other, with the notes at their right edge.
func (p *pen) entries(box Rect, entries []Entry, size, width float64, rows int) {
	for i, e := range entries {
		x := box.X + float64(i/rows)*(width+columnGap)
		y := box.Y + float64(i%rows)*rowStep*size
		note := fitted{Regular, size, e.Note}
		room := width
		if e.Note != "" {
			room -= note.width() + noteGap
		}
		// A name becomes shorter and not smaller, because it is small already.
		p.text(x, y, fitted{Regular, size, Regular.clean(e.Name)}.cut(room))
		p.text(x+width-note.width(), y, note)
	}
}

// without says how to read the tape if there is no tapeshelf any more. The README on the
// tape has the rest.
func (l Label) without() string {
	var drives []string
	for d := tape.Generation(1); d <= 20 && l.Generation > 0; d++ {
		if capacity, _ := d.Native(); capacity > 0 && d.Reads(l.Generation) {
			drives = append(drives, fmt.Sprint(int(d)))
		}
	}
	drive := "a drive that reads it"
	if n := len(drives); n > 0 {
		drive = "an LTO-" + drives[0] + " drive"
		if n > 1 {
			drive = "an LTO-" + strings.Join(drives[:n-1], ", ") + " or " + drives[n-1] + " drive"
		}
	}
	return "Without tapeshelf: " + drive + " and the free program LTFS show this tape as a folder. Read _tapeshelf/README.txt on it first."
}

// marks returns what is printed around an insert: where to cut, where to fold, and which
// one it is.
func (l Layout) marks(number string) []Shape {
	box := l.box(1)
	_, spine, _ := l.panels(box)
	var lines Area
	across := func(x, y, length float64) { lines = append(lines, Rect{x, y - lineWidth/2, length, lineWidth}) }
	down := func(x, y, length float64) { lines = append(lines, Rect{x - lineWidth/2, y, lineWidth, length}) }
	for _, y := range []float64{box.Y, box.bottom()} {
		across(box.X-markRoom, y, markLength)
		across(box.right()+markGap, y, markLength)
	}
	for _, top := range []float64{box.Y - markRoom, box.bottom() + markGap} {
		down(box.X, top, markLength)
		down(box.right(), top, markLength)
		for _, x := range []float64{spine.X, spine.right()} { // dashes
			for i := range 3 {
				down(x, top+float64(i)*1.5, 1)
			}
		}
	}
	shapes := []Shape{lines}
	text := fitted{Regular, 2.6, fmt.Sprintf("%s · %g × %g mm, spine %g mm · print at 100 %% · cut at the corner marks, fold at the dashes", number, l.Width, l.Height, l.Spine)}
	if top := box.bottom() + markRoom + 1.5; top+text.size <= l.printable().bottom() {
		p := &pen{}
		p.text(box.X, top, text)
		shapes = append(shapes, p.shapes...)
	}
	return shapes
}

// testInsert is the test sheet for an insert: its outline, and scales that begin at its left
// and its upper edge. Held to a case, they say where it has its folds and its edges.
func (l Layout) testInsert() Sheet {
	box := l.box(1)
	back, spine, front := l.panels(box)
	p := &pen{}
	var lines Area
	rect := func(r Rect) {
		if r = r.within(l.printable()); r.W > 0 && r.H > 0 {
			lines = append(lines, r)
		}
	}
	across := func(x, y, length float64) { rect(Rect{x, y - lineWidth/2, length, lineWidth}) }
	down := func(x, y, length float64) { rect(Rect{x - lineWidth/2, y, lineWidth, length}) }
	for _, y := range []float64{box.Y, box.bottom()} {
		across(box.X-markRoom, y, box.W+2*markRoom)
	}
	for _, x := range []float64{box.X, spine.X, spine.right(), box.right()} {
		down(x, box.Y-markRoom, box.H+2*markRoom)
	}
	// Both scales go on behind the insert, for a case that is larger.
	const beyond = 9
	tick := func(mm int) float64 {
		switch {
		case mm%10 == 0:
			return 4
		case mm%5 == 0:
			return 2.6
		}
		return 1.4
	}
	digits := func(mm int) fitted { return fitted{Regular, 2.4, fmt.Sprint(mm)} }
	scaleX, scaleY := front.X+front.W*0.8, box.Y+box.H*0.62
	across(box.X, scaleY, box.W+beyond)
	for mm := 0; float64(mm) <= box.W+beyond; mm++ {
		x := box.X + float64(mm)
		down(x, scaleY, tick(mm))
		// No number is where the scales cross, at the end of the paper or on the first edge.
		if at := x - digits(mm).width()/2; mm%10 == 0 && (x < scaleX-3 || x > scaleX+12) && x+3 < l.printable().right() {
			p.text(max(at, box.X+0.8), scaleY+5, digits(mm))
		}
	}
	down(scaleX, box.Y, box.H+beyond)
	for mm := 0; float64(mm) <= box.H+beyond; mm++ {
		y := box.Y + float64(mm)
		across(scaleX, y, tick(mm))
		if mm%10 == 0 && math.Abs(y-scaleY-3) > 5 && y+3 < l.printable().bottom() {
			p.text(scaleX+5, max(y-0.9, box.Y+0.8), digits(mm))
		}
	}
	p.shapes = append(p.shapes, lines)

	paragraph := func(at Rect, title string, texts ...string) {
		p.text(at.X, at.Y, fitWhole(Bold, 3.6, at.W, title))
		y := at.Y + 5.5
		for _, text := range texts {
			for _, f := range wrap(Regular, 3, at.W, 6, text) {
				p.text(at.X, y, f)
				y += 3.9
			}
			y += 1
		}
	}
	above := func(panel Rect) Rect { return Rect{panel.X + 4.5, panel.Y + 4.5, panel.W - 9, 0} }
	paragraph(above(back), fmt.Sprintf("Test print: insert, %g × %g mm", l.Width, l.Height),
		fmt.Sprintf("Shift right %g mm, down %g mm. Print at 100 %%: from 0 to 100 on the scales must be 100 mm.", l.ShiftX, l.ShiftY),
		fmt.Sprintf("Cut along the outer lines, but %d mm further out on the right and at the bottom, where the scales end. "+
			"Put the sheet around the case, with both zeros at the edges where paper begins to fit.", beyond))
	paragraph(Rect{spine.X + 2.5, spine.Y + 4.5, spine.W - 5, 0}, "spine", fmt.Sprintf("%g mm", l.Spine))
	right := above(front)
	right.W = scaleX - 3 - right.X
	paragraph(right, fmt.Sprintf("Front, %g mm, as the back", front.W),
		"If the case folds the paper somewhere else, read the scales and enter the sizes on the page Print labels:",
		"Width and height: where the paper has to end.", "Spine: the second fold minus the first one.")
	return Sheet{Layout: l, Cells: []Cell{{Index: 1, State: Free, Box: l.cell(1)}}, Shapes: p.shapes}
}
