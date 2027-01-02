// Package ltfsindex reads an LTFS volume without LTFS: it turns an index into the list of
// the files with the places of their data, and reads the data of a file from the blocks of
// the tape. It is for a tape that LTFS does not mount, and sends no command itself.
//
// It reads the indexes of the LTFS Format Specification 2.x, such as 2.4, and 2.2 of older
// LTFS. An index of version 1 does not say where in a file an extent belongs, and is refused.
//
// Left out are symbolic links and extended attributes, which tapeshelf never writes, and
// folders: a folder is only part of the paths of its files, so an empty one is missing.
//
// Everything in an index is foreign input. There are limits for its size, for the number
// of its entries and for each part of it, and whatever contradicts itself is an error:
// a list that is wrong in one place may be wrong in another.
package ltfsindex

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Index is the content of a volume at one moment.
type Index struct {
	UUID       string // of the volume
	Name       string // of the volume
	Generation uint64 // 1 for the index of the format, and more for each later one
	Time       time.Time
	// Files are in the order of their data on the tape, as tape.Volume.List promises. A
	// file without data comes before the file that was made after it.
	Files []File
}

// File is a file on the volume.
type File struct {
	tape.File
	// Extents are in the order of the file and do not overlap. Bytes that no extent has,
	// between two of them or at the end, are zeros.
	Extents []Extent

	number uint64
}

// Extent says where a part of a file is. Its data fills whole blocks; only the last one
// may be shorter.
type Extent struct {
	Partition  string // the letter
	Block      int64  // the first one
	ByteOffset int64  // where the data begins, counted from the beginning of that block
	Bytes      int64
	FileOffset int64
}

// Limits for an index. LTFS needs about 700 bytes for a file.
const (
	maxBytes     = 4 << 30
	maxEntries   = 5_000_000 // files, links, folders and extents
	maxPathBytes = 1 << 30   // of all paths together
	maxPath      = 4096      // bytes; Linux opens no longer one
	maxDepth     = 2000      // elements inside each other, two for each folder
	maxToken     = 1 << 20   // bytes; LTFS keeps no attribute that is as long
)

// Parse reads an index up to its end and ignores what follows, such as the rest of a block.
// label is that of the volume.
func Parse(r io.Reader, label Label) (*Index, error) {
	if err := label.check(); err != nil {
		return nil, err
	}
	p := newParser(r)
	p.label = label
	if err := p.index(); err != nil {
		return nil, p.explain(err)
	}
	if p.ix.UUID != label.UUID {
		return nil, fmt.Errorf("LTFS index: it belongs to the volume %q, not to %q", p.ix.UUID, label.UUID)
	}
	if err := p.unique(); err != nil {
		return nil, p.explain(err)
	}
	p.sort()
	return &p.ix, nil
}

// Beginning returns the UUID, the generation and the name from the beginning of an index. It needs the
// index only up to the name of the root folder, which is the name of the volume.
func Beginning(content []byte) (Index, error) {
	p := newParser(bytes.NewReader(content))
	p.beginning = true
	if err := p.index(); !errors.Is(err, errEnough) {
		return Index{}, p.explain(cmp.Or(err, errors.New("the volume has no name")))
	}
	return p.ix, nil
}

// errEnough ends the reading of a beginning.
var errEnough = errors.New("the beginning is read")

type parser struct {
	xml       *xml.Decoder
	in        *limited
	label     Label
	beginning bool
	depth     int
	entries   int
	pathBytes int
	ix        Index
}

func newParser(r io.Reader) *parser {
	in := &limited{r: r}
	return &parser{in: in, xml: xml.NewDecoder(in)}
}

// limited ends an input that is too long, or that has a single tag or text that is.
type limited struct {
	r            io.Reader
	total, token int64
}

func (l *limited) Read(b []byte) (int, error) {
	switch {
	case l.total > maxBytes:
		return 0, fmt.Errorf("it is longer than %d bytes", int64(maxBytes))
	case l.token > maxToken:
		return 0, fmt.Errorf("a tag or a text is longer than %d bytes", maxToken)
	}
	n, err := l.r.Read(b)
	l.total += int64(n)
	l.token += int64(n)
	return n, err
}

func (p *parser) explain(err error) error {
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("LTFS index, byte %d: %w", p.xml.InputOffset(), err)
}

