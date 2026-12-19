package lab

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"math/rand/v2"
	"sync"
	"time"
)

// flow moves files as the planned write pipeline does: a reader that hashes,
// a buffer in memory with a fixed size, and a writer with a fixed block size that
// starts a file only when the buffer is full.
type flow struct {
	src source
	dst sink
	// arena is the memory of the buffer. All of it is used, in pieces of block.
	arena []byte
	block int
	// refill makes the writer wait for a full buffer again whenever it ran empty.
	// The plan says nothing about it, and without it the writer goes on at the
	// speed of the source.
	refill bool
	// rate limits the source, in bytes per second. 0 does not limit it.
	rate  float64
	meter *meter
}

// source is where the files come from.
type source interface {
	// next returns the next file, or io.EOF after the last one.
	next() (sourceFile, error)
}

type sourceFile struct {
	name string
	size int64 // what will be read, unless the file changes
	r    io.ReadCloser
}

// sink is the tape.
type sink interface {
	begin(name string) error
	write([]byte) error
	end() error
}

// run returns when every file of the source was handed to the sink, or at the
// first error. It does not sync.
func (f *flow) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := newBuffer(f.arena, f.block)
	defer context.AfterFunc(ctx, b.abort)()
	f.meter.watch(b)

	read := make(chan struct{})
	go func() {
		defer close(read)
		b.finish(f.read(ctx, b))
	}()
	err := f.write(b)
	cancel()
	<-read
	if errors.Is(err, errAborted) {
		return context.Cause(ctx)
	}
	return err
}

func (f *flow) read(ctx context.Context, b *buffer) error {
	limit := limiter{rate: f.rate}
	for {
		file, err := f.src.next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the source failed: %w", err)
		}
		if err := f.readFile(ctx, b, &limit, file); err != nil {
			return err
		}
	}
}

func (f *flow) readFile(ctx context.Context, b *buffer, limit *limiter, file sourceFile) (err error) {
	defer func() { err = errors.Join(err, file.r.Close()) }()
	sum := sha256.New()
	for first := true; ; first = false {
		s, err := b.reserve()
		if err != nil {
			return err
		}
		n, err := io.ReadFull(file.r, s.data[:cap(s.data)])
		last := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !last {
			return fmt.Errorf("the source failed: %w", err)
		}
		if err := limit.wait(ctx, n); err != nil {
			return err
		}
		sum.Write(s.data[:n])
		s.data, s.name, s.first, s.last = s.data[:n], file.name, first, last
		f.meter.didRead(n)
		b.commit()
		if last {
			f.meter.hashed(sum)
			return nil
		}
	}
}

func (f *flow) write(b *buffer) error {
	mayStart := true // the next block starts a file
	for {
		start, empty := time.Now(), b.level() == 0
		s, err := b.next(mayStart || f.refill && empty)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			if !mayStart { // a file is open
				err = errors.Join(err, f.dst.end())
			}
			return err
		}
		if mayStart {
			f.meter.did(priming, start, time.Now(), 0)
		} else if empty {
			f.meter.did(starving, start, time.Now(), 0)
		}

		start = time.Now()
		if s.first {
			if err := f.dst.begin(s.name); err != nil {
				return err
			}
		}
		if len(s.data) > 0 { // a file can end with the block before
			if err := f.dst.write(s.data); err != nil {
				return errors.Join(err, f.dst.end())
			}
		}
		if s.last {
			if err := f.dst.end(); err != nil {
				return err
			}
		}
		f.meter.did(writing, start, time.Now(), len(s.data))
		mayStart = s.last
		b.release()
	}
}

// block is a part of a file in the buffer.
type block struct {
	data        []byte
	name        string
	first, last bool
}

// buffer is a ring of blocks between one reader and one writer. It uses no memory
// beyond the arena, and a short block at the end of a file occupies a whole one.
type buffer struct {
	mu          sync.Mutex
	changed     *sync.Cond
	ring        []block
	head, count int
	done        bool
	aborted     bool
	err         error // of the reader
}

var errAborted = errors.New("aborted")

func newBuffer(arena []byte, size int) *buffer {
	b := &buffer{ring: make([]block, max(1, len(arena)/size))}
	b.changed = sync.NewCond(&b.mu)
	for i := range b.ring {
		b.ring[i].data = arena[i*size : (i+1)*size : (i+1)*size]
	}
	return b
}

// reserve waits for a free block and returns it. The reader fills it and calls
// commit.
func (b *buffer) reserve() (*block, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for b.count == len(b.ring) && !b.aborted {
		b.changed.Wait()
	}
	if b.aborted {
		return nil, errAborted
	}
	return &b.ring[(b.head+b.count)%len(b.ring)], nil
}

