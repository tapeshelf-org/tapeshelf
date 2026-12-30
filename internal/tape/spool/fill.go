package spool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The methods here are for the caller, who fills the spool.

// Create implements tape.Volume.
func (v *volume) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	if err := tape.ValidatePath(name); err != nil {
		return nil, err
	}
	if err := v.begin(true); err != nil {
		return nil, err
	}
	w, err := v.create(ctx, name, modTime)
	if err != nil {
		v.end()
		return nil, err
	}
	return w, nil
}

func (v *volume) create(ctx context.Context, name string, modTime time.Time) (*writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := v.prepare(); err != nil {
		return nil, err
	}
	v.mu.Lock()
	used := v.names.used(name)
	v.mu.Unlock()
	if used {
		return nil, exists(name)
	}
	if err := v.there(name); err != nil {
		return nil, err
	}
	if err := v.fits(0); err != nil {
		return nil, err
	}
	if modTime.IsZero() {
		modTime = time.Now()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.last++
	w := &writer{v: v, ctx: ctx, e: &entry{n: v.last, path: name, modTime: modTime.Round(0)}}
	// Whoever waits for this file must not wait longer than the caller wants it.
	w.unwatch = context.AfterFunc(ctx, func() { v.abandon(w.e) })
	return w, nil
}

// there asks the volume behind whether the drive is still there. Nothing else would notice that
// before the spool is full. The file is one that it does not have.
func (v *volume) there(name string) error {
	_, err := v.behind.Stat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		v.checkFinal(err)
		return err
	}
	return v.problem()
}

// fits takes n more bytes of the room on the tape, or returns ErrNoSpace. With 0, it says whether
// there is any.
func (v *volume) fits(n int64) error {
	for asked := false; ; asked = true {
		v.mu.Lock()
		if err := v.problemLocked(); err != nil {
			v.mu.Unlock()
			return err
		}
		if v.free-v.given-v.unwritten >= max(n, 1) {
			v.unwritten += n
			v.inHand += n
			v.mu.Unlock()
			return nil
		}
		v.full = asked
		v.mu.Unlock()
		if asked {
			return tape.ErrNoSpace
		}
		if err := v.askFree(); err != nil {
			return err
		}
	}
}

// askFree asks the tape how much room it has. That can take seconds while an index is written, so
// in between the bytes that it gets are counted instead.
func (v *volume) askFree() error {
	v.mu.Lock()
	given := v.given
	v.mu.Unlock()
	u, err := v.behind.Usage()
	if err != nil {
		v.checkFinal(err)
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.free = u.Free + given // what came since then is still to be subtracted
	return nil
}

// lend returns memory for a piece. A file gives it back, and only one is open.
func (v *volume) lend() []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	piece := v.spare
	v.spare = nil
	if piece == nil {
		return make([]byte, head, head+v.piece)
	}
	return piece[:head]
}

// abandon lets pour forget the file that the caller writes.
func (v *volume) abandon(e *entry) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !e.complete {
		e.dead = true
		v.changed.Broadcast()
	}
}

// writer is the file that the caller writes. It collects pieces and puts them on the disk.
type writer struct {
	v       *volume
	ctx     context.Context
	e       *entry
	unwatch func() bool

	piece []byte // with room for its head
	held  int64  // bytes of the file in it
	out   file   // the part that is open
	done  bool
	err   error // the first one; it stays
}

func (w *writer) Write(p []byte) (int, error) {
	if w.done && w.err == nil {
		return 0, fs.ErrClosed
	}
	if w.err == nil {
		w.err = cmp.Or(w.ctx.Err(), w.v.there(w.e.path))
	}
	n := 0
	for n < len(p) && w.err == nil {
		if w.piece == nil {
			w.piece = w.v.lend()
		}
		part := p[n:min(len(p), n+cap(w.piece)-len(w.piece))]
		if w.err = w.v.fits(int64(len(part))); w.err != nil {
			break
		}
		w.piece = append(w.piece, part...)
		n, w.held = n+len(part), w.held+int64(len(part))
		if len(w.piece) == cap(w.piece) {
			w.err = w.store()
		}
	}
	if w.err != nil {
		w.drop()
	}
	return n, w.err
}