func (p *parser) next() (xml.Token, error) {
	p.in.token = 0
	token, err := p.xml.Token()
	if err != nil {
		return nil, err
	}
	switch token.(type) {
	case xml.StartElement:
		if p.depth++; p.depth > maxDepth {
			return nil, fmt.Errorf("more than %d elements are inside each other", maxDepth)
		}
	case xml.EndElement:
		p.depth--
	}
	return token, nil
}

// children calls f for each element up to the end of the present one. f has to read the
// element to its end.
func (p *parser) children(f func(start xml.StartElement) error) error {
	for {
		token, err := p.next()
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if err := f(token); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

// skip reads an element that means nothing here to its end.
func (p *parser) skip() error {
	for end := p.depth - 1; p.depth > end; {
		if _, err := p.next(); err != nil {
			return err
		}
	}
	return nil
}

func (p *parser) text(start xml.StartElement) (string, error) {
	var text []byte
	for {
		token, err := p.next()
		if err != nil {
			return "", err
		}
		switch token := token.(type) {
		case xml.CharData:
			if text = append(text, token...); len(text) > maxToken {
				return "", fmt.Errorf("<%s> is longer than %d bytes", start.Name.Local, maxToken)
			}
		case xml.StartElement:
			return "", fmt.Errorf("<%s> in <%s>, which has only text", token.Name.Local, start.Name.Local)
		case xml.EndElement:
			return string(text), nil
		}
	}
}

// name reads a name as LTFS does (decode_entry_name and xml_parse_filename in libltfs).
func (p *parser) name(start xml.StartElement) (string, error) {
	text, err := p.text(start)
	if err != nil {
		return "", err
	}
	for _, a := range start.Attr {
		if a.Name.Local == "percentencoded" && a.Value == "true" {
			text = decode(text)
		}
	}
	if !utf8.ValidString(text) {
		return "", fmt.Errorf("the name %q is not UTF-8", text)
	}
	return norm.NFC.String(text), nil
}

// decode replaces %XX by the byte. What cannot be in a name stays as it is written.
func decode(text string) string {
	b := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c == '%' && i+2 < len(text) {
			n, err := strconv.ParseUint(text[i+1:i+3], 16, 8)
			if err == nil && n != 0 && n != '/' && n != 0x1f {
				b = append(b, byte(n))
			} else {
				b = append(b, text[i:i+3]...)
			}
			i += 2
			continue
		}
		if c == '/' {
			c = '_'
		}
		b = append(b, c)
	}
	return string(b)
}

func (p *parser) number(start xml.StartElement) (int64, error) {
	text, err := p.text(start)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(text), 10, 63)
	if err != nil {
		return 0, fmt.Errorf("<%s> is %q, which is no number of this size", start.Name.Local, shorten(text))
	}
	return int64(n), nil
}

func (p *parser) time(start xml.StartElement) (time.Time, error) {
	text, err := p.text(start)
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text))
	if err != nil {
		return time.Time{}, fmt.Errorf("<%s> is %q, which is no time", start.Name.Local, shorten(text))
	}
	return t, nil
}

// shorten is for a text in an error.
func shorten(text string) string {
	if len(text) > 100 {
		return strings.ToValidUTF8(text[:100], "") + "…"
	}
	return text
}

// fields notes which elements an element had. Each may be there once.
type fields map[string]bool

func (f fields) add(start xml.StartElement) error {
	if name := start.Name.Local; f[name] {
		return fmt.Errorf("<%s> is there twice", name)
	}
	f[start.Name.Local] = true
	return nil
}

func (f fields) need(names ...string) error {
	for _, name := range names {
		if !f[name] {
			return fmt.Errorf("<%s> is missing", name)
		}
	}
	return nil
}

var version2 = regexp.MustCompile(`^2\.[0-9]+\.[0-9]+$`)

