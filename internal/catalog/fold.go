package catalog

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// plain has what is left of a letter that Unicode does not take apart, and the signs
// that a telephone or a text processor puts in place of those on the keyboard.
var plain = map[rune]string{
	'æ': "ae", 'œ': "oe", 'ß': "ss", 'þ': "th", 'ł': "l", 'đ': "d", 'ð': "d", 'ø': "o", 'ħ': "h", 'ı': "i", 'ŋ': "n", 'ŧ': "t", 'ς': "σ",
	'‘': "'", '’': "'", '“': `"`, '”': `"`, '„': `"`, '‐': "-", '–': "-", '—': "-", '−': "-",
}

// fold returns a text as the search compares it: in small letters and without accents,
// so that "zdjecia" finds "Zdjęcia". What is not valid UTF-8 becomes U+FFFD.
//
// The index has folded text. Whoever changes what this returns must have it made again;
// see "Lists and search" in AGENTS.md.
func fold(text string) string {
	ascii, small := true, true
	for i := range len(text) {
		ascii = ascii && text[i] < utf8.RuneSelf
		small = small && (text[i] < 'A' || text[i] > 'Z')
	}
	if ascii && small {
		return text
	}
	if ascii {
		return strings.ToLower(text)
	}
	var b strings.Builder
	for _, r := range norm.NFKD.String(text) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		r = unicode.ToLower(r)
		if s, ok := plain[r]; ok {
			b.WriteString(s)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
