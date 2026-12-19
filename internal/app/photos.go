package app

import (
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
)

// What the page Photos shows about a collection of the kind photos. Only the sample data
// has it yet: App gets the methods PhotoMonths, Photos and Preview with the previews
// themselves.

// PhotoFilter narrows the photos of a collection. An empty field leaves nothing out.
type PhotoFilter struct {
	Month string // such as "2019-12"
	Tape  string // its number, or NoTape
	Text  string // words that must all be in the path, as in the search
}

// NoTape stands for the photos that no tape has yet.
const NoTape = "none"

// PreviewState says where the preview of a photo is.
type PreviewState string

const (
	PreviewLocal  PreviewState = "local"
	PreviewOnTape PreviewState = "on_tape" // and not here any more
	PreviewNone   PreviewState = "none"    // nobody has made one yet, or it cannot be made
)

// PhotoMonth has the photos of one month that are on the same tape. They are counted
// once, also if the NAS does not have them any more or if there are copies of the tape.
type PhotoMonth struct {
	Month    string // such as "2019-12", in which they were taken
	Tape     string // that of copy 1; "" if no tape has them
	Files    int64
	Bytes    int64
	Previews PreviewState // of all of them
}

// Photo is a photo or a video.
type Photo struct {
	collection.File
	// TakenAt is nil if the file does not say it. Then the time of the file counts.
	TakenAt  *time.Time
	Duration time.Duration // of a video; 0 for a photo
	Preview  PreviewState
	Pixels   int // the longer side of the preview
}

// PreviewImage is a picture.
type PreviewImage struct {
	Type    string // such as "image/jpeg"
	Content []byte
}
