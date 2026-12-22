package copy

import "strings"

// The page with the labels.
const (
	Labels      = "Print labels"
	LabelsIntro = "Labels for the cartridge and its case, printed in pairs with the same number, on the A4 sheets you buy or on plain paper."
)

// The preview.
const (
	LabelsSheets     = "This print, on A4"
	LabelsLegend     = "orange outline: printed now · grey: already used"
	LabelsCartridges = "Cartridge labels"
	LabelsCases      = "Case labels"
	LabelsInserts    = "Case inserts"
	LabelsNoneOfKind = "Nothing to print on this sheet."
	LabelsRedBands   = "Red bands: where the printer cannot print. Nothing important is placed there; tapeshelf moves the number and the QR code inward on labels that touch the edge."
	LabelsNoQR       = "The case labels get no QR code, because tapeshelf does not know an address that will still work in years. Set TAPESHELF_BASE_URL, or open this page under the address of your NAS."
	LabelsPair       = "One pair, actual proportions"
	LabelsPairNote   = "the number must be the same on both"
)

// LabelsFor says how many tapes a print is for. n has the noun.
func LabelsFor(n string) string {
	if n == "" {
		return LabelsLegend
	}
	return n + " · " + LabelsLegend
}

// LabelsSheet describes a sheet: "70 × 16.9 mm · 51 per A4 (3 × 17)".
func LabelsSheet(size, perSheet, columns, rows string) string {
	return size + " · " + perSheet + " per A4 (" + columns + " × " + rows + ")"
}

// LabelsInsertSheet describes the sheet of an insert: "225 × 108 mm, spine 22 mm · one per A4, on its side".
func LabelsInsertSheet(size, spine string) string {
	return LabelsInsertSize(size, spine) + " · one per A4, on its side"
}

// LabelsInsertSize has the measures of an insert.
func LabelsInsertSize(size, spine string) string { return size + ", spine " + spine }

// LabelsInsertsPlace says how much paper inserts need. sheets has its noun.
func LabelsInsertsPlace(sheets string) string {
	return sheets + " of plain paper · cut at the corner marks, fold at the dashes"
}

// Where the labels of a print are.
func LabelsPlace(first, last string) string {
	if first == last {
		return "label " + first + " of this sheet"
	}
	return "labels " + first + "–" + last + " of this sheet"
}
func LabelsPlaceOnMany(first, sheets string) string {
	return "from label " + first + " of the first sheet on · " + sheets
}
func LabelsLeft(n string) string { return n + " left on it after this print" }
func LabelsMoreSheets(n string) string {
	return "and " + n + " more"
}

// Which tapes to print labels for.
const (
	LabelsWhich          = "Which tapes"
	LabelsPick           = "Pick tapes…"
	LabelsPicked         = "Tapes"
	LabelsNextBlank      = "Next blank numbers"
	LabelsCount          = "How many"
	LabelsCountNote      = "Each gets the label for the cartridge and for the case."
	LabelsUnlabelled     = "not printed yet"
	LabelsNoneChosen     = "Choose at least one tape."
	LabelsNoTapes        = "There is no tape yet. Labels for the first ones can be printed in advance, with the number only."
	LabelsAllPrinted     = "Every tape has its labels. Those for the next tapes can be printed in advance, with the number only."
	LabelsOnlyCartridges = "Only cartridge labels"
	LabelsOnlyCases      = "Only case labels"
	LabelsOnlyInserts    = "Only inserts"
	LabelsOldTapes       = "Stickers for old tapes"
	LabelsPDFNote        = "You get a PDF at exact size, one page per sheet. Print it at 100 %."
	LabelsCountsNote     = "A label counts as printed as soon as the PDF is made. If you lose it, pick the same tapes and set “Start at label” back."
	LabelsNotYours       = "You may look at the labels, but not print them."
	LabelsWholeNumber    = "must be a whole number."
	LabelsLength         = "must be a length in millimetres, such as 16.9."
)

func LabelsUnprinted(n string) string    { return "Not printed yet · " + n }
func LabelsAllOf(tapes string) string    { return "All " + tapes }
func LabelsNextFrom(first string) string { return "number only, from " + first + " on" }

// The buttons that make the PDF. The arguments have their nouns.
func LabelsPDFPairs(pairs string) string { return "PDF for " + pairs }
func LabelsPDFBoth(cartridges, cases string) string {
	return "PDF for " + cartridges + " and " + cases
}

// The sheets of one kind.
const (
	LabelsStock       = "A4 sheet"
	LabelsCustom      = "Custom: the sizes below"
	LabelsBarcode     = "Add a barcode for an autoloader"
	LabelsBarcodeNote = "The number then stands above the bars, about 4 mm high. 9 dots per bar at 600 dpi, as the LTO specification says."
)

