package summary

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// Handler gets what ReadBundle finds, in the order of the stream. An error of one of the
// functions ends the reading, and ReadBundle returns it. A function can be nil.
type Handler struct {
	Header func(Header) error
	// Entry gets the line too. An entry can come for a path that was there before. Then it
	// replaces the earlier one.
	Entry func(line int, e Entry) error
	// File gets each picture that an entry names, and each file of the view. The name is
	// that in the bundle, such as "pictures/12.png" or "view/index.html". The first bytes
	// of a picture can be anything; see PictureType.
	File func(name string, size int64, content io.Reader) error
	// Problem gets what was left out, and why.
	Problem func(Problem)
}

// Problem is something that does not keep tapeshelf from using the rest of a bundle.
type Problem struct {
	Line   int    // of summary.jsonl, or 0
	File   string // in the bundle, if Line is 0
	Reason string
}

func (p Problem) String() string {
	if p.Line > 0 {
		return fmt.Sprintf("line %d: %s", p.Line, p.Reason)
	}
	return p.File + ": " + p.Reason
}

// Counts is what a bundle had.
type Counts struct {
	Entries      int // also those that a later line replaces
	LeftOut      int // entries that break a rule
	Pictures     int
	PictureBytes int64
	Unused       int // pictures that no entry names
	NoPicture    int // pictures that an entry names and that are missing or too large
	ViewFiles    int
	ViewBytes    int64
	Bytes        int64 // of the stream
}

// ReadBundle reads a bundle. The error is ErrRefused, that of the context, one of the
// connection, or one of a function of the Handler.
//
// It asks the context before each read, but it cannot end a read that hangs. The body of an
// HTTP response does that by itself if the request had the same context.
func ReadBundle(ctx context.Context, in io.Reader, limits Limits, to Handler) (Counts, error) {
	r := &reader{
		in: &source{ctx: ctx, in: in, limit: limits.Bytes}, limits: limits, to: to,
		seed: maphash.MakeSeed(), paths: map[uint64]int{}, pictures: map[uint64]*picture{}, view: map[string]bool{},
	}
	err := r.read()
	if r.in.ended && !errors.Is(err, ErrRefused) {
		// Nobody reads on after the end of the tar, so the stream ended before it. The error
		// may be that of a function of the handler, which only knows that its copy failed.
		err = r.broken(cmp.Or(r.in.err, io.ErrUnexpectedEOF))
	}
	r.counts.Bytes = r.in.read
	return r.counts, err
}

type reader struct {
	in     *source
	limits Limits
	to     Handler
	counts Counts

	// Hashes and not texts, so that 200,000 long names do not fill the memory. The seed is
	// another one each time, so nobody can make two names with the same hash on purpose.
	seed     maphash.Seed
	paths    map[uint64]int      // the line of each path
	pictures map[uint64]*picture // those that the entries name
	view     map[string]bool     // in small letters; true for a file, false for a folder
}

type picture struct {
	line  int // of the first entry that names it
	found bool
}

func (r *reader) problem(p Problem) {
	if r.to.Problem != nil {
		r.to.Problem(p)
	}
}

func (r *reader) read() error {
	archive := tar.NewReader(r.in)
	first := true
	for {
		h, err := archive.Next()
		// The package tar also accepts a stream that just stops between two files. But then
		// nobody knows whether there was more.
		if err == io.EOF && !r.in.ended {
			return r.finish(first)
		}
		if err != nil {
			if first && r.in.err == nil && r.in.read > 0 && r.in.read <= tarBlock {
				return r.notTar()
			}
			return r.broken(err)
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue // tar adds them by itself, and they have no content
		}
		if err := regular(h); err != nil {
			return err
		}
		if first != (h.Name == entriesFile) {
			if first {
				return refused("its first file is %s, and not %s", quote(h.Name), entriesFile)
			}
			return refused("%s is there twice", entriesFile)
		}
		if first {
			first = false
			err = r.summary(archive)
		} else {
			err = r.file(h.Name, h.Size, archive)
		}
		if err != nil {
			return err
		}
	}
}

// finish checks what only the end shows.
func (r *reader) finish(empty bool) error {
	if empty {
		return refused("it has no file %s", entriesFile)
	}
	if r.counts.ViewFiles > 0 && !r.view[viewIndex] {
		return refused("%s has no %s", view, viewIndex)
	}
	missing := slices.DeleteFunc(slices.Collect(maps.Values(r.pictures)), func(p *picture) bool { return p.found })
	slices.SortFunc(missing, func(a, b *picture) int { return cmp.Compare(a.line, b.line) })
	for _, p := range missing {
		r.counts.NoPicture++
		r.problem(Problem{Line: p.line, Reason: "its picture is not in the bundle"})
	}
	return nil
}

