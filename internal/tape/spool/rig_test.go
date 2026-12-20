package spool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// ram is a disk in memory. Its faults are set by the test.
type ram struct {
	mu    sync.Mutex
	files map[string][]byte
	gone  map[string][]byte // removed, and a power cut can bring them back
	size  int64             // of the disk
	other int64             // what other programs use
	most  int64             // that the files had together, without the journal

	// before is called in front of each call, without mu. An error is the result, and the call is not
	// made, but for a half of a write if torn is set. after is called when a create, write or remove
	// was made, and its error is the result.
	before, after func(op, name string) error
	torn          bool
	// rate is how many bytes the disk does in a second, or 0 for no limit.
	rate float64
	owed time.Duration // what it still has to write
	last time.Time
}

func newRAM() *ram {
	return &ram{files: map[string][]byte{}, gone: map[string][]byte{}, size: 1e12}
}

// set changes a fault while the tape may run.
func (r *ram) set(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// failing sets before.
func (r *ram) failing(before func(op, name string) error) { r.set(func() { r.before = before }) }

func (r *ram) do(op, name string) error {
	r.mu.Lock()
	before := r.before
	r.mu.Unlock()
	if before == nil {
		return nil
	}
	return before(op, name)
}

func (r *ram) did(op, name string) error {
	r.mu.Lock()
	after := r.after
	r.mu.Unlock()
	if after == nil {
		return nil
	}
	return after(op, name)
}

func (r *ram) used() (n int64) {
	for _, content := range r.files {
		n += int64(len(content))
	}
	return n
}

// list returns the names of the files.
func (r *ram) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sorted(r.files)
}

func (r *ram) Names() (map[string]int64, error) {
	if err := r.do("names", ""); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	names := map[string]int64{}
	for name, content := range r.files {
		names[name] = int64(len(content))
	}
	return names, nil
}

func (r *ram) Create(name string) (file, error) {
	if err := r.do("create", name); err != nil {
		return nil, err
	}
	r.mu.Lock()
	_, there := r.files[name]
	if !there {
		r.files[name] = []byte{}
	}
	r.mu.Unlock()
	if there {
		return nil, fs.ErrExist
	}
	if err := r.did("create", name); err != nil {
		return nil, err
	}
	return &ramFile{r, name}, nil
}

func (r *ram) Open(name string) (file, error) {
	if err := r.do("open", name); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.files[name]; !ok {
		return nil, fs.ErrNotExist
	}
	return &ramFile{r, name}, nil
}

func (r *ram) Remove(name string) error {
	if err := r.do("remove", name); err != nil {
		return err
	}
	r.mu.Lock()
	content, there := r.files[name]
	if there {
		r.gone[name] = content
		delete(r.files, name)
	}
	r.mu.Unlock()
	if !there {
		return fs.ErrNotExist
	}
	return r.did("remove", name)
}

func (r *ram) Free() (int64, error) {
	if err := r.do("free", ""); err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return max(0, r.size-r.other-r.used()), nil
}

type ramFile struct {
	r    *ram
	name string
}

func (f *ramFile) ReadAt(p []byte, at int64) (int, error) {
	if err := f.r.do("read", f.name); err != nil {
		return 0, err
	}
	f.r.mu.Lock()
	content := f.r.files[f.name]
	n := 0
	if at < int64(len(content)) {
		n = copy(p, content[at:])
	}
	wait := f.r.reads(n)
	f.r.mu.Unlock()
	time.Sleep(wait)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *ramFile) WriteAt(p []byte, at int64) (int, error) {
	if err := f.r.do("write", f.name); err != nil {
		if f.r.torn {
			f.r.mu.Lock()
			defer f.r.mu.Unlock()
			_, _ = f.r.put(f.name, p[:len(p)/2], at)
		}
		return 0, err
	}
	f.r.mu.Lock()
	n, err := f.r.put(f.name, p, at)
	wait := f.r.writes(n)
	f.r.mu.Unlock()
	time.Sleep(wait)
	if err == nil {
		err = f.r.did("write", f.name)
	}
	return n, err
}

// put needs mu.
func (r *ram) put(name string, p []byte, at int64) (int, error) {
	content, ok := r.files[name]
	if !ok {
		return len(p), nil // it was removed while it was open
	}
	end := max(int64(len(content)), at+int64(len(p)))
	var err error
	if more := end - int64(len(content)); r.used()+more > r.size-r.other {
		p, err = p[:len(p)/2], syscall.ENOSPC
		end = max(int64(len(content)), at+int64(len(p)))
	}
	content = append(content, make([]byte, end-int64(len(content)))...)
	copy(content[at:], p)
	r.files[name] = content
	r.most = max(r.most, r.used()-int64(len(r.files[journalName])))
	return len(p), err
}

func (f *ramFile) Close() error { return nil }

// The system keeps a second of what is written in memory. The disk writes it later, or in turns with
// what is read.
func (r *ram) writes(n int) time.Duration {
	if r.rate == 0 {
		return 0
	}
	r.catchUp()
	r.owed += r.takes(n)
	return max(0, r.owed-time.Second)
}