func (p *parser) index() error {
	var root xml.StartElement
	for root.Name.Local == "" {
		token, err := p.next()
		if err != nil {
			return err
		}
		root, _ = token.(xml.StartElement)
	}
	if root.Name.Local != "ltfsindex" {
		return fmt.Errorf("it begins with <%s>", shorten(root.Name.Local))
	}
	// A beginning only names the volume, which all versions do in the same way.
	if !p.beginning {
		version := ""
		for _, a := range root.Attr {
			if a.Name.Local == "version" {
				version = a.Value
			}
		}
		if !version2.MatchString(version) {
			return fmt.Errorf("its version is %q, and only 2.x is known", shorten(version))
		}
	}

	seen := fields{}
	err := p.children(func(start xml.StartElement) (err error) {
		name := start.Name.Local
		if p.beginning && name != "volumeuuid" && name != "generationnumber" && name != "directory" {
			return p.skip()
		}
		switch name {
		case "volumeuuid":
			p.ix.UUID, err = p.text(start)
		case "generationnumber":
			var n int64
			n, err = p.number(start)
			p.ix.Generation = uint64(n)
		case "updatetime":
			p.ix.Time, err = p.time(start)
		case "directory":
			err = p.root()
		default:
			return p.skip()
		}
		return cmp.Or(err, seen.add(start))
	})
	return cmp.Or(err, seen.need("volumeuuid", "generationnumber", "updatetime", "directory"))
}

func (p *parser) root() error {
	seen := fields{}
	err := p.children(func(start xml.StartElement) (err error) {
		switch {
		case start.Name.Local == "name":
			if p.ix.Name, err = p.name(start); err == nil && p.beginning {
				return errEnough
			}
		case start.Name.Local == "contents" && !p.beginning:
			err = p.contents("")
		default:
			return p.skip()
		}
		return cmp.Or(err, seen.add(start))
	})
	return cmp.Or(err, seen.need("name", "contents"))
}

// contents reads what is in a folder. The path of the folder ends with a slash, or is empty
// for the root.
func (p *parser) contents(folder string) error {
	return p.children(func(start xml.StartElement) error {
		switch start.Name.Local {
		case "file":
			return p.file(folder)
		case "directory":
			return p.directory(folder)
		}
		return p.skip()
	})
}

func (p *parser) entry() error {
	if p.entries++; p.entries > maxEntries {
		return fmt.Errorf("it has more than %d entries", maxEntries)
	}
	return nil
}

// path reads the name of an entry of a folder and returns its path.
func (p *parser) path(folder string, start xml.StartElement) (string, error) {
	name, err := p.name(start)
	if err != nil {
		return "", err
	}
	// Such a name would lead somewhere else, or nowhere.
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return "", fmt.Errorf("%q in the folder %q is no name", shorten(name), shorten(folder))
	}
	path := folder + name
	if len(path) > maxPath {
		return "", fmt.Errorf("the path %q is longer than %d bytes", shorten(path), maxPath)
	}
	if p.pathBytes += len(path); p.pathBytes > maxPathBytes {
		return "", fmt.Errorf("its paths have more than %d bytes", maxPathBytes)
	}
	return path, nil
}

func (p *parser) directory(parent string) error {
	if err := p.entry(); err != nil {
		return err
	}
	path, seen := "", fields{}
	err := p.children(func(start xml.StartElement) (err error) {
		switch start.Name.Local {
		case "name":
			path, err = p.path(parent, start)
		case "contents":
			// LTFS always writes the name first. To wait for it would mean to keep the contents.
			if path == "" {
				return errors.New("the contents of a folder come before its name")
			}
			err = p.contents(path + "/")
		default:
			return p.skip()
		}
		return cmp.Or(err, seen.add(start))
	})
	if err = cmp.Or(err, seen.need("name", "contents")); err != nil && path == "" {
		return fmt.Errorf("a folder in %q: %w", shorten(parent), err)
	}
	return err
}

func (p *parser) file(folder string) error {
	if err := p.entry(); err != nil {
		return err
	}
	f, seen, link := File{}, fields{}, false
	err := p.children(func(start xml.StartElement) (err error) {
		switch start.Name.Local {
		case "name":
			f.Path, err = p.path(folder, start)
		case "length":
			f.Size, err = p.number(start)
		case "modifytime":
			f.ModTime, err = p.time(start)
		case "fileuid":
			var n int64
			n, err = p.number(start)
			f.number = uint64(n)
		case "extentinfo":
			f.Extents, err = p.extents()
		case "symlink":
			link = true
			return p.skip()
		default:
			return p.skip()
		}
		return cmp.Or(err, seen.add(start))
	})
	if err = cmp.Or(err, seen.need("name", "length", "modifytime")); err == nil && !link {
		err = f.arrange()
	}
	if err != nil {
		if f.Path == "" {
			return fmt.Errorf("a file in %q: %w", shorten(folder), err)
		}
		return fmt.Errorf("%q: %w", shorten(f.Path), err)
	}
	if !link {
		p.ix.Files = append(p.ix.Files, f)
	}
	return nil
}

