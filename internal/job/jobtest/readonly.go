package jobtest

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// ReadOnly is the drive for a job that only reads. It fails the test if the job could change a tape,
// and it counts what the job reads. Hold the lock while you use the fields of a drive that has a job.
type ReadOnly struct {
	*fake.Drive
	T testing.TB

	sync.Mutex
	// MountError is the answer to Mount, if it is set, and ListError that to List of every volume.
	MountError, ListError error
	// Spots are places that cannot be read, by the name of a file. What is after them can.
	Spots map[string]int64
	// Opened is called before a file is opened, and Opens is how often that was.
	Opened func(name string)
	Opens  int
	Wrong  int // what the history of the drive gets, see drives.ReadWrong

	read int64
}

var errNever = errors.New("never")

// Set runs f with the lock.
func (d *ReadOnly) Set(f func()) {
	d.Lock()
	defer d.Unlock()
	f()
}

// Bytes returns how much was read.
func (d *ReadOnly) Bytes() (n int64) {
	d.Set(func() { n = d.read })
	return n
}

// ReadWrong implements what drives.ReadWrong calls.
func (d *ReadOnly) ReadWrong() { d.Set(func() { d.Wrong++ }) }

// Format implements tape.Drive, as do the methods below.
func (d *ReadOnly) Format(context.Context, tape.FormatOptions) error {
	d.T.Error("the job formats a tape")
	return errNever
}

func (d *ReadOnly) Erase(context.Context, string) error {
	d.T.Error("the job erases a tape")
	return errNever
}

func (d *ReadOnly) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode == tape.ReadWrite {
		d.T.Error("the job mounts a tape so that it can change")
		return nil, errNever
	}
	var fails error
	if d.Set(func() { fails = d.MountError }); fails != nil {
		return nil, fails
	}
	v, err := d.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	return &readVolume{v, d}, nil
}

type readVolume struct {
	tape.Volume
	d *ReadOnly
}

func (v *readVolume) List(ctx context.Context) ([]tape.File, error) {
	var fails error
	if v.d.Set(func() { fails = v.d.ListError }); fails != nil {
		return nil, fails
	}
	return v.Volume.List(ctx)
}

func (v *readVolume) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	var opened func(string)
	v.d.Set(func() { opened = v.d.Opened; v.d.Opens++ })
	if opened != nil {
		opened(name)
	}
	r, err := v.Volume.Open(ctx, name, offset, length)
	if err != nil {
		return nil, err
	}
	return &countedReader{r, v.d, name, offset}, nil
}

type countedReader struct {
	io.ReadCloser
	d    *ReadOnly
	name string
	at   int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	var bad int64
	var ok bool
	r.d.Set(func() { bad, ok = r.d.Spots[r.name] })
	if ok && r.at <= bad {
		if p = p[:min(int64(len(p)), bad-r.at)]; len(p) == 0 {
			return 0, tape.ErrMedia
		}
	}
	n, err := r.ReadCloser.Read(p)
	r.at += int64(n)
	r.d.Set(func() { r.d.read += int64(n) })
	return n, err
}
