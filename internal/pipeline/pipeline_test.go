package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote/remotetest"
)

// Everything here is a thousand times smaller than in reality: the tape holds
// 1.5 GB and takes 140 kB/s, a block has 1 kB, and the buffer 64 of them. So a
// test writes less than a megabyte, and the times are the real ones.
const (
	kB        = 1000
	block     = 1 * kB
	tapeSpeed = 140 * kB
)

func small() Options { return Options{Buffer: 64 * kB, Block: block, StallAfter: time.Minute} }

// counter is a memory that counts. It overwrites a block that is given back, so
// that data in it cannot be right by accident.
type counter struct {
	mu                sync.Mutex
	live, most, taken int // blocks
	size              int
	limit             int // blocks that exist, if not 0
}

func (c *counter) get(size int) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.limit > 0 && c.live == c.limit {
		return nil, errors.New("out of memory")
	}
	c.live++
	c.taken++
	c.most = max(c.most, c.live)
	c.size = size
	return make([]byte, size), nil
}

func (c *counter) put(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live--
	for i := range b {
		b[i] = 0xEE
	}
}

func (c *counter) now() (live, most, taken int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live, c.most, c.taken
}

// rig is a pipeline with a mounted tape. Create it in a bubble.
type rig struct {
	*testing.T
	p      *Pipeline
	memory *counter
	drive  *fake.Drive
	from   tape.Drive // that mounts: drive, or the same one in another computer
	tape   *fake.Tape
	volume *spy
	// results has what done was called with.
	results []Result
}

func newRig(t *testing.T) *rig { return newRigOn(t, 1.5e9) }

func newRigOn(t *testing.T, capacity int64) *rig {
	t.Helper()
	shelf, err := fake.Open(t.TempDir())
	r := &rig{T: t, memory: &counter{}}
	r.ok(err)
	r.drive, err = shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
	r.ok(err)
	r.tape, err = shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.ok(err)
	r.ok(r.drive.Insert(r.tape))
	r.ok(r.drive.Load(t.Context()))
	r.ok(r.drive.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}))
	r.from = r.drive
	r.mount()
	r.p = New()
	r.p.memory = r.memory
	r.p.available = func() int64 { return 0 }
	r.p.space = func(*os.File) (int64, error) { return 1e6, nil }
	t.Cleanup(func() {
		if live, _, _ := r.memory.now(); live != 0 {
			t.Errorf("%d blocks were not given back", live)
		}
	})
	return r
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) mount() {
	r.Helper()
	v, err := r.from.Mount(r.Context(), tape.ReadWrite)
	r.ok(err)
	r.volume = &spy{Volume: v}
}

// away moves the drive into another computer, so that Verify uses tape.Digester.
func (r *rig) away() *remotetest.Cable {
	r.Helper()
	r.ok(r.volume.Unmount())
	var cable *remotetest.Cable
	r.from, cable = remotetest.Away(r.T, r.drive)
	r.mount()
	if _, ok := tape.As[tape.Digester](r.volume); !ok {
		r.Fatal("the volume is no Digester")
	}
	return cable
}

// bothWays runs a test in a bubble with the drive beside the program, and with one in another computer.
func bothWays(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Helper()
	in(t, "beside", func(t *testing.T) { f(t, newRig(t)) })
	in(t, "away", func(t *testing.T) {
		r := newRig(t)
		r.away()
		f(t, r)
	})
}

// remount does what the caller of Verify must do.
func (r *rig) remount() {
	r.Helper()
	r.ok(r.volume.Unmount())
	r.mount()
}

func (r *rig) done(result Result) error {
	r.results = append(r.results, result)
	return nil
}

func (r *rig) write(o Options, files ...File) (Stats, error) {
	return r.p.Write(r.Context(), r.volume, slices.Values(files), o, r.done)
}

