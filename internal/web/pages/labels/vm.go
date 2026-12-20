package labels

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label/printing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// PageVM is the whole page.
type PageVM struct {
	Shell layout.ShellVM
	// Error is why there is no PDF.
	Error   string
	Preview PreviewVM
	Choice  ChoiceVM
	// The fragments.
	Changed, Cartridge, Case, OldTape templ.Component
}

// PreviewVM is the print as it will be.
type PreviewVM struct {
	Summary string
	Sheets  []KindVM
	Pair    []string // pictures of both labels of the first tape
	// WidePair is for a pair with an insert, which is more than twice as wide as a sticker.
	WidePair bool
	NoQR     bool
}

// KindVM are the sheets for one kind of label.
type KindVM struct {
	Title, About, Place string
	Pictures            []string
	More                string // if there are sheets without a picture
	Wide                bool   // for sheets that lie on their side
	Error               string // in place of the pictures
}

// ChoiceVM is the form with the tapes to print labels for.
type ChoiceVM struct {
	Unprinted, All, NextBlank Option
	Picked                    Option
	Tapes                     []TapeVM // to pick from; nil unless somebody does
	Count                     string
	AskCount                  bool
	Error, ErrorField         string
	Note                      string // why there is nothing to print
	Buttons                   []ButtonVM
}

// Option is an answer to the question which tapes.
type Option struct {
	Value, Title, Note string
	Chosen             bool
}

// TapeVM is a tape that can be picked.
type TapeVM struct {
	Number, About string
	Picked        bool
}

// ButtonVM makes a PDF with the labels of these kinds.
type ButtonVM struct {
	Label, Kinds string
	Primary      bool
}

// maxPictures is the number of sheets of one kind with a picture. The others look the
// same.
const maxPictures = 3

// maxInserts is the same for inserts. They are not the same, but one is a whole sheet, and
// the first one is below in a size that can be read.
const maxInserts = 2

func newPage(c choice, tapes []library.Tape, prints []sheets, unprinted int, next string) PageVM {
	vm := PageVM{Preview: newPreview(prints), Choice: newChoiceForm(c, tapes, prints, unprinted, next)}
	if vm.Choice.Error != "" {
		// It is next to the choice, and once is enough.
		for i := range vm.Preview.Sheets {
			vm.Preview.Sheets[i].Error = ""
		}
	}
	return vm
}

func newPreview(prints []sheets) PreviewVM {
	var vm PreviewVM
	tapes := map[string]bool{}
	for _, p := range prints {
		vm.Sheets = append(vm.Sheets, newKind(p))
		vm.WidePair = vm.WidePair || p.kind == label.Insert
		for _, id := range printed(p.sheets) {
			tapes[id] = true
		}
		for _, s := range p.sheets {
			for _, c := range s.Cells {
				vm.NoQR = vm.NoQR || p.kind != label.Cartridge && c.State == label.Now && c.URL == ""
			}
		}
	}
	if len(tapes) > 0 {
		vm.Summary = countTapes(len(tapes))
	}
	vm.Summary = copy.LabelsFor(vm.Summary)
	vm.Pair = pair(prints)
	return vm
}

func newKind(p sheets) KindVM {
	l := p.layout
	vm := KindVM{
		Title: heading(p.kind),
		About: copy.LabelsSheet(format.Size(l.Width, l.Height), format.Count(l.PerSheet()), format.Count(l.Columns), format.Count(l.Rows)),
	}
	if p.kind == label.Insert {
		vm.Wide = true
		vm.About = copy.LabelsInsertSheet(format.Size(l.Width, l.Height), format.Millimetres(l.Spine))
	}
	if p.err != nil {
		vm.Error = problem(p.err)
		return vm
	}
	shown := maxPictures
	if p.kind == label.Insert {
		shown = maxInserts
	}
	if n := len(p.sheets) - shown; n > 0 {
		vm.More = copy.LabelsMoreSheets(format.CountOf(n, "sheet", "sheets"))
	}
	for _, s := range p.sheets[:min(len(p.sheets), shown)] {
		vm.Pictures = append(vm.Pictures, string(s.SVG()))
	}
	n := len(printed(p.sheets))
	if n == 0 {
		vm.Place = copy.LabelsNoneOfKind
		return vm
	}
	if p.kind == label.Insert {
		vm.Place = copy.LabelsInsertsPlace(format.CountOf(len(p.sheets), "sheet", "sheets"))
		return vm
	}
	first, last := l.NextFree, (l.NextFree+n-2)%l.PerSheet()+1
	vm.Place = copy.LabelsPlace(format.Count(first), format.Count(last))
	if len(p.sheets) > 1 {
		vm.Place = copy.LabelsPlaceOnMany(format.Count(first), format.CountOf(len(p.sheets), "sheet", "sheets"))
	}
	vm.Place += " · " + copy.LabelsLeft(format.Count(l.PerSheet()-last))
	return vm
}

