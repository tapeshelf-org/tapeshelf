package pipeline

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"iter"
	"syscall"
	"time"
)

// reader runs on a goroutine of its own and fills the blocks, from the sources or
// from staging. It is the only part that touches a source, so nothing else can
// hang with it.
type reader struct {
	f     *flow
	block []byte // the one that it fills now
	// batch is what is in the spool and not passed on yet.
	batch []*copied
	// broken is why staging is not tried again in this call.
	broken error
}

// copied is a file in the spool.
type copied struct {
	*item
	at, size int64
}

func newReader(f *flow) *reader { return &reader{f: f} }

// maxBatch limits the files in the spool, because their names are in memory.
const maxBatch = 4096

func (r *reader) run(files iter.Seq[File]) {
	defer func() {
		r.f.release(r.block)
		if s := r.f.spool; s != nil { // only this goroutine sets it
			s.close()
		}
	}()
	for file := range files {
		if r.file(file) != nil {
			return
		}
	}
	_ = r.flush() // errGone is for this goroutine only
}

// need makes sure that there is a block to fill.
func (r *reader) need() error {
	if r.block == nil {
		r.block = r.f.reserve()
	}
	if r.block == nil {
		return errGone
	}
	return nil
}

// push passes the block on with the file that it belongs to.
func (r *reader) push(p piece) bool {
	p.block, r.block = r.block, nil
	return r.f.push(p)
}

func (r *reader) fail(i *item, err error) {
	block := r.block
	r.block = nil
	r.f.fail(i, err, block)
}

// errAgain means that the file must be read from its beginning once more.
var errAgain = errors.New("read it again")

// file reads one file, with all its errors. It returns errGone when the reader
// must end, and no other error.
func (r *reader) file(file File) error {
	slow := false
	var notStaged error
	for {
		if err := r.need(); err != nil {
			return err
		}
		i := &item{File: file, notStaged: notStaged}
		err := r.once(i, slow)
		if err != errAgain {
			return err
		}
		// Either the source turned out to be slow, or staging did not work.
		slow, notStaged = true, i.notStaged
	}
}

// once reads a file directly, or copies it to staging if its source is slow.
func (r *reader) once(i *item, slow bool) (err error) {
	f := r.f
	f.setCurrent(i)
	f.begin(onSource)
	c, err := i.Source.Open()
	if err == nil {
		i.info = c.Info()
	}
	took, gone := f.done()
	if err == nil {
		defer func() {
			f.begin(onSource)
			c.Close() // nothing was written, so it has nothing to say
			if _, gone := f.done(); gone != nil {
				err = gone
			}
		}()
	}
	if gone != nil {
		return gone
	}
	if err != nil {
		return r.refuse(i, SourceError(err))
	}
	r.measured(i, 0, took)
	f.o.Meter.add(i.From, Flow{Largest: i.info.Size})

	if slow || i.Stage || r.slow(i) {
		if i.notStaged == nil {
			i.notStaged = r.room(i)
		}
		if i.notStaged == nil {
			return r.stage(i, c)
		}
	}
	if err := r.flush(); err != nil {
		return err
	}
	if err := r.need(); err != nil {
		return err
	}
	f.setCurrent(i)
	return r.direct(i, c)
}

// refuse ends a file with an error, after those that were before it.
func (r *reader) refuse(i *item, err error) error {
	if err := r.flush(); err != nil {
		return err
	}
	if err := r.need(); err != nil {
		return err
	}
	r.fail(i, err)
	return nil
}

// measured notes how long a read of a source took.
func (r *reader) measured(i *item, n int, took time.Duration) {
	r.f.p.rates.add(i.info.Device, n, took)
	r.f.o.Meter.add(i.From, Flow{Read: int64(n), ReadTime: min(took, longestOp)})
}

func (r *reader) slow(i *item) bool {
	return r.f.o.StageBelow > 0 && r.f.p.rates.below(i.info.Device, r.f.o.StageBelow)
}

