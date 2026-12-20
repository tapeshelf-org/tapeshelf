// Package label lays out the labels for cartridges and cases on A4 sheets, and the
// paper insert that goes around a case; see insert.go.
//
// Layout.Sheets turns labels into sheets. A Sheet has one list of shapes, in
// millimetres from the top left corner of the paper, and both SVG and PDF draw
// exactly this list. Neither of them measures, shortens or moves anything, so the
// preview and the print cannot differ. The layout also sets the place of every
// character, because a browser spaces text differently than a PDF viewer.
//
// The barcode follows the "IBM LTO Ultrium Cartridge Label Specification", part
// number 19P0034, EC N99211B of September 2025; see code39.go.
// https://www.ibm.com/support/pages/ibm-lto-ultrium-cartridge-label-specification
package label

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// A4 in millimetres. A sheet with an insert lies on its side.
const (
	SheetWidth  = 210.0
	SheetHeight = 297.0
)

// PrinterMargin is the strip along each edge of the paper in which nothing is
// placed. Common laser printers cannot print in the outer sixth of an inch,
// which is 4.23 mm.
const PrinterMargin = 4.3

// Limits for the size of a label in millimetres. A label outside the recess of
// the cartridge can catch in the drive, so the maximum is the size of the recess.
const (
	maxCartridgeWidth  = 79.0
	maxCartridgeHeight = 17.0
	minCartridgeWidth  = 50.0
	minCartridgeHeight = 12.0
	minCaseWidth       = 60.0
	minCaseHeight      = 40.0
	minBarcodeWidth    = 68.0
	maxShift           = 10.0
)

// tolerance forgives the rounding of sizes that people add up, in millimetres.
const tolerance = 0.01

// Kind says what a label is stuck to.
type Kind string

const (
	Cartridge Kind = "cartridge"
	Case      Kind = "case" // a sticker
	// Insert is the sheet of paper around a case, with its back, spine and front. It and
	// Case are two forms for the same place.
	Insert Kind = "insert"
	// OldTape goes on a cartridge next to its label. It says that another tape has taken the place of
	// this one, and what this one is now.
	OldTape Kind = "old_tape"
)

// HasQR says whether labels of this kind have a QR code with the address of their tape. Those of
// cartridges and old tapes have none, also if Label.URL is set.
func (k Kind) HasQR() bool { return k == Case || k == Insert }

// Layout describes the sheets with labels that the user has bought, and the
// printer. All lengths are in millimetres.
type Layout struct {
	Kind          Kind
	Width, Height float64 // of one label
	Columns, Rows int
	Top, Left     float64 // from the edge of the paper to the first label
	GapX, GapY    float64 // between two labels
	// ShiftX and ShiftY move everything that is printed to the right and down,
	// for a printer that does not hit the labels.
	ShiftX, ShiftY float64
	// Barcode adds the code that a tape library reads. Only for cartridges.
	Barcode bool
	// NextFree is the first label of the first sheet that is not used yet. Labels
	// count from 1, row by row.
	NextFree int
	// Spine is the width of the spine of an insert. The back and the front share the rest.
	Spine float64
	// SpineUp turns the text on the spine, so that it reads from the bottom to the top.
	SpineUp bool
	// Version counts the changes of a layout that is stored. It has no effect here.
	Version int64
}

// Default returns the layout of the most common sheets: 70 × 16.9 mm, 51 per
// sheet, for cartridges and old tapes, and 99.1 × 67.7 mm, 8 per sheet, for cases. The insert is that of
// the case of an HPE LTO-5 cartridge, as somebody has measured it with a tape measure.
func Default(kind Kind) Layout {
	switch kind {
	case Case:
		return Layout{Kind: Case, Width: 99.1, Height: 67.7, Columns: 2, Rows: 4, Top: 13.1, Left: 4.65, GapX: 2.5, NextFree: 1}
	case Insert:
		return Layout{Kind: Insert, Width: 225, Height: 108, Spine: 22}.Centred()
	}
	return Layout{Kind: kind, Width: 70, Height: 16.9, Columns: 3, Rows: 17, Top: 4.85, NextFree: 1}
}

// PerSheet is the number of labels on a sheet.
func (l Layout) PerSheet() int { return l.Columns * l.Rows }

// After returns NextFree for the time after n more labels have been printed.
func (l Layout) After(n int) int { return (l.NextFree-1+n)%l.PerSheet() + 1 }

