package jobtest

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Drive passes everything on to another drive and notes what the job does with it,
// so that a test can interrupt the job at every moment: in the middle of an
// operation, or between its end and the line in which the job stores that. It is
// safe for concurrent use.
//
// An operation is what takes a real drive time: load, format, erase, mount, unmount,
// sync, write, from Create to Close of a file, and read, from Open to Close. Eject
// is not one of them, because nothing is stored after it.
type Drive struct {
	tape.Drive

	mu    sync.Mutex
	begun []string
	// begins is closed when the nth operation begins.
	begins    chan struct{}
	beginning int
	// held is closed when the nth operation has ended, which goes on after release.
	held, released chan struct{}
	ending         int
	wrong          int
}

// Watch returns a drive for the job. Give it to the registry instead of d.
func Watch(d tape.Drive) *Drive { return &Drive{Drive: d} }

// ReadWrong implements what drives.ReadWrong calls.
func (d *Drive) ReadWrong() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.wrong++
}

// WrongReads returns how often the job has called drives.ReadWrong.
func (d *Drive) WrongReads() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.wrong
}

// Operations returns the operations that have begun since the last call of Begins or
// HoldAfter.
func (d *Drive) Operations() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.begun)
}

// Begins returns a channel that is closed when the nth operation from now on begins.
func (d *Drive) Begins(n int) <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.begun, d.beginning, d.ending = nil, n, 0
	d.begins = make(chan struct{})
	return d.begins
}

// HoldAfter stops the job when the nth operation from now on has succeeded, before
// the job learns that. held is closed then. After release, the job goes on; defer it
// too, or a test that fails before it hangs.
//
// For a power cut at this moment, copy the database with storetest.AfterCrash, switch
// the drive off, and only then call release: what the old process does now reaches
// neither the tape nor the copy.
func (d *Drive) HoldAfter(n int) (held <-chan struct{}, release func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.begun, d.beginning, d.ending = nil, 0, n
	d.held = make(chan struct{})
	released := make(chan struct{})
	d.released = released
	return d.held, sync.OnceFunc(func() { close(released) })
}

// operation runs f and notes it.
func (d *Drive) operation(name string, f func() error) error {
	n := d.begin(name)
	return d.end(n, f())
}

// begin returns the number of the operation for end.
func (d *Drive) begin(name string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.begun = append(d.begun, name)
	if len(d.begun) == d.beginning {
		close(d.begins)
	}
	return len(d.begun)
}

func (d *Drive) end(n int, err error) error {
	d.mu.Lock()
	hold := err == nil && n == d.ending
	released := d.released
	if hold {
		d.ending = 0
		close(d.held)
	}
	d.mu.Unlock()
	if hold {
		<-released
	}
	return err
}

// Load implements tape.Drive, as do the methods below.
func (d *Drive) Load(ctx context.Context) error {
	return d.operation("load", func() error { return d.Drive.Load(ctx) })
}

func (d *Drive) Format(ctx context.Context, opts tape.FormatOptions) error {
	return d.operation("format", func() error { return d.Drive.Format(ctx, opts) })
}

func (d *Drive) Erase(ctx context.Context, cartridge string) error {
	return d.operation("erase", func() error { return d.Drive.Erase(ctx, cartridge) })
}

// WriteChip implements tape.ChipWriter.
func (d *Drive) WriteChip(ctx context.Context, cartridge, text string) error {
	return d.operation("chip", func() error { return tape.WriteChip(ctx, d.Drive, cartridge, text) })
}

func (d *Drive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	var v tape.Volume
	err := d.operation("mount", func() (err error) {
		v, err = d.Drive.Mount(ctx, mode)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &volume{Volume: v, d: d}, nil
}

type volume struct {
	tape.Volume
	d *Drive
	// unmounted means that another Unmount does nothing. The registry of the drives
	// calls it once more when the job is over.
	unmounted bool
}

func (v *volume) Sync() error { return v.d.operation("sync", v.Volume.Sync) }

func (v *volume) Unmount() error {
	if v.unmounted {
		return v.Volume.Unmount()
	}
	return v.d.operation("unmount", func() error {
		err := v.Volume.Unmount()
		v.unmounted = !errors.Is(err, tape.ErrBusy) // a file is open, so nothing has changed
		return err
	})
}

func (v *volume) Create(ctx context.Context, path string, modTime time.Time) (tape.FileWriter, error) {
	n := v.d.begin("write")
	w, err := v.Volume.Create(ctx, path, modTime)
	if err != nil {
		return nil, err
	}
	return &writer{FileWriter: w, d: v.d, n: n}, nil
}

func (v *volume) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	n := v.d.begin("read")
	r, err := v.Volume.Open(ctx, path, offset, length)
	if err != nil {
		return nil, err
	}
	return &reader{ReadCloser: r, d: v.d, n: n}, nil
}

type writer struct {
	tape.FileWriter
	d *Drive
	n int
}

func (w *writer) Close() error { return w.d.end(w.n, w.FileWriter.Close()) }

type reader struct {
	io.ReadCloser
	d *Drive
	n int
}

func (r *reader) Close() error { return r.d.end(r.n, r.ReadCloser.Close()) }