func (r *ram) reads(n int) time.Duration {
	if r.rate == 0 {
		return 0
	}
	r.catchUp()
	takes := r.takes(n)
	both := min(takes, r.owed)
	r.owed -= both
	r.last = r.last.Add(takes + both)
	return takes + both
}

func (r *ram) takes(n int) time.Duration {
	return time.Duration(float64(n) / r.rate * float64(time.Second))
}

func (r *ram) catchUp() {
	if now := time.Now(); r.last.Before(now) {
		r.owed = max(0, r.owed-now.Sub(r.last))
		r.last = now
	}
}

// watch is the drive behind the spool. It remembers when the tape got something, and tells the test
// what is done with it.
type watch struct {
	tape.Drive
	// before and after are called around each call that uses the tape. An error of before is the
	// result, and the call is not made. One of after is the result of a call that was made.
	before, after func(op, name string) error

	mu     sync.Mutex
	ended  time.Time // the last call, in which the tape moved
	gaps   []gap
	syncs  int
	begins time.Time // the first Create
	volume *watched
	// waiting returns what waits in the spool.
	waiting func() int64
}

// gap is a time of more than a second in which the tape had nothing to do.
type gap struct {
	from, to time.Time
	waiting  int64 // in the spool, at its end
}

func (w *watch) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := w.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	w.volume = &watched{v, w}
	return w.volume, nil
}

func (w *watch) do(op, name string, f func() error) error {
	if w.before != nil {
		if err := w.before(op, name); err != nil {
			if op == "unmount" { // the end of a process does that, too
				_ = f()
			}
			return err
		}
	}
	w.mu.Lock()
	if op == "unmount" {
		w.ended = time.Time{}
	}
	if w.begins.IsZero() && op == "create" {
		w.begins = time.Now()
	}
	if !w.ended.IsZero() && time.Since(w.ended) > time.Second {
		w.gaps = append(w.gaps, gap{w.ended, time.Now(), w.waiting()})
	}
	if op == "sync" {
		w.syncs++
	}
	w.mu.Unlock()
	err := f()
	w.mu.Lock()
	w.ended = time.Now()
	w.mu.Unlock()
	if w.after != nil {
		if err := w.after(op, name); err != nil {
			return err
		}
	}
	return err
}

type watched struct {
	tape.Volume
	w *watch
}

func (v *watched) Create(ctx context.Context, name string, at time.Time) (f tape.FileWriter, err error) {
	err = v.w.do("create", name, func() (err error) { f, err = v.Volume.Create(ctx, name, at); return err })
	if err != nil {
		if f != nil {
			f.Abort()
		}
		return nil, err
	}
	return &watchedFile{f, v.w, name}, nil
}

func (v *watched) Sync() error { return v.w.do("sync", "", v.Volume.Sync) }
func (v *watched) Remove(name string) error {
	return v.w.do("remove", name, func() error { return v.Volume.Remove(name) })
}
func (v *watched) Rename(from, to string) error {
	return v.w.do("rename", from, func() error { return v.Volume.Rename(from, to) })
}
func (v *watched) Unmount() error { return v.w.do("unmount", "", v.Volume.Unmount) }

type watchedFile struct {
	tape.FileWriter
	w    *watch
	name string
}

func (f *watchedFile) Write(p []byte) (n int, err error) {
	err = f.w.do("write", f.name, func() (err error) { n, err = f.FileWriter.Write(p); return err })
	return n, err
}
func (f *watchedFile) Close() error { return f.w.do("close", f.name, f.FileWriter.Close) }

// rig is a drive with a tape and a spool.
type rig struct {
	*testing.T
	shelf  *fake.Shelf
	real   *fake.Drive
	tape   *fake.Tape
	watch  *watch
	disk   *ram
	o      Options
	drive  *Drive
	volume tape.Spooled
}

// MB stands for a megabyte: a tape has 150 MB of capacity in place of 1.5 TB, so it takes as long.
const MB = 100

// newRig is for tests on the fake clock.
func newRig(t *testing.T, o Options) *rig {
	return rigOn(t, o, fake.DriveOptions{Serial: "HU1", Generation: 5}, 150e6)
}

// fast has a drive that never waits, for tests that do not care about time.
func fast(t *testing.T, o Options) *rig {
	return rigOn(t, o, fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant}, 150e6)
}