// pair returns the labels of the first tape, in the same scale. Only one of them, if
// the other one is not printed.
func pair(prints []sheets) []string {
	var all []string
	tape, widest := "", 0.0
	for _, p := range prints {
		widest = max(widest, p.layout.Width)
	}
	for _, p := range prints {
		ids := printed(p.sheets)
		if tape == "" && len(ids) > 0 {
			tape = ids[0]
		}
		for _, s := range p.sheets {
			for _, c := range s.Cells {
				if c.State == label.Now && c.Tape == tape {
					all = append(all, string(s.LabelSVG(c.Index, widest)))
				}
			}
		}
	}
	return all
}

func heading(kind label.Kind) string {
	switch kind {
	case label.Case:
		return copy.LabelsCases
	case label.Insert:
		return copy.LabelsInserts
	case label.OldTape:
		return copy.LabelsOldTapes
	}
	return copy.LabelsCartridges
}

func problem(f *fault.Error) string { return copy.LabelsProblem(fieldOf(f), f.Message) }

func countTapes(n int) string { return format.CountOf(n, "tape", "tapes") }

func newChoiceForm(c choice, tapes []library.Tape, prints []sheets, unprinted int, next string) ChoiceVM {
	count := 0
	for _, t := range tapes {
		if t.InUse() {
			count++
		}
	}
	vm := ChoiceVM{
		Unprinted: Option{Value: string(printing.Unprinted), Title: copy.LabelsUnprinted(format.Count(unprinted))},
		All:       Option{Value: string(printing.All), Title: copy.TapesAll},
		Picked:    Option{Value: string(printing.Chosen), Title: copy.LabelsPick},
		NextBlank: Option{Value: string(printing.NextBlank), Title: copy.LabelsNextBlank, Note: copy.LabelsNextFrom(next)},
		Count:     c.Count,
	}
	if count > 1 {
		vm.All.Title = copy.LabelsAllOf(countTapes(count))
	}
	switch c.Select {
	case printing.All:
		vm.All.Chosen = true
	case printing.Chosen:
		vm.Picked.Chosen = true
		vm.Tapes = newTapes(c, tapes)
	case printing.NextBlank:
		vm.NextBlank.Chosen, vm.AskCount = true, true
	default:
		vm.Unprinted.Chosen = true
	}

	vm.Buttons = newButtons(prints)
	if first := prints[0].err; first != nil && !slices.ContainsFunc(prints, func(p sheets) bool { return p.err == nil || p.err.Message != first.Message }) {
		vm.Error, vm.ErrorField = problem(first), fieldOf(first)
	} else if len(vm.Buttons) == 0 {
		vm.Note = copy.LabelsAllPrinted
		if count == 0 {
			vm.Note = copy.LabelsNoTapes
		}
	}
	return vm
}

// newTapes has every tape that may get a label. The number of a destroyed one must not
// get onto another cartridge.
func newTapes(c choice, tapes []library.Tape) []TapeVM {
	var all []TapeVM
	for _, t := range tapes {
		if t.Condition == library.Destroyed {
			continue
		}
		one := TapeVM{Number: t.ID, About: t.Name, Picked: slices.Contains(c.Tapes, t.ID)}
		if !t.LabelPrinted {
			one.About += " · " + copy.LabelsUnlabelled
		}
		all = append(all, one)
	}
	return all
}

func newButtons(prints []sheets) []ButtonVM {
	type some struct {
		kind   label.Kind
		tapes  []string
		button string // the name of the button next to the one for both
		noun   string // how many labels
	}
	var all []some
	var old *ButtonVM // stickers for old tapes have a button of their own
	for _, p := range prints {
		if tapes := printed(p.sheets); len(tapes) > 0 {
			one := some{p.kind, tapes, copy.LabelsOnlyCartridges, format.CountOf(len(tapes), "cartridge label", "cartridge labels")}
			switch p.kind {
			case label.Case:
				one.button, one.noun = copy.LabelsOnlyCases, format.CountOf(len(tapes), "case label", "case labels")
			case label.Insert:
				one.button, one.noun = copy.LabelsOnlyInserts, format.CountOf(len(tapes), "insert", "inserts")
			case label.OldTape:
				old = &ButtonVM{Label: copy.LabelsPDFPairs(format.CountOf(len(tapes), "old tape sticker", "old tape stickers")), Kinds: string(p.kind)}
				continue
			}
			all = append(all, one)
		}
	}
	var buttons []ButtonVM
	switch len(all) {
	case 0:
	case 1:
		buttons = []ButtonVM{{Label: copy.LabelsPDFPairs(all[0].noun), Kinds: string(all[0].kind), Primary: true}}
	default:
		both := ButtonVM{Label: copy.LabelsPDFBoth(all[0].noun, all[1].noun), Kinds: string(all[0].kind) + " " + string(all[1].kind), Primary: true}
		if slices.Equal(all[0].tapes, all[1].tapes) {
			both.Label = copy.LabelsPDFPairs(format.CountOf(len(all[0].tapes), "pair", "pairs"))
		}
		buttons = []ButtonVM{both, {Label: all[0].button, Kinds: string(all[0].kind)}, {Label: all[1].button, Kinds: string(all[1].kind)}}
	}
	if old != nil {
		old.Primary = len(buttons) == 0
		buttons = append(buttons, *old)
	}
	return buttons
}