func (w *writer) Close() error {
	if w.done {
		return w.err
	}
	if w.err = cmp.Or(w.ctx.Err(), w.v.there(w.e.path)); w.err == nil && len(w.piece) > head {
		w.err = w.store()
	}
	if w.err == nil && w.out != nil {
		out := w.out
		w.out = nil
		w.err = w.v.diskFailed(call(w.v.store, onFilling, out.Close))
	}
	if w.err == nil && !w.unwatch() {
		w.err = w.ctx.Err()
	}
	if w.err != nil {
		w.drop()
		return w.err
	}
	e, v := w.e, w.v
	// From here on, the context does not count, because the journal has the file.
	v.store.note(line{File: e.n, Path: e.path, ModTime: e.modTime, Size: e.size, Parts: e.parts})

	v.mu.Lock()
	if w.err = v.problemLocked(); w.err != nil { // so no mark comes after it
		v.mu.Unlock()
		w.drop()
		return w.err
	}
	defer v.mu.Unlock()
	w.done, e.complete = true, true
	v.closed, v.busy = e.n, false
	v.spare = w.piece
	v.names.add(e.path, e)
	v.ready += e.size - e.done
	v.fresh = true
	if !e.passes {
		v.waiting = append(v.waiting, e)
		v.kept++
		v.largest = max(v.largest, e.size)
	}
	if v.enough() {
		v.startPouring()
	}
	v.changed.Broadcast()
	return nil
}

func (w *writer) Abort() {
	if !w.done {
		w.err = cmp.Or(w.err, errors.New("the file was aborted"))
		w.drop()
	}
}

// drop forgets the file. If the tape has a part of it, pour drops it there.
func (w *writer) drop() {
	if w.done {
		return
	}
	w.done = true
	w.unwatch()
	if w.out != nil {
		_ = call(w.v.store, onFilling, w.out.Close)
		w.out = nil
	}
	v, e := w.v, w.e
	v.mu.Lock()
	v.unwritten -= w.held
	v.inHand -= w.held
	e.dead = true
	var unused rest
	if e.passes && !e.gone {
		v.changed.Broadcast() // for pour
	} else {
		unused = v.forget(e)
	}
	v.mu.Unlock()
	v.remove(unused)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.busy, v.spare = false, w.piece
	v.changed.Broadcast()
}

// rest is what nobody needs any more on the disk.
type rest struct {
	parts []part
	size  int64
	files int
}

func (r *rest) add(other rest) {
	r.parts, r.size, r.files = append(r.parts, other.parts...), r.size+other.size, r.files+other.files
}

// remove gives the room of something back, when it is gone from the disk.
func (v *volume) remove(r rest) {
	if len(r.parts) == 0 && r.files == 0 {
		return
	}
	v.mu.Lock()
	v.removing++
	v.mu.Unlock()
	v.store.remove(r.parts)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.removing--
	v.used -= r.size
	v.kept -= r.files
	v.frees++
	v.changed.Broadcast()
}

// forget ends what is known of a file and returns all of it that is on the disk. It needs mu.
func (v *volume) forget(e *entry) (r rest) {
	if !e.gone {
		e.gone = true
		v.unwritten -= e.size - e.done
		if e.complete {
			v.ready -= e.size - e.done
		}
		if e.complete || e.passes {
			r.files = 1
		}
	}
	v.forgetParts(e, len(e.parts), &r)
	return r
}

// forgetParts adds the parts of a file in front of one to r, if they are still there. It needs mu.
func (v *volume) forgetParts(e *entry, before int, r *rest) {
	for ; e.removed < before; e.removed++ {
		r.parts = append(r.parts, part{e.n, e.removed})
		r.size += e.parts[e.removed]
	}
}

// store puts the piece on the disk, as soon as there is room.
func (w *writer) store() error {
	v, e := w.v, w.e
	size := int64(len(w.piece))
	for refused := false; ; refused = true {
		if err := v.makeRoom(w, size, refused); err != nil {
			return err
		}
		v.mu.Lock()
		next := len(e.parts) == 0 || w.out != nil && e.parts[len(e.parts)-1] >= v.part
		old := w.out
		if next {
			w.out = nil
			e.parts = append(e.parts, 0)
		}
		k := len(e.parts) - 1
		at := part{e.n, k}
		from := e.parts[k]
		v.mu.Unlock()
		seal(w.piece, at, from)
		// The call may still run when nobody waits for it any more, so it shares nothing that changes.
		piece, open := w.piece, w.out
		out, err := do(w.ctx, v.store, onFilling, func() (out file, err error) {
			if next && old != nil {
				if err := old.Close(); err != nil {
					return nil, err
				}
			}
			if out = open; out == nil {
				if out, err = v.store.files.Create(v.store.part(at.n, at.k)); err != nil {
					return nil, err
				}
			}
			_, err = out.WriteAt(piece, from)
			return out, err
		})
		if out != nil {
			w.out = out
		}
		if err == nil {
			v.arrived(e, k, size)
			w.piece, w.held = w.piece[:head], 0
			return nil
		}
		if w.ctx.Err() != nil {
			w.piece = nil // it may still be read
			return w.ctx.Err()
		}
		if !errors.Is(err, syscall.ENOSPC) {
			w.piece = nil
			return v.diskFailed(err)
		}
	}
}

