package ontape

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Kind says what a line of the manifest is about.
type Kind string

const (
	Whole   Kind = "file"    // a file that is on the tape under its own name
	Packed  Kind = "pack"    // a file in a pack
	Part    Kind = "part"    // a part of a file that is larger than a tape
	Same    Kind = "copy"    // a file that is not there itself; another one has the same content
	Unknown Kind = "unknown" // something on the tape that tapeshelf has not written
	// Earlier is a file that a snapshot on this tape has, and only an earlier tape of its chain. Everything
	// about the place is about that tape. Such a line says nothing about this one, so only
	// Folder.Earlier returns it.
	Earlier Kind = "earlier"
)

// Line is a line of the manifest: a path of the NAS, and where its content is on the tape.
// Whatever the Kind is, Length bytes of the file Name from Offset on are the content, or a
// part of it.
type Line struct {
	Kind Kind
	// Partition and Block say where Name begins on the tape. An empty file has no place.
	Partition string
	Block     int64
	Offset    int64
	Length    int64
	// Size is that of the whole file at Path. Only a part has less, from PartOffset on.
	Size       int64
	PartOffset int64
	SHA256     Hash // of the whole file; zero for Unknown
	Modified   time.Time
	// WrittenAt and VerifiedAt are for the tape. They are zero if it is not known or if the
	// file was not read back yet.
	WrittenAt, VerifiedAt time.Time
	Version               int64 // of the file at Path, from 1 on; the numbers are those of the catalog
	Outdated              bool  // the tape has something of a newer version too

	Name string // on the tape: Path itself, a pack, a part, or a name in _tapeshelf/versions
	Path string // below the storage folder
	// WrittenAs is the path under which the content was written, for Same. That is also its
	// name in the pack.
	WrittenAs string
	Item      string

	// Owner is nil and Attributes is empty if nobody has looked, or if the user did not want
	// them on the tape. Nothing says how many attributes were left out.
	Owner      *filemeta.Owner
	Attributes filemeta.Attributes

	// PartSHA256 is the hash of the part itself, if the content is one; otherwise zero.
	PartSHA256 Hash
	// Snapshots are those on the tape that have the file at Path with this content.
	Snapshots catalog.SnapshotNumbers
	// Tape is the number of the tape that has the content, for Earlier. It is "" for this tape.
	Tape string
}

// columns are the header. The columns with names are together and in quotation marks, and no name has one
// in it. So simple tools can divide a line at the quotation marks, and the part before the
// first one at the commas. A new column comes at the end.
var columns = []string{
	"kind", "partition", "block", "offset", "length", "size", "part_offset", "sha256", "modified",
	"written_at", "verified_at", "version", "outdated", "escaped", "file", "path", "written_as", "item",
	"owner", "mode", "attributes", "part_sha256", "snapshots", "tape",
}

// alwaysThere is how many of the columns a manifest must have. Older ones have only these.
const alwaysThere = 18

// appendTo adds the line to b. A name can have any byte, and the manifest has to stay text
// with one line for each file. So if one of the names has control characters, quotation
// marks or bytes that are not UTF-8, all names of the line are escaped. That is rare enough
// to say so in a column, and nobody else has to think about backslashes.
func (l *Line) appendTo(b []byte) []byte {
	number := func(n int64) { b = append(strconv.AppendInt(b, n, 10), ',') }
	moment := func(t time.Time) {
		if !t.IsZero() {
			b = t.UTC().AppendFormat(b, time.RFC3339Nano)
		}
		b = append(b, ',')
	}
	flag := func(is bool) {
		if is {
			number(1)
		} else {
			number(0)
		}
	}
	b = append(append(b, l.Kind...), ',')
	b = append(append(b, l.Partition...), ',')
	for _, n := range []int64{l.Block, l.Offset, l.Length, l.Size, l.PartOffset} {
		number(n)
	}
	if l.Kind != Unknown {
		b = append(b, l.SHA256.String()...)
	}
	b = append(b, ',')
	moment(l.Modified)
	moment(l.WrittenAt)
	moment(l.VerifiedAt)
	number(l.Version)
	flag(l.Outdated)
	escaped := l.escaped()
	flag(escaped)
	for i, text := range []string{l.Name, l.Path, l.WrittenAs, l.Item} {
		if i > 0 {
			b = append(b, ',')
		}
		if escaped {
			text = escape(text)
		}
		b = append(append(append(b, '"'), text...), '"')
	}
	b = append(b, ',')
	if l.Owner != nil {
		b = append(append(b, l.Owner.Numbers()...), ',')
		b = append(append(b, l.Owner.Octal()...), ',')
	} else {
		b = append(b, ",,"...)
	}
	b = append(b, l.Attributes.Text()...)
	b = append(b, ',')
	if l.PartSHA256 != (Hash{}) {
		b = append(b, l.PartSHA256.String()...)
	}
	b = append(append(b, ','), l.Snapshots.String()...)
	b = append(append(b, ','), l.Tape...)
	return append(b, '\n')
}

