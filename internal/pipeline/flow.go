package pipeline

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"sync"
	"time"
)

// flow is what the goroutines of one call share: the blocks of memory and the
// pieces of files on their way. The reader fills blocks, the hasher passes them
// on, and the consumer, on the goroutine of the caller, gives them back.
type flow struct {
	p   *Pipeline
	o   Options
	max int // blocks

	mu      sync.Mutex
	changed *sync.Cond // something below

	free [][]byte // used before; the last one is taken first
	made int      // blocks that exist

	unhashed, ready pieces
	readDone        bool // nothing more comes from the reader
	hashDone        bool // nothing more comes from the hasher
	ended           bool // the call is over, and nobody needs anything
	failure         error
	panicked        *caught
	// rest lets the reader wait for half of the blocks after it had to wait for one, and
	// resting says that it does.
	rest, resting bool

	// What the reader does. current is nil between two files.
	current *item
	op      op
	since   time.Time // when op began
	copying bool      // to staging, so nothing arrives for a long time
	spool   *spool
	// left means that a read has not returned in time, and nobody waits for the
	// reader any more.
	left bool

	pauses int

	unwatch                func() bool // stops to wait for the context
	readerGone, hasherGone chan struct{}
}

// op is an operation that may never return.
type op int

const (
	idle op = iota
	onSource
	onStaging
)

// item is a file on its way.
type item struct {
	File
	info      Info
	staged    bool
	notStaged error

	// The fields below are guarded by flow.mu until the last piece was popped.

	// started means that the consumer has seen a part of it.
	started bool
	// dead means that its pieces are thrown away, because it has failed, the volume
	// has refused it or it is read again.
	dead bool
	err  error
	sum  [sha256.Size]byte

	// want is the hash that the content must have, unless it is nil, and wrong the
	// error if it has another one.
	want  *[sha256.Size]byte
	wrong error
}

// piece is a part of a file in one block. Every file has at least one.
type piece struct {
	*item
	block       []byte // nil only when the reader was left
	data        []byte // the used part of block
	first, last bool
	failed      bool // the file ends here, with item.err
}

type caught struct {
	value any
	stack []byte
}

// errGone tells the reader that nobody needs it any more.
var errGone = errors.New("the call is over")

func newFlow(p *Pipeline, o Options) *flow {
	f := &flow{
		p: p, o: o, max: blocks(o.Buffer, o.Block, p.available()),
		readerGone: make(chan struct{}), hasherGone: make(chan struct{}),
	}
	f.changed = sync.NewCond(&f.mu)
	return f
}

// start starts the reader and the hasher. ctx wakes up everybody who waits.
func (f *flow) start(ctx context.Context, read func()) {
	f.unwatch = context.AfterFunc(ctx, f.wake)
	go func() {
		defer close(f.readerGone)
		defer f.finishReading()
		defer f.catch()
		read()
	}()
	go func() {
		defer close(f.hasherGone)
		defer f.catch()
		f.hash()
	}()
}

// stop ends the call and gives the memory back. It waits for the reader, but not
// longer than patience, unless that is 0. What the reader still holds then comes
// back later.
func (f *flow) stop(patience time.Duration) {
	f.unwatch()
	f.mu.Lock()
	f.ended = true
	f.changed.Broadcast()
	left := f.left
	f.mu.Unlock()
	<-f.hasherGone

	var timeout <-chan time.Time
	if patience > 0 {
		timeout = time.After(patience)
	}
	if !left {
		select {
		case <-f.readerGone:
		case <-timeout:
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, q := range []*pieces{&f.unhashed, &f.ready} {
		for q.len() > 0 {
			f.put(q.pop().block)
		}
	}
	for _, b := range f.free {
		f.p.memory.put(b)
	}
	f.free = nil
	// The room in staging must not wait for a share that never answers.
	if f.op == onSource && f.spool != nil {
		f.spool.discard()
	}
}

// gone returns nil when nothing is left of an earlier call. It waits as long as
// that read may take in all.
func (f *flow) gone(ctx context.Context, stallAfter time.Duration) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	since, busy := f.since, f.op != idle
	f.mu.Unlock()
	wait := stallAfter
	if busy {
		wait -= time.Since(since)
	}
	select {
	case <-f.readerGone:
		return nil
	default:
	}
	timeout := time.NewTimer(max(wait, 0))
	defer timeout.Stop()
	select {
	case <-f.readerGone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timeout.C:
		return fmt.Errorf("%w: a read that began %s ago has not returned", ErrUnreachable, time.Since(since).Round(time.Second))
	}
}

// catch keeps a panic for the goroutine of the caller, where it can be handled.
func (f *flow) catch() {
	if v := recover(); v != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.panicked == nil {
			f.panicked = &caught{v, debug.Stack()}
		}
		f.changed.Broadcast()
	}
}

