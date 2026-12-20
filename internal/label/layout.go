package label

import (
	"fmt"
	"math"
	"strings"
)

// Sheets lays out the labels. The first one goes to NextFree of the first sheet,
// and the sheets after it are new. Without labels, there is one sheet that shows
// what is used and free.
func (l Layout) Sheets(labels []Label) ([]Sheet, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	var sheets []Sheet
	for first := l.NextFree; len(sheets) == 0 || len(labels) > 0; first = 1 {
		n := min(len(labels), l.PerSheet()-first+1)
		sheet, err := l.sheet(first, labels[:n])
		if err != nil {
			return nil, err
		}
		sheets, labels = append(sheets, sheet), labels[n:]
	}
	return sheets, nil
}

func (l Layout) sheet(first int, labels []Label) (Sheet, error) {
	s := Sheet{Layout: l}
	for i := 1; i <= l.PerSheet(); i++ {
		c := Cell{Index: i, State: Free, Box: l.cell(i)}
		switch {
		case i < first:
			c.State = Used
		case i-first < len(labels):
			label := labels[i-first]
			if err := label.check(l); err != nil {
				return Sheet{}, err
			}
			draw := map[Kind]func(*pen, Rect, Label) error{Cartridge: l.drawCartridge, Case: l.drawCase, Insert: l.drawInsert, OldTape: l.drawOldTape}[l.Kind]
			p := &pen{}
			if err := draw(p, l.box(i), label); err != nil {
				return Sheet{}, err
			}
			c.State, c.Tape, c.Lines = Now, label.Number, p.lines
			if l.Kind == Case || l.Kind == Insert {
				c.URL = label.URL
			}
			c.from = len(s.Shapes)
			s.Shapes = append(s.Shapes, p.shapes...)
			c.to = len(s.Shapes)
			if l.Kind == Insert {
				s.Shapes = append(s.Shapes, l.marks(label.Number)...)
			}
		}
		s.Cells = append(s.Cells, c)
	}
	return s, nil
}

// cell returns where a label is on the paper.
func (l Layout) cell(position int) Rect {
	column, row := float64((position-1)%l.Columns), float64((position-1)/l.Columns)
	return Rect{l.Left + column*(l.Width+l.GapX), l.Top + row*(l.Height+l.GapY), l.Width, l.Height}
}

// box returns where to print a label so that this printer hits its cell.
func (l Layout) box(position int) Rect {
	c := l.cell(position)
	c.X += l.ShiftX
	c.Y += l.ShiftY
	return c
}

// pen collects what a label consists of.
type pen struct {
	shapes []Shape
	lines  []string
}

// text draws a fitted text with its capital letters between top and
// top + size*capHeight.
func (p *pen) text(x, top float64, f fitted) { p.write(x, top, f, false) }

func (p *pen) write(x, top float64, f fitted, white bool) {
	if f.text == "" {
		return
	}
	p.shapes = append(p.shapes, Text{X: x, Y: top + capHeight*f.size, Size: f.size, Font: f.font, Text: f.text, White: white})
	p.lines = append(p.lines, f.text)
}

// strip draws the colour of a collection at the left edge of box, as high as it
// is, and returns what is left of content to the right of it. A printer does not
// reach the edge of the paper, so the strip moves inward there.
func (p *pen) strip(box, content Rect, width, gap float64, colour Colour) Rect {
	if colour == "" {
		return content
	}
	s := Rect{max(box.X, printable.X), box.Y, width, box.H}.within(printable)
	p.shapes = append(p.shapes, Band{s, colour})
	left := max(content.X, s.right()+gap)
	content.W -= left - content.X
	content.X = left
	return content
}

// Words on labels.

func (l Label) volume() string {
	if l.Volume == 0 {
		return ""
	}
	return fmt.Sprintf("Vol. %d", l.Volume)
}

func (l Label) generation() string {
	if l.Generation <= 0 {
		return ""
	}
	return fmt.Sprintf("LTO-%d", int(l.Generation))
}

// copy repeats the number of the tape, so that nobody takes the one of the
// original for it.
func (l Label) copy() string {
	if l.CopyNumber < 2 {
		return ""
	}
	return l.Number + " · " + l.copyOf()
}