func (p *parser) extents() ([]Extent, error) {
	var list []Extent
	err := p.children(func(start xml.StartElement) error {
		if start.Name.Local != "extent" {
			return p.skip()
		}
		if err := p.entry(); err != nil {
			return err
		}
		e, err := p.extent()
		if err != nil {
			return fmt.Errorf("extent %d: %w", len(list)+1, err)
		}
		list = append(list, e)
		return nil
	})
	return list, err
}

func (p *parser) extent() (e Extent, err error) {
	seen := fields{}
	err = p.children(func(start xml.StartElement) (err error) {
		switch start.Name.Local {
		case "partition":
			var letter string
			letter, err = p.text(start)
			switch letter {
			case p.label.Index:
				e.Partition = p.label.Index
			case p.label.Data:
				e.Partition = p.label.Data
			default:
				err = cmp.Or(err, fmt.Errorf("there is no partition %q", shorten(letter)))
			}
		case "startblock":
			e.Block, err = p.number(start)
		case "byteoffset":
			e.ByteOffset, err = p.number(start)
		case "bytecount":
			e.Bytes, err = p.number(start)
		case "fileoffset":
			e.FileOffset, err = p.number(start)
		default:
			return p.skip()
		}
		return cmp.Or(err, seen.add(start))
	})
	if err = cmp.Or(err, seen.need("partition", "startblock", "byteoffset", "bytecount", "fileoffset")); err != nil {
		return Extent{}, err
	}
	// So that no sum of them overflows later.
	if e.ByteOffset > math.MaxInt64-e.Bytes || e.Block > math.MaxInt64-e.ByteOffset-e.Bytes ||
		e.FileOffset > math.MaxInt64-e.Bytes {
		return Extent{}, errors.New("it ends behind every possible block")
	}
	return e, nil
}

// arrange puts the extents into the order of the file and checks them, and notes where the
// data begins.
func (f *File) arrange() error {
	f.Extents = slices.DeleteFunc(f.Extents, func(e Extent) bool { return e.Bytes == 0 })
	slices.SortFunc(f.Extents, func(a, b Extent) int { return cmp.Compare(a.FileOffset, b.FileOffset) })
	end := int64(0)
	for _, e := range f.Extents {
		if e.FileOffset < end {
			return fmt.Errorf("two extents have the byte %d", e.FileOffset)
		}
		end = e.FileOffset + e.Bytes
	}
	if end > f.Size {
		return fmt.Errorf("its extents end at byte %d, but it has %d bytes", end, f.Size)
	}
	if len(f.Extents) > 0 {
		f.Position = tape.Position{Partition: f.Extents[0].Partition, Block: f.Extents[0].Block}
	}
	return nil
}

// unique checks that no two files have the same path, and that no file is a folder too.
func (p *parser) unique() error {
	files := make(map[string]bool, len(p.ix.Files))
	for _, f := range p.ix.Files {
		if files[f.Path] {
			return fmt.Errorf("the file %q is there twice", shorten(f.Path))
		}
		files[f.Path] = true
	}
	for _, f := range p.ix.Files {
		for i, c := range f.Path {
			if c == '/' && files[f.Path[:i]] {
				return fmt.Errorf("%q is a file and a folder", shorten(f.Path[:i]))
			}
		}
	}
	return nil
}

// sort makes the same order as the List of a mounted volume in the package ltfs: by the
// numbers that LTFS gives to files, then by place. A file without a place goes before the
// next one that has one.
func (p *parser) sort() {
	files := p.ix.Files
	slices.SortFunc(files, func(a, b File) int {
		return cmp.Or(cmp.Compare(a.number, b.number), strings.Compare(a.Path, b.Path))
	})
	type placed struct {
		File
		at tape.Position
	}
	list := make([]placed, len(files))
	at := tape.Position{Partition: "~", Block: math.MaxInt64}
	for i := len(files) - 1; i >= 0; i-- {
		if len(files[i].Extents) > 0 {
			at = files[i].Position
		}
		list[i] = placed{files[i], at}
	}
	slices.SortStableFunc(list, func(a, b placed) int {
		return cmp.Or(strings.Compare(a.at.Partition, b.at.Partition), cmp.Compare(a.at.Block, b.at.Block))
	})
	for i, f := range list {
		files[i] = f.File
	}
}
