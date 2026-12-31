package spool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// run is one time that the spool is emptied. Two goroutines do that: read brings pieces from the disk
// to the memory, and pour gives them to the tape and writes the indexes. Both end when the spool is
// empty. They go on while a file that passes through still arrives, because the tape has a part of it.
type run struct {
	ahead   []ahead // pieces in memory, in their order
	free    [][]byte
	reading bool // a piece is on its way from the disk
	over    bool

	// entry is what the tape gets now, out is the file there, and cancel interrupts it. Only pour
	// sets them, with mu.
	entry  *entry
	out    tape.FileWriter
	cancel context.CancelFunc
	// The rest is only for pour. moves means that the tape has got something since it stood still for
	// a reason, so a wait for the disk counts now.
	supply pipeline.Supply
	moves  bool
	wrote  bool // files, and not only an index
}

// ahead is a piece of a file in memory, or the news that all of it was read, or could not be.
type ahead struct {
	*entry
	block, data []byte
	part        int
	last        bool
	err         error
}

// startPouring lets the tape run. It needs mu.
func (v *volume) startPouring() {
	if v.pouring {
		return
	}
	v.pouring = true
	if !v.since.IsZero() && v.collected > 0 {
		v.source = int64(float64(v.collected) / max(time.Since(v.since), time.Millisecond).Seconds())
	}
	if !v.dryAt.IsZero() && v.unwritten > 0 {
		v.stops++
		v.idle += time.Since(v.dryAt)
		v.dryAt = time.Time{}
	}
	v.since = time.Time{}
	if v.run == nil {
		v.run = &run{cancel: func() {}, supply: pipeline.NewSupply(v.speeds.slowest, v.speeds.memory)}
		go v.read(v.run)
		go v.pour(v.run)
	}
	v.changed.Broadcast()
}

// The methods below are for the goroutine of read.

