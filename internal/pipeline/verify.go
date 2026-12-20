package pipeline

import (
	"context"
	"fmt"
	"io"
	"iter"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Expected is what a file on the tape must contain: a file, a part of one, or a
// pack.
type Expected struct {
	Name   string
	Size   int64
	SHA256 [32]byte
}

// Verified is what came of comparing one file.
type Verified struct {
	Expected
	// Err is nil if the file is the expected one. It is ErrMismatch if the content
	// differs, tape.ErrMedia if the tape cannot be read there, and fs.ErrNotExist if
	// the volume does not have the file. The other files may be fine.
	Err error
}

// verifyBuffer is enough to read while the last blocks are hashed. Reading has no
// slow source, so more would not help.
const verifyBuffer = 64e6

// Verify reads files from the volume and compares them. It calls done once for
// each of them, in their order, which should be that of Volume.List, because every
// other one makes the tape travel. An error of done ends Verify, which returns it.
//
// The volume is read ahead meanwhile, also while done runs, so done must not use
// it. No file is open any more when Verify returns.
//
// To count as a proof, what is compared must come from the tape and not from a
// buffer on the way to it. So unmount the volume after writing and mount it again
// before this. That is the duty of the caller.
//
// If the volume is a tape.Digester, it reads and hashes the files by itself, and only the hashes
// come here. What Verify says is the same.
//
// Of the options, Buffer, Block, Stop and Progress apply. An error of the drive or
// of the whole volume ends Verify with a *TapeError.
func (p *Pipeline) Verify(ctx context.Context, v tape.Volume, files iter.Seq[Expected], o Options, done func(Verified) error) (Stats, error) {
	return p.read(ctx, v, files, o, nil, done)
}

// Read is Verify that also writes the content of each file somewhere: to is called before
// done, once for each file of which anything could be read. The writer gets the content in
// blocks and must not keep them. Nothing that it got may be used before done was called for
// the file without an Err, because only the last byte completes the hash.
//
// An error of to or of a writer ends Read, which returns it, as one of done does. A writer
// that is slower than the tape fills the buffer. Then the tape stops, and goes on only when
// half of the buffer is empty, so that it does not stop again at once.
func (p *Pipeline) Read(ctx context.Context, v tape.Volume, files iter.Seq[Expected], o Options, to func(Expected) (io.Writer, error), done func(Verified) error) (Stats, error) {
	return p.read(ctx, v, files, o, to, done)
}

func (p *Pipeline) read(ctx context.Context, v tape.Volume, files iter.Seq[Expected], o Options, to func(Expected) (io.Writer, error), done func(Verified) error) (Stats, error) {
	f, err := p.begin(ctx, o)
	if err != nil {
		return Stats{}, err
	}
	defer p.end(f)
	if f.rest = to != nil; !f.rest {
		f.max = min(f.max, max(int(verifyBuffer/int64(f.o.Block)), 2))
	}

	reading, cancel := context.WithCancel(ctx)
	c := &comparer{f: f, ctx: ctx, to: to, done: done}
	read := (&tapeReader{reader{f: f}, reading, v}).run
	if d, ok := tape.As[tape.Digester](v); ok && to == nil {
		read = (&digestReader{reader{f: f}, reading, d}).run
	}
	f.start(ctx, func() { read(files) }, false)
	defer f.stop(0) // the volume is free again only when the reader has closed it
	defer cancel()
	err = c.run()
	return f.stats(), err
}

// tapeReader takes the place of reader.
type tapeReader struct {
	reader
	ctx    context.Context
	volume tape.Volume
}

func (r *tapeReader) run(files iter.Seq[Expected]) {
	defer func() { r.f.release(r.block) }()
	for e := range files {
		if err := r.file(e); err != nil {
			return
		}
	}
}

func (r *tapeReader) file(e Expected) error {
	if err := r.need(); err != nil {
		return err
	}
	i := expectedItem(e)
	in, err := r.volume.Open(r.ctx, e.Name, 0, tape.ToEnd)
	if err != nil {
		return r.failed(i, err)
	}
	defer in.Close()
	var size int64
	for first := true; ; first = false {
		if err := r.need(); err != nil {
			return err
		}
		n, err := io.ReadFull(in, r.block)
		size += int64(n)
		last := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !last {
			return r.failed(i, err)
		}
		if last && size < e.Size || size > e.Size {
			return r.fail(i, wrongSize(e))
		}
		if !r.push(piece{item: i, data: r.block[:n], first: first, last: last}) || last {
			return nil
		}
	}
}

// failed ends the file, or everything if the volume cannot be used any more.
func (r *tapeReader) failed(i *item, err error) error {
	if r.ctx.Err() == nil && !tape.IsFinal(err) {
		return r.fail(i, err)
	}
	r.f.endWith(&TapeError{Name: i.Name, Err: err})
	return errGone
}

func expectedItem(e Expected) *item {
	return &item{File: File{Name: e.Name}, info: Info{Size: e.Size}, want: &e.SHA256, wrong: ErrMismatch}
}

func wrongSize(e Expected) error {
	return fmt.Errorf("%s: %w: it does not have %d bytes", e.Name, ErrMismatch, e.Size)
}

// comparer is the consumer of Verify and Read.
type comparer struct {
	f     *flow
	ctx   context.Context
	to    func(Expected) (io.Writer, error) // nil for Verify
	w     io.Writer
	done  func(Verified) error
	files int
	bytes int64 // of the complete files
	read  int64 // of the next one
}

func (c *comparer) run() error {
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if c.read == 0 && c.f.o.Stop != nil && c.f.o.Stop() {
			return ErrStopped
		}
		p, ok, err := c.f.tryNext(false)
		if err == io.EOF {
			return c.f.end()
		}
		if !ok {
			c.f.wait(c.ctx, false)
			continue
		}
		c.read += int64(len(p.data)) + p.size
		if err = c.write(p); err == nil && (p.last || p.failed) {
			err = c.finish(p)
		}
		c.progress(p.Name)
		c.f.release(p.block)
		if err != nil {
			return err
		}
	}
}

func (c *comparer) write(p piece) (err error) {
	// A file that could not be read ends with a piece without data. The last piece of one
	// with another content has some, and goes the way of the others.
	if c.to == nil || p.data == nil {
		return nil
	}
	if p.first {
		if c.w, err = c.to(expected(p)); err != nil {
			return err
		}
	}
	_, err = c.w.Write(p.data)
	return err
}

func expected(p piece) Expected { return Expected{p.Name, p.info.Size, *p.want} }

func (c *comparer) finish(p piece) error {
	result := Verified{Expected: expected(p)}
	if p.failed {
		result.Err = p.item.err
	} else {
		c.bytes += c.read
		c.files++
	}
	c.read = 0
	return c.done(result)
}

func (c *comparer) progress(name string) {
	if c.f.o.Progress != nil {
		c.f.o.Progress(Progress{Phase: Reading, File: name, Files: c.files, Bytes: c.bytes + c.read})
	}
}