// LayoutVM is the form with the sheets of one kind. Its values are texts, because it
// also comes back with what somebody has typed.
type LayoutVM struct {
	ID, Title, URL string
	Fragment       string   // which a change replaces
	Forms          []Option // only for a case: a sticker or an insert
	Notes          []string
	StockLabel     string
	Stocks         []StockVM
	Stock          string // the chosen one
	StockBefore    string // the one that the sizes in the form belong to
	Version        string
	Rows           [][]FieldVM
	Used           string
	HasBarcode     bool
	Barcode        bool
	BarcodeError   string
	HasSpine       bool
	SpineUp        bool
}

// StockVM is a kind of sheet to choose.
type StockVM struct {
	ID, Value, Text string
	Chosen          bool
}

// FieldVM is a field with a number.
type FieldVM struct {
	ID, Name, Label, Value string
	Length                 bool // in millimetres
	Alone                  bool // in its row, next to LayoutVM.Used
	Error                  string
}

const custom = "custom"

// fieldRows are the numbers of a layout, as they are in the form. The names are those
// of the API, which the errors have too.
var fieldRows = [][]string{
	{"width_mm", "height_mm", "columns", "rows"},
	{"top_mm", "left_mm", "gap_x_mm", "gap_y_mm"},
	{"shift_x_mm", "shift_y_mm"},
	{"next_free"},
}

// insertRows are the numbers of an insert. Everything else follows from them.
var insertRows = [][]string{{"width_mm", "height_mm", "spine_mm"}, {"shift_x_mm", "shift_y_mm"}}

func rowsOf(kind label.Kind) [][]string {
	if kind == label.Insert {
		return insertRows
	}
	return fieldRows
}

// layoutFields are the fields that can have an error next to them.
var layoutFields = func() map[string]bool {
	all := map[string]bool{"barcode": true}
	for _, row := range slices.Concat(fieldRows, insertRows) {
		for _, name := range row {
			all[name] = true
		}
	}
	return all
}()

// lengths are the fields of l that have a length.
func lengths(l *label.Layout) map[string]*float64 {
	return map[string]*float64{
		"width_mm": &l.Width, "height_mm": &l.Height, "top_mm": &l.Top, "left_mm": &l.Left,
		"gap_x_mm": &l.GapX, "gap_y_mm": &l.GapY, "shift_x_mm": &l.ShiftX, "shift_y_mm": &l.ShiftY, "spine_mm": &l.Spine,
	}
}

// numbers are the fields of l that count something.
func numbers(l *label.Layout) map[string]*int {
	return map[string]*int{"columns": &l.Columns, "rows": &l.Rows, "next_free": &l.NextFree}
}

// newLayoutForm returns the form for the stored sheets.
func newLayoutForm(l label.Layout) LayoutVM {
	values := url.Values{"stock": {stockOf(l)}, "stock_before": {stockOf(l)}, "version": {strconv.FormatInt(l.Version, 10)}}
	for name, v := range lengths(&l) {
		values.Set(name, format.Millimetres(*v))
	}
	values.Set("shift_x_mm", format.Shift(l.ShiftX))
	values.Set("shift_y_mm", format.Shift(l.ShiftY))
	for name, v := range numbers(&l) {
		values.Set(name, strconv.Itoa(*v))
	}
	if l.Barcode {
		values.Set("barcode", "on")
	}
	if l.SpineUp {
		values.Set("spine_up", "on")
	}
	vm := typedLayoutForm(l.Kind, values, "", "")
	if l.NextFree > 1 {
		vm.Used = copy.LabelsUsedBefore(format.Count(l.NextFree - 1))
	}
	return vm
}

