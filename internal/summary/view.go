package summary

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"path"
	"strings"
	"time"
)

// This file writes what a view loads: data.js and the files with pictures, as "A view" in
// docs/exporters.md promises them. The page of a collection and a tape use the same code.
//
// A tape differs from the page in what it passes. Its ViewHeader has the Tape. Its entries
// are only those that the tape has something of, and their Tapes are the ones that were known
// when it was written. The caller says in which file a picture is, so a tape to which
// something is added can keep the files that it has and go on with the next number.

// ViewPolicy is the Content-Security-Policy of everything in a view, and ViewSandbox what the
// frame around it may do. The view is the code of somebody else.
const (
	ViewSandbox = "allow-scripts allow-popups allow-popups-to-escape-sandbox"
	ViewPolicy  = "sandbox " + ViewSandbox + "; default-src 'none'; script-src 'self' 'unsafe-inline'; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; form-action 'none'"
)

// ViewData is the name of the file with the entries, and ViewIndex that of the page itself.
const (
	ViewData  = "data.js"
	ViewIndex = viewIndex
)

// PicturesInFile is how many pictures a file should have. With small pictures of about 30 KB
// it has about 20 MB then.
const PicturesInFile = 500

// PicturesFile is the name of a file with pictures. The first one has the number 1.
func PicturesFile(number int) string { return fmt.Sprintf("pictures-%03d.js", number) }

// PictureID names a picture by its hash, so a view can never show the one of something else.
func PictureID(hash [32]byte) string { return base64.RawURLEncoding.EncodeToString(hash[:9]) }

// TitleOrder returns what a view compares to put titles in order. Pictures that follow each
// other in it belong into one file, so that one screen needs one file and not one for each
// folder.
func TitleOrder(title string) string { return strings.TrimPrefix(strings.ToLower(title), "the ") }

// IsViewFile says whether a bundle can have brought a file of this name in its view. It is
// no path that leads out of a folder, on any system.
func IsViewFile(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if !viewPart.MatchString(part) {
			return false
		}
	}
	return true
}

// viewTypes are fixed, so that nothing in a file can make a browser take it for something
// else.
var viewTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8",
	".txt": "text/plain; charset=utf-8", ".svg": "image/svg+xml",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
}

// ViewType returns the media type of a file in a view by its name.
func ViewType(name string) string {
	if t, ok := viewTypes[strings.ToLower(path.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

// ViewHeader is what data.js says besides the entries.
type ViewHeader struct {
	Collection  Named
	Tape        *Named // nil if the data is not that of one tape
	Exporter    Program
	GeneratedAt time.Time
	Entry       Noun
	Fields      []Field
	// Panel says that the page around the frame shows an entry that was chosen.
	Panel bool
}

// viewHeader is ViewHeader in JSON. data.js always has all keys.
type viewHeader struct {
	Version     int       `json:"version"`
	Collection  Named     `json:"collection"`
	Tape        *Named    `json:"tape"`
	Exporter    Program   `json:"exporter"`
	GeneratedAt time.Time `json:"generated_at"`
	Entry       Noun      `json:"entry"`
	Fields      []Field   `json:"fields"`
	Panel       bool      `json:"panel"`
}

// ViewEntry is an entry in data.js.
type ViewEntry struct {
	Entry
	// Picture takes the place of the name in the bundle. nil means that there is none.
	Picture *ViewPicture `json:"picture,omitempty"`
	Tapes   []Named      `json:"tapes"`
	OnNAS   bool         `json:"on_nas"`
	Kept    bool         `json:"kept"`
}

// ViewPicture says where the picture of an entry is.
type ViewPicture struct {
	File string `json:"file"`
	ID   string `json:"id"`
}

// WriteViewData writes data.js. It takes one entry after the other, so nothing but the entry
// is in memory, and ends at their first error. The file is of no use then.
func WriteViewData(w io.Writer, h ViewHeader, entries iter.Seq2[ViewEntry, error]) error {
	if h.Fields == nil {
		h.Fields = []Field{}
	}
	// json.Marshal writes <, > and &, and the two line ends that only JavaScript knows, as
	// \u…. So no text can end the script that it is in.
	head, err := json.Marshal(viewHeader{Version, h.Collection, h.Tape, h.Exporter, h.GeneratedAt.UTC().Truncate(time.Second), h.Entry, h.Fields, h.Panel})
	if err != nil {
		return err
	}
	out := bufio.NewWriterSize(w, 1<<16)
	fmt.Fprintf(out, "tapeshelfSummary(%s,\"entries\":[", head[:len(head)-1])
	between := "\n"
	for e, err := range entries {
		if err != nil {
			return err
		}
		if e.Tapes == nil {
			e.Tapes = []Named{}
		}
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		out.WriteString(between)
		if _, err := out.Write(line); err != nil {
			return err // the reader is gone
		}
		between = ",\n"
	}
	out.WriteString("\n]})\n")
	return out.Flush()
}

// SmallPicture is a JPEG with its id in a file.
type SmallPicture struct {
	ID   string
	JPEG []byte
}

// WriteViewPictures writes a file with pictures. The file has to know its own name. It works
// as WriteViewData does.
func WriteViewPictures(w io.Writer, file string, pictures iter.Seq2[SmallPicture, error]) error {
	out := bufio.NewWriterSize(w, 1<<16)
	name, err := json.Marshal(file)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "tapeshelfPictures(%s, {", name)
	between := "\n"
	for p, err := range pictures {
		if err != nil {
			return err
		}
		id, err := json.Marshal(p.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s%s:\"data:image/jpeg;base64,", between, id)
		code := base64.NewEncoder(base64.StdEncoding, out)
		code.Write(p.JPEG)
		if err := code.Close(); err != nil {
			return err
		}
		out.WriteString("\"")
		between = ",\n"
	}
	out.WriteString("\n})\n")
	return out.Flush()
}