func appendHeader(b []byte) []byte { return append(append(b, strings.Join(columns, ",")...), '\n') }

func (l *Line) escaped() bool { return odd(l.Name) || odd(l.Path) || odd(l.WrittenAs) || odd(l.Item) }

func odd(name string) bool {
	return !utf8.ValidString(name) || strings.ContainsFunc(name, special)
}

func special(r rune) bool { return r < ' ' || r == 0x7f || r == '"' }

// escape writes a name so that printf %b of any shell gives it back: \\ for a backslash,
// and \0 with three octal digits for any other byte that cannot be there.
func escape(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); {
		r, n := utf8.DecodeRuneInString(name[i:])
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case special(r) || r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\0%03o`, name[i])
		default:
			b.WriteString(name[i : i+n])
		}
		i += n
	}
	return b.String()
}

func unescape(text string) (string, error) {
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(text, `\`)
		b.WriteString(before)
		if !found {
			return b.String(), nil
		}
		if after, ok := strings.CutPrefix(rest, `\`); ok {
			b.WriteByte('\\')
			text = after
			continue
		}
		if len(rest) < 4 || rest[0] != '0' {
			return "", errors.New("a backslash without a meaning")
		}
		code, err := strconv.ParseUint(rest[1:4], 8, 8)
		if err != nil {
			return "", errors.New("a backslash without a meaning")
		}
		b.WriteByte(byte(code))
		text = rest[4:]
	}
}

// maxLine is more than three paths of 4096 bytes need if every byte is escaped.
const maxLine = 1 << 18

// No list that tapeshelf writes comes near these numbers. The catalog adds them up, so one that is damaged or forged
// could make a total too large for the database, and then no scan could store anything any more.
const (
	maxBytes   = 1 << 50 // of a file, and for its place on the tape: 1,000 TB, many times what a tape holds
	maxTotal   = 1 << 56 // of all files in a list together, also of those that are not there themselves
	maxVersion = 1 << 31
)

// maxWindow is how much memory a decompressor may use. zstd itself accepts no more either
// without being told to.
const maxWindow = 128 << 20

// Manifest calls each for every line, in the order of the tape. An error of each ends it.
// Lines of a kind that this version does not know are left out, and so are those of the kind Earlier, because
// they are about files that are not on this tape.
//
// If the result is an ErrDamaged, the lines before the damage were read all the same. They
// can be used if there is nothing better, because a file is known by its SHA256.
func (f *Folder) Manifest(ctx context.Context, each func(Line) error) error {
	return f.manifest(ctx, func(l Line) error {
		if l.Kind == Earlier {
			return nil
		}
		return each(l)
	})
}

// Earlier calls each for every file that a snapshot on this tape has and only an earlier tape of its chain. Together
// with what Manifest says for the same number, this is the whole snapshot. The errors are those of
// Manifest.
func (f *Folder) Earlier(ctx context.Context, each func(Line) error) error {
	return f.manifest(ctx, func(l Line) error {
		if l.Kind != Earlier {
			return nil
		}
		return each(l)
	})
}

func (f *Folder) manifest(ctx context.Context, each func(Line) error) error {
	return f.file(ctx, manifestFile, func(in io.Reader) error {
		z, err := zstd.NewReader(in, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxWindow))
		if err != nil {
			return err
		}
		defer z.Close()
		return f.lines(ctx, z, each)
	})
}

func (f *Folder) lines(ctx context.Context, in io.Reader, each func(Line) error) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 1<<16), maxLine)
	var fields []string
	var places []int // of columns, in the file
	var n int64      // lines without the header
	var total int64  // of their sizes
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		if fields, err = split(scanner.Text(), fields[:0]); err != nil {
			return damaged(manifestFile, fmt.Errorf("line %d: %w", n+1, err))
		}
		if places == nil {
			for n, column := range columns {
				i := slices.Index(fields, column)
				if i < 0 && n < alwaysThere {
					return damaged(manifestFile, fmt.Errorf("it has no column %q", column))
				}
				places = append(places, i)
			}
			continue
		}
		// More lines than tape.json says would be no harm, but there could be no end of them.
		if n++; n > f.ManifestLines {
			return damaged(manifestFile, fmt.Errorf("it has more than %d lines", f.ManifestLines))
		}
		line, known, err := parse(fields, places)
		if err != nil {
			return damaged(manifestFile, fmt.Errorf("line %d: %w", n, err))
		}
		if !known {
			continue
		}
		if total += line.Size; total > maxTotal {
			return damaged(manifestFile, fmt.Errorf("line %d: no tape can have so many bytes of files", n))
		}
		if line.Kind == Earlier != (line.Tape != "") || line.Tape != "" && !f.Chain.names(line.Tape) {
			return damaged(manifestFile, fmt.Errorf("line %d: the tape %q cannot have what the kind %q says", n, line.Tape, line.Kind))
		}
		if err := each(line); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return damaged(manifestFile, fmt.Errorf("after line %d: %w", n, err))
	}
	if n < f.ManifestLines {
		return damaged(manifestFile, fmt.Errorf("it ends after line %d of %d", n, f.ManifestLines))
	}
	return nil
}

// split divides a line at its commas. A field can be in quotation marks.
func split(line string, fields []string) ([]string, error) {
	for {
		var field string
		if rest, ok := strings.CutPrefix(line, `"`); ok {
			at := 0
			for {
				i := strings.IndexByte(rest[at:], '"')
				if i < 0 {
					return nil, errors.New("a quotation mark is missing")
				}
				at += i
				if !strings.HasPrefix(rest[at+1:], `"`) {
					break
				}
				at += 2
			}
			field, line = strings.ReplaceAll(rest[:at], `""`, `"`), rest[at+1:]
			if line != "" && line[0] != ',' {
				return nil, errors.New("there is something after a quotation mark")
			}
		} else {
			i := strings.IndexByte(line, ',')
			if i < 0 {
				i = len(line)
			}
			field, line = line[:i], line[i:]
		}
		fields = append(fields, field)
		if line == "" {
			return fields, nil
		}
		line = line[1:]
	}
}