// Validate returns a *fault.Error when labels of this layout would not work. The
// error names the field as the API does, such as "width_mm".
func (l Layout) Validate() error {
	minWidth, minHeight, maxWidth, maxHeight := minCartridgeWidth, minCartridgeHeight, maxCartridgeWidth, maxCartridgeHeight
	switch l.Kind {
	case Cartridge, OldTape:
	case Case:
		minWidth, minHeight, maxWidth, maxHeight = minCaseWidth, minCaseHeight, SheetWidth, SheetHeight
	case Insert:
		return l.validateInsert()
	default:
		return fault.Invalid("kind", `must be "cartridge", "case", "insert" or "old_tape".`)
	}
	if l.Spine != 0 || l.SpineUp {
		return fault.Invalid("spine_mm", "is only for an insert.")
	}
	for _, f := range []struct {
		name            string
		value, min, max float64
	}{
		{"width_mm", l.Width, minWidth, maxWidth},
		{"height_mm", l.Height, minHeight, maxHeight},
		{"top_mm", l.Top, 0, SheetHeight},
		{"left_mm", l.Left, 0, SheetWidth},
		{"gap_x_mm", l.GapX, 0, SheetWidth},
		{"gap_y_mm", l.GapY, 0, SheetHeight},
		{"shift_x_mm", l.ShiftX, -maxShift, maxShift},
		{"shift_y_mm", l.ShiftY, -maxShift, maxShift},
	} {
		if !(f.value >= f.min && f.value <= f.max) { // also refuses NaN
			return fault.Invalid(f.name, fmt.Sprintf("must be between %g and %g mm for a %s label.", f.min, f.max, l.Kind))
		}
	}
	// No sheet has more than this, because a label is at least 50 × 12 mm.
	if l.Columns < 1 || l.Columns > 4 {
		return fault.Invalid("columns", "must be between 1 and 4.")
	}
	if l.Rows < 1 || l.Rows > 24 {
		return fault.Invalid("rows", "must be between 1 and 24.")
	}
	last := l.cell(l.PerSheet())
	if last.X+last.W > SheetWidth+tolerance {
		return fault.Invalid("columns", fmt.Sprintf("do not fit: the labels, gaps and left margin need %.1f mm, and A4 is %g mm wide.", last.X+last.W, SheetWidth))
	}
	if last.Y+last.H > SheetHeight+tolerance {
		return fault.Invalid("rows", fmt.Sprintf("do not fit: the labels, gaps and top margin need %.1f mm, and A4 is %g mm high.", last.Y+last.H, SheetHeight))
	}
	if l.NextFree < 1 || l.NextFree > l.PerSheet() {
		return fault.Invalid("next_free", fmt.Sprintf("must be between 1 and %d.", l.PerSheet()))
	}
	if l.Barcode {
		return l.validateBarcode()
	}
	return nil
}

func (l Layout) validateBarcode() error {
	if l.Kind != Cartridge {
		return fault.Invalid("barcode", "is only for cartridge labels.")
	}
	if l.Width < minBarcodeWidth {
		return fault.Invalid("barcode", fmt.Sprintf("needs a label that is at least %g mm wide.", minBarcodeWidth))
	}
	// The printer cannot print at the edge of the paper, so the labels there have
	// less room. The first and the last label touch all four edges.
	for _, position := range []int{1, l.PerSheet()} {
		if _, _, ok := barcodeRows(l.box(position)); !ok {
			return fault.Invalid("barcode", fmt.Sprintf("does not fit on label %d of the sheet. It needs %.1f × %.1f mm that the printer can reach.",
				position, code39Width*dot, barcodeHeight))
		}
	}
	return nil
}

// Label is the content of one label. Only Number is required: a blank tape has
// no collection yet.
type Label struct {
	Number string // "T007"
	// Barcode is the VOLSER, such as "T00007L5". A layout with a barcode needs it.
	Barcode    string
	Generation tape.Generation
	Collection string
	// Colour is that of the collection. One never comes without the other.
	Colour Colour
	Volume int // 0 if it has none
	// CopyNumber is 2 for the second copy, whose original is CopyOf. An original
	// has none of the two.
	CopyNumber int
	CopyOf     string // "T001", or "" if there is no original any more
	// Contents says in a few words what is on the tape. Only for cases and inserts.
	Contents string
	// Inside is for inserts, which have room for more.
	Inside Inside
	// Main is the tape that has taken the place of this one, and MainName its name, such as "PS5 Vol.
	// 1–3". Retired says that nobody needs this one any more. Only for old tapes.
	Main, MainName string
	Retired        bool
	// URL is the address in the QR code. Not for cartridges; without it there is no
	// code.
	URL string
}