// typedLayoutForm returns the form with what somebody has typed, and a message next to
// one field.
func typedLayoutForm(kind label.Kind, values url.Values, field, message string) LayoutVM {
	id := "labels-" + strings.ReplaceAll(string(kind), "_", "-") // the name of a fragment has no "_"
	vm := LayoutVM{
		ID: id, Fragment: layoutIDs[kind], Title: heading(kind), URL: routes.LabelLayout(string(kind)), Version: values.Get("version"), StockLabel: copy.LabelsStock,
		Stock: cmp.Or(values.Get("stock"), custom), StockBefore: cmp.Or(values.Get("stock_before"), custom), HasBarcode: kind == label.Cartridge, Barcode: values.Has("barcode"),
	}
	name := copy.LabelsField
	if kind == label.Insert {
		name = copy.LabelsInsertField
		vm.StockLabel, vm.HasSpine, vm.SpineUp = copy.LabelsCaseModel, true, values.Has("spine_up")
		vm.Notes = []string{copy.LabelsMeasure, copy.LabelsOpenTape}
	}
	if kind == label.Case || kind == label.Insert {
		vm.ID += "-sizes"
		vm.Forms = []Option{
			{Value: string(label.Case), Title: copy.LabelsSticker, Note: copy.LabelsStickerAbt, Chosen: kind == label.Case},
			{Value: string(label.Insert), Title: copy.LabelsInsert, Note: copy.LabelsInsertAbt, Chosen: kind == label.Insert},
		}
	}
	message = copy.LabelsProblemWith(name(field), field, message)
	if field == "barcode" {
		vm.BarcodeError = message
	}
	for _, row := range rowsOf(kind) {
		var fields []FieldVM
		for _, one := range row {
			f := FieldVM{ID: id + "-" + one, Name: one, Label: name(one), Value: values.Get(one), Alone: len(row) == 1}
			_, f.Length = lengths(&label.Layout{})[one]
			if one == field {
				f.Error = message
			}
			fields = append(fields, f)
		}
		vm.Rows = append(vm.Rows, fields)
	}
	add := func(value, text string) {
		s := StockVM{ID: id + "-stock-" + value, Value: value, Text: text, Chosen: value == vm.Stock}
		if s.Chosen {
			// A new id makes a new element. An <option> that has been there does not
			// become the chosen one of its <select> by getting the attribute.
			s.ID += "-chosen"
		}
		vm.Stocks = append(vm.Stocks, s)
	}
	for _, s := range kind.Stocks() {
		l := s.Layout
		if kind == label.Insert {
			add(s.ID, copy.LabelsCaseOf(s.ID, format.Size(l.Width, l.Height), format.Millimetres(l.Spine)))
			continue
		}
		add(s.ID, copy.LabelsStockOf(format.Size(l.Width, l.Height), format.Count(l.PerSheet()), format.Count(l.Columns), format.Count(l.Rows), s.Plain))
	}
	add(custom, copy.LabelsCustom)
	return vm
}

// stockOf returns the id of the sheets that have this layout.
func stockOf(l label.Layout) string {
	for _, s := range l.Kind.Stocks() {
		if s.Is(l) {
			return s.ID
		}
	}
	return custom
}

// readLayout returns the layout that somebody has typed. If other sheets were chosen,
// these begin, whatever the sizes say.
func readLayout(kind label.Kind, values url.Values) (label.Layout, error) {
	l := label.Layout{Kind: kind, Barcode: values.Has("barcode"), SpineUp: values.Has("spine_up")}
	l.Version, _ = strconv.ParseInt(values.Get("version"), 10, 64) // app refuses 0
	var begin *label.Stock
	if stock := values.Get("stock"); stock != values.Get("stock_before") {
		for _, s := range kind.Stocks() {
			if s.ID == stock {
				begin = &s
			}
		}
	}
	sizes, counts := lengths(&l), numbers(&l)
	for _, row := range rowsOf(kind) {
		for _, name := range row {
			text := values.Get(name)
			if begin != nil && name != "shift_x_mm" && name != "shift_y_mm" {
				continue
			}
			if size := sizes[name]; size != nil {
				mm, ok := format.ParseMillimetres(text)
				if !ok {
					return l, fault.Invalid(name, copy.LabelsLength)
				}
				*size = mm
				continue
			}
			n, err := strconv.Atoi(text)
			if err != nil {
				return l, fault.Invalid(name, copy.LabelsWholeNumber)
			}
			*counts[name] = n
		}
	}
	if begin != nil {
		l = begin.Begin(l)
	}
	if kind == label.Insert {
		l = l.Centred()
	}
	return l, nil
}