// direct passes a file on while it reads it.
func (r *reader) direct(i *item, c Content) error {
	left := i.info.Size
	for first := true; ; first = false {
		if err := r.need(); err != nil {
			return err
		}
		n, err := r.fill(i, c, r.block[:min(int64(len(r.block)), left)])
		left -= int64(n)
		if err == nil && left == 0 {
			err = r.check(c)
		}
		if err == errGone {
			return err
		}
		if err != nil {
			r.fail(i, err)
			return nil
		}
		if left > 0 && i.notStaged == nil && r.slow(i) {
			if i.notStaged = r.room(i); i.notStaged == nil {
				if r.f.recall(i) {
					return errAgain
				}
				i.notStaged = obstacle{FoundLate, errors.New("its source was not known to be slow when the file began")}
			}
		}
		if !r.push(piece{item: i, data: r.block[:n], first: first, last: left == 0}) {
			return nil // the volume has refused it, or the call has ended
		}
		if left == 0 {
			return nil
		}
	}
}

// fill reads until p is full.
func (r *reader) fill(i *item, c Content, p []byte) (int, error) {
	n, nothing := 0, 0
	for n < len(p) {
		r.f.begin(onSource)
		m, err := c.Read(p[n:])
		took, gone := r.f.done()
		if gone != nil {
			return n, gone
		}
		r.measured(i, m, took)
		n += m
		switch {
		case n == len(p):
			return n, nil // whatever err is, everything is there
		case err == io.EOF:
			return n, fmt.Errorf("%s: %w: it became shorter", i.Name, ErrChanged)
		case err != nil:
			return n, SourceError(err)
		case m > 0:
			nothing = 0
		default:
			if nothing++; nothing > 100 {
				return n, SourceError(io.ErrNoProgress)
			}
		}
	}
	return n, nil
}

func (r *reader) check(c Content) error {
	r.f.begin(onSource)
	err := c.Check()
	if _, gone := r.f.done(); gone != nil {
		return gone
	}
	if err != nil {
		return SourceError(err)
	}
	return nil
}

// room returns why a file cannot go through staging, or nil.
func (r *reader) room(i *item) error {
	if r.broken != nil {
		return r.broken
	}
	s := r.f.spool
	if s == nil {
		if r.f.o.Staging == "" {
			return obstacle{NoFolder, errors.New("there is no staging folder")}
		}
		r.f.begin(onStaging)
		s, err := r.f.p.newSpool(r.f.o.Staging)
		if _, gone := r.f.done(); gone != nil {
			if s != nil {
				s.close()
			}
			return gone // the next step of the reader notices it too
		}
		if err != nil {
			r.broken = obstacle{Unusable, fmt.Errorf("the staging folder cannot be used: %w", err)}
			if errors.Is(err, fs.ErrNotExist) {
				r.broken = obstacle{NoFolder, err}
			}
			return r.broken
		}
		r.f.setSpool(s)
		return r.room(i)
	}
	if s.device != 0 && s.device == i.info.Device {
		return obstacle{SameDisk, errors.New("the staging folder is on the same disk as the source")}
	}
	if r.f.p.rates.below(s.device, cmp.Or(r.f.o.Slowest, r.f.o.StageBelow)) {
		return obstacle{SlowDisk, errors.New("the staging folder is too slow itself")}
	}
	r.f.begin(onStaging)
	free, err := r.f.p.space(s.file)
	if _, gone := r.f.done(); gone != nil {
		return gone
	}
	if err != nil {
		return fmt.Errorf("measure the staging folder: %w", err)
	}
	// What is in the spool now will be gone when this file needs the room.
	if i.info.Size > free+s.size {
		return obstacle{NoRoom, fmt.Errorf("the staging folder has no room for %d bytes", i.info.Size)}
	}
	return nil
}