// regular says why something in the tar is not a file with a good name.
func regular(h *tar.Header) error {
	switch h.Typeflag {
	case tar.TypeReg, tar.TypeGNUSparse:
	case tar.TypeLink, tar.TypeSymlink:
		return refused("%s is a link, and only files can be in it", quote(h.Name))
	default:
		return refused("%s is neither a file nor a folder", quote(h.Name))
	}
	// A few bytes of a sparse file can stand for any number of zeros.
	sparse := h.Typeflag == tar.TypeGNUSparse
	for key := range h.PAXRecords {
		sparse = sparse || strings.HasPrefix(key, "GNU.sparse.")
	}
	if sparse {
		return refused("%s is a sparse file, and only ordinary ones can be in it", quote(h.Name))
	}
	if why := badName(h.Name); why != "" {
		return refused("the name %s %s", quote(h.Name), why)
	}
	return nil
}

// file reads a file after summary.jsonl. One that has no meaning in this version is
// skipped, so that later ones can add something.
func (r *reader) file(name string, size int64, content io.Reader) error {
	if rest, ok := strings.CutPrefix(name, pictures); ok {
		return r.picture(name, rest, size, content)
	}
	if rest, ok := strings.CutPrefix(name, view); ok {
		return r.viewFile(name, rest, size, content)
	}
	return nil
}

func (r *reader) picture(name, rest string, size int64, content io.Reader) error {
	if strings.Contains(rest, "/") {
		return refused("%s is in a folder below %s", quote(name), pictures)
	}
	p := r.pictures[maphash.String(r.seed, name)]
	switch {
	case p == nil:
		r.counts.Unused++
		return nil
	case p.found:
		return refused("%s is there twice", quote(name))
	}
	p.found = true
	if size > r.limits.Picture {
		r.counts.NoPicture++
		r.problem(Problem{File: name, Reason: fmt.Sprintf("the picture has %d bytes, and %d are allowed", size, r.limits.Picture)})
		return nil
	}
	r.counts.Pictures++
	r.counts.PictureBytes += size
	return r.handOut(name, size, content)
}

// viewPart is what a file or a folder of a view can be called. A view is written to tapes,
// and every system has to be able to read it there.
var viewPart = regexp.MustCompile(`^[A-Za-z0-9_-]([A-Za-z0-9._-]*[A-Za-z0-9_-])?$`)

func (r *reader) viewFile(name, rest string, size int64, content io.Reader) error {
	for part := range strings.SplitSeq(rest, "/") {
		if !viewPart.MatchString(part) {
			return refused("%s: a file of a view can only have the letters a to z, digits, \".\", \"_\" and \"-\" in its name, and no \".\" at the beginning or the end", quote(name))
		}
	}
	// Some systems do not tell capital letters from small ones.
	folded := strings.ToLower(rest)
	if folded == "data.js" || strings.HasPrefix(folded, "pictures-") {
		return refused("%s has a name that tapeshelf uses for its own files", quote(name))
	}
	if _, there := r.view[folded]; there {
		return refused("%s is there twice, perhaps with other capital letters", quote(name))
	}
	for i := range folded {
		if folded[i] == '/' {
			if r.view[folded[:i]] {
				return refused("%s is in a folder that is also a file", quote(name))
			}
			r.view[folded[:i]] = false
		}
	}
	// The index has to have exactly this name.
	r.view[folded] = folded != viewIndex || rest == viewIndex
	if r.counts.ViewFiles++; r.counts.ViewFiles > r.limits.ViewFiles {
		return refused("%s has more than %d files", view, r.limits.ViewFiles)
	}
	if size > r.limits.ViewBytes-r.counts.ViewBytes {
		return refused("%s has more than %d bytes", view, r.limits.ViewBytes)
	}
	r.counts.ViewBytes += size
	return r.handOut(name, size, content)
}

func (r *reader) handOut(name string, size int64, content io.Reader) error {
	if r.to.File == nil {
		return nil
	}
	return r.to.File(name, size, content)
}

