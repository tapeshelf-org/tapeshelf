// Package preview makes a small picture of each photo and video of the collections of
// the kind Photos, and reads when and with what it was taken.
//
// # What reads the files
//
// ExifTool, libvips and ffmpeg do, as processes of their own, because files of cameras
// are complicated, and some on a NAS are damaged. A file that makes one of them crash,
// hang or write nonsense costs its own preview. This is noted with the reason, and the
// file is tried again only when its content or Version changes. After a crash or a hang, it has
// maxTries first, because a computer without memory or time does the same to a good file.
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
// missing is what the two databases do not have. Only the tries of a file begin again.
//
// The disk belongs to the catalog. When less stays free than the catalog takes and store.Spare,
// nothing more is made until there is room.
//
// # Pictures of entries
//
// entries.go makes small pictures of what the exporters of collections send, with the same
// limits. They have nothing to do with the photos, not even when the bytes are the same: they
// are in tables of their own, and the package collection/describing decides when they are
// made and deleted. Their files are in the data directory, so nobody waits for the NAS.
package preview

import (
	"context"
	"os"
	"path"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/media"
)

// Version is stored with every preview and all details. Raise it when a change of this
// package gives better ones. Then everything is made again from the files on the NAS, also
// what has failed. The pictures of entries are made again when the exporter sends them the next
// time, because what it has sent is deleted as soon as the small picture is there. Until
// then, the old ones stay.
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
	// FailureCanPass and NoDetailsCanPass say that the computer may be to blame and not the file:
	// a program was ended by a signal, or did not finish in time.
	FailureCanPass, NoDetailsCanPass bool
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

type mediaKind = media.Kind

const (
	other   = media.Other
	picture = media.Picture
	raw     = media.Raw
	video   = media.Video
)

func kindOf(name string) mediaKind { return media.KindOf(name) }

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