// check compares the tape, after a sync and a new mount, with the results and the
// sources.
func (r *rig) check() {
	r.Helper()
	r.ok(r.volume.Sync())
	r.remount()
	listed, err := r.volume.List(r.Context())
	r.ok(err)
	var onTape, good []string
	for _, f := range listed {
		onTape = append(onTape, f.Path)
	}
	for _, result := range r.results {
		if result.Err != nil {
			continue
		}
		good = append(good, result.File.Name)
		in, err := r.volume.Open(r.Context(), result.File.Name, 0, tape.ToEnd)
		r.ok(err)
		content, err := io.ReadAll(in)
		r.ok(err)
		r.ok(in.Close())
		if sha256.Sum256(content) != result.SHA256 || int64(len(content)) != result.Size {
			r.Errorf("%s: the result is not that of the %d bytes on the tape", result.File.Name, len(content))
		}
		if s, ok := result.File.Source.(*source); ok && !bytes.Equal(content, s.content()) {
			r.Errorf("%s: the tape has not what the source had", result.File.Name)
		}
	}
	if !slices.Equal(onTape, good) {
		r.Errorf("on the tape: %v\nresults without an error: %v", onTape, good)
	}
}

// summary returns the results as text, such as "a: ok".
func (r *rig) summary() []string {
	var lines []string
	for _, result := range r.results {
		what := "ok"
		for _, err := range []error{ErrChanged, ErrUnreachable, ErrStaging, ErrNotRegular, os.ErrNotExist, os.ErrExist, tape.ErrInvalidPath} {
			if errors.Is(result.Err, err) {
				what = err.Error()
			}
		}
		if result.Err != nil && what == "ok" {
			what = result.Err.Error()
		}
		if result.Staged {
			what += " (staged)"
		}
		lines = append(lines, result.File.Name+": "+what)
	}
	return lines
}

func (r *rig) want(lines ...string) {
	r.Helper()
	if got := r.summary(); !slices.Equal(got, lines) {
		r.Errorf("results: %q\nwant     %q", got, lines)
	}
}

// spy records when the tape gets its data.
type spy struct {
	tape.Volume
	writes []written
}

type written struct {
	name       string
	begin, end time.Time
	size       int
}

func (s *spy) Unwrap() tape.Volume { return s.Volume }

func (s *spy) Create(ctx context.Context, name string, modTime time.Time) (tape.FileWriter, error) {
	w, err := s.Volume.Create(ctx, name, modTime)
	if err != nil {
		return nil, err
	}
	return &spyWriter{w, s, name}, nil
}

type spyWriter struct {
	tape.FileWriter
	s    *spy
	name string
}

func (w *spyWriter) Write(p []byte) (int, error) {
	begin := time.Now()
	n, err := w.FileWriter.Write(p)
	w.s.writes = append(w.s.writes, written{w.name, begin, time.Now(), n})
	return n, err
}

// longest returns the longest time without data between two writes.
func (s *spy) longest() time.Duration {
	var most time.Duration
	for i := 1; i < len(s.writes); i++ {
		most = max(most, s.writes[i].begin.Sub(s.writes[i-1].end))
	}
	return most
}

// source is a file on a share with a certain speed.
type source struct {
	size   int
	rate   float64 // bytes per second, 0 for no limit
	device uint64
	// at lets something happen when so many bytes were read. Its error is that of
	// the read.
	at map[int]func() error
	// end is the result of Check.
	end error

	opened int
	read   int // in all, also by an earlier Open
}

func file(name string, s *source) File { return File{Name: name, Source: s} }

// content depends on the size only.
func (s *source) content() []byte {
	b := make([]byte, s.size)
	rand.NewChaCha8([32]byte{byte(s.size), byte(s.size >> 8), byte(s.size >> 16)}).Read(b)
	return b
}

func (s *source) Open() (Content, error) {
	s.opened++
	return &sourceContent{s: s, content: s.content()}, nil
}

type sourceContent struct {
	s       *source
	content []byte
	offset  int
}

func (c *sourceContent) Info() Info {
	return Info{Size: int64(c.s.size), Stamp: Stamp{int64(c.s.size), time.Unix(1e9, 0)}, Device: c.s.device}
}