// What goes onto a case.
const (
	LabelsForCases   = "For the cases"
	LabelsSticker    = "Sticker"
	LabelsStickerAbt = "one label on the front"
	LabelsInsert     = "Paper insert"
	LabelsInsertAbt  = "goes around the case, with front, spine and back"
	LabelsCaseModel  = "Case"
	LabelsSpineUp    = "Spine reads upwards"
	LabelsSpineUpAbt = "From the bottom to the top. Without it, from the top to the bottom."
	LabelsMeasure    = "Every case is a little different. Width: from the outer edge of the back, around the spine, to the outer edge of the front. Better 1 mm too small than too large. The test print has scales to hold to your case."
	LabelsOpenTape   = "A tape that is not full gets an insert too. Its back says of which day the list is, and it is offered here again when the tape is full."
)

// LabelsCaseOf describes a case to choose. The name is the one of the maker.
func LabelsCaseOf(id, size, spine string) string {
	return map[string]string{"hpe-lto5": "HPE LTO-5"}[id] + " · " + LabelsInsertSize(size, spine)
}

// LabelsStockOf describes sheets to choose from.
func LabelsStockOf(size, perSheet, columns, rows string, plain bool) string {
	if plain {
		return "Plain A4 · " + size + ", " + perSheet + " to cut out (" + columns + " × " + rows + ")"
	}
	return size + " · " + perSheet + " per sheet (" + columns + " × " + rows + ")"
}

func LabelsUsedBefore(n string) string { return n + " used on this sheet before" }

// LabelsField is the name of a field of a layout, which is given as in the API.
func LabelsField(name string) string {
	return labelsFields[name]
}

// LabelsInsertField is the same for an insert.
func LabelsInsertField(name string) string {
	switch name {
	case "width_mm":
		return "Width"
	case "height_mm":
		return "Height"
	case "spine_mm":
		return "Spine"
	}
	return LabelsField(name)
}

var labelsFields = map[string]string{
	"width_mm": "Label width", "height_mm": "Label height", "columns": "Columns", "rows": "Rows",
	"top_mm": "Top margin", "left_mm": "Left margin", "gap_x_mm": "Gap across", "gap_y_mm": "Gap down",
	"next_free": "Start at label", "shift_x_mm": "Shift right", "shift_y_mm": "Shift down",
	"barcode": "The barcode", "count": LabelsCount, "tapes": LabelsPicked,
}

// LabelsProblem puts the name of a field into a message about it. The messages begin
// with the name that the field has in the API.
func LabelsProblem(field, message string) string {
	return LabelsProblemWith(LabelsField(field), field, message)
}

// LabelsProblemWith does it with another name.
func LabelsProblemWith(name, field, message string) string {
	rest, found := strings.CutPrefix(message, field+" ")
	if name == "" || !found {
		return message
	}
	return name + " " + rest
}

// The printer.
const (
	LabelsPrinter     = "Printer"
	LabelsPrinterNote = "The test print draws the outline of every label of the sheets above on plain paper. Hold it over a label sheet against the light, and enter above how far off it is: each sheet has its own shift. The one of an insert has scales: put it around the case, and read off where the folds and the edges belong."
	LabelsTestPrint   = "Test print"
)

// What to buy.
const (
	LabelsBuy       = "What to buy"
	LabelsBuyNote   = "sizes to aim for"
	LabelsBuyInsert = "Nothing: an insert is cut out of plain A4 paper."
	LabelsBuyCase   = "No standard: measure the flat front of your case and pick the largest A4 sheet that fits inside it. Around 100 × 60–70 mm suits most cases and leaves room for a large number and the QR code. Anything from 60 × 40 mm on still works."
)

// LabelsSizes are the rows of the table with cartridge labels: what, which size, why.
var LabelsSizes = [][3]string{
	{"Ideal", "79 × 17 mm", "fills the recess on the cartridge, the same on every LTO generation"},
	{"Fine", "70–79 × 15.9–17 mm", "for example 70 × 16.9 mm or 76.2 × 15.9 mm"},
	{"Never", "wider than 79 or taller than 17 mm", "an edge outside the recess can catch in the drive"},
	{"Barcode", "at least 68 mm wide", "only if you turn the barcode on"},
	{"Material", "matte paper, laser or inkjet to match your printer", "rounded corners peel less"},
}

const LabelsMixUps = "So tapes don't end up in the wrong case"

// LabelsMixUpList says what keeps a tape and its case together.
var LabelsMixUpList = []string{
	"Where a tape lives is not printed: it changes with every trip. The QR code on the case shows it.",
	"When a job needs another tape than the one in the drive, the page " + InsertTape + " says which one is out and into which case it goes.",
	"tapeshelf knows which tape is in the drive from the cartridge chip, not from the label, so a swapped label is caught the moment you insert the tape.",
	"Scan the QR code on a case with your phone to see which tape should be inside.",
	"A copy says so on both labels: “T101 · copy 2 of T001”. Copies are numbered original + 100 (T106 is copy 2 of T006, T206 would be copy 3); this can be changed in Settings › Catalog.",
}
