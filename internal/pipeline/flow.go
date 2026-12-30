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
// on, and the consumer, on the goroutine of the caller, gives them back. Between
// the reader and the hasher, they can take the way through the spool; see pour.go.
type flow struct {
	p   *Pipeline
	o   Options
	max int // blocks

	mu      sync.Mutex
	changed *sync.Cond // something below

	free [][]byte // used before; the last one is taken first
	made int      // blocks that exist

	unhashed, ready queue[piece]
	readDone        bool // nothing more comes from the reader
	hashDone        bool // nothing more comes from the hasher
	ended           bool // the call is over, and nobody needs anything
	failure         error
	panicked        *caught
	// rest lets the reader wait for half of the blocks after it had to wait for one, and
	// resting says that it does.
	rest, resting bool

	// The two goroutines that can hang: the reader, and the one that empties the spool.
	fill, empty hand
	// current is the file that the reader reads, or nil between two files.
	current *item

	// The fields below are about the spool; see pour.go.

	spool    *spool // nil until it is needed for the first time
	spooling bool   // the files go through it now
	pouring  bool   // it may be emptied
	inTurns  bool   // it is not filled meanwhile
	flushing bool   // the reader waits until it is empty
	// got is how much was read of all files. collected went into the spool since it was empty for
	// the last time, at since. early means that the guess of enough was used.
	got, collected int64
	most           int64 // how large the spool may get, as the reader has seen it last
	since          time.Time
	early          bool

	unwatch                func() bool // stops to wait for the context
	readerGone, hasherGone chan struct{}
}

// hand is a goroutine that does operations which may never return.
type hand struct {
	op    op
	since time.Time // when op began
	// left means that op has not returned in time, and nobody waits for it any more.
	left bool
}

// op is such an operation.
type op int

const (
	idle op = iota
	onSource
	onStaging
)

// item is a file on its way.
type item struct {
	File
	info Info

	// The fields below are guarded by flow.mu until the last piece was popped.

	// staged means that it went into the spool, spooled how much of it did, and notStaged why the
	// rest did not, although it should have.
	staged    bool
	spooled   int64
	notStaged error
	// complete means that all of it was read.
	complete bool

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
	// hashed means that sum is known already, because the volume has read the file by itself.
	hashed bool
}

// piece is a part of a file in one block. Every file has at least one.
type piece struct {
	*item
	block       []byte // nil only when the reader was left
	data        []byte // the used part of block
	size        int64  // how much was read, if the volume keeps the data for itself
	first, last bool
	failed      bool // the file ends here, with item.err
	spooled     bool // it comes from the spool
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

// start starts the reader and the hasher, and what empties the spool if there can be one. ctx
// wakes up everybody who waits.
func (f *flow) start(ctx context.Context, read func(), spool bool) {
	f.unwatch = context.AfterFunc(ctx, f.wake)
	var readers sync.WaitGroup
	readers.Go(func() {
		defer f.finishReading()
		defer f.catch()
		read()
	})
	if spool {
		readers.Go(func() {
			defer f.catch()
			f.pour()
		})
	}
	go func() {
		defer close(f.readerGone)
		readers.Wait()
		if f.spool != nil { // nobody else is left
			f.spool.close()
		}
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
	left := f.fill.left || f.empty.left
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
	for _, q := range f.queues() {
		for q.len() > 0 {
			f.put(q.pop().block)
		}
	}
	for _, b := range f.free {
		f.p.memory.put(b)
	}
	f.free = nil
	// The room in staging must not wait for a share that never answers.
	if f.fill.op == onSource && f.empty.op == idle && f.spool != nil {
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
	since, wait := time.Now(), stallAfter
	for _, h := range []hand{f.fill, f.empty} {
		if h.op != idle && h.since.Before(since) {
			since, wait = h.since, stallAfter-time.Since(h.since)
		}
	}
	f.mu.Unlock()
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
	return Stats{Buffer: int64(f.max) * int64(f.o.Block)}
}

// The methods below are for the reader, and some for the goroutine of pour.

// reserve waits for a free block. It returns nil when the goroutine must end.
func (f *flow) reserve(h *hand) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	for !f.ended && !h.left {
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

// begin says what a goroutine is going to do, and that it may never return.
func (f *flow) begin(h *hand, o op) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h.op, h.since = o, time.Now()
}

// done returns how long the operation took, or errGone when nobody has waited.
func (f *flow) done(h *hand) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h.op = idle
	if h.left || f.ended {
		return 0, errGone
	}
	return time.Since(h.since), nil
}

func (f *flow) setCurrent(i *item) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = i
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
		p.complete, f.current = true, nil // what happens now does not concern it any more
	}
	f.got += int64(len(p.data))
	f.unhashed.push(p)
	f.changed.Broadcast()
	return true
}

