package pipeline

import (
	"cmp"
	"errors"
	"fmt"
	"hash/maphash"
	"io/fs"
	"syscall"
	"time"
)

// The files of a slow source take the way through the spool, block by block:
//
//	reader → spool on a disk → pour → hasher → tape
//
// The spool is either collecting or pouring. It collects until it is full, or nothing more comes
// for it, and the tape waits. Then it pours until it is empty, and the reader fills it again at
// the same time. So the tape stops as seldom as that size allows: it runs for S·D/(D−R) bytes, if
// it takes D and the source gives R, where two halves that are filled and emptied in turn would
// give S/2. The package buffer calculates with it.
//
// A disk that cannot do both gives the tape less than the drive needs while it is written. As soon
// as that is seen, the reader waits while the spool pours: filling and emptying happen in turns,
// and the disk does one thing at a time. That stays so until the end of the call, because a disk
// that is asked again and again stops the tape each time.
//
// Nothing about what counts as written depends on the spool. It keeps the order of the files, and
// all that the writer sees are pieces of files in that order, as from a source. What is in the
// spool when the call ends, for whatever reason, is not on the tape and has no Result. A file that
// fails before the tape has got to it costs nothing there; if it is on its way already, it is
// aborted like one that comes from the source directly.

// mostFiles is how many files may be in the spool, with those in packs, because what the jobs know
// about each is in memory: 0.7 kB in a pack and 1 kB for a file of its own (measured with paths of
// 75 characters). So that is 100 MB at most, and the garbage collector of Go can double it. Files of
// 1 MB on average still fill 100 GB. A chunk takes 40 bytes for each megabyte on top of that, which
// is 4 MB for 100 GB.
//
// Neither the syncs nor the transactions depend on it. They follow what is on the tape.
const mostFiles = 100_000

// safety is by how much the estimate of enough may be wrong.
const safety = 1.25

// collecting says whether files go into the spool, but not out of it.
func (f *flow) collecting() bool { return f.spooling && !f.pouring }

func (f *flow) spoolEmpty() bool { return f.spool == nil || f.spool.chunks.len() == 0 }

// startPouring lets the spool pour.
func (f *flow) startPouring() {
	if !f.pouring {
		f.pouring = true
		f.changed.Broadcast()
	}
}

// The methods below are for the reader.

var (
	errRefused = errors.New("nobody needs the rest of the file")
	errTooLong = errors.New("the spool has no room even if it is empty")
)

// room waits until there is room for a chunk of a file, and returns where. limit is how large the
// spool may get, which is less than Options.StagingLimit if the disk has no room for that.
func (f *flow) room(i *item, size, limit int64, files int) (at int64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.spool
	if !f.spooling {
		f.spooling, f.since = true, time.Now()
	}
	f.most = limit
	for {
		at, fits := s.place(size, limit)
		full := !fits || s.files > 0 && s.files+files > mostFiles
		switch {
		case f.ended || f.fill.left:
			return 0, errGone
		case i.dead:
			return 0, errRefused
		case !full && !(f.inTurns && f.pouring):
			return at, nil
		case full && s.chunks.len() == 0:
			return 0, errTooLong
		case full && !f.pouring:
			if !fits && limit < f.o.StagingLimit {
				f.o.Meter.add(i.From, Flow{Cramped: 1})
			}
			f.startPouring()
		}
		f.changed.Wait()
	}
}

// keep puts a chunk into the spool, whose content is there already. It returns errGone if the spool
// was abandoned since: nobody would take the chunk out again, and the hasher would wait for that.
func (f *flow) keep(c chunk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fill.left || f.ended {
		return errGone
	}
	f.spool.push(c)
	f.got += c.size
	f.collected += c.size
	c.staged, c.spooled = true, c.spooled+c.size
	if c.last {
		c.complete, f.current = true, nil
	}
	if f.enough() {
		f.startPouring()
	}
	f.changed.Broadcast()
	return nil
}

// enough says whether the rest of all files will come faster than the tape can take what is in the
// spool and that rest. Then it would be a waste of time to fill the spool. The source is judged by
// how fast it has filled the spool this time, with all its gaps. That happens once in a call, so
// that a wrong guess costs one stop.
func (f *flow) enough() bool {
	left, took := f.o.Total-f.got, time.Since(f.since)
	if f.pouring || f.early || f.o.Total == 0 || left < 0 {
		return false
	}
	f.early = InTime(f.spool.bytes+int64(f.ready.len())*int64(f.o.Block), left, f.collected, took, f.o.Fastest)
	return f.early
}

// giveUp ends a file with an error, behind everything that is in the spool. What is there of the
// file is skipped. It returns the block if it was not needed for that.
func (f *flow) giveUp(i *item, err error, block []byte) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.giveUpLocked(i, err, block)
}

func (f *flow) giveUpLocked(i *item, err error, block []byte) []byte {
	if f.spoolEmpty() {
		f.failLocked(i, err, block)
		return nil
	}
	f.current = nil
	if !i.dead && !f.ended {
		f.drop(i)
		i.err = err
		f.spool.push(chunk{item: i, files: 1, last: true, failed: true})
	}
	f.changed.Broadcast()
	return block
}

