package pipeline

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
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
		p, ok, err := w.f.tryNext(w.prime)
		if err != nil {
			return piece{}, err
		}
		if ok {
			if w.starving {
				w.f.paused()
			}
			w.starving, w.prime, w.emptySince = false, false, time.Time{}
			return p, nil
		}
		if w.begun && w.emptySince.IsZero() && !w.prime {
			w.emptySince = time.Now()
		}
		w.waiting()
		w.f.wait(w.ctx, w.prime)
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
	w.begun = true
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
		n, err := w.out.Write(p.data)
		w.written += int64(n)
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
	r.File, r.Source, r.Staged, r.NotStaged = i.File, i.info.Stamp, i.staged, i.notStaged
	return w.done(r)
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
		w.f.o.Progress(Progress{Phase: phase, File: name, Files: w.files, Bytes: w.bytes + w.written})
	}
}
