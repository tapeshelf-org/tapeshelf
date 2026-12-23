package format

import (
	"path"
	"strings"
	"unicode"
)

// Path writes a name or a path from a disk. Linux allows everything in it except a zero byte:
// bytes that no page can have, line breaks, and marks that turn the text around them, so that
// "gpj.exe" would look like "exe.jpg". These become signs that everybody sees.
//
// Windows does not allow some characters in a name. A Mac or a Linux client that writes such a
// name over SMB stores a character for private use in their place, which no font has. Path shows
// the one that somebody has typed, such as "*". This is only for the eye: the name on the disk
// is still the one with the other character.
func Path(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < ' ':
			return '\u2400' + r // the picture of the control character, such as "␊"
		case typed[r] != 0:
			return typed[r]
		case r > '\uF000' && r < '\uF020': // the control characters of the same table
			return '\u2400' + r - '\uF000'
		case unicode.IsControl(r), unicode.Is(unicode.Co, r), r >= '\u202A' && r <= '\u202E', r >= '\u2066' && r <= '\u2069':
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(name, string(unicode.ReplacementChar)))
}

// typed has what the characters for private use stand for: first the table of "Services for
// Macintosh", which macOS and Samba use, and then the one of "Services for UNIX", which Linux
// clients can use.
var typed = map[rune]rune{
	'\uF020': '"', '\uF021': '*', '\uF022': ':', '\uF023': '<', '\uF024': '>', '\uF025': '?', '\uF026': '\\', '\uF027': '|', '\uF028': ' ', '\uF029': '.',
	'\uF02A': '*', '\uF03A': ':', '\uF03C': '<', '\uF03E': '>', '\uF03F': '?', '\uF05C': '\\', '\uF07C': '|',
}

// Folder is the short name of a folder in a list of names: its path below the storage folder,
// such as "home/shared" for /storage/home/shared, or only its last part if that path has more
// than two, such as "Downloads" for /storage/home/mikolaj/Downloads. A folder outside of storage
// has its last part too.
func Folder(storage, folder string) string {
	below, inside := strings.CutPrefix(folder, strings.TrimSuffix(storage, "/")+"/")
	if parts := strings.Split(below, "/"); !inside || storage == "" || len(parts) > 2 {
		return Path(path.Base(folder))
	}
	return Path(below)
}