func (c *sourceContent) Read(p []byte) (int, error) {
	n := min(len(p), len(c.content)-c.offset)
	for at, f := range c.s.at {
		if at >= c.offset && at < c.offset+n {
			if at > c.offset {
				n = at - c.offset
				break
			}
			if err := f(); err != nil {
				return 0, err
			}
		}
	}
	if c.s.rate > 0 {
		time.Sleep(time.Duration(float64(n) / c.s.rate * float64(time.Second)))
	}
	copy(p, c.content[c.offset:c.offset+n])
	c.offset += n
	c.s.read += n
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (c *sourceContent) Check() error { return c.s.end }
func (c *sourceContent) Close() error { return nil }

// in runs a test in a bubble.
func in(t *testing.T, name string, f func(t *testing.T)) {
	t.Run(name, func(t *testing.T) { synctest.Test(t, f) })
}

func TestWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		var files []File
		for i, size := range []int{0, 1, block - 1, block, block + 1, 0, 63 * block, 64 * block, 200*block + 7, 5} {
			files = append(files, file(fmt.Sprintf("dir/%d.bin", i), &source{size: size}))
		}
		stats, err := r.write(small(), files...)
		r.ok(err)
		if len(r.results) != len(files) {
			t.Fatalf("%d results for %d files", len(r.results), len(files))
		}
		for i, result := range r.results {
			if result.Err != nil || result.File != files[i] || result.Size != int64(files[i].Source.(*source).size) || result.Lost != 0 {
				t.Errorf("result %d = %+v", i, result)
			}
		}
		if stats != (Stats{Buffer: 64 * kB}) {
			t.Errorf("stats = %+v", stats)
		}
		// Every write has a whole block, except the last one of a file.
		for i, w := range r.volume.writes[:len(r.volume.writes)-1] {
			if w.size != block && r.volume.writes[i+1].name == w.name {
				t.Errorf("a write of %d bytes inside %s", w.size, w.name)
			}
		}
		r.check()
		info, err := r.volume.Stat("dir/3.bin")
		r.ok(err)
		if !info.ModTime.Equal(time.Unix(1e9, 0)) {
			t.Errorf("time on the tape = %v", info.ModTime)
		}
		r.ok(r.volume.Unmount())
	})
}

func TestPriming(t *testing.T) {
	slowest := 47 * float64(kB) // what the drive can slow down to
	tests := []struct {
		name  string
		rate  float64
		every bool
		// hiccup is a pause of the source in the second file.
		hiccup time.Duration
		files  []int
		// first is when the tape gets its first data, and pauses how often it stops.
		first  time.Duration
		pauses int
		// longest is the longest time between two writes.
		longest time.Duration
	}{
		{name: "fast source", files: []int{200 * kB, 200 * kB}},
		{name: "a little slower than the tape", rate: 100 * kB, files: []int{300 * kB, 300 * kB},
			first: 640 * time.Millisecond, longest: 2857 * time.Microsecond},
		{name: "as slow as the drive allows", rate: slowest, files: []int{300 * kB, 300 * kB},
			first: 1361 * time.Millisecond, longest: 14134 * time.Microsecond},
		{name: "every file", rate: 100 * kB, every: true, files: []int{300 * kB, 300 * kB},
			first: 640 * time.Millisecond, longest: 640 * time.Millisecond},
		{name: "less than the buffer", rate: 100 * kB, files: []int{20 * kB, 10 * kB},
			first: 300 * time.Millisecond},
		{name: "a short hiccup", rate: 130 * kB, hiccup: 1300 * time.Millisecond, files: []int{50 * kB, 400 * kB},
			first: 492 * time.Millisecond, longest: time.Second},
		{name: "a long hiccup", rate: 130 * kB, hiccup: 10 * time.Second, files: []int{50 * kB, 400 * kB},
			// 10 s without data, of which the buffer covers 0.46 s, and then it
			// fills up for 0.49 s.
			first: 492 * time.Millisecond, pauses: 1, longest: 10100 * time.Millisecond},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			var files []File
			for i, size := range tt.files {
				s := &source{size: size, rate: tt.rate}
				if i == 1 && tt.hiccup > 0 {
					s.at = map[int]func() error{100 * block: func() error { time.Sleep(tt.hiccup); return nil }}
				}
				files = append(files, file(fmt.Sprint(i), s))
			}
			o := small()
			o.PrimeEveryFile = tt.every
			begin := time.Now()
			stats, err := r.write(o, files...)
			r.ok(err)
			// Moving to the end of the data takes two seconds of their own.
			first := r.volume.writes[0].begin.Sub(begin)
			if d := first - tt.first; d < 0 || d > 2*time.Second+50*time.Millisecond {
				t.Errorf("the first write was after %v, want %v", first, tt.first)
			}
			if stats.Stops != tt.pauses {
				t.Errorf("%d stops, want %d", stats.Stops, tt.pauses)
			}
			if got := r.volume.longest(); got > tt.longest+tt.longest/50 || got < tt.longest*9/10 {
				t.Errorf("the longest time without data was %v, want %v", got, tt.longest)
			}
			r.check()
			r.ok(r.volume.Unmount())
		})
	}
}