// parse makes a Line of the fields. places has the place of each of columns in them, or -1.
func parse(fields []string, places []int) (l Line, known bool, err error) {
	at := 0
	next := func() string {
		at++
		switch place := places[at-1]; {
		case place < 0:
			return ""
		case place < len(fields):
			return fields[place]
		}
		err = errors.New("it is too short")
		return ""
	}
	wrong := func(text string) {
		if err == nil {
			err = fmt.Errorf("%q cannot be in the column %s", text, columns[at-1])
		}
	}
	number := func(most int64) int64 {
		text := next()
		n, parseErr := strconv.ParseInt(text, 10, 64)
		if parseErr != nil || n < 0 || n > most {
			wrong(text)
		}
		return n
	}
	moment := func() time.Time {
		text := next()
		if text == "" {
			return time.Time{}
		}
		t, parseErr := time.Parse(time.RFC3339Nano, text)
		if parseErr != nil {
			wrong(text)
		}
		return t
	}
	flag := func() bool {
		text := next()
		if text != "0" && text != "1" {
			wrong(text)
		}
		return text == "1"
	}

	l.Kind = Kind(next())
	if err != nil || !slices.Contains([]Kind{Whole, Packed, Part, Same, Unknown, Earlier}, l.Kind) {
		return l, false, err
	}
	l.Partition = next()
	l.Block, l.Offset, l.Length, l.Size, l.PartOffset = number(maxBytes), number(maxBytes), number(maxBytes), number(maxBytes), number(maxBytes)
	if text := next(); (text != "" || l.Kind != Unknown) && l.SHA256.UnmarshalText([]byte(text)) != nil {
		wrong(text)
	}
	l.Modified, l.WrittenAt, l.VerifiedAt, l.Version, l.Outdated = moment(), moment(), moment(), number(maxVersion), flag()
	escaped := flag()
	for _, name := range []*string{&l.Name, &l.Path, &l.WrittenAs, &l.Item} {
		text := next()
		*name = text
		if escaped {
			var escapeErr error
			if *name, escapeErr = unescape(text); escapeErr != nil {
				wrong(text)
			}
		}
		// Whoever restores a file creates it under this path.
		if (*name != "" || name == &l.Name || name == &l.Path) && !inside(*name) {
			wrong(text)
		}
	}
	if owner, mode := next(), next(); owner != "" || mode != "" {
		var ownerErr error
		if l.Owner, ownerErr = filemeta.ParseOwner(owner, mode); ownerErr != nil {
			wrong(owner + "," + mode)
		}
	}
	if text := next(); text != "" {
		var attributesErr error
		if l.Attributes, attributesErr = filemeta.ParseText(text); attributesErr != nil && err == nil {
			err = attributesErr // without the text, which may be secret
		}
	}
	if text := next(); text != "" && l.PartSHA256.UnmarshalText([]byte(text)) != nil {
		wrong(text)
	}
	if text := next(); text != "" {
		var numbersErr error
		if l.Snapshots, numbersErr = catalog.ParseSnapshotNumbers(text); numbersErr != nil {
			wrong(text)
		}
	}
	l.Tape = next()
	if err != nil {
		return l, false, err
	}
	switch {
	case tape.ValidatePath(l.Name) != nil:
		err = fmt.Errorf("no file on a tape can be %q", l.Name)
	case l.PartOffset > l.Size-l.Length:
		err = fmt.Errorf("%d bytes from %d on are not in a file of %d", l.Length, l.PartOffset, l.Size)
	case l.Length != l.Size && l.Kind != Part && l.Kind != Same && l.Kind != Earlier:
		err = fmt.Errorf("only %d of %d bytes are there", l.Length, l.Size)
	}
	return l, err == nil, err
}

// inside says whether a path stays in the folder to which it is added.
func inside(name string) bool {
	if strings.ContainsRune(name, 0) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// ErrTooLarge means that the catalog has more bytes than the caller has room for.
var ErrTooLarge = errors.New("the catalog on the tape is larger than expected")

// Catalog writes the copy of the catalog to w, as a database that store.Open accepts under
// the name store.FileName. It writes at most limit bytes, because a few kilobytes on a
// tape can fill any disk. Only if the result is nil, w has got the right thing.
func (f *Folder) Catalog(ctx context.Context, w io.Writer, limit int64) error {
	return f.file(ctx, catalogFile, func(in io.Reader) error {
		to := &limited{w: w, left: limit}
		err := backup.Unpack(ctx, to, in)
		if err == nil || to.err != nil || ctx.Err() != nil {
			return errors.Join(to.err, ctx.Err())
		}
		return damaged(catalogFile, err)
	})
}

// limited remembers its error, to tell it from one of the tape.
type limited struct {
	w    io.Writer
	left int64
	err  error
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		l.err = ErrTooLarge
		return 0, l.err
	}
	n, err := l.w.Write(p)
	l.left -= int64(n)
	l.err = err
	return n, err
}
