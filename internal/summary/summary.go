// Package summary is the contract between tapeshelf and an exporter: a program of somebody
// else that says what the files of a collection are. docs/exporters.md is the
// specification. It is a promise, because nobody can change the exporters of other people,
// nor a view that is on a tape. So never change what it says about contract 1.
//
// An Exporter sends the request and reads the answer, ReadBundle reads a bundle from
// anywhere, and WriteEntries writes the entries for a tape.
//
// # A bundle is foreign input
//
// ReadBundle holds one line in memory, and a few bytes for each entry to find paths and
// pictures that are there twice. It counts what it reads and not what the bundle says about
// itself, never reads more than Limits.Bytes, and hands out only names that stay in the
// folder to which they are added. What it has handed out is worth something only when it
// returns without an error: until then, the rest can be missing.
//
// Two kinds of mistakes are told apart. One in the structure, such as a link in the tar,
// comes from the program, and the whole bundle is refused. One in an entry or a picture
// comes from the data, where one odd title among thousands is normal. It costs only
// itself, and is reported as a Problem.
package summary

import (
	"errors"
	"fmt"
	"time"
)

// Contract is the version of the request that tapeshelf sends.
const Contract = 1

// Version is the version of summary.jsonl, which is in its header.
const Version = 1

const format = "tapeshelf-summary"

// Names in a bundle.
const (
	entriesFile = "summary.jsonl"
	pictures    = "pictures/"
	view        = "view/"
	viewIndex   = "index.html"
)

// Limits for the texts of an entry and of the header, in bytes of UTF-8 as they arrive.
const (
	maxPath        = 4096
	maxName        = 255 // a part of a path, and a whole name in the bundle
	maxTitle       = 300 // also the subtitle, the group and the edition
	maxDescription = 8000
	maxTags        = 32
	maxTag         = 100
	maxFields      = 32
	maxValue       = 500
	maxValues      = 32
	maxLinks       = 8
	maxURL         = 2000
	maxLabel       = 100 // the short texts of the header, and the label of a link
	maxYear        = 9999
)

// Limits are for a whole bundle. The user can change some of them.
type Limits struct {
	Bytes     int64 // the stream, with everything that tar adds
	Entries   int   // the lines of summary.jsonl without the header
	Line      int   // bytes of one of them, without its end
	Picture   int64 // bytes of one picture
	ViewFiles int
	ViewBytes int64 // all files of the view together
}

// MaxPixels is how many a picture may have, width times height. A few bytes can stand for any
// number of them, and a decoder needs memory for each. ReadBundle does not look at it.
const MaxPixels = 50_000_000

// DefaultLimits are those that docs/exporters.md promises.
func DefaultLimits() Limits {
	return Limits{Bytes: 8 << 30, Entries: 200_000, Line: 64 << 10, Picture: 8 << 20, ViewFiles: 200, ViewBytes: 20 << 20}
}

// DefaultTime is how long an exporter may take for its whole answer.
const DefaultTime = 10 * time.Minute

// ErrRefused means that a bundle breaks a rule, or ends in the middle. The rest of the
// message says what is wrong, for the user and for the author of the exporter.
var ErrRefused = errors.New("the bundle was refused")

func refused(text string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(text, args...))
}

// Header is the first line of summary.jsonl.
type Header struct {
	Format   string  `json:"format"`
	Version  int     `json:"version"`
	Exporter Program `json:"exporter"`
	// GeneratedAt is zero if the exporter does not say when it made the bundle.
	GeneratedAt time.Time `json:"generated_at,omitzero"`
	Entry       Noun      `json:"entry"`
	Fields      []Field   `json:"fields,omitempty"`
	// Collection and Tape are only on a tape. An exporter does not send them, and
	// ReadBundle does not look at them.
	Collection *Named `json:"collection,omitempty"`
	Tape       *Named `json:"tape,omitempty"`
}

// Program is the exporter.
type Program struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// Noun is what an entry is called, such as "film" and "films".
type Noun struct {
	One  string `json:"one"`
	Many string `json:"many"`
}

// Field says how a view shows one of the fields of the entries.
type Field struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Filter bool   `json:"filter"`           // there is a menu for it
	Detail bool   `json:"detail,omitempty"` // it is no column in a list
}

// Named is a collection or a tape.
type Named struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Entry describes one file or folder. It has no methods for JSON, so that another struct
// can embed it and replace a key, as data.js does with the picture.
type Entry struct {
	// Path is below the storage folder, exactly as the exporter has written it. The catalog
	// decides what it means; nobody opens it.
	Path string `json:"path"`
	// Title is never empty: without one, it is the last part of the path.
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle,omitempty"`
	Year        int    `json:"year,omitempty"`
	Description string `json:"description,omitempty"` // the only text with line breaks
	// Picture is the name of a file in the bundle, such as "pictures/12.png". It can be
	// missing there.
	Picture string   `json:"picture,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	// Fields has a string, a float64 or a []string for each name.
	Fields map[string]any `json:"fields,omitempty"`
	// Links has addresses that begin with http:// or https://, by their labels.
	Links map[string]string `json:"links,omitempty"`
	// Group is the same for all entries that are versions of one thing. It is never shown.
	Group string `json:"group,omitempty"`
	// Edition says which version it is, such as "Europe, Rev 1".
	Edition string `json:"edition,omitempty"`
}

// PictureType returns the media type of a picture that a bundle may have, by its first 12
// bytes, or "". The name does not matter.
func PictureType(first []byte) string {
	has := func(at int, text string) bool {
		return len(first) >= at+len(text) && string(first[at:at+len(text)]) == text
	}
	switch {
	case has(0, "\xff\xd8\xff"):
		return "image/jpeg"
	case has(0, "\x89PNG\r\n\x1a\n"):
		return "image/png"
	case has(0, "RIFF") && has(8, "WEBP"):
		return "image/webp"
	}
	return ""
}