// The reader must wait for the tape, also while done syncs.
func TestBackPressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		sources := []*source{{size: 150 * kB}, {size: 150 * kB}, {size: 150 * kB}}
		read := func() (n int) {
			for _, s := range sources {
				n += s.read
			}
			return n
		}
		var written int
		files := func(yield func(File) bool) {
			for i, s := range sources {
				if !yield(file(fmt.Sprint(i), s)) {
					return
				}
			}
		}
		o := small()
		o.Progress = func(p Progress) {
			synctest.Wait()
			if ahead := read() - int(p.Bytes); ahead > 64*kB {
				t.Errorf("the reader is %d bytes ahead", ahead)
			}
			written = int(p.Bytes)
		}
		_, err := r.p.Write(t.Context(), r.volume, files, o, func(result Result) error {
			if err := r.volume.Sync(); err != nil { // takes ten seconds
				return err
			}
			synctest.Wait()
			// The block that was written last is still in use.
			if ahead := read() - written; written < 450*kB && ahead != 63*kB {
				t.Errorf("%d bytes were read ahead during a sync, want 63000", ahead)
			}
			return r.done(result)
		})
		r.ok(err)
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestMemoryIsBounded(t *testing.T) {
	many := func(n, size int, s source) []File {
		var files []File
		for i := range n {
			one := s
			one.size = size
			files = append(files, file(fmt.Sprintf("%05d", i), &one))
		}
		return files
	}
	tests := []struct {
		name  string
		files []File
		o     func(*Options)
		least int // blocks that must have been in use at some moment
	}{
		{"one large file", many(1, 900*kB, source{}), nil, 64},
		{"empty files", many(1000, 0, source{}), nil, 64},
		{"tiny files", many(1000, 3, source{}), nil, 64},
		{"files of a block and a byte", many(150, block+1, source{}), nil, 64},
		{"files with errors", many(1000, 5000, source{at: map[int]func() error{3000: func() error { return io.ErrClosedPipe }}}), nil, 64},
		{"changed files", many(50, 5000, source{end: ErrChanged}), nil, 2},
		{"slow source", many(3, 100*kB, source{rate: 60 * kB}), nil, 64},
		{"staging", many(30, 20*kB, source{rate: 20 * kB, device: 7}), func(o *Options) { o.StagingLimit = 150 * kB }, 64},
		{"the smallest buffer", many(20, 2500, source{}), func(o *Options) { o.Buffer = 2 * block }, 2},
		{"staging with the smallest buffer", many(20, 20*kB, source{rate: 20 * kB, device: 7}), func(o *Options) { o.Buffer = 2 * block }, 2},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			o := small()
			o.Staging, o.StageBelow = t.TempDir(), 47*kB
			if tt.o != nil {
				tt.o(&o)
			}
			_, err := r.write(o, tt.files...)
			r.ok(err)
			limit := int(o.Buffer) / o.Block
			live, most, taken := r.memory.now()
			if live != 0 || most > limit || most < tt.least || r.memory.size != o.Block {
				t.Errorf("%d blocks at most, %d left; want %d to %d, and none", most, live, tt.least, limit)
			}
			if taken != most {
				t.Errorf("%d blocks were taken from the system, but never more than %d were in use", taken, most)
			}
			if len(r.results) != len(tt.files) {
				t.Errorf("%d results for %d files", len(r.results), len(tt.files))
			}

			r.remount()
			var expected []Expected
			for _, result := range r.results {
				if result.Err == nil {
					expected = append(expected, result.Expected())
				}
			}
			r.memory.most = 0
			_, err = r.p.Verify(t.Context(), r.volume, slices.Values(expected), o, func(v Verified) error { return v.Err })
			r.ok(err)
			if _, most, _ := r.memory.now(); most > limit {
				t.Errorf("Verify used %d blocks, want %d at most", most, limit)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

// A buffer is only taken as far as it is needed.
func TestMemoryIsTakenWhenNeeded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		if _, _, taken := r.memory.now(); taken != 0 {
			t.Errorf("New has taken %d blocks", taken)
		}
		o := small()
		o.Buffer = 4e12
		_, err := r.write(o, file("a", &source{size: 10 * kB}))
		r.ok(err)
		if _, most, _ := r.memory.now(); most > 11 {
			t.Errorf("%d blocks for a file of 10", most)
		}
		r.ok(r.volume.Unmount())
	})
}