func rigOn(t *testing.T, o Options, d fake.DriveOptions, capacity int64) *rig {
	t.Helper()
	r := &rig{T: t, disk: newRAM(), o: o}
	var err error
	r.shelf, err = fake.Open(t.TempDir())
	r.ok(err)
	r.real, err = r.shelf.AddDrive(d)
	r.ok(err)
	r.tape, err = r.shelf.AddTape(fake.TapeOptions{Generation: d.Generation, Capacity: capacity})
	r.ok(err)
	r.ok(r.real.Insert(r.tape))
	r.ok(r.real.Load(t.Context()))
	r.ok(r.real.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L" + fmt.Sprint(int(d.Generation))}))
	r.start()
	r.mount()
	return r
}

// start is the next process.
func (r *rig) start() {
	if r.o.Dir == "" {
		r.o.Dir = "/spool"
	}
	if r.o.Size == 0 {
		r.o.Size = 10_000 * MB
	}
	r.o.Reserve, r.o.Least = max(r.o.Reserve, 1), 1000
	if r.o.Log == nil {
		r.o.Log = slog.New(slog.DiscardHandler)
	}
	// The speeds of the scaled tape.
	g := r.real.Info().Generation
	_, fastest := g.Native()
	if r.o.Fastest == 0 {
		r.o.Fastest, r.o.Slowest, r.o.DriveMemory = fastest/1e6*MB, g.Slowest()/1e6*MB, g.Memory()/1e6*MB
	}
	if r.o.Memory == 0 {
		r.o.Memory = 256 * MB
	}
	r.watch = &watch{Drive: r.real}
	r.drive = New(r.watch, r.o)
	r.drive.files = r.disk
	if r.o.Size > 1000*MB {
		r.drive.piece = 10 * MB // a tenth of a second
	}
}

func (r *rig) mount() {
	r.Helper()
	v, err := r.drive.Mount(r.Context(), tape.ReadWrite)
	r.ok(err)
	var ok bool
	if r.volume, ok = tape.As[tape.Spooled](v); !ok {
		r.Fatal("the volume has no spool")
	}
	r.watch.waiting = func() int64 { return r.volume.Spool().Waiting }
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

func (r *rig) is(err, want error) {
	r.Helper()
	if !errors.Is(err, want) {
		r.Errorf("%v, want %v", err, want)
	}
}

func (r *rig) marked() tape.Mark {
	r.Helper()
	m, err := r.volume.Mark()
	r.ok(err)
	return m
}

// content is what a file has in a test, so its name and size say what must be there.
func content(name string, size int) []byte {
	var seed [32]byte
	copy(seed[:], name)
	copy(seed[24:], fmt.Sprint(size))
	p := make([]byte, size)
	rand.NewChaCha8(seed).Read(p)
	return p
}

// write writes a file as fast as rate, in bytes per second, or at once.
func (r *rig) write(name string, size int, rate ...float64) {
	r.Helper()
	r.ok(put(r.Context(), r.volume, name, content(name, size), rate...))
}

func put(ctx context.Context, v tape.Volume, name string, p []byte, rate ...float64) error {
	w, err := v.Create(ctx, name, time.Time{})
	if err != nil {
		return err
	}
	defer w.Abort()
	for part := range slices.Chunk(p, 10*MB) {
		if len(rate) > 0 {
			time.Sleep(time.Duration(float64(len(part)) / rate[0] * float64(time.Second)))
		}
		if n, err := w.Write(part); err != nil {
			return err
		} else if n != len(part) {
			return io.ErrShortWrite
		}
	}
	return w.Close()
}

// want checks what is on the tape, with an index, and that the volume says the same.
func (r *rig) want(names ...string) {
	r.Helper()
	files, err := r.tape.Files()
	r.ok(err)
	var got []string
	for _, f := range files {
		got = append(got, f.Path)
		p, err := r.tape.ReadFile(f.Path)
		r.ok(err)
		if !bytes.Equal(p, content(f.Path, int(f.Size))) {
			r.Errorf("%s has other content", f.Path)
		}
	}
	if !slices.Equal(got, names) {
		r.Errorf("the tape has %q, want %q", got, names)
	}
}

func (r *rig) listed() (names []string) {
	r.Helper()
	files, err := r.volume.List(r.Context())
	r.ok(err)
	for _, f := range files {
		names = append(names, f.Path)
		if again, err := r.volume.Stat(f.Path); err != nil || again.Size != f.Size {
			r.Errorf("Stat(%s) = %+v, %v", f.Path, again, err)
		}
	}
	return names
}

func (r *rig) lists(want ...string) {
	r.Helper()
	if got := r.listed(); !slices.Equal(got, want) {
		r.Errorf("List has %q, want %q", got, want)
	}
}

// in runs a test on the fake clock, which fails if a goroutine is left.
func in(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, f)
}

// damage is what a power cut can do to a disk to which nothing was flushed: files are missing, end
// early or have holes, and removed ones are back.
func (r *ram) damage(random *rand.Rand) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, name := range sorted(r.gone) {
		if _, there := r.files[name]; !there && random.IntN(3) == 0 {
			r.files[name] = r.gone[name]
		}
	}
	for _, name := range sorted(r.files) {
		p := slices.Clone(r.files[name])
		switch random.IntN(5) {
		case 0:
			delete(r.files, name)
			continue
		case 1:
			p = p[:random.IntN(len(p)+1)]
		case 2:
			if len(p) > 0 {
				at := random.IntN(len(p))
				clear(p[at:min(len(p), at+512)])
			}
		}
		r.files[name] = p
	}
}

func sorted(files map[string][]byte) (names []string) {
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