// drained lets everything out of the spool and waits for it.
func (f *flow) drained() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flushing = true
	defer func() { f.flushing = false }()
	for !f.spoolEmpty() {
		if f.ended || f.fill.left {
			return errGone
		}
		f.startPouring()
		f.changed.Wait()
	}
	f.spooling = false
	f.changed.Broadcast()
	return nil
}

// flush empties the spool and gives its room back, because what comes next does not go there.
func (r *reader) flush() error {
	f, s := r.f, r.f.spool
	if s == nil || !f.spooling { // only this goroutine sets them
		return nil
	}
	if err := f.drained(); err != nil {
		return err
	}
	f.begin(&f.fill, onStaging)
	err := s.file.Truncate(0)
	if _, gone := f.done(&f.fill); gone != nil {
		return gone
	}
	if err == nil {
		f.mu.Lock()
		s.size = 0
		f.mu.Unlock()
	}
	return nil
}

// put copies the block to the spool. why is the reason if that is not possible. Then the block
// still has its content, so nothing has to be read again.
func (r *reader) put(i *item, data []byte, first, last bool) (why, err error) {
	f, s := r.f, r.f.spool
	c := chunk{item: i, size: int64(len(data)), first: first, last: last}
	if !i.staged { // only this goroutine sets it
		c.files = int32(max(i.Files, 1))
	}
	for again := false; ; again = true {
		limit, err := r.limit()
		if err != nil {
			return nil, err
		}
		c.at, err = f.room(i, c.size, limit, int(c.files))
		if err == errTooLong {
			return obstacle{NoRoom, fmt.Errorf("the staging folder has no room for %d bytes", c.size)}, nil
		}
		if err != nil {
			return nil, err
		}
		if c.size == 0 {
			break
		}
		c.sum = maphash.Bytes(s.seed, data)
		f.begin(&f.fill, onStaging)
		_, err = s.writeAt(s.file, data, c.at)
		if _, gone := f.done(&f.fill); gone != nil {
			return nil, gone
		}
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENOSPC) {
			r.broken = obstacle{Unusable, fmt.Errorf("the staging folder cannot be used: %w", err)}
			return r.broken, nil
		}
		// Another program has used the room. Try it once more when the spool has none of it.
		if again {
			return obstacle{NoRoom, err}, nil
		}
		f.o.Meter.add(i.From, Flow{Cramped: 1})
		if err := r.flush(); err != nil {
			return nil, err
		}
	}
	return nil, f.keep(c)
}

// limit returns how large the spool may get now.
func (r *reader) limit() (int64, error) {
	f, s := r.f, r.f.spool
	if s.size >= f.o.StagingLimit { // only this goroutine sets it
		return f.o.StagingLimit, nil
	}
	f.begin(&f.fill, onStaging)
	free, err := f.p.space(s.file)
	if _, gone := f.done(&f.fill); gone != nil {
		return 0, gone
	}
	if err != nil {
		free = 0
	}
	return min(f.o.StagingLimit, s.size+free), nil
}

// usable returns why a file cannot go through the spool, or nil.
func (r *reader) usable(i *item) (why, err error) {
	f := r.f
	if r.broken != nil {
		return r.broken, nil
	}
	if f.spool == nil {
		if f.o.Staging == "" {
			return obstacle{NoFolder, errors.New("there is no staging folder")}, nil
		}
		f.begin(&f.fill, onStaging)
		s, err := f.p.newSpool(f.o.Staging)
		if _, gone := f.done(&f.fill); gone != nil {
			if s != nil {
				s.close()
			}
			return nil, gone
		}
		if err != nil {
			r.broken = obstacle{Unusable, fmt.Errorf("the staging folder cannot be used: %w", err)}
			if errors.Is(err, fs.ErrNotExist) {
				r.broken = obstacle{NoFolder, err}
			}
			return r.broken, nil
		}
		f.mu.Lock()
		f.spool, f.inTurns = s, f.p.both.below(s.device, f.o.needs())
		f.mu.Unlock()
	}
	s := f.spool
	if s.device != 0 && s.device == i.info.Device {
		return obstacle{SameDisk, errors.New("the staging folder is on the same disk as the source")}, nil
	}
	if f.p.disks.below(s.device, f.o.needs()) {
		return obstacle{SlowDisk, errors.New("the staging folder is too slow itself")}, nil
	}
	limit, err := r.limit()
	if err != nil {
		return nil, err
	}
	if least := min(f.o.Buffer, f.o.StagingLimit); limit < least {
		return obstacle{NoRoom, fmt.Errorf("the staging folder has no room for %d bytes, which the memory has", least)}, nil
	}
	return nil, nil
}

// needs is how fast the disk of the spool must be read.
func (o *Options) needs() int64 { return cmp.Or(o.Slowest, o.StageBelow) }

// The methods below are for the goroutine that empties the spool.