// failLocked ends a file with an error. Pieces of it that the consumer has not seen are
// of no use. block is free again when the consumer has seen the error, so errors
// cannot pile up.
func (f *flow) failLocked(i *item, err error, block []byte) {
	if i == f.current {
		f.current = nil
	}
	if i.dead || f.ended {
		f.put(block)
	} else {
		f.drop(i)
		i.err = err
		f.unhashed.push(piece{item: i, block: block, last: true, failed: true})
	}
	f.changed.Broadcast()
}

func (f *flow) queues() [2]*queue[piece] { return [2]*queue[piece]{&f.unhashed, &f.ready} }

func (f *flow) drop(i *item) {
	i.dead = true
	for _, q := range f.queues() {
		q.remove(func(p piece) bool {
			if p.item == i {
				f.put(p.block)
			}
			return p.item == i
		})
	}
}

// endWith lets the call end with an error after the last piece.
func (f *flow) endWith(err error) {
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
		case f.readDone && f.spoolEmpty():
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
			if !p.item.hashed {
				sum(p.sum[:0])
			}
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
// or nothing arrives any more. While files are collected in the spool, what is in
// the memory would not keep the tape running for long.
func (f *flow) primed() bool {
	held := 0
	if f.spooling {
		held = 1 // the reader keeps its block
	}
	return f.hashDone || !f.collecting() && f.ready.len() >= f.max-held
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
	for _, h := range []*hand{&f.fill, &f.empty} {
		if h.op != idle && !h.left {
			left := f.o.StallAfter - time.Since(h.since)
			if left <= 0 {
				f.leave(h)
				return
			}
			most = min(most, left)
		}
	}
	timer := time.AfterFunc(most, f.wake)
	defer timer.Stop()
	f.changed.Wait()
}

// leave goes on without a goroutine, because its operation does not return. If that is a read of
// a source, what is complete in the spool still goes to the tape. If the disk of the spool does
// not answer, everything in it is lost.
func (f *flow) leave(h *hand) {
	f.failure = fmt.Errorf("%w: no answer for %s", ErrUnreachable, f.o.StallAfter)
	h.left = true
	i := f.current
	if h.op == onStaging {
		f.failure = fmt.Errorf("%w: no answer for %s", ErrStaging, f.o.StallAfter)
		f.fill.left, f.empty.left = true, true
		i = f.abandon()
	}
	if i != nil {
		f.giveUpLocked(i, f.failure, nil)
	}
	f.pouring, f.readDone = true, true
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

// queue is a queue.
type queue[T any] struct {
	items []T
	head  int
}

func (q *queue[T]) len() int { return len(q.items) - q.head }

func (q *queue[T]) oldest() T { return q.items[q.head] }

func (q *queue[T]) push(v T) {
	if q.head > len(q.items)/2 {
		q.remove(func(T) bool { return false })
	}
	q.items = append(q.items, v)
}

func (q *queue[T]) pop() T {
	var none T
	v := q.items[q.head]
	q.items[q.head] = none
	q.head++
	return v
}

// remove takes some out and moves the others to the beginning of the memory.
func (q *queue[T]) remove(which func(T) bool) {
	kept := q.items[:copy(q.items, q.items[q.head:])]
	clear(q.items[len(kept):])
	q.items, q.head = slices.DeleteFunc(kept, which), 0
}
