package label

import (
	"bytes"
	"cmp"
	"compress/zlib"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// drawn is what a file draws, in millimetres from the top left corner.
type drawn struct {
	rects []Rect
	texts []Text
	hex   []string // the glyphs of each text, only in a PDF
	// The colours of the rectangles and of the texts, such as "#a23c7a".
	fills, inks []string
}

const black, white = "#000000", "#ffffff"

func numbers(t *testing.T, fields ...string) []float64 {
	t.Helper()
	var all []float64
	for _, f := range fields {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, v)
	}
	return all
}

var (
	pageContent = regexp.MustCompile(`/Filter/FlateDecode/Length \d+\n>>\nstream\n`)
	mediaBox    = regexp.MustCompile(`/MediaBox \[ 0 0 (\S+) (\S+) \]`)
	svgRect     = regexp.MustCompile(`M(\S+) (\S+)h([0-9.]+)v([0-9.]+)h-([0-9.]+)z`)
)

// pageBoxes returns the width and the height of each page, which are those of the whole
// document for a page without its own.
func pageBoxes(pdf []byte) (boxes [][2]string) {
	parts := bytes.Split(pdf, []byte("/Type /Page\n"))
	whole := mediaBox.FindSubmatch(pdf[bytes.Index(pdf, []byte("/Type /Pages")):])
	for _, part := range parts[1:] {
		page, _, _ := bytes.Cut(part, []byte("endobj"))
		box := mediaBox.FindSubmatch(page)
		if box == nil {
			box = whole
		}
		boxes = append(boxes, [2]string{string(box[1]), string(box[2])})
	}
	return boxes
}

// readPDF returns what each page of a PDF draws.
func readPDF(t *testing.T, pdf []byte) []drawn {
	t.Helper()
	var pages []drawn
	boxes := pageBoxes(pdf)
	for i, at := range pageContent.FindAllIndex(pdf, -1) {
		r, err := zlib.NewReader(bytes.NewReader(pdf[at[1]:]))
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		height := numbers(t, boxes[i][1])[0] // the origin of a PDF is at the bottom
		var d drawn
		unturned := []float64{1, 0, 0, 1, 0, 0}
		matrix := unturned
		text, colour := Text{}, black // with which every page begins
		var before []string
		for line := range strings.Lines(string(content)) {
			f := append(before, strings.Fields(line)...)
			if before = nil; len(line) > 1 && strings.Trim(f[len(f)-1], "-.0123456789") == "" {
				before = f // the numbers of a matrix are on several lines
				continue
			}
			switch {
			case f[len(f)-1] == "TD":
				v := numbers(t, f[0], f[1])
				text.X, text.Y = v[0]*point, (height-v[1])*point
			case len(f) > 2 && f[2] == "Tf":
				text.Size = numbers(t, f[1])[0] * point
			case f[len(f)-1] == "cm":
				m, o := numbers(t, f[:6]...), matrix
				matrix = []float64{
					m[0]*o[0] + m[1]*o[2], m[0]*o[1] + m[1]*o[3], m[2]*o[0] + m[3]*o[2], m[2]*o[1] + m[3]*o[3],
					m[4]*o[0] + m[5]*o[2] + o[4], m[4]*o[1] + m[5]*o[3] + o[5],
				}
			case f[0] == "Q":
				matrix = unturned
			case f[len(f)-1] == "TJ":
				// Where the text begins on the paper, and in which direction it goes.
				turned, m := text, matrix
				x, y := text.X/point, height-text.Y/point
				turned.X, turned.Y = (m[0]*x+m[2]*y+m[4])*point, (height-m[1]*x-m[3]*y-m[5])*point
				turned.Turn = Turn(math.Round(-math.Atan2(m[1], m[0]) * 180 / math.Pi))
				d.texts = append(d.texts, turned)
				d.hex = append(d.hex, strings.Trim(f[0], "[<>]"))
				d.inks = append(d.inks, colour)
			case f[len(f)-1] == "g":
				colour = hexOf(numbers(t, f[0], f[0], f[0]))
			case f[len(f)-1] == "rg":
				colour = hexOf(numbers(t, f[:3]...))
			case len(f) > 4 && f[4] == "re":
				v := numbers(t, f[:4]...)
				d.rects = append(d.rects, Rect{v[0] * point, (height - v[1] - v[3]) * point, v[2] * point, v[3] * point})
				d.fills = append(d.fills, colour)
			case strings.Contains(" BT ET q ", " "+f[0]+" "):
			default:
				t.Fatalf("an operator that the test does not know: %s", line)
			}
		}
		pages = append(pages, d)
	}
	return pages
}

