package label

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// SVG returns a picture of a sheet for the preview: the paper, what will be
// printed, and what the print does not show, namely which labels are used, free or
// printed now, and the margins that the printer does not reach.
//
// It has no size, so it fills the width of its container. It has no style
// attributes, style element or script, which the content security policy of the
// pages forbids. The colours are attributes, which every rule in a style sheet
// overrides; the classes are there for that.
func (s Sheet) SVG() []byte {
	var b bytes.Buffer
	paper := s.Layout.paper()
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %g %g" class="label-sheet" role="img" aria-label="%s">`,
		paper.W, paper.H, escape(description(s)))
	fmt.Fprintf(&b, `<rect class="label-paper" width="%g" height="%g" fill="#f3f1ea"/>`, paper.W, paper.H)
	for _, c := range s.Cells {
		attributes := `fill="#fbfaf7" stroke="#c9c4b8" stroke-width="0.25" stroke-dasharray="1.5 1"`
		switch c.State {
		case Used:
			attributes = `fill="#d9d4c8"`
		case Now:
			attributes = `fill="#fbfaf7" stroke="#f5a54a" stroke-width="0.75"`
		}
		// The outline lies inside the label, so that neighbours do not cover it.
		box := c.Box.inset(0.4, 0.4)
		fmt.Fprintf(&b, `<rect class="label-%s" x="%s" y="%s" width="%s" height="%s" rx="1" %s/>`,
			c.State, number(box.X), number(box.Y), number(box.W), number(box.H), attributes)
		if c.State == Used {
			fmt.Fprintf(&b, `<text class="label-used-text" x="%s" y="%s" font-family="Inter, sans-serif" font-size="4" text-anchor="middle" fill="#55514a">used</text>`,
				number(box.X+box.W/2), number(box.Y+box.H/2+1.4))
		}
		s.Layout.folds(&b, c.Box)
	}
	fmt.Fprintf(&b, `<path class="label-unprintable" fill="#e06c6c" fill-opacity="0.15" fill-rule="evenodd" d="%s%s"/>`,
		path(paper), path(s.Layout.printable()))
	draw(&b, s.Shapes)
	b.WriteString(`</svg>`)
	return b.Bytes()
}

// LabelSVG returns a picture of one label that will be printed, as it looks on the
// cartridge or the case. Labels of different sheets that have the same widest have the
// same scale if they are in containers of the same width: that is the width in
// millimetres for which the container stands.
func (s Sheet) LabelSVG(index int, widest float64) []byte {
	c, box := s.Cells[index-1], s.Layout.box(index)
	name, lines := string(s.Layout.Kind)+" label: ", c.Lines
	if s.Layout.Kind == Insert {
		name = "insert of the case: "
		// Only the front, which comes first: a list of a hundred entries is no name. The
		// back begins with the number again.
		if i := slices.Index(lines, c.Tape); i >= 0 {
			if back := slices.Index(lines[i+1:], c.Tape); back >= 0 {
				lines = lines[:i+1+back]
			}
		}
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="%s %s %s %s" width="%s%%" class="label-single" role="img" aria-label="%s">`,
		number(box.X), number(box.Y), number(box.W), number(box.H), number(100*box.W/widest),
		escape(name+strings.Join(lines, ", ")))
	fmt.Fprintf(&b, `<rect class="label-blank" x="%s" y="%s" width="%s" height="%s" fill="#fbfaf7"/>`, number(box.X), number(box.Y), number(box.W), number(box.H))
	s.Layout.folds(&b, box)
	draw(&b, s.Shapes[c.from:c.to])
	b.WriteString(`</svg>`)
	return b.Bytes()
}

// draw writes what the printer prints.
func draw(b *bytes.Buffer, shapes []Shape) {
	b.WriteString(`<g class="label-print" fill="#000">`)
	for _, shape := range shapes {
		switch shape := shape.(type) {
		case Area:
			b.WriteString(`<path d="`)
			for _, r := range shape {
				b.WriteString(path(r))
			}
			b.WriteString(`"/>`)
		case Band:
			fmt.Fprintf(b, `<path class="label-band" fill="%s" d="%s"/>`, shape.Colour.Hex(), path(shape.Rect))
		case Text:
			font, more := fonts[shape.Font], ""
			if shape.White {
				more = ` fill="#fff"`
			}
			if shape.Turn != 0 {
				more += fmt.Sprintf(` transform="rotate(%d %s %s)"`, shape.Turn, number(shape.X), number(shape.Y))
			}
			// One x for each character, so that the browser adds no kerning.
			fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-weight="%d" font-size="%s"%s>%s</text>`,
				strings.Join(shape.positions(), " "), number(shape.Y), font.family, font.weight, number(shape.Size), more, escape(shape.Text))
		}
	}
	b.WriteString(`</g>`)
}

// positions returns where each character starts, as the PDF places them.
func (t Text) positions() []string {
	var all []string
	x := t.X
	for _, r := range t.Text {
		all = append(all, number(x))
		w, _ := t.Font.advance(r)
		x += w * t.Size
	}
	return all
}

// description says what the picture shows to people who cannot see it.
func description(s Sheet) string {
	var tapes []string
	for _, c := range s.Cells {
		if c.State == Now {
			tapes = append(tapes, c.Tape)
		}
	}
	text := fmt.Sprintf("A4 sheet with %d %s labels", len(s.Cells), s.Layout.Kind)
	if s.Layout.Kind == Insert {
		text = "A4 sheet on its side with the insert of a case"
	}
	if len(tapes) > 0 {
		text += ", printed now: " + strings.Join(tapes, ", ")
	}
	return text
}

// folds shows where an insert is folded, which is not printed on it.
func (l Layout) folds(b *bytes.Buffer, box Rect) {
	if l.Kind != Insert {
		return
	}
	_, spine, _ := l.panels(box)
	for _, x := range []float64{spine.X, spine.right()} {
		fmt.Fprintf(b, `<path class="label-fold" fill="none" stroke="#a9a49a" stroke-width="0.3" stroke-dasharray="1.5 1" d="M%s %sv%s"/>`,
			number(x), number(box.Y), number(box.H))
	}
}

// path returns a closed rectangle.
func path(r Rect) string {
	return fmt.Sprintf("M%s %sh%sv%sh%sz", number(r.X), number(r.Y), number(r.W), number(r.H), number(-r.W))
}

// number formats millimetres with a tenth of a micrometre.
func number(mm float64) string {
	return strconv.FormatFloat(math.Round(mm*1e4)/1e4, 'f', -1, 64)
}

func escape(text string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(text)) // a strings.Builder never fails
	return b.String()
}