// stage copies a file to the spool. It is passed on later, with the batch.
func (r *reader) stage(i *item, c Content) error {
	s := r.f.spool
	r.f.begin(onStaging)
	free, err := r.f.p.space(s.file)
	if _, gone := r.f.done(); gone != nil {
		return gone
	}
	if err != nil {
		free = 0
	}
	if s.size > 0 && i.info.Size > free && s.size+i.info.Size <= r.f.o.StagingLimit {
		r.f.o.Meter.add(i.From, Flow{Cramped: 1})
	}
	if len(r.batch) == maxBatch || s.size > 0 && (s.size+i.info.Size > r.f.o.StagingLimit || i.info.Size > free) {
		if err := r.flush(); err != nil {
			return err
		}
		if err := r.need(); err != nil {
			return err
		}
		r.f.setCurrent(i)
	}
	r.f.setCopying(true)
	defer r.f.setCopying(false)

	e := &copied{item: i, at: s.size, size: i.info.Size}
	i.staged = true
	sum := sha256.New()
	err, staging := r.copy(i, c, sum)
	if err == errGone {
		return err
	}
	if err != nil || staging != nil {
		s.cut(e.at)
	}
	if staging != nil {
		// The source is fine, so the file can still be written directly.
		i.notStaged = obstacle{Unusable, fmt.Errorf("the staging folder cannot be used: %w", staging)}
		if errors.Is(staging, syscall.ENOSPC) {
			i.notStaged = obstacle{NoRoom, staging} // another program has used the room; ask again next time
		} else {
			r.broken = i.notStaged
		}
		return errAgain
	}
	if err != nil {
		e.size, i.err = 0, err
	} else {
		i.want, i.wrong = (*[sha256.Size]byte)(sum.Sum(nil)), ErrStaging
	}
	r.batch = append(r.batch, e)
	return nil
}

// copy returns the error of the source and that of the staging folder.
func (r *reader) copy(i *item, c Content, sum hash.Hash) (source, staging error) {
	for left := i.info.Size; left > 0; {
		n, err := r.fill(i, c, r.block[:min(int64(len(r.block)), left)])
		if err != nil {
			return err, nil
		}
		left -= int64(n)
		sum.Write(r.block[:n])
		r.f.begin(onStaging)
		err = r.f.spool.write(r.block[:n])
		took, gone := r.f.done()
		if gone != nil {
			return gone, nil
		}
		if err != nil {
			return nil, err
		}
		r.f.p.rates.add(r.f.spool.device, n, took)
	}
	return r.check(c), nil
}

// flush passes everything on that is in the spool, and empties it.
func (r *reader) flush() error {
	if len(r.batch) == 0 {
		return nil
	}
	for _, e := range r.batch {
		r.f.setCurrent(e.item)
		if err := r.replay(e); err != nil {
			return err
		}
	}
	clear(r.batch)
	r.batch = r.batch[:0]
	r.f.spool.cut(0)
	return nil
}

func (r *reader) replay(e *copied) error {
	s := r.f.spool
	for done := int64(0); ; {
		if err := r.need(); err != nil {
			return err
		}
		if e.item.err != nil {
			r.fail(e.item, e.item.err)
			return nil
		}
		p := r.block[:min(int64(len(r.block)), e.size-done)]
		r.f.begin(onStaging)
		_, err := s.file.ReadAt(p, e.at+done)
		took, gone := r.f.done()
		if gone != nil {
			return gone
		}
		if err != nil {
			r.fail(e.item, fmt.Errorf("%s: %w: %w", e.Name, ErrStaging, err))
			return nil
		}
		r.f.p.rates.add(s.device, len(p), took)
		r.f.o.Meter.add(e.From, Flow{Spooled: int64(len(p)), SpoolTime: min(took, longestOp)})
		first := done == 0
		done += int64(len(p))
		if !r.push(piece{item: e.item, data: p, first: first, last: done == e.size}) || done == e.size {
			return nil
		}
	}
}