// hexOf writes red, green and blue from 0 to 1 as SVG does.
func hexOf(v []float64) string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(v[0]*255)), int(math.Round(v[1]*255)), int(math.Round(v[2]*255)))
}

// readSVG returns what the group with the print draws.
func readSVG(t *testing.T, svg []byte) drawn {
	t.Helper()
	var root struct {
		Groups []struct {
			Class string `xml:"class,attr"`
			Fill  string `xml:"fill,attr"`
			Shape []struct {
				XMLName xml.Name
				D       string `xml:"d,attr"`
				Fill    string `xml:"fill,attr"`
				X       string `xml:"x,attr"`
				Y       string `xml:"y,attr"`
				Family  string `xml:"font-family,attr"`
				Weight  int    `xml:"font-weight,attr"`
				Size    string `xml:"font-size,attr"`
				Turn    string `xml:"transform,attr"`
				Text    string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"g"`
	}
	if err := xml.Unmarshal(svg, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Groups) != 1 || root.Groups[0].Class != "label-print" {
		t.Fatalf("groups: %v", root.Groups)
	}
	var d drawn
	long := map[string]string{"#000": black, "#fff": white}
	for _, s := range root.Groups[0].Shape {
		colour := cmp.Or(s.Fill, root.Groups[0].Fill)
		colour = cmp.Or(long[colour], colour)
		if s.XMLName.Local == "path" {
			found := svgRect.FindAllStringSubmatch(s.D, -1)
			if len(found) != strings.Count(s.D, "M") {
				t.Fatalf("a path has something else than rectangles: %s", s.D)
			}
			for _, m := range found {
				v := numbers(t, m[1:]...)
				d.rects = append(d.rects, Rect{v[0], v[1], v[2], v[3]})
				d.fills = append(d.fills, colour)
			}
			continue
		}
		x := strings.Fields(s.X)
		if len(x) != len([]rune(s.Text)) {
			t.Errorf("%q has %d places for its characters", s.Text, len(x))
		}
		text := Text{X: numbers(t, x[0])[0], Y: numbers(t, s.Y)[0], Size: numbers(t, s.Size)[0], Text: s.Text}
		if s.Turn != "" {
			var x, y float64
			if _, err := fmt.Sscanf(s.Turn, "rotate(%d %f %f)", &text.Turn, &x, &y); err != nil || x != text.X || y != text.Y {
				t.Errorf("%q at %v, %v is turned with %s, %v", s.Text, text.X, text.Y, s.Turn, err)
			}
		}
		for f, font := range fonts {
			if font.family == s.Family && font.weight == s.Weight {
				text.Font = Font(f)
			}
		}
		// The last character starts where the widths in the PDF put it.
		runes := []rune(s.Text)
		if want := text.X + text.Font.width(string(runes[:len(runes)-1]), text.Size); math.Abs(numbers(t, x[len(x)-1])[0]-want) > 0.005 {
			t.Errorf("the last character of %q is at %s, want %v", s.Text, x[len(x)-1], want)
		}
		d.texts = append(d.texts, text)
		d.inks = append(d.inks, colour)
	}
	return d
}

// SVG and PDF must both draw exactly the shapes of the sheet, in this order and in
// these colours. After a label in a colour comes one without.
func TestSVGAndPDFDrawTheSameShapes(t *testing.T) {
	t.Parallel()
	var all []Sheet
	for name, l := range layouts {
		test, err := l.TestSheet()
		if err != nil {
			t.Fatal(name, err)
		}
		all = append(append(all, sheets(t, l, retro, second, blank, long)...), test)
		if l.Kind == Insert {
			all = append(all, sheets(t, l, insertLabels...)...)
		}
	}
	pdf, err := PDF(all...)
	if err != nil {
		t.Fatal(err)
	}
	pages := readPDF(t, pdf)
	if len(pages) != len(all) {
		t.Fatalf("%d pages for %d sheets", len(pages), len(all))
	}
	for i, sheet := range all {
		var rects []Rect
		var texts []Text
		var fills, inks []string
		for _, s := range sheet.Shapes {
			switch s := s.(type) {
			case Area:
				rects = append(rects, s...)
				fills = append(fills, slices.Repeat([]string{black}, len(s))...)
			case Band:
				rects = append(rects, s.Rect)
				fills = append(fills, s.Colour.Hex())
			case Text:
				texts = append(texts, s)
				inks = append(inks, map[bool]string{false: black, true: white}[s.White])
			}
		}
		for name, d := range map[string]drawn{"SVG": readSVG(t, sheet.SVG()), "PDF": pages[i]} {
			if len(d.rects) != len(rects) || len(d.texts) != len(texts) || len(texts) == 0 {
				t.Fatalf("%s: %d rectangles and %d texts, want %d and %d", name, len(d.rects), len(d.texts), len(rects), len(texts))
			}
			if !slices.Equal(d.fills, fills) || !slices.Equal(d.inks, inks) {
				t.Fatalf("%s: the colours are %v and %v, want %v and %v", name, d.fills, d.inks, fills, inks)
			}
			// The PDF has two decimals of a point, which is 0.0035 mm.
			same := func(a, b float64) bool { return math.Abs(a-b) < 0.006 }
			for j, want := range rects {
				if got := d.rects[j]; !same(got.X, want.X) || !same(got.Y, want.Y) || !same(got.W, want.W) || !same(got.H, want.H) {
					t.Fatalf("%s: rectangle %d is %v, want %v", name, j, got, want)
				}
			}
			for j, want := range texts {
				got := d.texts[j]
				if !same(got.X, want.X) || !same(got.Y, want.Y) || !same(got.Size, want.Size) || got.Turn != want.Turn {
					t.Fatalf("%s: text %d is %v, want %v", name, j, got, want)
				}
				if name == "SVG" && (got.Text != want.Text || got.Font != want.Font) {
					t.Fatalf("SVG: text %d is %v, want %v", j, got, want)
				}
				if name == "PDF" && d.hex[j] != glyphs(t, want) {
					t.Fatalf("PDF: text %d has the glyphs %s, want those of %v", j, d.hex[j], want)
				}
			}
		}
	}
}

// glyphs returns the glyphs of a text as they are in a PDF.
func glyphs(t *testing.T, text Text) string {
	t.Helper()
	var b strings.Builder
	for _, r := range text.Text {
		glyph, err := parsed()[text.Font].CharCodeToGlyphIndex(r)
		if err != nil || glyph == 0 {
			t.Fatalf("the font has no %q", r)
		}
		fmt.Fprintf(&b, "%04X", glyph)
	}
	return b.String()
}

func TestPDFPage(t *testing.T) {
	t.Parallel()
	sheet := Sheet{Layout: Default(Case), Shapes: []Shape{Area{{X: 25.4, Y: 50.8, W: 12.7, H: 2.54}}}}
	pdf, err := PDF(sheet)
	if err != nil {
		t.Fatal(err)
	}
	box := mediaBox.FindSubmatch(pdf)
	if box == nil || string(box[1]) != "595.28" || string(box[2]) != "841.89" {
		t.Errorf("the page is %q, want A4: 210 × 297 mm are 595.28 × 841.89 points", box)
	}
	// One inch from the left and two from the top, in points from the bottom.
	content := pdf[pageContent.FindIndex(pdf)[1]:]
	r, err := zlib.NewReader(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := "72.00 690.69 36.00 7.20 re f"; !strings.Contains(string(stream), want) {
		t.Errorf("the page draws %q, want %q", stream, want)
	}
	if bytes.Contains(pdf, []byte("/FontFile2")) {
		t.Error("a page without text has a font")
	}
}

func TestPDFIsDeterministic(t *testing.T) {
	t.Parallel()
	var first []byte
	for range 5 {
		pdf, err := PDF(sheets(t, Default(Case), retro, second, long)...)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = pdf
		} else if !bytes.Equal(first, pdf) {
			t.Fatal("the same sheets give another PDF")
		}
	}
	if bytes.Contains(first, []byte("CreationDate")) {
		t.Error("the PDF has a date")
	}
	// Only the letters that the labels use are in the file, not 1.1 MB of fonts.
	if n := bytes.Count(first, []byte("/FontFile2")); n != 3 || len(first) > 100_000 {
		t.Errorf("the PDF has %d fonts and %d bytes", n, len(first))
	}
}

// The preview is shown in a page whose policy allows no inline styles or scripts,
// and names come from the user.
func TestSVGIsSafe(t *testing.T) {
	t.Parallel()
	label := retro
	label.Collection = `<b>"a"&'b'` // short enough to stay whole
	svg := string(sheets(t, Default(Case), label)[0].SVG())
	if strings.Contains(svg, "<b>") || !strings.Contains(svg, "&lt;b&gt;") {
		t.Error("the name is not escaped")
	}
	d := xml.NewDecoder(strings.NewReader(svg))
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		e, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if !strings.Contains(" svg g rect path text ", " "+e.Name.Local+" ") {
			t.Errorf("the element <%s> is not expected", e.Name.Local)
		}
		for _, a := range e.Attr {
			if a.Name.Local == "style" || a.Name.Local == "href" || strings.HasPrefix(a.Name.Local, "on") {
				t.Errorf("<%s> has the attribute %s", e.Name.Local, a.Name.Local)
			}
		}
	}
}

func TestSVGShowsTheStates(t *testing.T) {
	t.Parallel()
	svg := string(sheets(t, with(Case, func(l *Layout) { l.NextFree = 3 }), retro, second)[0].SVG())
	for class, want := range map[string]int{"label-used": 2, "label-now": 2, "label-free": 4, "label-unprintable": 1} {
		if got := strings.Count(svg, `class="`+class+`"`); got != want {
			t.Errorf("%d elements with the class %s, want %d", got, class, want)
		}
	}
	if !strings.Contains(svg, `viewBox="0 0 210 297"`) || !strings.Contains(svg, "printed now: T007, T101") {
		t.Error("the size of the sheet or its description is wrong")
	}
}

// The picture of one label must show what the sheet has there, and nothing of its
// neighbours.
func TestLabelSVG(t *testing.T) {
	t.Parallel()
	layout := with(Case, func(l *Layout) { l.NextFree, l.ShiftX, l.ShiftY = 2, 0.5, -0.5 })
	sheet := sheets(t, layout, second, retro)[0]
	svg := string(sheet.LabelSVG(3, 198.2))
	// The label is at 4.65 and 80.8 mm, and the picture moves with what is printed.
	for _, want := range []string{`viewBox="5.15 80.3 99.1 67.7"`, `width="50%"`, `aria-label="case label: Retro Games, T007, Vol. 1 · LTO-5, 1,832 items · 2026"`} {
		if !strings.Contains(svg, want) {
			t.Errorf("there is no %s in %.300s", want, svg)
		}
	}
	if strings.Contains(svg, "PS5") || strings.Contains(svg, "label-used") {
		t.Error("the picture has more than the one label")
	}
	_, printed, _ := strings.Cut(svg, `<g class="label-print"`)
	printed = strings.TrimSuffix(printed, "</svg>")
	for part := range strings.SplitSeq(strings.TrimSuffix(strings.TrimPrefix(printed, ` fill="#000">`), "</g>"), "/>") {
		if !strings.Contains(string(sheet.SVG()), part) {
			t.Errorf("the sheet does not have %.200s", part)
		}
	}
}