func TestShortOfMemory(t *testing.T) {
	in(t, "known before", func(t *testing.T) {
		r := newRig(t)
		r.p.available = func() int64 { return 40 * kB }
		stats, err := r.write(small(), file("a", &source{size: 100 * kB}))
		r.ok(err)
		if _, most, _ := r.memory.now(); stats.Buffer != 20*kB || most != 20 {
			t.Errorf("buffer = %d and %d blocks, want half of what is free", stats.Buffer, most)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
	in(t, "the system refuses", func(t *testing.T) {
		r := newRig(t)
		r.memory.limit = 10
		stats, err := r.write(small(), file("a", &source{size: 100 * kB}), file("b", &source{size: 100 * kB}))
		r.ok(err)
		if stats.Buffer != 10*kB {
			t.Errorf("buffer = %d, want what the system gives", stats.Buffer)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
	in(t, "nothing at all", func(t *testing.T) {
		r := newRig(t)
		r.memory.limit = 1
		if _, err := r.write(small(), file("a", &source{size: 100 * kB})); err == nil {
			t.Error("Write = nil without memory")
		}
		r.memory.limit = 0
		r.ok(r.volume.Unmount())
	})
}

func TestSourceErrors(t *testing.T) {
	broken := func() error { return errors.New("input/output error") }
	after := func(n int, f func() error) map[int]func() error { return map[int]func() error{n: f} }
	tests := []struct {
		name   string
		source source
		want   string
		// lost is whether a part of the file was on the tape already.
		lost bool
	}{
		{"read error at once", source{size: 50 * kB, at: after(0, broken)}, "the source is unreachable", false},
		{"read error in the buffer", source{size: 50 * kB, at: after(30*kB, broken)}, "the source is unreachable", false},
		{"read error after the start", source{size: 500 * kB, at: after(400*kB+10, broken)}, "the source is unreachable", true},
		{"shorter", source{size: 50 * kB, at: after(30*kB, func() error { return io.EOF })}, "the file has changed", false},
		{"changed in the buffer", source{size: 50 * kB, end: fmt.Errorf("x: %w", ErrChanged)}, "the file has changed", false},
		{"changed after the start", source{size: 500 * kB, end: fmt.Errorf("x: %w", ErrChanged)}, "the file has changed", true},
		{"check fails", source{size: 50 * kB, end: errors.New("stale file handle")}, "the source is unreachable", false},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			files := []File{file("a", &source{size: 10 * kB}), file("b", &tt.source), file("c", &source{size: 90 * kB})}
			_, err := r.write(small(), files...)
			r.ok(err)
			r.want("a: ok", "b: "+tt.want, "c: ok")
			if lost := r.results[1].Lost; (lost > 0) != tt.lost || lost > int64(tt.source.size) {
				t.Errorf("lost = %d", lost)
			}
			r.check()

			// The name is free, so the file can be written again.
			tt.source.at, tt.source.end = nil, nil
			r.results = nil
			_, err = r.write(small(), files[1])
			r.ok(err)
			r.want("b: ok")
			info, err := r.volume.Stat("b")
			r.ok(err)
			if info.Size != int64(tt.source.size) {
				t.Errorf("b has %d bytes on the tape", info.Size)
			}
			r.ok(r.volume.Unmount())
		})
	}
}

func TestStalledSource(t *testing.T) {
	tests := []struct {
		name  string
		at    int
		sizes []int
		want  []string
	}{
		{"in the middle of a file on the tape", 400 * kB, []int{10 * kB, 500 * kB, 5}, []string{"0: ok", "1: the source is unreachable"}},
		{"before its file begins", 30 * kB, []int{10 * kB, 50 * kB, 5}, []string{"0: ok", "1: the source is unreachable"}},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			dead := make(chan struct{})
			var files []File
			for i, size := range tt.sizes {
				files = append(files, file(fmt.Sprint(i), &source{size: size}))
			}
			files[1].Source.(*source).at = map[int]func() error{tt.at: func() error { <-dead; return nil }}
			begin := time.Now()
			_, err := r.write(small(), files...)
			if !errors.Is(err, ErrUnreachable) {
				t.Errorf("Write = %v", err)
			}
			if d := time.Since(begin); d < time.Minute || d > 70*time.Second {
				t.Errorf("Write has returned after %v, want StallAfter and the time of the tape", d)
			}
			r.want(tt.want...)
			if live, _, _ := r.memory.now(); live != 1 {
				t.Errorf("%d blocks are in use, want the one of the read that hangs", live)
			}
			r.check() // the volume is fine

			// As long as the read hangs, no other one begins.
			r.results = nil
			healthy := &source{size: 100 * kB}
			for range 3 {
				begin = time.Now()
				if _, err := r.write(small(), file("x", healthy)); !errors.Is(err, ErrUnreachable) {
					t.Errorf("Write = %v while a read hangs", err)
				}
				if d := time.Since(begin); d > 0 {
					t.Errorf("that took %v", d)
				}
			}
			if healthy.opened != 0 {
				t.Error("another source was opened")
			}

			// The share is back, and the late answer must not disturb the next call.
			close(dead)
			synctest.Wait()
			files[1].Source.(*source).at = nil
			_, err = r.write(small(), files[1], file("x", healthy))
			r.ok(err)
			r.want("1: ok", "x: ok")
			r.ok(r.volume.Unmount())
		})
	}
}

// The answer comes after the read was given up, but before Write has ended.
func TestLateAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		dead := make(chan struct{})
		late := &source{size: 50 * kB, at: map[int]func() error{30 * kB: func() error { <-dead; return nil }}}
		next := &source{size: 10 * kB}
		_, err := r.p.Write(t.Context(), r.volume, slices.Values([]File{file("a", &source{size: 10 * kB}), file("b", late), file("c", next)}), small(),
			func(result Result) error {
				if result.Err != nil {
					close(dead)
					synctest.Wait()
				}
				return r.done(result)
			})
		if !errors.Is(err, ErrUnreachable) {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok", "b: the source is unreachable")
		if next.opened != 0 {
			t.Error("the reader went on")
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

// A source that is only slow to answer is not given up.
func TestSlowAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		wait := func() error { time.Sleep(50 * time.Second); return nil }
		_, err := r.write(small(), file("a", &source{size: 200 * kB, at: map[int]func() error{0: wait, 70 * kB: wait, 150 * kB: wait}}))
		r.ok(err)
		r.want("a: ok")
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestTapeErrors(t *testing.T) {
	in(t, "full", func(t *testing.T) {
		r := newRigOn(t, 300*kB)
		whole := &source{size: 200 * kB}
		_, err := r.write(small(), file("a", &source{size: 150 * kB}), file("b", whole), file("c", &source{size: 5}))
		var full *TapeError
		if !errors.Is(err, tape.ErrNoSpace) || !errors.As(err, &full) {
			t.Fatalf("Write = %v", err)
		}
		if full.Name != "b" || full.Lost != 150*kB {
			t.Errorf("error = %+v, want 150 kB of b", full)
		}
		r.want("a: ok")
		r.check()
		r.ok(r.volume.Unmount())
	})
	in(t, "drive gone", func(t *testing.T) {
		r := newRig(t)
		_, err := r.write(small(), file("a", &source{size: 10 * kB}))
		r.ok(err)
		r.ok(r.volume.Sync())
		r.drive.PowerOffAfter(120 * kB)
		_, err = r.write(small(), file("b", &source{size: 100 * kB}), file("c", &source{size: 100 * kB}))
		if !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok", "b: ok") // b was never synced
		if err := r.volume.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("Unmount = %v", err)
		}
		r.drive.PowerOn()
		r.ok(r.drive.Load(t.Context()))
		r.mount()
		r.results = r.results[:1]
		r.check()
		r.ok(r.volume.Unmount())
	})
	in(t, "refused names", func(t *testing.T) {
		r := newRig(t)
		big := &source{size: 900 * kB}
		_, err := r.write(small(), file("a", &source{size: 10}), file("a", &source{size: 20}), file("b\n", big), file("a/b", &source{}), file("c", &source{size: 10}))
		r.ok(err)
		r.want("a: ok", "a: file already exists", "b\n: invalid path on tape", "a/b: file already exists", "c: ok")
		if big.read > 100*kB {
			t.Errorf("%d bytes of a file were read that the volume has refused", big.read)
		}
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestDoneEndsWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		mine := errors.New("mine")
		files := slices.Values([]File{file("a", &source{size: 10 * kB}), file("b", &source{size: 10 * kB})})
		_, err := r.p.Write(t.Context(), r.volume, files, small(), func(result Result) error {
			r.done(result)
			return mine
		})
		if err != mine {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok")
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestCancel(t *testing.T) {
	tests := []struct {
		name   string
		source func(dead chan struct{}) source
		after  time.Duration
		within time.Duration
	}{
		{"while writing", func(chan struct{}) source { return source{size: 900 * kB} }, 5 * time.Second, 0},
		{"while the buffer fills up", func(chan struct{}) source { return source{size: 900 * kB, rate: 10 * kB} }, 3 * time.Second, 100 * time.Millisecond},
		{"while a read hangs", func(dead chan struct{}) source {
			return source{size: 900 * kB, at: map[int]func() error{0: func() error { <-dead; return nil }}}
		}, 3 * time.Second, patience},
	}
	for _, tt := range tests {
		in(t, tt.name, func(t *testing.T) {
			r := newRig(t)
			dead := make(chan struct{})
			s := tt.source(dead)
			ctx, cancel := context.WithCancel(t.Context())
			var at time.Time
			time.AfterFunc(tt.after, func() { at = time.Now(); cancel() })
			_, err := r.p.Write(ctx, r.volume, slices.Values([]File{file("a", &s)}), small(), r.done)
			if err != context.Canceled {
				t.Errorf("Write = %v, want the error of the context", err)
			}
			if d := time.Since(at); d > tt.within {
				t.Errorf("Write has returned %v after the cancellation", d)
			}
			r.want()
			r.check() // nothing is there, and the volume works
			close(dead)
			synctest.Wait()
			s.at, s.rate = nil, 0
			_, err = r.write(small(), file("a", &s))
			r.ok(err)
			r.want("a: ok")
			r.ok(r.volume.Unmount())
		})
	}
}

func TestStop(t *testing.T) {
	in(t, "between two files", func(t *testing.T) {
		r := newRig(t)
		o := small()
		o.Stop = func() bool { return len(r.results) == 2 }
		last := file("c", &source{size: 100 * kB})
		_, err := r.write(o, file("a", &source{size: 100 * kB}), file("b", &source{size: 100 * kB}), last)
		if err != ErrStopped {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok", "b: ok")
		r.check()
		_, err = r.write(small(), last)
		r.ok(err)
		r.ok(r.volume.Unmount())
	})
	in(t, "while the buffer fills up", func(t *testing.T) {
		r := newRig(t)
		begin := time.Now()
		o := small()
		o.Stop = func() bool { return time.Since(begin) > 10*time.Second }
		_, err := r.write(o, file("a", &source{size: 100 * kB, rate: 1 * kB}))
		if err != ErrStopped || time.Since(begin) > 12*time.Second {
			t.Errorf("Write = %v after %v", err, time.Since(begin))
		}
		r.ok(r.volume.Unmount())
	})
	in(t, "not in the middle of a file", func(t *testing.T) {
		r := newRig(t)
		var asked bool
		o := small()
		o.Progress = func(p Progress) { asked = asked || p.Bytes > 100*kB }
		o.Stop = func() bool { return asked }
		_, err := r.write(o, file("a", &source{size: 300 * kB, rate: 60 * kB}), file("b", &source{size: 10}))
		if err != ErrStopped {
			t.Errorf("Write = %v", err)
		}
		r.want("a: ok")
		r.ok(r.volume.Unmount())
	})
}

func TestOneCallAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		_, err := r.p.Write(t.Context(), r.volume, slices.Values([]File{file("a", &source{size: 5})}), small(), func(Result) error {
			_, err := r.write(small(), file("b", &source{size: 5}))
			return err
		})
		if err != ErrBusy {
			t.Errorf("Write inside Write = %v", err)
		}
		r.ok(r.volume.Unmount())
	})
}

func TestProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		var all []Progress
		o := small()
		o.Progress = func(p Progress) { all = append(all, p) }
		_, err := r.write(o, file("a", &source{size: 100 * kB, rate: 50 * kB}),
			file("b", &source{size: 100 * kB, end: ErrChanged}), file("c", &source{size: 100 * kB}))
		r.ok(err)
		if all[0] != (Progress{Phase: Buffering}) {
			t.Errorf("first = %+v", all[0])
		}
		if last := all[len(all)-1]; last != (Progress{Phase: Writing, File: "c", Files: 1, Bytes: 200 * kB}) {
			t.Errorf("last = %+v", last)
		}
		drops := 0
		for i := 1; i < len(all); i++ {
			if all[i].Bytes < all[i-1].Bytes {
				drops++
			}
		}
		if drops != 1 {
			t.Errorf("the bytes became fewer %d times, want once, for b", drops)
		}
		r.ok(r.volume.Unmount())
	})
}

// The job engine can only catch a panic on its own goroutine.
func TestPanicOfASource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		func() {
			defer func() {
				if v := recover(); v == nil || !bytes.Contains([]byte(fmt.Sprint(v)), []byte("a bug")) {
					t.Errorf("recovered %v", v)
				}
			}()
			r.write(small(), file("a", &source{size: 5, at: map[int]func() error{0: func() error { panic("a bug") }}}))
		}()
		_, err := r.write(small(), file("b", &source{size: 5}))
		r.ok(err)
		r.check()
		r.ok(r.volume.Unmount())
	})
}

func TestOptions(t *testing.T) {
	for _, o := range []Options{{Buffer: 10, Block: 6}, {Block: -1}, {StallAfter: -1}, {StageBelow: -1}, {StagingLimit: -1}, {Slowest: -1}, {DriveMemory: -1}} {
		if _, err := New().Write(t.Context(), nil, nil, o, nil); err == nil {
			t.Errorf("%+v is accepted", o)
		}
	}
	if o, err := (Options{}).withDefaults(); err != nil || o.Buffer != 2e9 || o.Block != 1<<20 {
		t.Errorf("defaults = %+v, %v", o, err)
	}
}