func (f *flow) wake() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed.Broadcast()
}

func (f *flow) stats() Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return Stats{Buffer: int64(f.max) * int64(f.o.Block), Pauses: f.pauses}
}

// The methods below are for the reader.

// reserve waits for a free block. It returns nil when the reader must end.
func (f *flow) reserve() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	for !f.ended && !f.left {
		if n := len(f.free); n > 0 && (!f.resting || n >= f.max/2) {
			b := f.free[n-1]
			f.free = f.free[:n-1]
			f.resting = false
			return b
		}
		if f.made >= f.max {
			f.resting = f.rest
		} else {
			b, err := f.p.memory.get(f.o.Block)
			if err == nil {
				f.made++
				return b
			}
			if f.made < 2 {
				f.failure = fmt.Errorf("no memory for the buffer: %w", err)
				return nil
			}
			f.max = f.made // go on with what there is
			f.changed.Broadcast()
			continue
		}
		f.changed.Wait()
	}
	return nil
}

// release gives a block back that is not needed any more.
func (f *flow) release(b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.put(b)
	f.changed.Broadcast()
}

func (f *flow) put(b []byte) {
	switch {
	case b == nil:
	case f.ended:
		f.p.memory.put(b)
	default:
		f.free = append(f.free, b)
	}
}

// begin says what the reader is going to do, and that it may never return.
func (f *flow) begin(o op) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.op, f.since = o, time.Now()
}

// done returns how long the operation took, or errGone when nobody has waited.
func (f *flow) done() (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.op = idle
	if f.left || f.ended {
		return 0, errGone
	}
	return time.Since(f.since), nil
}

func (f *flow) setCurrent(i *item) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = i
}

func (f *flow) setCopying(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.copying = on
	f.changed.Broadcast()
}

func (f *flow) setSpool(s *spool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spool = s
}

// push passes a piece on. It returns false when nobody needs the rest of the file.
func (f *flow) push(p piece) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.dead || f.ended {
		f.put(p.block)
		f.changed.Broadcast()
		return false
	}
	if p.last {
		f.current = nil // what happens now does not concern it any more
	}
	f.unhashed.push(p)
	f.changed.Broadcast()
	return true
}

// fail ends a file with an error. Pieces of it that the consumer has not seen are
// of no use. block is free again when the consumer has seen the error, so errors
// cannot pile up.
func (f *flow) fail(i *item, err error, block []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failLocked(i, err, block)
}

func (f *flow) failLocked(i *item, err error, block []byte) {
	f.current = nil
	if i.dead || f.ended {
		f.put(block)
	} else {
		f.drop(i)
		i.err = err
		f.unhashed.push(piece{item: i, block: block, last: true, failed: true})
	}
	f.changed.Broadcast()
}

// recall takes a file back that the consumer has not seen yet.
func (f *flow) recall(i *item) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i.started {
		return false
	}
	f.drop(i)
	f.changed.Broadcast()
	return true
}

func (f *flow) drop(i *item) {
	i.dead = true
	for _, q := range []*pieces{&f.unhashed, &f.ready} {
		q.remove(func(p piece) bool {
			if p.item == i {
				f.put(p.block)
			}
			return p.item == i
		})
	}
}

// give lets the call end with an error after the last piece.
func (f *flow) give(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failure = err
}

func (f *flow) finishReading() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readDone = true
	f.changed.Broadcast()
}

// hash is the goroutine in the middle. It is one of its own because a processor
// without instructions for SHA-256 needs all of a core for it.
func (f *flow) hash() {
	h := sha256.New()
	for {
		p, ok := f.nextUnhashed()
		if !ok {
			return
		}
		if p.first {
			h.Reset()
		}
		h.Write(p.data)
		f.hashed(p, h.Sum)
	}
}

