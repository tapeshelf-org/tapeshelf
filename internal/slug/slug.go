// Package slug makes the ids in URLs from the names that the user has chosen, for
// collections and for places.
package slug

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const maxLength = 60

// reserved are words that stand, or may stand, for something else in the place of
// the id in the URLs of the API and of the pages.
var reserved = []string{"add", "edit", "frag", "new", "preview"}

// latin has the letters of the Latin languages of Europe in ASCII. Letters of
// other scripts are left out, because a wrong transcription is worse than none.
var latin = func() map[rune]string {
	letters := map[rune]string{'æ': "ae", 'œ': "oe", 'ß': "ss", 'þ': "th", 'ĳ': "ij"}
	for ascii, variants := range map[string]string{
		"a": "àáâãäåāăąǎ", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęě", "g": "ĝğġģ", "h": "ĥħ", "i": "ìíîïĩīĭįı",
		"j": "ĵ", "k": "ķ", "l": "ĺļľŀł", "n": "ñńņňŉŋ", "o": "òóôõöøōŏőǒ", "r": "ŕŗř", "s": "śŝşšș", "t": "ţťŧț",
		"u": "ùúûüũūŭůűųǔ", "w": "ŵ", "y": "ýÿŷ", "z": "źżž",
	} {
		for _, letter := range variants {
			letters[letter] = ascii
		}
	}
	return letters
}()

// Make returns the id for a name: "Zdjęcia 2010–2021" becomes "zdjecia-2010-2021".
// taken says whether something else has an id already; a number then makes it
// different. fallback is the id when no letter of the name can be used.
func Make(name, fallback string, taken func(string) bool) string {
	var b strings.Builder
	separate := false
	for _, r := range name {
		r = unicode.ToLower(r)
		part := latin[r]
		switch {
		case 'a' <= r && r <= 'z' || '0' <= r && r <= '9':
			part = string(r)
		case unicode.Is(unicode.Mn, r):
			continue // the accent of the letter before it
		case r == '\'' || r == '’':
			continue // "Mum's photos" is "mums-photos"
		case part == "":
			separate = true
			continue
		}
		if separate && b.Len() > 0 {
			part = "-" + part
		}
		separate = false
		if b.Len()+len(part) > maxLength {
			break
		}
		b.WriteString(part)
	}
	base := b.String()
	if base == "" {
		base = fallback
	}
	id := base
	for n := 2; taken(id) || slices.Contains(reserved, id); n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	return id
}