// pour passes on what is in the spool, when it may.
func (f *flow) pour() {
	for {
		c, ok := f.nextChunk()
		if !ok {
			return
		}
		block := f.reserve(&f.empty)
		if block == nil {
			return
		}
		var err error
		if c.size > 0 {
			var gone bool
			if err, gone = f.readChunk(c, block); gone {
				f.release(block)
				return
			}
		}
		f.passOn(c, block, err)
	}
}

func (f *flow) nextChunk() (chunk, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		switch {
		case f.ended || f.empty.left || f.readDone && f.spoolEmpty():
			return chunk{}, false
		case f.pouring && !f.spoolEmpty():
			c := f.spool.chunks.oldest()
			if !c.dead || c.failed {
				return c, true
			}
			f.popChunk()
		default:
			f.changed.Wait()
		}
	}
}

// popChunk removes the oldest chunk. An empty spool has to be filled before the tape gets
// something from it again.
func (f *flow) popChunk() {
	f.spool.pop()
	if f.spoolEmpty() {
		f.pouring, f.since, f.collected = false, time.Now(), 0
	}
	f.changed.Broadcast()
}

// readChunk reads a chunk and learns how fast the disk is.
func (f *flow) readChunk(c chunk, block []byte) (err error, gone bool) {
	s, p := f.spool, block[:c.size]
	f.mu.Lock()
	alone := f.inTurns || f.flushing
	f.mu.Unlock()
	f.begin(&f.empty, onStaging)
	_, err = s.readAt(s.file, p, c.at)
	took, left := f.done(&f.empty)
	if left != nil {
		return nil, true
	}
	if err != nil {
		return fmt.Errorf("%s: %w: %w", c.Name, ErrStaging, err), false
	}
	if maphash.Bytes(s.seed, p) != c.sum {
		return fmt.Errorf("%s: %w: the content is different", c.Name, ErrStaging), false
	}
	f.o.Meter.add(c.From, Flow{Spooled: c.size, SpoolTime: min(took, longestOp)})
	if (SpoolDisks{f.p.disks, f.p.both}).Read(s.device, len(p), took, alone, f.o.needs()) {
		f.mu.Lock()
		f.inTurns = true
		f.mu.Unlock()
	}
	return nil, false
}

// passOn gives a chunk to the hasher. Only then it is out of the spool.
func (f *flow) passOn(c chunk, block []byte, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.spoolEmpty() { // it was abandoned
		f.put(block)
		return
	}
	switch {
	case c.dead && !c.failed || f.ended:
		f.put(block)
	case err != nil:
		f.failLocked(c.item, err, block)
	default:
		f.unhashed.push(piece{item: c.item, block: block, data: block[:c.size], first: c.first, last: c.last, failed: c.failed, spooled: true})
	}
	f.popChunk()
}

// The methods below are for the consumer.

// hurry asks for the rest of the file that the tape is writing, because the call has to stop after
// it. The consumer calls it again while it waits. As soon as all of that file was read, it returns
// true and the spool pours, so nobody has to wait until a buffer is full.
func (f *flow) hurry(i *item) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.spooling && i.complete {
		f.startPouring()
	}
	return i.complete
}

// abandon forgets what is in the spool, because its disk does not answer. It returns the file that
// has waited for that.
func (f *flow) abandon() *item {
	i := f.current
	if f.empty.op == onStaging && !f.spoolEmpty() {
		i = f.spool.chunks.oldest().item
	}
	if f.spool != nil {
		f.spool.chunks = queue[chunk]{}
	}
	return i
}

// toStaging returns the file that is copied to the spool while the tape cannot get anything, or "".
func (f *flow) toStaging() (name string, collecting bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.collecting() && f.current != nil {
		name = f.current.Name
	}
	return name, f.collecting()
}

// quiet returns since when a source has not answered, if that is long ago.
func (f *flow) quiet() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fill.op != onSource || f.fill.left || time.Since(f.fill.since) < QuietAfter {
		return time.Time{}
	}
	return f.fill.since
}

// buffered says how full the spool is and when the tape starts, by the rules of room and enough. It
// returns nil if the files take no way through it.
func (f *flow) buffered() *Buffered {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.spooling && f.spoolEmpty() {
		return nil
	}
	ready := int64(0) // not whole blocks, as in enough: a small file takes only a part of one
	for _, q := range f.queues() {
		for _, p := range q.items[q.head:] {
			ready += int64(len(p.data))
		}
	}
	b := &Buffered{Waiting: f.spool.bytes + ready, Room: f.most, Pouring: f.pouring}
	if !f.pouring {
		left := int64(-1)
		if f.o.Total > 0 && f.got <= f.o.Total {
			left = f.o.Total - f.got
		}
		b.Starts = Filling{
			Waiting: b.Waiting, Room: f.most + ready, Left: left, Files: f.spool.files, MostFiles: mostFiles,
			Guess: !f.early, Collected: f.collected, Took: time.Since(f.since), Fastest: f.o.Fastest,
		}.StartsAt()
	}
	return b
}

// way returns which way a file has taken.
func (f *flow) way(i *item) (staged bool, spooled int64, notStaged error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return i.staged, i.spooled, i.notStaged
}