func (f *flow) nextUnhashed() (piece, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		switch {
		case f.ended:
			return piece{}, false
		case f.unhashed.len() > 0:
			return f.unhashed.pop(), true
		case f.readDone:
			f.hashDone = true
			f.changed.Broadcast()
			return piece{}, false
		}
		f.changed.Wait()
	}
}

func (f *flow) hashed(p piece, sum func([]byte) []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.dead && !p.failed || f.ended {
		f.put(p.block)
	} else {
		if p.last && !p.failed {
			sum(p.sum[:0])
			if p.want != nil && *p.want != p.sum {
				p.err = fmt.Errorf("%s: %w: the content is different", p.Name, p.wrong)
				p.failed = true
			}
		}
		f.ready.push(p)
	}
	f.changed.Broadcast()
}

// The methods below are for the consumer.

// primed reports whether waiting longer would bring nothing: the buffer is full,
// or nothing arrives any more, or not for a long time.
func (f *flow) primed() bool {
	return f.ready.len() >= f.max || f.hashDone || f.copying && f.unhashed.len() == 0
}

// tryNext returns the next piece if there is one, or io.EOF after the last one.
// With prime, the buffer must be full.
func (f *flow) tryNext(prime bool) (p piece, ok bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.panicked != nil {
		panic(fmt.Sprintf("%v\n\nin the pipeline:\n%s", f.panicked.value, f.panicked.stack))
	}
	if f.ready.len() == 0 {
		if f.hashDone {
			return piece{}, false, io.EOF
		}
		return piece{}, false, nil
	}
	if prime && !f.primed() {
		return piece{}, false, nil
	}
	p = f.ready.pop()
	p.started = true
	return p, true, nil
}

// wait returns when something has changed, or after a second. The consumer calls
// it when tryNext has nothing. It gives up a read that takes too long.
func (f *flow) wait(ctx context.Context, prime bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil || f.panicked != nil || f.hashDone || f.ready.len() > 0 && (!prime || f.primed()) {
		return
	}
	most := time.Second
	if f.op != idle && !f.left {
		left := f.o.StallAfter - time.Since(f.since)
		if left <= 0 {
			f.leave()
			return
		}
		most = min(most, left)
	}
	timer := time.AfterFunc(most, f.wake)
	defer timer.Stop()
	f.changed.Wait()
}

// leave goes on without the reader, because an operation does not return.
func (f *flow) leave() {
	f.left = true
	f.failure = fmt.Errorf("%w: no answer for %s", ErrUnreachable, f.o.StallAfter)
	if f.op == onStaging {
		f.failure = fmt.Errorf("%w: no answer for %s", ErrStaging, f.o.StallAfter)
	}
	if f.current != nil {
		f.failLocked(f.current, f.failure, nil)
	}
	f.readDone = true
	f.changed.Broadcast()
}

// end returns the error of the whole call after the last piece.
func (f *flow) end() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failure
}

// refuse throws away what is there of a file, and what still comes.
func (f *flow) refuse(i *item) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drop(i)
	f.changed.Broadcast()
}

func (f *flow) paused() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauses++
}

// toStaging returns the file that is copied to staging now, or "".
func (f *flow) toStaging() (name string, copying bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copying && f.current != nil {
		name = f.current.Name
	}
	return name, f.copying
}

// pieces is a queue.
type pieces struct {
	items []piece
	head  int
}

func (q *pieces) len() int { return len(q.items) - q.head }

func (q *pieces) push(p piece) {
	if q.head > len(q.items)/2 {
		q.remove(func(piece) bool { return false })
	}
	q.items = append(q.items, p)
}

func (q *pieces) pop() piece {
	p := q.items[q.head]
	q.items[q.head] = piece{}
	q.head++
	return p
}

// remove takes pieces out and moves the others to the beginning of the memory.
func (q *pieces) remove(which func(piece) bool) {
	kept := q.items[:copy(q.items, q.items[q.head:])]
	clear(q.items[len(kept):])
	q.items, q.head = slices.DeleteFunc(kept, which), 0
}
