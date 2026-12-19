// Package preview makes a small picture of each photo and video of the collections of
// the kind Photos, and reads when and with what it was taken.
//
// # What reads the files
//
// ExifTool, libvips and ffmpeg do, as processes of their own, because files of cameras
// are complicated, and some on a NAS are damaged. A file that makes one of them crash,
// hang or write nonsense costs its own preview. This is noted with the reason, and the
// file is tried again only when its content or Version changes.
//
// Every program has a time limit, a limited output and a process group that is ended as
// a whole. On Linux, its memory is limited too, it cannot write files, and it gets only
// processor time and disk that nobody else wants. libvips and ffmpeg never see a name:
// they get the open file as their standard input, so a name like "-x" or "a.jpg[page=2]"
// means nothing to them, and ffmpeg may read nothing else, whatever a playlist says.
// Everything that they write is a picture in a pipe, and it is decoded here before it is
// stored.
//
// # When it runs
//
// After a scan, and only while nobody else needs the disks: no job uses files of the
// user, no speed is measured and the scanner reads nothing. When a job begins, the
// programs are killed at once. Nothing needs to be remembered for a restart: what is
// missing is what the two databases do not have.
package preview

import (
	"context"
	"os"
	"path"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// Version is stored with every preview and all details. Raise it when a change of this
// package gives better ones. Then everything is made again from the files on the NAS, also
// what has failed.
const Version = 1

// File is a file to make a preview of.
type File struct {
	Path string // absolute, for ExifTool
	// Open is the open file. Its position changes.
	Open    *os.File
	ModTime time.Time
}

// Want says what is needed of a file.
type Want struct {
	Px      int  // the longest side of the picture, 0 for no picture
	Details bool // when and with what it was taken
	GPS     bool // and where
}

// Result is what came of a file.
type Result struct {
	JPEG []byte // nil after a Failure
	// Failure says why there is no picture although one was wanted.
	Failure string
	// NoDetails says why nothing is known about a file although it was asked.
	NoDetails string
	// Details are nil unless they were wanted. Of a file that cannot be read, they have
	// only the time of the file.
	Details *catalog.PhotoDetails
}

// Maker makes one preview at a time. An error means that the programs do not work at all,
// or that ctx has ended. Whatever is wrong with a file is in the Result.
type Maker interface {
	Make(context.Context, File, Want) (Result, error)
	Close()
}

type mediaKind int

const (
	other mediaKind = iota
	picture
	raw // a photo as the sensor saw it, with a picture inside
	video
)

var kinds = map[string]mediaKind{}

func init() {
	for kind, extensions := range map[mediaKind]string{
		picture: "jpg jpeg jpe png gif webp tif tiff heic heif hif avif",
		raw:     "nef nrw cr2 cr3 crw arw srf sr2 dng raf orf rw2 pef srw raw rwl 3fr fff iiq x3f erf kdc dcr mrw mos mef",
		video:   "mp4 mov m4v 3gp 3g2 avi mkv webm mts m2ts mpg mpeg wmv",
	} {
		for e := range strings.FieldsSeq(extensions) {
			kinds["."+e] = kind
		}
	}
}

// kindOf goes by the name, because looking into every file would take too long.
func kindOf(name string) mediaKind {
	name = path.Base(name)
	if strings.HasPrefix(name, "._") {
		return other // what a Mac leaves next to a photo on a share
	}
	return kinds[strings.ToLower(path.Ext(name))]
}

// TypeOf returns what `tapeshelf lab previews` calls the type of a file, such as "jpg" or
// "nef", or "" if it gets no preview.
func TypeOf(name string) string {
	if kindOf(name) == other {
		return ""
	}
	switch e := strings.ToLower(path.Ext(name)[1:]); e {
	case "jpeg", "jpe":
		return "jpg"
	case "heif", "hif":
		return "heic"
	default:
		return e
	}
}
