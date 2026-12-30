package pipeline

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// writer is the consumer of Write. It runs on the goroutine of the caller and is
// the only part that uses the volume.
type writer struct {
	f      *flow
	ctx    context.Context
	volume tape.Volume
	done   func(Result) error

	// prime means that the next piece needs a full buffer.
	prime bool
	// emptySince is when the tape began to wait for the next piece, and starving
	// means that it has waited for so long that it stands still.
	emptySince time.Time
	starving   bool
	begun      bool // something was written already
	// collecting means that files were copied to staging while the tape has waited.
	collecting bool
	supply     Supply
	// since is when the file before was done, or when the first one began.
	since time.Time

	stops, refills int

	file    *item // open on the volume, or nil
	out     tape.FileWriter
	written int64
	refused *item // by the volume

	files int
	bytes int64 // of the complete files
}

// starvedAfter is how long the tape may be without data before it needs a full
// buffer again. The memory of the drive itself lasts for about two seconds.
const starvedAfter = time.Second

func (w *writer) run() error {
	defer func() {
		if w.out != nil {
			w.out.Abort()
		}
	}()
	for {
		p, err := w.next()
		if err == io.EOF {
			return w.f.end()
		}
		if err != nil {
			return err
		}
		err = w.handle(p)
		w.f.release(p.block)
		if err != nil {
			return err
		}
	}
}

// next waits for a piece. Only here the tape has nothing to do.
func (w *writer) next() (piece, error) {
	for {
		if err := w.ctx.Err(); err != nil {
			return piece{}, err
		}
		if w.out == nil && w.f.o.Stop != nil && w.f.o.Stop() {
			return piece{}, ErrStopped
		}
		if !w.emptySince.IsZero() && time.Since(w.emptySince) >= starvedAfter {
			w.starving, w.prime = true, true
		}
		if w.out != nil && w.prime && w.f.o.Stop != nil && w.f.o.Stop() {
			w.prime = !w.f.hurry(w.file)
		}
		p, ok, err := w.f.tryNext(w.prime)
		if err != nil {
			return piece{}, err
		}
		if ok {
			w.count(p)
			w.starving, w.prime, w.collecting, w.emptySince = false, false, false, time.Time{}
			return p, nil
		}
		if w.begun && w.emptySince.IsZero() && !w.prime {
			w.emptySince = time.Now()
		}
		w.waiting()
		w.f.wait(w.ctx, w.prime)
	}
}

// count decides what it was when the tape has waited for a piece.
func (w *writer) count(p piece) {
	if w.emptySince.IsZero() {
		return // the tape did not wait, or on purpose for a full buffer
	}
	waited := time.Since(w.emptySince)
	if !w.starving {
		stopped, still := w.supply.Waited(waited)
		if stopped {
			w.stops++
			w.f.o.Meter.add(p.From, Flow{Stops: 1})
		} else if still {
			w.f.o.Meter.add(p.From, Flow{Idle: waited})
		}
		return
	}
	w.supply.Full()
	switch {
	case w.collecting && p.spooled:
		w.refills++
		w.f.o.Meter.add(p.From, Flow{Refills: 1, Filling: waited})
	case p.failed && errors.Is(p.item.err, ErrUnreachable): // the share is gone, and not slow
	default:
		w.stops++
		w.f.o.Meter.add(p.From, Flow{Stops: 1, Idle: waited})
	}
}

func (w *writer) handle(p piece) error {
	switch {
	case p.item == w.refused:
		return nil // the rest of a file that has its result
	case p.failed:
		lost := w.written
		if w.file != nil {
			w.out.Abort()
			w.close()
		}
		return w.report(p.item, Result{Err: p.item.err, Lost: lost})
	}
	if !w.begun {
		w.begun, w.since = true, time.Now()
	}
	if w.file == nil {
		out, err := w.volume.Create(w.ctx, p.Name, p.info.Stamp.ModTime)
		if errors.Is(err, tape.ErrInvalidPath) || errors.Is(err, fs.ErrExist) {
			w.refused = p.item
			w.f.refuse(p.item)
			return w.report(p.item, Result{Err: err})
		}
		if err != nil {
			return w.tapeError(p.item, err)
		}
		w.file, w.out = p.item, out
	}
	if len(p.data) > 0 {
		began := time.Now()
		n, err := w.out.Write(p.data)
		w.written += int64(n)
		w.supply.Got(n, time.Since(began))
		if err != nil {
			return w.tapeError(p.item, err)
		}
	}
	w.progress(Writing, p.Name)
	if !p.last {
		return nil
	}
	if err := w.out.Close(); err != nil {
		return w.tapeError(p.item, err)
	}
	size := w.written
	w.close()
	w.files++
	w.bytes += size
	return w.report(p.item, Result{Size: size, SHA256: p.sum})
}

// close forgets the open file, after Close or Abort.
func (w *writer) close() {
	w.file, w.out, w.written = nil, nil, 0
	w.prime = w.f.o.PrimeEveryFile
}

func (w *writer) report(i *item, r Result) error {
	staged, spooled, why := w.f.way(i)
	r.File, r.Source, r.Staged, r.NotStaged = i.File, i.info.Stamp, staged, why
	through := Flow{}
	if w.begun {
		through.Took = time.Since(w.since)
	}
	if r.Err == nil {
		through.Bytes = r.Size
		through.Staged = spooled
		if why != nil {
			through.Refused, through.Obstacle = r.Size-spooled, obstacleOf(why)
		}
	}
	w.f.o.Meter.add(i.From, through)
	began := time.Now()
	err := w.done(r)
	if time.Since(began) >= starvedAfter {
		w.supply.Full() // it was a sync, and the buffer was filled meanwhile
	}
	w.since = time.Now()
	return err
}

// tapeError returns the error of the volume, or that of the context if it is the
// reason.
func (w *writer) tapeError(i *item, err error) error {
	if ctx := w.ctx.Err(); ctx != nil && errors.Is(err, ctx) {
		return ctx
	}
	return &TapeError{Name: i.Name, Lost: w.written, Err: err}
}

// waiting reports progress while the tape has nothing to do.
func (w *writer) waiting() {
	if name, copying := w.f.toStaging(); copying {
		w.collecting = true
		w.progress(Staging, name)
		return
	}
	name := ""
	if w.file != nil {
		name = w.file.Name
	}
	w.progress(Buffering, name)
}

func (w *writer) progress(phase Phase, name string) {
	if w.f.o.Progress != nil {
		p := Progress{Phase: phase, File: name, Files: w.files, Bytes: w.bytes + w.written, Quiet: w.f.quiet(), Buffer: w.f.buffered()}
		if w.file != nil {
			p.Left = max(0, w.file.info.Size-w.written)
		}
		if p.Buffer != nil {
			p.Buffer.Refills = w.refills
		}
		w.f.o.Progress(p)
	}
}
