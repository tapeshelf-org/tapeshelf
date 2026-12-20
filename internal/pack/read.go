package pack

import (
	"archive/tar"
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Volume is what reading needs of a tape.Volume.
type Volume interface {
	Stat(path string) (tape.File, error)
	Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error)
}

var _ Volume = tape.Volume(nil)

const (
	// gap is how much is read for nothing between two members, because it is faster
	// than to stop the tape and to position it.
	gap = 64 << 20
	// firstSkip is how much is left out after a place that cannot be read. LTFS writes
	// blocks of 512 KiB, and one block is readable or not. It doubles with every
	// failure, because a drive can try for minutes before it gives up.
	firstSkip = 512 << 10
)

// ReadOne writes the content of one file in a pack to w. It reads the headers of the
// member and its bytes, and nothing else. An error is one of those of Read, or that of
// w. Nothing that w got may be used before ReadOne has returned nil, because only the
// last byte completes the hash. With io.Discard, the file is only compared, as by Read without
// to.
func ReadOne(ctx context.Context, w io.Writer, v Volume, name string, e Entry) error {
	var result error
	to := func(Entry) (io.Writer, error) { return w, nil }
	if w == io.Discard {
		to = nil
	}
	err := Read(ctx, v, name, []Entry{e}, to, func(_ Entry, err error) error {
		result = err
		return nil
	})
	return cmp.Or(err, result)
}

// Read reads files of one pack in one pass and compares them with what was written. to
// says where the content of each goes; nil means that it is only compared, so that a
// damaged file in a pack can be named. done is called once for each entry after that, in
// the order of their offsets, with one of these errors:
//
//	nil                    the content is the one that was written
//	pipeline.ErrMismatch   the content or the headers are different, or the pack is shorter
//	tape.ErrMedia          the tape cannot be read there
//	fs.ErrNotExist         the volume does not have the pack
//
// The other files may be fine, so Read goes on. But after a place that cannot be read,
// it leaves out the files that are close to it, and they get a tape.ErrMedia too. To
// rescue them, try each of them again with ReadOne.
//
// An error of to, of a writer or of done ends Read, which returns it, as does the end of
// the context. An error of the drive or of the whole volume ends it with a
// *pipeline.TapeError. The pack is open meanwhile, so nothing else can use the volume.
//
// Without to, a volume that is a tape.Digester reads and hashes the files by itself, and only the
// headers and the hashes come here. The results are the same.
func Read(ctx context.Context, v Volume, name string, entries []Entry, to func(Entry) (io.Writer, error), done func(Entry, error) error) error {
	entries = slices.SortedFunc(slices.Values(entries), func(a, b Entry) int { return cmp.Compare(a.Offset, b.Offset) })
	r := &reader{ctx: ctx, volume: v, name: name, entries: entries}
	if full, ok := v.(tape.Volume); ok && to == nil {
		r.digester, _ = tape.As[tape.Digester](full)
	}
	defer r.close()
	file, missing := v.Stat(name)
	for _, e := range entries {
		if end := e.Offset + e.Size; end <= file.Size {
			r.end = max(r.end, end)
		}
	}
	for i, e := range entries {
		r.next = i
		target := &target{w: io.Discard}
		if to != nil {
			w, err := to(e)
			if err != nil {
				return err
			}
			target.w = w
		}
		err := missing
		if err == nil {
			err = r.entry(target, e)
		}
		if target.err != nil {
			return target.err
		}
		if ended := ctx.Err(); ended != nil {
			return ended
		}
		if tape.IsFinal(err) {
			return &pipeline.TapeError{Name: name, Err: err}
		}
		if err := done(e, err); err != nil {
			return err
		}
	}
	return nil
}

// Header is what a pack itself says about a file in it.
type Header struct {
	Name    string
	Size    int64
	ModTime time.Time
}

// Members returns what is in a pack that nobody has a list of. It reads the whole pack, and
// compares nothing.
func Members(ctx context.Context, v Volume, name string) (members []Header, err error) {
	in, err := v.Open(ctx, name, 0, tape.ToEnd)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	for r := tar.NewReader(bufio.NewReaderSize(in, 1<<20)); ; {
		h, err := r.Next()
		if err == io.EOF {
			return members, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		members = append(members, Header{Name: h.Name, Size: h.Size, ModTime: h.ModTime})
	}
}

// target remembers the error of a writer, to tell it from one of the tape.
type target struct {
	w   io.Writer
	err error
}

func (t *target) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	t.err = cmp.Or(t.err, err)
	return n, err
}

// reader reads a pack from its beginning to its end.
type reader struct {
	ctx    context.Context
	volume Volume
	name   string
	end    int64 // of the last entry that the pack can have
	// digester reads the pack in place of volume, if it is not nil.
	digester tape.Digester

	entries []Entry
	next    int // the entry that is read now

	in source // nil if nothing is open
	at int64
	// passed is where the content of the last entry ends that has the right place. It is more than at if
	// that was not read, because its headers are wrong.
	passed int64

	// After a failure, nothing before resume is tried. skip is how far that was away.
	resume, skip int64
}

