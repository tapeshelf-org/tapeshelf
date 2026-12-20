package archiving

import (
	"context"
	"crypto/sha256"
	"encoding"
	"errors"
	"fmt"
	"hash"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file has the hash of a file that is larger than a tape.
//
// Every tape with a part of it says what the whole file is, so the hash has to be known
// before the first part is written. Almost always it is, because the scan has read the file.
// Otherwise the job reads it once before it is written, which takes hours for some terabytes,
// but holds up only this job and no tape. While the parts are written, they are hashed again,
// and the last one is only written if they make the same whole.

// chain is the SHA-256 over a file that is read in pieces, one after the other. After the
// first piece that fails, it takes no more. Only the goroutine that reads the files uses it.
type chain struct {
	at    int64
	state []byte // of the hash up to there
	// unknown means that nobody can tell that state. Then the pieces are only hashed one by
	// one, and that the size and the time of the file stay the same has to be enough.
	unknown bool
}

// newChain goes on from a state that was stored.
func newChain(at int64, state []byte) *chain {
	c := &chain{at: at, state: state}
	_, err := c.hash()
	c.unknown = at > 0 && err != nil
	return c
}

func (c *chain) hash() (hash.Hash, error) {
	h := sha256.New()
	if c.at == 0 {
		return h, nil
	}
	return h, h.(encoding.BinaryUnmarshaler).UnmarshalBinary(c.state)
}

// piece is the source of some bytes of a file that follow on those before.
type piece struct {
	pipeline.Source
	of             *chain
	offset, length int64
	// want is what the hash must be after the piece, if it is the last one.
	want *catalog.SHA256
	// state is that of the hash after the piece, when all of it was read.
	state []byte
}

var (
	// errBefore means that a piece before this one is missing.
	errBefore = errors.New("the piece before this one is missing")
	// errOther means that the file has changed, and nobody could see that from outside.
	errOther = fmt.Errorf("%w: it has another content, but the same size and time", pipeline.ErrChanged)
)

// Open implements pipeline.Source.
func (p *piece) Open() (pipeline.Content, error) {
	if p.of.at != p.offset {
		return nil, errBefore
	}
	content, err := p.Source.Open()
	if err != nil {
		return nil, err
	}
	h, _ := p.of.hash() // newChain has looked at the error
	return &pieceContent{content, p, h}, nil
}

type pieceContent struct {
	pipeline.Content
	p    *piece
	hash hash.Hash
}

func (c *pieceContent) Read(b []byte) (int, error) {
	n, err := c.Content.Read(b)
	c.hash.Write(b[:n])
	return n, err
}

func (c *pieceContent) Check() error {
	if err := c.Content.Check(); err != nil {
		return err
	}
	if !c.p.of.unknown {
		if c.p.want != nil && [32]byte(c.hash.Sum(nil)) != *c.p.want {
			return errOther
		}
		state, err := c.hash.(encoding.BinaryMarshaler).MarshalBinary()
		if err != nil {
			return err
		}
		c.p.state, c.p.of.state = state, state
	}
	c.p.of.at += c.p.length
	return nil
}

// hashing is how far a job has read a file to learn its hash.
type hashing struct {
	File  int64
	Stamp pipeline.Stamp
	At    int64
	State []byte
}

// nowhere is a volume that keeps nothing. With it, the pipeline only reads.
type nowhere struct{ tape.Volume }

func (nowhere) Create(context.Context, string, time.Time) (tape.FileWriter, error) {
	return nothing{}, nil
}

type nothing struct{}

func (nothing) Write(p []byte) (int, error) { return len(p), nil }
func (nothing) Close() error                { return nil }
func (nothing) Abort()                      {}

// options are those of the pipeline. Without a staging folder they are for reading, when no
// tape waits. g is the generation of the tape.
func (w *work) options(ctx context.Context, staging string, g tape.Generation) (pipeline.Options, error) {
	s, err := w.Settings(ctx)
	if err != nil {
		return pipeline.Options{}, storeError{err}
	}
	o := pipeline.Configured(s.Writing, staging, g)
	o.Stop = w.run.PauseRequested
	if w.tune != nil {
		w.tune(&o)
	}
	return o, nil
}

// bigFile is a file that is larger than a tape, as the catalog has it, and as it is now.
type bigFile struct {
	catalog.File
	now pipeline.Stamp
}

// known says whether the catalog has the hash of what the file is now.
func (f *bigFile) known() bool {
	return f.SHA256 != nil && f.now.Equal(pipeline.Stamp{Size: f.Size, ModTime: f.ModTime})
}

// large returns the file that is an item by itself, and looks at it on the NAS. f is nil if
// the catalog does not have it any more. why is the reason if it cannot be read.
func (w *work) large(ctx context.Context, item int64) (f *bigFile, why, err error) {
	files, err := w.Catalog.ItemFiles(ctx, item, paging.Request{Limit: 1})
	if err != nil || len(files.Items) == 0 || files.Items[0].NAS != catalog.Present {
		return nil, nil, ignoreGone(err)
	}
	f = &bigFile{File: files.Items[0]}
	o, err := w.options(ctx, "", 0)
	if err != nil {
		return nil, nil, err
	}
	o.Stop = nil // it takes a moment only
	// Only the pipeline can read from a share that does not answer. One byte is enough.
	d := w.file(f.Path)
	d.Length = 1
	first := func(yield func(pipeline.File) bool) { yield(pipeline.File{Name: f.Path, Source: w.source(d)}) }
	_, err = w.pipeline(w.drive.Info().Serial).Write(ctx, nowhere{}, first, o, func(r pipeline.Result) error {
		f.now, why = r.Source, r.Err
		return nil
	})
	if errors.Is(err, pipeline.ErrUnreachable) {
		why, err = err, nil
	}
	return f, why, err
}

// ready says whether the part of a file can be written. If not, plan again: either the file
// was read, and the catalog knows its hash now, or the job leaves it. If there is an outcome,
// the job cannot go on now.
func (w *work) ready(ctx context.Context, p *plan.Part) (ready bool, out *job.Outcome, err error) {
	if p == nil || p.Length == 0 {
		return true, nil, nil // nothing is written of it
	}
	f, why, err := w.large(ctx, p.Item)
	switch {
	case err != nil:
		return false, nil, err
	case f == nil:
		w.c.leave(p.Item)
		return false, nil, nil
	case why == nil && f.known():
		return true, nil, nil
	}
	if why == nil {
		why, err = w.hash(ctx, f)
	}
	if err != nil {
		if errors.Is(err, pipeline.ErrStopped) {
			return false, new(job.Pause()), nil
		}
		return false, nil, err
	}
	if why == nil {
		return false, nil, nil
	}
	s, err := w.newSources(ctx)
	if err != nil {
		return false, nil, err
	}
	none, err := s.look(ctx, f.Path, why)
	if err != nil {
		return false, nil, err
	}
	if none.is() {
		out, err := w.unreachable(ctx, none)
		return false, &out, err
	}
	w.c.leave(p.Item)
	reason, _ := reasonOf(why)
	return false, nil, w.log("“%s” goes on waiting. %s.", shown(f.Path), reason)
}

// hash reads a file and tells the catalog what it is. why is the reason if that cannot be
// done. A pause and the end of the server cost only the last piece.
func (w *work) hash(ctx context.Context, f *bigFile) (why, err error) {
	size := f.now.Size
	r := w.c.Reading
	if r == nil || r.File != f.ID || !r.Stamp.Equal(f.now) {
		r = &hashing{File: f.ID, Stamp: f.now}
		w.c.Reading = r
		if err := w.log("Reading “%s” once before it is written. It is larger than a tape, so each tape gets only a part of it, and has to say what the whole is.", shown(f.Path)); err != nil {
			return nil, err
		}
	}
	c := newChain(r.At, r.State)
	if c.unknown {
		c = newChain(0, nil)
	}
	o, err := w.options(ctx, "", 0)
	if err != nil {
		return nil, err
	}
	at, began, from := c.at, time.Now(), c.at
	show := func(more int64) {
		w.run.Progress(job.Amount{Bytes: min(at+more, size)}, job.Amount{Bytes: size, Files: 1})
		w.run.Detail("Reading “" + shown(f.Path) + "” before it is written")
		if spent := time.Since(began); spent >= time.Second {
			w.run.Measured(int64(float64(at+more-from) / spent.Seconds()))
		}
	}
	o.Progress = func(p pipeline.Progress) { show(p.Bytes - (at - from)) }
	show(0)
	pieces := func(yield func(pipeline.File) bool) {
		for offset := from; offset < size; {
			p := w.piece(f.Path, f.now, c, offset, min(plan.Piece(size), size-offset))
			offset += p.length
			if !yield(pipeline.File{Name: f.Path, Source: p}) {
				return
			}
		}
	}
	_, err = w.pipeline(w.drive.Info().Serial).Write(ctx, nowhere{}, pieces, o, func(result pipeline.Result) error {
		p := result.File.Source.(*piece)
		if why != nil || result.Err != nil {
			why = errors.Join(why, result.Err)
			return nil
		}
		at = p.offset + p.length
		r.At, r.State = at, p.state
		return errors.Join(w.run.Solved(), w.save(nil))
	})
	if errors.Is(err, pipeline.ErrUnreachable) {
		return errors.Join(why, err), nil
	}
	if err != nil || why != nil {
		return why, err
	}
	whole, err := newChain(r.At, r.State).hash()
	if err != nil {
		return nil, err
	}
	w.c.Reading = nil
	return nil, w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Read(catalog.WrittenContent{File: f.ID, Size: size, ModTime: f.now.ModTime, SHA256: [32]byte(whole.Sum(nil))})
	})
}

// piece returns the source of a piece of a file.
func (w *work) piece(path string, now pipeline.Stamp, c *chain, offset, length int64) *piece {
	d := w.file(path)
	d.Offset, d.Length, d.Expect = offset, length, now
	return &piece{Source: w.source(d), of: c, offset: offset, length: length}
}