// copyOf is for next to the number.
func (l Label) copyOf() string {
	if l.CopyNumber < 2 {
		return ""
	}
	if l.CopyOf == "" {
		return fmt.Sprintf("copy %d", l.CopyNumber)
	}
	return fmt.Sprintf("copy %d of %s", l.CopyNumber, l.CopyOf)
}

// join puts a dot between the parts that are not empty.
func join(parts ...string) string {
	var some []string
	for _, p := range parts {
		if p != "" {
			some = append(some, p)
		}
	}
	return strings.Join(some, " · ")
}

// line is a text with the size that it has if there is room.
type line struct {
	font Font
	size float64
	text string
	// name says that the text comes from the user, so it may be cut if it is too
	// long. The other lines have a limited length and must stay complete: a label
	// that does not say whole that it is a copy is worse than one in small print.
	name bool
}

func (l line) fit(width float64) fitted {
	if l.name {
		return fit(l.font, l.size, width, l.text)
	}
	return fitWhole(l.font, l.size, width, l.text)
}

// lineGap is the space between two lines, as a part of the size of the upper one.
// Letters such as g reach a quarter of the size below the line.
const lineGap = 0.42

// block draws lines one below the other, in the middle of the height of box.
func (p *pen) block(box Rect, lines []line) {
	var fits []fitted
	height, gap := 0.0, 0.0
	for _, l := range lines {
		if l.text == "" {
			continue
		}
		f := l.fit(box.W)
		fits = append(fits, f)
		height += gap + capHeight*f.size
		gap = lineGap * f.size
	}
	y := box.Y + (box.H-height)/2
	for _, f := range fits {
		p.text(box.X, y, f)
		y += (capHeight + lineGap) * f.size
	}
}

// drawCartridge draws the number on the left and the words next to it.
func (l Layout) drawCartridge(p *pen, box Rect, label Label) error {
	if l.Barcode {
		return l.drawBarcodeLabel(p, box, label)
	}
	k := box.H / 16.9 // the sizes are for the default label
	content := p.strip(box, box.inset(2, 1).within(printable), 4*k, 2*k, label.Colour)
	words := []line{
		{Bold, 3.5 * k, label.Collection, true},
		{Regular, 2.9 * k, join(label.volume(), label.generation()), false},
		{Regular, 2.9 * k, label.copy(), false},
	}
	number := fitWhole(Mono, 11*k, content.W*0.45, label.Number)
	p.text(content.X, content.Y+(content.H-capHeight*number.size)/2, number)
	left := content.X + number.width() + 3*k
	p.block(Rect{left, content.Y, content.right() - left, content.H}, words)
	return nil
}

// drawOldTape says in large letters what an old tape is now, and which tape has its files. It has the
// number too, because it is printed together with those for other tapes.
func (l Layout) drawOldTape(p *pen, box Rect, label Label) error {
	k := box.H / 16.9
	head := "REPLACED"
	switch {
	case label.Retired:
		head = "RETIRED"
	case label.CopyNumber > 1:
		head = fmt.Sprintf("COPY %d", label.CopyNumber)
	}
	p.block(box.inset(2, 1).within(printable), []line{
		{Bold, 5.5 * k, label.Number + " · " + head, false},
		{Regular, 2.9 * k, "The main tape is " + label.Main, false},
		{Regular, 2.9 * k, label.MainName, true},
	})
	return nil
}

// The label with a barcode has a row of text above the bars. The specification
// wants the bars on the side of the hub, which is the lower edge of the label.
const (
	minTextRow    = 3.2
	maxTextRow    = 4.5
	barcodeMargin = 0.5 // above the text and below the bars
	barcodeGap    = 0.6 // between the two
	barcodeHeight = 2*barcodeMargin + minTextRow + barcodeGap + minBarHeight
	// stripGap is the space between the colour and the bars, which is more than the
	// text has: in the light of a scanner, blue is a black block.
	stripGap = 1.0
)

