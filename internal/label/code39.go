package label

import "fmt"

// The geometry of the barcode, in dots of a printer with 600 dpi, so that every
// bar begins and ends on a dot and all bars of one kind are equally wide.
//
// The specification of IBM (see label.go), "Physical Parameters", asks for:
//
//	narrow bars, spaces and gaps  0.432 mm +0.03 −0.076, so at least 0.356 mm
//	wide to narrow                2.75
//	height of the bars            at least 11.1 mm
//	quiet zones                   at least 10 × the narrow width on both sides
//	content                       start, six characters, two for the kind of tape, stop
//
// With the nominal width the code is 74 mm long, which is too much for labels of
// 70 mm. 9 dots are 0.381 mm, within the tolerance, and 25 dots give 2.78. The
// characters of the number and the gaps then need 58.0 mm, and 65.7 mm with the
// quiet zones.
//
// The symbology is Code 39, AIM USS-39 or ISO/IEC 16388. Its check character is
// optional, and the specification for tapes has no place for one.
const (
	dot       = 25.4 / 600 // in millimetres
	narrow    = 9          // the following are in dots
	wide      = 25
	quietZone = 10 * narrow
	// Ten characters of six narrow and three wide elements, and nine gaps.
	code39Width = 10*(6*narrow+3*wide) + 9*narrow

	minBarHeight = 11.1 // in millimetres
)

// code39Characters has the five bars and four spaces of each character in turn,
// n for narrow and w for wide. The asterisk is the start and stop character.
var code39Characters = map[rune]string{
	'0': "nnnwwnwnn", '1': "wnnwnnnnw", '2': "nnwwnnnnw", '3': "wnwwnnnnn", '4': "nnnwwnnnw",
	'5': "wnnwwnnnn", '6': "nnwwwnnnn", '7': "nnnwnnwnw", '8': "wnnwnnwnn", '9': "nnwwnnwnn",
	'A': "wnnnnwnnw", 'B': "nnwnnwnnw", 'C': "wnwnnwnnn", 'D': "nnnnwwnnw", 'E': "wnnnwwnnn",
	'F': "nnwnwwnnn", 'G': "nnnnnwwnw", 'H': "wnnnnwwnn", 'I': "nnwnnwwnn", 'J': "nnnnwwwnn",
	'K': "wnnnnnnww", 'L': "nnwnnnnww", 'M': "wnwnnnnwn", 'N': "nnnnwnnww", 'O': "wnnnwnnwn",
	'P': "nnwnwnnwn", 'Q': "nnnnnnwww", 'R': "wnnnnnwwn", 'S': "nnwnnnwwn", 'T': "nnnnwnwwn",
	'U': "wwnnnnnnw", 'V': "nwwnnnnnw", 'W': "wwwnnnnnn", 'X': "nwnnwnnnw", 'Y': "wwnnwnnnn",
	'Z': "nwwnwnnnn", '*': "nwnnwnwnn",
}

// bar is a black bar, in dots from the start of the code.
type bar struct{ start, width int }

// code39 returns the bars for a text with start and stop characters.
func code39(text string) ([]bar, error) {
	var bars []bar
	x := 0
	for _, r := range "*" + text + "*" {
		elements, ok := code39Characters[r]
		if !ok {
			return nil, fmt.Errorf("label: the barcode cannot contain %q", r)
		}
		for i, e := range elements {
			w := narrow
			if e == 'w' {
				w = wide
			}
			if i%2 == 0 {
				bars = append(bars, bar{x, w})
			}
			x += w
		}
		x += narrow // the gap between two characters
	}
	return bars, nil
}
