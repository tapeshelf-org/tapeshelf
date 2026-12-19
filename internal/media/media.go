// Package media says which files are photos and videos. It goes by their names, because
// looking into every file would take too long.
package media

import (
	"path"
	"strings"
)

// Kind is what a file is.
type Kind int

const (
	Other Kind = iota
	Picture
	Raw // a photo as the sensor saw it, with a picture inside
	Video
)

// The table photos of the catalog has only files with these extensions. Whoever adds one
// also adds a migration that notes the files again; see "Photos by month" in AGENTS.md.
var kinds = map[string]Kind{}

func init() {
	for kind, extensions := range map[Kind]string{
		Picture: "jpg jpeg jpe png gif webp tif tiff heic heif hif avif",
		Raw:     "nef nrw cr2 cr3 crw arw srf sr2 dng raf orf rw2 pef srw raw rwl 3fr fff iiq x3f erf kdc dcr mrw mos mef",
		Video:   "mp4 mov m4v 3gp 3g2 avi mkv webm mts m2ts mpg mpeg wmv",
	} {
		for e := range strings.FieldsSeq(extensions) {
			kinds["."+e] = kind
		}
	}
}

// KindOf returns the kind of a file with a name or a path.
func KindOf(name string) Kind {
	name = path.Base(name)
	if strings.HasPrefix(name, "._") {
		return Other // what a Mac leaves next to a photo on a share
	}
	return kinds[strings.ToLower(path.Ext(name))]
}
