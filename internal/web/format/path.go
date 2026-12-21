package format

import (
	"path"
	"strings"
	"unicode"
)

// Path writes a name or a path from a disk. Linux allows everything in it except a zero byte:
// bytes that no page can have, line breaks, and marks that turn the text around them, so that
// "gpj.exe" would look like "exe.jpg". These become signs that everybody sees.
func Path(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r < ' ':
			return '\u2400' + r // the picture of the control character, such as "␊"
		case unicode.IsControl(r), r >= '\u202A' && r <= '\u202E', r >= '\u2066' && r <= '\u2069':
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(name, string(unicode.ReplacementChar)))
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