// A tape number has at most two letters and six characters. A few more do no
// harm, but the number is never shortened, so there must be a limit.
var (
	validNumber = regexp.MustCompile(`^[A-Z0-9-]{1,8}$`)
	validVolser = regexp.MustCompile(`^[A-Z0-9]{8}$`)
)

func (l Label) check(layout Layout) error {
	if !validNumber.MatchString(l.Number) {
		return fmt.Errorf("label: %q is not the number of a tape", l.Number)
	}
	if l.CopyOf != "" && !validNumber.MatchString(l.CopyOf) {
		return fmt.Errorf("label %s: %q is not the number of a tape", l.Number, l.CopyOf)
	}
	if layout.Kind == OldTape && !validNumber.MatchString(l.Main) {
		return fmt.Errorf("label %s: %q is not the number of the tape that has taken its place", l.Number, l.Main)
	}
	if (l.Colour == "") != (l.Collection == "") || l.Colour != "" && !slices.Contains(Colours(), l.Colour) {
		return fmt.Errorf("label %s: the colour %q does not go with the collection %q", l.Number, l.Colour, l.Collection)
	}
	if layout.Barcode && !validVolser.MatchString(l.Barcode) {
		return fmt.Errorf("label %s: the barcode %q does not have eight capital letters and digits", l.Number, l.Barcode)
	}
	return nil
}

// CellState says what happens to a label of a sheet.
type CellState string

const (
	Used CellState = "used" // printed earlier, or peeled off
	Now  CellState = "now"  // will be printed
	Free CellState = "free"
)

// Cell is one label of a sheet.
type Cell struct {
	Index int // from 1, row by row
	State CellState
	Box   Rect     // where the label is on the paper
	Tape  string   // the number, if State is Now
	Lines []string // the text as it is printed, if State is Now
	URL   string   // the address in the QR code, if there is one
	// What is printed on it is Sheet.Shapes[from:to].
	from, to int
}

// Sheet is one sheet of paper.
type Sheet struct {
	Layout Layout
	Cells  []Cell
	// Shapes is everything that is printed. SVG and PDF draw only this; what the
	// preview shows in addition comes from Cells.
	Shapes []Shape
}

// Shape is an Area, a Band or a Text.
type Shape interface{ shape() }

// Area is the union of rectangles, which may overlap. A renderer fills it as one
// shape, so that no light seams appear between the modules of a QR code. It is
// always black, because every code is an Area and scanners look with red light, in
// which orange and red are as bright as the paper.
type Area []Rect

// Band is a rectangle in the colour of a collection.
type Band struct {
	Rect
	Colour Colour
}

// Text is one line of text, black or White.
type Text struct {
	X, Y float64 // the start of the baseline
	Size float64 // the em size in millimetres
	Font Font
	Text string
	// White is for text on a Band. Numbers are always black.
	White bool
	// Turn is for the spine of an insert. The text turns around its start.
	Turn Turn
}

// Turn is how far a text is turned, in degrees clockwise.
type Turn int

const (
	Down Turn = 90  // it reads from the top to the bottom
	Up   Turn = -90 // it reads from the bottom to the top
)

func (Area) shape() {}
func (Band) shape() {}
func (Text) shape() {}

// Rect is a rectangle in millimetres from the top left corner of the paper.
type Rect struct{ X, Y, W, H float64 }

func (r Rect) right() float64  { return r.X + r.W }
func (r Rect) bottom() float64 { return r.Y + r.H }

// inset makes r smaller by x on the left and right and by y above and below.
func (r Rect) inset(x, y float64) Rect { return Rect{r.X + x, r.Y + y, r.W - 2*x, r.H - 2*y} }

// within returns the part of r that is in s, which may have no area.
func (r Rect) within(s Rect) Rect {
	x, y := max(r.X, s.X), max(r.Y, s.Y)
	return Rect{x, y, max(0, min(r.right(), s.right())-x), max(0, min(r.bottom(), s.bottom())-y)}
}

// paper is the whole sheet.
func (l Layout) paper() Rect {
	if l.Kind == Insert {
		return Rect{0, 0, SheetHeight, SheetWidth}
	}
	return Rect{0, 0, SheetWidth, SheetHeight}
}

// printable is the part of the paper that the printer reaches.
func (l Layout) printable() Rect { return l.paper().inset(PrinterMargin, PrinterMargin) }

// printable is that of a sheet with labels.
var printable = Layout{}.printable()

// Thousands writes 1832 as "1,832".
func Thousands[N int | int64](n N) string {
	text := strconv.FormatInt(int64(n), 10)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}