// summary reads summary.jsonl.
func (r *reader) summary(in io.Reader) error {
	lines := bufio.NewReaderSize(in, r.limits.Line+1) // with the end of the line
	header := false
	why := "" // the first entry was left out
	for n := 1; ; n++ {
		line, err := lines.ReadSlice('\n')
		long := err == bufio.ErrBufferFull
		for err == bufio.ErrBufferFull {
			_, err = lines.ReadSlice('\n')
		}
		if err != nil && err != io.EOF {
			return r.broken(err)
		}
		line = bytes.TrimSpace(line)
		long = long || len(line) > r.limits.Line
		switch {
		case len(line) == 0 && !long:
		case !header:
			if long {
				return refused("the first line of %s has more than %d bytes", entriesFile, r.limits.Line)
			}
			h, err := parseHeader(line)
			if err != nil {
				return refused("the first line of %s: %s", entriesFile, err)
			}
			header = true
			if r.to.Header != nil {
				if err := r.to.Header(h); err != nil {
					return err
				}
			}
		default:
			if r.counts.Entries+r.counts.LeftOut == r.limits.Entries {
				return refused("it has more than %d entries", r.limits.Entries)
			}
			var e Entry
			wrong := fmt.Errorf("it has more than %d bytes", r.limits.Line)
			if !long {
				e, wrong = parseEntry(line)
			}
			if wrong != nil {
				r.counts.LeftOut++
				r.problem(Problem{Line: n, Reason: wrong.Error()})
				why = cmp.Or(why, fmt.Sprintf("line %d: %s", n, wrong))
				break
			}
			if err := r.entry(n, e); err != nil {
				return err
			}
		}
		if err == io.EOF {
			break
		}
	}
	if !header {
		return refused("%s is empty", entriesFile)
	}
	// Something is wrong with the program, and nobody wants the good result of yesterday
	// replaced by nothing.
	if r.counts.Entries == 0 && r.counts.LeftOut > 0 {
		return refused("none of its %d entries can be used; %s", r.counts.LeftOut, why)
	}
	return nil
}

func (r *reader) entry(line int, e Entry) error {
	r.counts.Entries++
	path := maphash.String(r.seed, e.Path)
	if before := r.paths[path]; before > 0 {
		r.problem(Problem{Line: before, Reason: fmt.Sprintf("line %d has the same path, and replaces it", line)})
	}
	r.paths[path] = line
	if e.Picture != "" {
		if name := maphash.String(r.seed, e.Picture); r.pictures[name] == nil {
			r.pictures[name] = &picture{line: line}
		}
	}
	if r.to.Entry == nil {
		return nil
	}
	return r.to.Entry(line, e)
}

// broken explains an error of the stream.
func (r *reader) broken(err error) error {
	switch {
	case r.in.ctx.Err() != nil:
		return context.Cause(r.in.ctx)
	case errors.Is(err, errTooLarge):
		return refused("it has more than %d bytes", r.limits.Bytes)
	case errors.Is(err, io.EOF) && r.in.read == 0:
		return refused("it is empty")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET):
		return refused("it ends in the middle; perhaps the exporter has stopped, or the connection was cut")
	case errors.Is(err, tar.ErrHeader), errors.Is(err, tar.ErrFieldTooLong):
		return refused("its tar stream is damaged after %d bytes", r.in.read)
	}
	return &connectionError{err, r.in.read}
}

// connectionError is for the user, who has no use for the text of the cause: it is for
// programmers, and can have addresses in it.
type connectionError struct {
	cause error
	read  int64
}

func (e *connectionError) Error() string {
	return fmt.Sprintf("the connection broke after %d bytes", e.read)
}
func (e *connectionError) Unwrap() error { return e.cause }

// tarBlock is what a tar stream consists of. The first one names the first file.
const tarBlock = 512

// compressed has the first bytes of what people compress a tar with.
var compressed = []struct{ first, name string }{
	{"\x1f\x8b", "gzip"}, {"\x28\xb5\x2f\xfd", "zstd"}, {"BZh", "bzip2"}, {"\xfd7zXZ\x00", "xz"}, {"PK\x03\x04", "zip"},
}

func (r *reader) notTar() error {
	for _, c := range compressed {
		if strings.HasPrefix(string(r.in.first), c.first) {
			return refused("it is compressed with %s, and has to be a tar stream without compression", c.name)
		}
	}
	return refused("it is not a tar stream; it begins with %s", quote(string(r.in.first)))
}

var errTooLarge = errors.New("too large")

// source counts what is read, and knows why the stream has ended.
type source struct {
	ctx   context.Context
	in    io.Reader
	limit int64
	read  int64
	first []byte

	pending error // came together with the last bytes
	ended   bool  // the reader has seen the end of the stream, or an error instead of it
	err     error // the one that it has seen, unless it was only the end
}

func (s *source) Read(p []byte) (int, error) {
	if s.ended {
		return 0, cmp.Or(s.err, io.EOF)
	}
	if s.pending == nil {
		s.pending = s.ctx.Err()
	}
	if s.pending == nil && s.read == s.limit {
		s.pending = errTooLarge
	}
	if s.pending != nil {
		s.ended = true
		if s.pending != io.EOF {
			s.err = s.pending
		}
		return 0, s.pending
	}
	n, err := s.in.Read(p[:min(int64(len(p)), s.limit-s.read)])
	s.read += int64(n)
	s.pending = err
	if len(s.first) < 12 {
		s.first = append(s.first, p[:min(n, 12-len(s.first))]...)
	}
	if n == 0 && err != nil {
		return s.Read(nil) // the branch above notes the error
	}
	return n, nil
}
