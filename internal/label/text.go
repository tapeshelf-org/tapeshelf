package label

import (
	"embed"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/signintech/gopdf"
	"golang.org/x/text/unicode/norm"
)

// Font is one of the fonts on labels. The files are from the same releases as the
// fonts of the user interface, Inter 4.1 and JetBrains Mono 2.304, so a page with
// our style sheet shows the same letters as the PDF. The PDF library cannot read
// the compressed files in internal/web/static/fonts.
type Font int

const (
	Regular Font = iota
	Bold
	Mono // for numbers: no digit can be taken for a letter
)

//go:embed fonts
var fontFiles embed.FS

var fonts = [...]struct {
	file, family string
	weight       int
}{
	Regular: {"Inter-Regular.ttf", "Inter", 400},
	Bold:    {"Inter-Bold.ttf", "Inter", 700},
	Mono:    {"JetBrainsMono-SemiBold.ttf", "JetBrains Mono", 600},
}

func (f Font) data() []byte {
	data, err := fontFiles.ReadFile("fonts/" + fonts[f].file)
	if err != nil {
		panic(err) // the file is embedded
	}
	return data
}

// parsed holds the fonts as the PDF library reads them, so the widths here are
// the ones in the PDF, with the same rounding.
var parsed = sync.OnceValue(func() []*gopdf.SubsetFontObj {
	var all []*gopdf.SubsetFontObj
	for f := range fonts {
		font := &gopdf.SubsetFontObj{}
		if err := font.SetTTFData(Font(f).data()); err != nil {
			panic(fmt.Sprintf("label: read %s: %v", fonts[f].file, err))
		}
		all = append(all, font)
	}
	return all
})

// capHeight is the height of capital letters and digits as a part of the size.
// The fonts differ by less than one hundredth.
const capHeight = 0.73

// advance returns the width of a character as a part of the size, and whether the
// font has it.
func (f Font) advance(r rune) (float64, bool) {
	font := parsed()[f]
	// Characters above U+FFFF are emoji and rare scripts, which the fonts lack.
	if r > 0xFFFF {
		return 0, false
	}
	glyph, err := font.CharCodeToGlyphIndex(r)
	if err != nil || glyph == 0 {
		return 0, false
	}
	return float64(font.GlyphIndexToPdfWidth(glyph)) / 1000, true
}

// width returns the width of a text in millimetres. The characters stand next to
// each other without kerning, because the PDF library does not know the tables
// that these fonts have for it.
func (f Font) width(text string, size float64) float64 {
	sum := 0.0
	for _, r := range text {
		w, _ := f.advance(r)
		sum += w
	}
	return sum * size
}

// missing is printed for a character that the font does not have.
const missing = '□'

// clean returns the text as it can be printed. Letters with accents become one
// character, also in names from a Mac, which stores them as two. Characters that
// the font does not have, such as Chinese ones and emoji, become a box: a name
// with boxes is still a hint, and the number identifies the tape. Invisible
// characters are left out.
func (f Font) clean(text string) string {
	var b strings.Builder
	for _, r := range norm.NFC.String(strings.ToValidUTF8(text, string(missing))) {
		switch _, ok := f.advance(r); {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.In(r, unicode.C, unicode.M):
		case ok:
			b.WriteRune(r)
		default:
			b.WriteRune(missing)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// fitted is a text with the size at which it fits.
type fitted struct {
	font Font
	size float64
	text string
}

func (f fitted) width() float64 { return f.font.width(f.text, f.size) }

// smallest is how much smaller a text may become before it is shortened.
const smallest = 0.75

// fit is the rule for all names on labels: a text that is too wide becomes
// smaller, down to three quarters of its size, and is then cut with an ellipsis.
func fit(font Font, size, width float64, text string) fitted {
	f := fitted{font, size, font.clean(text)}
	if w := f.width(); w > width {
		f.size = size * max(smallest, width/w)
	}
	return f.cut(width)
}

// cut shortens a text with an ellipsis until it fits.
func (f fitted) cut(width float64) fitted {
	runes := []rune(f.text)
	for f.width() > width+1e-9 && len(runes) > 0 { // a size that just fits may be rounded up
		runes = runes[:len(runes)-1]
		f.text = strings.TrimRight(string(runes), " ·,") + "…"
	}
	return f
}

// fitWhole is for text that must not be cut, such as numbers: it becomes as small
// as needed. The font must have all its characters.
func fitWhole(font Font, size, width float64, text string) fitted {
	f := fitted{font, size, text}
	if w := f.width(); w > width {
		f.size = size * width / w
	}
	return f
}

// wrap breaks a text between words into at most n lines of the same size. What
// does not fit is cut with an ellipsis.
func wrap(font Font, size, width float64, n int, text string) []fitted {
	var lines []fitted
	words := strings.Fields(font.clean(text))
	for len(words) > 0 && len(lines) < n {
		count := 1
		for count < len(words) && font.width(strings.Join(words[:count+1], " "), size) <= width {
			count++
		}
		if len(lines) == n-1 {
			count = len(words)
		}
		// The end of the line divides what a dot divides within one.
		text := strings.TrimSuffix(strings.Join(words[:count], " "), " ·")
		lines, words = append(lines, fitted{font, size, text}.cut(width)), words[count:]
		if len(words) > 0 && words[0] == "·" {
			words = words[1:]
		}
	}
	return lines
}