// barcodeRows divides a label into the row of text and the bars, which lie on the
// dots of the printer. It returns false if there is not enough room.
func barcodeRows(box Rect) (text, bars Rect, ok bool) {
	reach := box.inset(0, barcodeMargin).within(printable)
	text = box.inset(2, barcodeMargin).within(printable)
	// The bars get a little more than the minimum, because their ends are rough.
	text.H = max(minTextRow, min(maxTextRow, reach.H-barcodeGap-minBarHeight-0.2))

	// The quiet zones must be on the label, but the printer need not reach them.
	from := max(box.X+quietZone*dot, reach.X)
	to := min(box.right()-quietZone*dot, reach.right())
	width := code39Width * dot
	x := min(max(box.X+(box.W-width)/2, from), to-width)
	top := text.bottom() + barcodeGap
	// 1e-6 keeps a height that fits exactly from growing by a dot.
	first, last := math.Floor(top/dot+1e-6), math.Ceil(reach.bottom()/dot-1e-6)
	bars = Rect{math.Round(x/dot) * dot, first * dot, width, (last - first) * dot}
	return text, bars, to-from >= width && reach.bottom()-top >= minBarHeight-1e-6
}

func (l Layout) drawBarcodeLabel(p *pen, box Rect, label Label) error {
	row, bars, _ := barcodeRows(box) // Validate has checked that they fit
	code, err := code39(label.Barcode)
	if err != nil {
		return err
	}
	// There is no room beside the bars, so the strip is only next to the text. It
	// begins below the edge, because the bars of the label above end there.
	row = p.strip(Rect{box.X, row.Y, box.W, bars.Y - stripGap - row.Y}, row, 4, 1, label.Colour)
	number := fitWhole(Mono, row.H/capHeight, row.W*0.3, label.Number)
	p.text(row.X, row.Y, number)
	// People must be able to read everything that is in the barcode.
	volser := fitWhole(Mono, 2.6, row.W*0.3, label.Barcode)
	left, right := row.X+number.width()+2, row.right()-volser.width()
	size := row.H / (2*capHeight + lineGap) // for two lines
	about := label.copy()
	if about == "" {
		about = label.generation() // a copy has no room for it; the VOLSER ends with it
	}
	p.block(Rect{left, row.Y, right - 2 - left, row.H}, []line{
		{Bold, size, label.Collection, true},
		{Regular, size, join(label.volume(), about), false},
	})
	p.text(right, row.bottom()-capHeight*volser.size, volser)

	var area Area
	for _, b := range code {
		area = append(area, Rect{bars.X + float64(b.start)*dot, bars.Y, float64(b.width) * dot, bars.H})
	}
	p.shapes = append(p.shapes, area)
	return nil
}

// drawCase draws a band with the collection on top, the number below it, then the
// words, and the QR code in the lower right corner.
func (l Layout) drawCase(p *pen, box Rect, label Label) error {
	def := Default(Case)
	k := min(box.W/def.Width, box.H/def.Height, 2) // the sizes are for the default label
	content := box.inset(4*k, 4*k).within(printable)
	y := content.Y

	if label.Collection != "" {
		// 11k high, or as little as 7k where the printer does not reach the edge of
		// the label, so that everything below has the same room.
		band := Rect{box.X, box.Y, box.W, y + 7*k - box.Y}.within(printable)
		p.shapes = append(p.shapes, Band{band, label.Colour})
		// The name begins above the number, but never at the very end of the band.
		inside := content.within(band.inset(2*k, 0))
		name := fit(Bold, 6*k, inside.W, label.Collection)
		p.write(inside.X, band.Y+(band.H-capHeight*name.size)/2, name, true)
		y = band.bottom() + 4*k
	}
	number := fitWhole(Mono, 20*k, content.W, label.Number)
	p.text(content.X, y, number)
	y += capHeight*number.size + 4*k

	width := content.W // next to the QR code
	if label.URL != "" {
		code, err := qrCode(label.URL, max(22*k, 16), k)
		if err != nil {
			return err
		}
		// The light frame lies on the margin of the label, which is 4k wide like
		// the gap to the text. No module is wider than k.
		p.shapes = append(p.shapes, code.at(content.right()-code.size(), content.bottom()-code.size()))
		width -= code.size() + 4*k
	}
	for _, t := range []line{
		{Bold, 4.8 * k, join(label.volume(), label.generation()), false},
		{Regular, 4.2 * k, label.copy(), false},
	} {
		if f := t.fit(width); f.text != "" {
			p.text(content.X, y, f)
			y += (capHeight + 0.55) * t.size
		}
	}
	size := 3.6 * k
	step := (capHeight + lineGap) * size
	room := int((content.bottom()-y-capHeight*size)/step) + 1
	for _, f := range wrap(Regular, size, width, max(0, min(room, 3)), label.Contents) {
		p.text(content.X, y, f)
		y += step
	}
	return nil
}