func (v *volume) read(r *run) {
	for {
		e, at, block := v.nextRead(r)
		if e == nil {
			return
		}
		v.mu.Lock()
		alone := v.inTurns || v.flushing
		from, length := e.off, min(int64(len(block)), e.parts[at.k]-e.off)
		v.mu.Unlock()
		began := time.Now()
		data, err := v.store.read(at, from, block[:length])
		took := time.Since(began)

		v.mu.Lock()
		r.reading = false
		v.changed.Broadcast()
		if err != nil && (e.dead || e.gone) { // its files were removed
			v.mu.Unlock()
			continue
		}
		switch {
		case err != nil:
			v.unread = len(v.waiting) // nothing after it is of use
			block = nil               // the call may still write to it
		case v.d.disks.Read(theDisk, len(data), took, alone, v.speeds.slowest):
			v.inTurns = true
		}
		e.off += head + int64(len(data))
		r.ahead = append(r.ahead, ahead{entry: e, block: block, data: data, part: at.k, err: err})
		v.changed.Broadcast()
		v.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// nextRead waits until there is something to read and memory for it. It returns nil at the end of the run.
func (v *volume) nextRead(r *run) (*entry, part, []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for {
		if r.over || v.failed != nil {
			return nil, part{}, nil
		}
		if e := v.readable(); e != nil && v.pouring && len(r.ahead) < v.blocks {
			if e.part == len(e.parts) || e.off == e.parts[e.part] {
				r.ahead = append(r.ahead, ahead{entry: e, last: true})
				v.unread++
				v.changed.Broadcast()
				continue
			}
			var block []byte
			if n := len(r.free); n > 0 {
				block, r.free = r.free[n-1], r.free[:n-1]
			} else {
				block = make([]byte, head+v.piece)
			}
			r.reading = true
			return e, part{e.n, e.part}, block
		}
		v.changed.Wait()
	}
}

// readable returns the next file of which something can be read, or only its end. It needs mu.
func (v *volume) readable() *entry {
	for v.unread < len(v.waiting) {
		e := v.waiting[v.unread]
		for !e.dead && e.part+1 < len(e.parts) && e.off == e.parts[e.part] {
			e.part, e.off = e.part+1, 0
		}
		switch {
		case e.dead:
			v.unread++
			continue
		case e.part < len(e.parts) && e.off < e.parts[e.part], e.complete:
			return e
		}
		return nil // the rest of it has not come yet
	}
	return nil
}

// The methods below are for the goroutine of pour.

func (v *volume) pour(r *run) {
	for {
		for v.step(r) {
		}
		v.mu.Lock()
		dirty := v.dirty && v.failed == nil
		v.mu.Unlock()
		if dirty {
			// The tape stops anyway, and this gives the room back.
			v.index(r)
		}
		v.mu.Lock()
		if v.pouring && !v.stopping && v.failed == nil && len(v.waiting) > 0 {
			v.mu.Unlock()
			continue
		}
		// It is in the middle of a piece only when the rest is not wanted any more.
		for r.over = true; r.reading; {
			v.changed.Wait()
		}
		if r.wrote && !v.flushing && !v.stopping && !v.full {
			v.dryAt = time.Now()
		}
		r.ahead, r.free = nil, nil
		v.run, v.pouring = nil, false
		v.giveUpNow()
		v.changed.Broadcast()
		v.mu.Unlock()
		return
	}
}

// step does one thing with the tape. It returns false when there is nothing more to do.
func (v *volume) step(r *run) bool {
	v.mu.Lock()
	var since time.Time // the tape waits for the disk
	for {
		e := r.entry
		switch {
		case v.failed != nil || e != nil && v.aborting:
			v.mu.Unlock()
			v.abort(r)
			return false
		case len(v.waiting) > 0 && v.waiting[0].dead:
			dead := v.waiting[0]
			v.mu.Unlock()
			v.abort(r)
			v.mu.Lock()
			v.pop()
			unused := v.forget(dead)
			v.mu.Unlock()
			v.remove(unused)
			return true
		case e == nil && v.indexDue():
			v.mu.Unlock()
			v.index(r)
			return true
		case e == nil && (v.stopping || !v.pouring):
			v.mu.Unlock()
			return false
		case len(r.ahead) > 0:
			a := r.ahead[0]
			r.ahead = r.ahead[1:]
			if !since.IsZero() {
				v.waited(r, time.Since(since))
			}
			wanted := len(v.waiting) > 0 && a.entry == v.waiting[0] // and not one that was dead when its turn came
			v.mu.Unlock()
			if wanted {
				v.put(r, a)
			}
			v.mu.Lock()
			if a.block != nil {
				r.free = append(r.free, a.block)
			}
			v.changed.Broadcast()
			v.mu.Unlock()
			return true
		case v.pouring && !r.reading && v.readable() == nil:
			v.pouring, v.collected = false, 0
			v.changed.Broadcast()
			if e == nil {
				v.mu.Unlock()
				return false
			}
			v.dryAt, since, r.moves = time.Now(), time.Time{}, false
		case since.IsZero() && v.pouring && r.moves:
			since = time.Now()
		}
		v.changed.Wait()
	}
}

// waited counts a wait of the tape for the disk. It needs mu.
func (v *volume) waited(r *run, d time.Duration) {
	if d >= time.Second {
		r.supply.Full()
		v.stops++
		v.idle += d
		return
	}
	stopped, still := r.supply.Waited(d)
	if stopped {
		v.stops++
	} else if still {
		v.idle += d
	}
}

// pop takes the first file out of waiting. It needs mu.
func (v *volume) pop() {
	v.waiting = v.waiting[1:]
	v.unread = max(0, v.unread-1)
}

// put gives a piece to the tape.
func (v *volume) put(r *run, a ahead) {
	e := a.entry
	if a.err != nil {
		v.abort(r)
		v.spoiled(fmt.Errorf("the spool in %s has failed: %s: %w", v.d.o.Dir, e.path, a.err))
		return
	}
	if r.entry == nil {
		ctx, cancel := context.WithCancel(context.Background())
		v.mu.Lock()
		v.dirty, r.entry, r.cancel = true, e, cancel
		if v.aborting {
			cancel()
		}
		v.mu.Unlock()
		out, err := v.behind.Create(ctx, e.path, e.modTime)
		if err != nil {
			v.abort(r)
			v.refused(e, err)
			return
		}
		r.out, r.wrote = out, true
	}
	if !a.last {
		began := time.Now()
		n, err := r.out.Write(a.data)
		r.supply.Got(n, time.Since(began))
		r.moves = true
		v.mu.Lock()
		v.given += int64(n)
		e.done += int64(n)
		v.unwritten -= int64(n)
		if e.complete {
			v.ready -= int64(n)
		}
		var unused rest
		if e.passes {
			v.forgetParts(e, a.part, &unused)
		}
		v.changed.Broadcast()
		v.mu.Unlock()
		v.remove(unused)
		if err != nil {
			v.abort(r)
			v.refused(e, err)
		}
		return
	}
	if err := r.out.Close(); err != nil {
		v.abort(r)
		v.refused(e, err)
		return
	}
	r.cancel()
	v.mu.Lock()
	defer v.mu.Unlock()
	r.entry, r.out = nil, nil
	if len(v.waiting) == 0 {
		return // it was lost meanwhile
	}
	v.pop()
	v.written = append(v.written, e)
	v.indexless += e.taken()
	v.names.files[e.path] = nil
}

// abort drops the file that the tape has in part, if there is one. In the spool it stays.
func (v *volume) abort(r *run) {
	if r.out != nil {
		r.out.Abort()
	}
	r.cancel()
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := r.entry; e != nil && !e.gone {
		// The tape has to get all of it again, and what it has got is lost there.
		v.unwritten += e.done
		if e.complete {
			v.ready += e.done
		}
		e.done = 0
	}
	r.entry, r.out = nil, nil
}

// refused deals with an error of the volume behind for a file, which is the first one that waits.
func (v *volume) refused(e *entry, err error) {
	v.mu.Lock()
	aborting := v.aborting
	v.mu.Unlock()
	switch {
	case final(err):
		v.lose(err)
	case errors.Is(err, tape.ErrNoSpace):
		v.mu.Lock()
		v.full = true
		// If nothing complete waits, the caller still writes the file, and learns it so, or has given it up.
		v.news = !v.restoring && slices.ContainsFunc(v.waiting, func(e *entry) bool { return e.complete })
		v.void = v.news
		v.mu.Unlock()
		v.cut()
	case aborting:
	default:
		// Such as a name that only this backend refuses. Whoever wrote the file has long gone on.
		v.spoiled(fmt.Errorf("the tape does not take %s: %w", e.path, err))
	}
}

// spoiled ends the mount because a file in the spool cannot get to the tape. While Begin runs, only
// the rest of what was left is dropped.
func (v *volume) spoiled(err error) {
	v.mu.Lock()
	restoring := v.restoring
	v.void = !restoring
	v.mu.Unlock()
	if restoring {
		v.log.Warn("a file that was left in the spool is of no use, and those after it are not written", "err", err)
	} else {
		v.giveUp(err)
	}
	v.cut()
}

// cut drops everything that waits, for good. The journal still has it. If Begin ever reads that, it
// finds nothing on the disk, or comes to the same error.
func (v *volume) cut() {
	v.mu.Lock()
	front := v.front()
	var unused rest
	for _, e := range v.waiting {
		if e.complete {
			v.names.drop(e.path)
		}
		unused.add(v.forget(e))
	}
	v.waiting, v.unread = nil, 0
	v.marks = slices.DeleteFunc(v.marks, func(m mark) bool { return m.after >= front })
	if v.run != nil {
		v.run.ahead = nil
	}
	v.changed.Broadcast()
	v.mu.Unlock()
	v.remove(unused)
}

// giveUp ends the mount because of the disk, or of a file that the tape refuses: after the index of what the tape has, every method
// fails with ErrDriveGone.
func (v *volume) giveUp(err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ending != nil || v.failed != nil {
		return
	}
	v.ending = fmt.Errorf("%w: %w", tape.ErrDriveGone, err)
	if errors.Is(err, fs.ErrNotExist) {
		v.ending = fmt.Errorf("%w (is its disk still mounted?)", v.ending)
	}
	v.log.Error("the mount ends", "err", err)
	v.stopping = true
	if v.run == nil && v.dirty {
		v.startPouring()
	} else if v.run == nil {
		v.giveUpNow()
	}
	v.changed.Broadcast()
}

// giveUpNow ends the mount if giveUp has been called, when nothing runs any more. It needs mu.
func (v *volume) giveUpNow() {
	if v.failed == nil && v.ending != nil {
		v.failed = v.ending
		v.dropWaiting(0)
	}
}

// lose ends the mount because of the tape or the drive. What waits stays on the disk.
func (v *volume) lose(err error) {
	if err == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.failed == nil {
		v.log.Error("the volume is lost", "err", err, "waiting", len(v.waiting))
	}
	v.failed = cmp.Or(v.failed, err)
	v.dropWaiting(0)
	v.written, v.marks = nil, nil
	if v.run != nil {
		v.run.ahead = nil
	}
	v.changed.Broadcast()
}

// indexDue says whether it is time for an index between two files. It needs mu.
func (v *volume) indexDue() bool {
	if len(v.marks) > 0 && v.marks[0].after < v.front() {
		return true
	}
	if len(v.written) == 0 {
		return false
	}
	// Only an index makes room: for a file that gets all of it, or before the spool is full.
	if len(v.waiting) > 0 && v.waiting[0].passes || 3*len(v.written) > v.d.most {
		return true
	}
	return 3*v.indexless > v.room
}

// taken is the room of a file on the disk.
func (e *entry) taken() (n int64) {
	for _, size := range e.parts[e.removed:] {
		n += size
	}
	return n
}

// front is the number of the first file that the tape has not got. It needs mu.
func (v *volume) front() int64 {
	if len(v.waiting) > 0 {
		return v.waiting[0].n
	}
	return v.closed + 1
}

// index writes an index to the tape. Everything in front of it is safe then.
func (v *volume) index(r *run) {
	v.mu.Lock()
	front, n := v.front(), len(v.written)
	v.mu.Unlock()
	if err := v.behind.Sync(); err != nil {
		if !final(err) { // nobody knows what is on the tape now
			err = fmt.Errorf("%w: %w", tape.ErrMedia, err)
		}
		v.lose(err)
		return
	}
	r.supply.Full()
	r.moves = false
	v.mu.Lock()
	if v.failed != nil { // a call of the caller has noticed it first
		v.mu.Unlock()
		return
	}
	v.dirty, v.indexless = false, 0
	indexed := v.written[:n]
	v.written = v.written[n:]
	for len(v.marks) > 0 && v.marks[0].after < front {
		v.safe, v.marks = v.marks[0].mark, v.marks[1:]
	}
	v.changed.Broadcast()
	v.mu.Unlock()

	if front > 1 {
		v.store.note(line{Index: front - 1})
	}
	var unused rest
	v.mu.Lock()
	for _, e := range indexed {
		unused.add(v.forget(e))
	}
	v.mu.Unlock()
	v.remove(unused)
	if err := v.askFree(); err != nil && !errors.Is(err, tape.ErrUnmounted) {
		v.log.Warn("the tape does not say how much room it has", "err", err)
	}
}