func (b *buffer) commit() { b.change(func() { b.count++ }) }

// next waits for a block, or with full until the buffer has no free block or the
// reader has finished. It returns io.EOF after the last one.
func (b *buffer) next(full bool) (*block, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	want := 1
	if full {
		want = len(b.ring)
	}
	for b.count < want && !b.done && !b.aborted {
		b.changed.Wait()
	}
	switch {
	case b.aborted:
		return nil, errAborted
	case b.err != nil:
		return nil, b.err
	case b.count == 0:
		return nil, io.EOF
	}
	return &b.ring[b.head], nil
}

// release gives the block of the last next back to the reader.
func (b *buffer) release() {
	b.change(func() {
		b.head = (b.head + 1) % len(b.ring)
		b.count--
	})
}

func (b *buffer) finish(err error) { b.change(func() { b.done, b.err = true, err }) }

func (b *buffer) abort() { b.change(func() { b.aborted = true }) }

func (b *buffer) change(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f()
	b.changed.Broadcast()
}

// level is how full the buffer is, from 0 to 1.
func (b *buffer) level() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return float64(b.count) / float64(len(b.ring))
}

// limiter slows a reader down to a rate. It does not catch up after a pause, as
// a slow network share does not either.
type limiter struct {
	rate float64 // bytes per second
	next time.Time
}

// slack is how late the reader may be without losing the time. Timers are late
// by up to a millisecond, which would add up over many small blocks.
const slack = 100 * time.Millisecond

// wait returns when n more bytes may have arrived.
func (l *limiter) wait(ctx context.Context, n int) error {
	if l.rate <= 0 {
		return ctx.Err()
	}
	now := time.Now()
	if now.Sub(l.next) > slack {
		l.next = now
	}
	l.next = l.next.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(l.next.Sub(now)):
		return nil
	}
}

// meter collects what happens in a flow. The sampler reads it at any time.
type meter struct {
	begin time.Time

	mu      sync.Mutex
	buffer  *buffer
	stalls  *stallDetector
	doing   activity
	read    int64
	written int64
	first   time.Time     // when the first block went out
	last    time.Time     // when the last one was accepted
	atEmpty int64         // written when the buffer ran empty for the first time
	sums    []string      // of the files, in the order of the source
	longest time.Duration // the longest write since the last call of now
}

func newMeter(threshold time.Duration) *meter {
	now := time.Now()
	return &meter{begin: now, doing: priming, stalls: newStallDetector(now, threshold)}
}

func (m *meter) watch(b *buffer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.buffer = b
}

func (m *meter) didRead(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.read += int64(n)
}

func (m *meter) hashed(h hash.Hash) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sums = append(m.sums, fmt.Sprintf("%x", h.Sum(nil)))
}

// did records an activity that is over. n bytes were written in it.
func (m *meter) did(a activity, start, end time.Time, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stalls.firstEmpty.IsZero() {
		m.atEmpty = m.written
	}
	m.stalls.observe(a, start, end)
	if a != writing {
		return
	}
	if m.first.IsZero() {
		m.first = start
	}
	m.last = end
	m.written += int64(n)
	m.longest = max(m.longest, end.Sub(start))
}

// moment is the state of a flow at one time.
type moment struct {
	read, written int64
	level         float64
	longest       time.Duration // the longest write since the last moment
}

func (m *meter) now() moment {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := moment{read: m.read, written: m.written, longest: m.longest}
	m.longest = 0
	if m.buffer != nil {
		s.level = m.buffer.level()
	}
	return s
}

// generated is a source of files that a drive cannot compress. The content
// depends only on the name, so it can be compared later without a copy.
type generated struct {
	prefix string
	size   int64
	count  int
	made   int
	// stop ends an endless source (count < 0) after the current file.
	stop <-chan struct{}
}

func (g *generated) next() (sourceFile, error) {
	select {
	case <-g.stop:
		return sourceFile{}, io.EOF
	default:
	}
	if g.count >= 0 && g.made == g.count {
		return sourceFile{}, io.EOF
	}
	name := fmt.Sprintf("%s%06d.bin", g.prefix, g.made)
	g.made++
	return sourceFile{name, g.size, io.NopCloser(contentOf(name, g.size))}, nil
}

// contentOf returns the content of a generated file.
func contentOf(name string, size int64) io.Reader {
	return io.LimitReader(rand.NewChaCha8(sha256.Sum256([]byte(name))), size)
}

func rateOf(bytes int64, d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	return round(float64(bytes)/1e6/d.Seconds(), 1)
}

func round(v float64, digits int) float64 {
	p := math.Pow10(digits)
	return math.Round(v*p) / p
}