// source is an open pack. Each method goes on behind the one before it, and returns how far it
// came.
type source interface {
	// reaches reports whether a skip to an offset works, for an entry whose content begins at front.
	reaches(to, front int64) bool
	skip(n int64) (int64, error)
	read(p []byte) (int, error) // all of p
	// content reads the content of an entry and gives it to w.
	content(w io.Writer, size int64) (n int64, sum [sha256.Size]byte, err error)
	close()
}

// fetched is a pack whose bytes come here.
type fetched struct {
	in   io.Closer
	from *bufio.Reader
}

func (f *fetched) reaches(int64, int64) bool { return true }

func (f *fetched) skip(n int64) (int64, error) { return io.CopyN(io.Discard, f.from, n) }

func (f *fetched) read(p []byte) (int, error) { return io.ReadFull(f.from, p) }

func (f *fetched) content(w io.Writer, size int64) (n int64, sum [sha256.Size]byte, err error) {
	hash := sha256.New()
	n, err = io.Copy(io.MultiWriter(w, hash), io.LimitReader(f.from, size))
	if err == nil && n < size {
		err = io.ErrUnexpectedEOF
	}
	return n, [sha256.Size]byte(hash.Sum(nil)), err
}

func (f *fetched) close() { f.in.Close() }

// misplaced says why a pack cannot have an entry, or returns nil.
func (r *reader) misplaced(e Entry) error {
	if e.Offset < headersSize(e.Name) || e.Size < 0 || e.Offset%blockSize != 0 {
		return fmt.Errorf("no file can be at %d", e.Offset)
	}
	if e.Offset+e.Size > r.end {
		return errors.New("the pack is too short")
	}
	return nil
}

func (r *reader) entry(w io.Writer, e Entry) error {
	if err := r.misplaced(e); err != nil {
		return r.mismatch(e, err)
	}
	front, err := r.before(e, headersSize(e.Name), mostFront)
	r.passed = e.Offset + e.Size
	if err != nil {
		return err
	}
	// The headers are longer if there are extended attributes.
	length := marked(front[:len(front)-blockSize], e.Name) + 2*blockSize
	if length > e.Offset {
		return r.mismatch(e, errors.New("the header is not as it was written"))
	}
	if length > int64(len(front)) {
		if front, err = r.before(e, length, length); err != nil {
			return err
		}
	}
	if err := matches(front[int64(len(front))-length:], e); err != nil {
		return r.mismatch(e, err)
	}
	n, sum, err := r.in.content(w, e.Size)
	r.at += n
	if err != nil {
		return r.failed(err)
	}
	r.skip = 0
	if sum != e.SHA256 {
		return r.mismatch(e, errors.New("the content is different"))
	}
	return nil
}

// near reports whether a place is reached faster by reading on from at than by opening the pack there.
func near(at, place int64) bool { return place >= at && place-at <= gap }

// before reads what is in front of the content of an entry: least bytes, and up to most if
// the tape passes them anyway. So nothing is read again for longer headers, and a damaged
// place in front of the headers does no harm.
func (r *reader) before(e Entry, least, most int64) ([]byte, error) {
	start := e.Offset - least
	if start < r.resume {
		return nil, fmt.Errorf("%s in %s: %w: it is close to a place that cannot be read", e.Name, r.name, tape.ErrMedia)
	}
	if r.in != nil && near(r.at, start) {
		from := r.at
		if r.passed <= start {
			from = max(from, r.passed)
		}
		start = max(from, e.Offset-most)
	}
	if err := r.move(start, e.Offset); err != nil {
		return nil, r.failed(err)
	}
	front := make([]byte, e.Offset-start)
	n, err := r.in.read(front)
	if r.at += int64(n); err != nil {
		return nil, r.failed(err)
	}
	return front, nil
}

func (r *reader) mismatch(e Entry, why error) error {
	return fmt.Errorf("%s at %d in %s: %w: %w", e.Name, e.Offset, r.name, pipeline.ErrMismatch, why)
}

// move goes to an offset, from where everything up to front is read next. It reads on if that is not
// far away.
func (r *reader) move(to, front int64) error {
	if r.in != nil && near(r.at, to) && r.in.reaches(to, front) {
		n, err := r.in.skip(to - r.at)
		r.at += n
		return err
	}
	r.close()
	r.at = to
	if r.digester != nil {
		r.in = digest(r.ctx, r.digester, r.plan(to))
		return nil
	}
	in, err := r.volume.Open(r.ctx, r.name, to, r.end-to)
	if err != nil {
		return err
	}
	r.in = &fetched{in, bufio.NewReaderSize(in, int(min(r.end-to, 1<<20)))}
	return nil
}

// failed decides where to go on after a place that cannot be read.
func (r *reader) failed(err error) error {
	r.close()
	r.skip = max(2*r.skip, firstSkip)
	r.resume = r.at + r.skip
	return err
}

func (r *reader) close() {
	if r.in != nil {
		r.in.close()
		r.in = nil
	}
}