// arrived counts a piece that is on the disk.
func (v *volume) arrived(e *entry, k int, size int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.inHand -= size - head
	if e.gone { // pour has failed meanwhile, and has removed what it knew
		v.unwritten -= size - head
		return
	}
	e.parts[k] += size
	e.size += size - head
	v.used += size
	v.got += size - head
	if v.pouring {
		v.since = time.Time{}
	} else if v.since.IsZero() {
		v.since, v.collected = time.Now(), 0
	} else {
		v.collected += size - head
	}
	v.changed.Broadcast()
}

// diskFailed ends the mount because of an error of the disk.
func (v *volume) diskFailed(err error) error {
	if err == nil {
		return nil
	}
	v.giveUp(fmt.Errorf("the spool in %s has failed: %w", v.d.o.Dir, err))
	return v.problem()
}

// makeRoom waits until the spool can take size more bytes of a file. refused means that the disk had
// no room for them, although it had said so.
func (v *volume) makeRoom(w *writer, size int64, refused bool) error {
	e := w.e
	first := -1 // how often room was made when the disk has refused
	for {
		v.mu.Lock()
		frees := v.frees
		v.mu.Unlock()
		free, err := v.store.free(w.ctx)
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if err != nil {
			return v.diskFailed(err)
		}

		v.mu.Lock()
		if refused && first < 0 {
			first = frees
		}
		switch err := v.problemLocked(); {
		case err != nil:
			v.mu.Unlock()
			return err
		case v.frees != frees: // so free is too old
			v.mu.Unlock()
			continue
		}
		room := min(v.d.o.Size, v.used+max(0, free-v.d.o.Reserve))
		if v.removing == 0 { // otherwise something counts as used and as free
			v.room = room
		}
		full := v.used+size > room || v.kept >= v.d.most || refused && first == v.frees
		if !full && !(v.inTurns && v.pouring) {
			v.mu.Unlock()
			return nil
		}
		alone := v.run == nil && len(v.waiting)+len(v.written) == 0 // nothing else can make room
		switch {
		case !full:
		case e.passes && e.done == e.size && e.removed < len(e.parts):
			// The tape has all of it, and only the part that is not full yet takes room.
			var unused rest
			v.forgetParts(e, len(e.parts), &unused)
			out := w.out
			e.parts, w.out = append(e.parts, 0), nil
			v.mu.Unlock()
			if out != nil {
				_ = call(v.store, onFilling, out.Close)
			}
			v.remove(unused)
			continue
		case !e.passes && alone && e.size > 0:
			e.passes = true
			v.waiting = append(v.waiting, e)
			v.kept++
			v.startPouring()
		case alone || e.passes && e.done == e.size:
			v.mu.Unlock()
			return v.diskFailed(fmt.Errorf("its disk has no room for %d bytes, because other programs use it; %d are free, and %d of them stay free", size, free, v.d.o.Reserve))
		default:
			v.startPouring()
		}
		v.changed.Wait()
		err = w.ctx.Err()
		v.mu.Unlock()
		if err != nil {
			return err
		}
	}
}

// enough says whether the tape can start before the spool is full. It needs mu.
func (v *volume) enough() bool {
	if v.pouring || v.early || v.o.Everything || v.o.Total == 0 || v.got > v.o.Total {
		return false
	}
	switch left := v.o.Total - v.got; {
	case left == 0:
		v.early = true
	case !v.inTurns: // otherwise nothing comes while the tape runs
		// A file is of use to the tape only when all of it is here. So when the tape has everything
		// else, it waits for the last one, and that may be as large as any.
		v.early = pipeline.InTime(v.unwritten-v.largest, left, v.collected, time.Since(v.since), v.speeds.fastest)
	}
	return v.early
}
