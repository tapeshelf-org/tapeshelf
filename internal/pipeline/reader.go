package pipeline

import (
	"fmt"
	"io"
	"iter"
	"time"
)

// reader runs on a goroutine of its own and fills the blocks from the sources. It is
// the only part that touches a source, so nothing else can hang with it.
type reader struct {
	f     *flow
	block []byte // the one that it fills now
	// broken is why staging is not tried again in this call.
	broken error
	// slowOnes are the devices that were slow in this call.
	slowOnes map[uint64]bool
}

func newReader(f *flow) *reader { return &reader{f: f, slowOnes: map[uint64]bool{}} }

func (r *reader) run(files iter.Seq[File]) {
	defer func() { r.f.release(r.block) }()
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
		r.block = r.f.reserve(&r.f.fill)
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

// fail ends a file with an error, after those that were before it.
func (r *reader) fail(i *item, err error) error {
	if r.f.spooling { // only this goroutine sets it
		if _, gone := r.f.room(i, 0, r.f.o.StagingLimit, 1); gone == errGone {
			return gone
		}
	}
	r.block = r.f.giveUp(i, err, r.block)
	return nil
}

// file reads one file, with all its errors. It returns errGone when the reader
// must end, and no other error.
func (r *reader) file(file File) (err error) {
	if err := r.need(); err != nil {
		return err
	}
	f, i := r.f, &item{File: file}
	f.setCurrent(i)
	f.begin(&f.fill, onSource)
	c, err := i.Source.Open()
	if err == nil {
		i.info = c.Info()
	}
	took, gone := f.done(&f.fill)
	if err == nil {
		defer func() {
			f.begin(&f.fill, onSource)
			c.Close() // nothing was written, so it has nothing to say
			if _, gone := f.done(&f.fill); gone != nil {
				err = gone
			}
		}()
	}
	if gone != nil {
		return gone
	}
	if err != nil {
		return r.fail(i, SourceError(err))
	}
	r.measured(i, 0, took+i.info.Waited)
	f.o.Meter.add(i.From, Flow{Largest: i.info.Size})

	through := false // the spool; a file stays there, also if its source gets faster
	for left, first := i.info.Size, true; ; first = false {
		if err := r.need(); err != nil {
			return err
		}
		if !through && i.notStaged == nil && (i.Stage || r.slow(i)) {
			why, err := r.usable(i)
			if err != nil {
				return err
			}
			r.notStaged(i, why)
			through = why == nil
		}
		p := r.block[:min(int64(len(r.block)), left)]
		_, err := r.fill(i, c, p)
		left -= int64(len(p))
		if err == nil && left == 0 {
			err = r.check(c)
		}
		if err == errGone {
			return err
		}
		if err != nil {
			return r.fail(i, err)
		}
		if through {
			why, err := r.put(i, p, first, left == 0)
			if err == errRefused {
				return nil
			}
			if err != nil {
				return err
			}
			r.notStaged(i, why)
			through = why == nil
		}
		if !through {
			if err := r.flush(); err != nil {
				return err
			}
			if !r.push(piece{item: i, data: p, first: first, last: left == 0}) {
				return nil // the volume has refused it, or the call has ended
			}
		}
		if left == 0 {
			return nil
		}
	}
}

// notStaged notes why a file does not go through the spool from now on.
func (r *reader) notStaged(i *item, why error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	i.notStaged = why
}

// measured notes how long a read of a source took.
func (r *reader) measured(i *item, n int, took time.Duration) {
	r.f.p.rates.add(i.info.Device, n, took)
	r.f.o.Meter.add(i.From, Flow{Read: int64(n), ReadTime: min(took, longestOp)})
}

// slow says whether a source is slower than Options.StageBelow. One that was slow must be clearly
// faster to count as fast again. Otherwise the spool would be emptied each time, and the tape stop.
func (r *reader) slow(i *item) bool {
	limit := r.f.o.StageBelow
	if r.slowOnes[i.info.Device] {
		limit += limit / 4
	}
	slow := limit > 0 && r.f.p.rates.below(i.info.Device, limit)
	r.slowOnes[i.info.Device] = slow
	return slow
}

// fill reads until p is full.
func (r *reader) fill(i *item, c Content, p []byte) (int, error) {
	n, nothing := 0, 0
	for n < len(p) {
		r.f.begin(&r.f.fill, onSource)
		m, err := c.Read(p[n:])
		took, gone := r.f.done(&r.f.fill)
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
	r.f.begin(&r.f.fill, onSource)
	err := c.Check()
	if _, gone := r.f.done(&r.f.fill); gone != nil {
		return gone
	}
	if err != nil {
		return SourceError(err)
	}
	return nil
}
