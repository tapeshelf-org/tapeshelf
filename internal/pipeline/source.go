package pipeline

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"
)

// Source is where a file comes from: Disk, or something that is put together while
// it is read, such as a pack of small files. Its methods and those of Content are
// called on a goroutine of the pipeline, one at a time.
type Source interface {
	// Open starts at the beginning. It is called again when the file must be read a
	// second time, for example through staging.
	Open() (Content, error)
}

// Content is an open Source.
//
// Errors that are ErrChanged, ErrNotRegular, fs.ErrNotExist or fs.ErrPermission
// reach the caller as they are. Every other one becomes an ErrUnreachable.
type Content interface {
	// Info is called once, after Open.
	Info() Info
	// Read is called until it has returned Info().Size bytes. Nothing after them is
	// read. An earlier end is an ErrChanged.
	io.Reader
	// Check is called after the last byte. It returns an ErrChanged unless
	// everything since Open came from one and the same version of the source.
	Check() error
	io.Closer
}

// Info describes a Content.
type Info struct {
	Size  int64 // what Read delivers, exactly
	Stamp Stamp // its time is also that of the file on the volume
	// Device is the same for everything from the same disk or share. The speed is
	// measured for each one. 0 is unknown, and then the file never goes through
	// staging.
	Device uint64
	// Waited is how long the pipeline has waited for the file before Open. It belongs to the time
	// that the source needs, for one that has to fetch each file first.
	Waited time.Duration
}

// Stamp is the state of a file, by which the product recognises changes.
type Stamp struct {
	Size    int64
	ModTime time.Time
}

// Equal reports whether the file did not change.
func (s Stamp) Equal(t Stamp) bool { return s.Size == t.Size && s.ModTime.Equal(t.ModTime) }

// Disk is a file under /storage, or a part of one.
type Disk struct {
	Path string
	// Offset and Length select a part. A Length of 0 means up to the end.
	Offset, Length int64
	// Expect is the state that the file must have, unless it is the zero value. If
	// the file is different, nothing is written.
	Expect Stamp
}

var _ Source = Disk{}

// Open implements Source.
func (d Disk) Open() (Content, error) {
	// Opening a pipe would wait for a writer, so look first.
	if info, err := os.Stat(d.Path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", d.Path, ErrNotRegular)
	}
	f, err := os.Open(d.Path)
	if err != nil {
		return nil, err
	}
	c := &diskContent{path: d.Path, f: f}
	if err := c.init(d); err != nil {
		f.Close()
		return nil, err
	}
	return c, nil
}

type diskContent struct {
	path string
	f    *os.File
	info Info
}

func (c *diskContent) init(d Disk) error {
	info, err := c.f.Stat()
	if err != nil {
		return err
	}
	now := stampOf(info)
	if d.Expect != (Stamp{}) && !now.Equal(d.Expect) {
		return fmt.Errorf("%s: %w", d.Path, ErrChanged)
	}
	if d.Offset < 0 || d.Length < 0 {
		return fmt.Errorf("%s: invalid part %d+%d", d.Path, d.Offset, d.Length)
	}
	length := d.Length
	if length == 0 {
		length = now.Size - d.Offset
	}
	if d.Offset > now.Size || length > now.Size-d.Offset {
		return fmt.Errorf("%s: %w: it has only %d bytes", d.Path, ErrChanged, now.Size)
	}
	if d.Offset > 0 {
		if _, err := c.f.Seek(d.Offset, io.SeekStart); err != nil {
			return err
		}
	}
	c.info = Info{Size: length, Stamp: now, Device: deviceOf(info)}
	return nil
}

func (c *diskContent) Info() Info                 { return c.info }
func (c *diskContent) Read(p []byte) (int, error) { return c.f.Read(p) }
func (c *diskContent) Close() error               { return c.f.Close() }

// Check compares the open file, which shows a change in place, and the path, which
// shows that the file was replaced. The path is opened and not only looked up,
// because only that makes NFS ask the server instead of its cache.
//
// A file that was replaced by one with the same size and time counts as the same,
// as everywhere in the product. What was read is the old one, complete.
func (c *diskContent) Check() error {
	info, err := c.f.Stat()
	if err != nil {
		return err
	}
	if !stampOf(info).Equal(c.info.Stamp) {
		return fmt.Errorf("%s: %w", c.path, ErrChanged)
	}
	again, err := os.Open(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w: it was removed", c.path, ErrChanged)
	}
	if err != nil {
		return err
	}
	defer again.Close()
	if info, err = again.Stat(); err != nil {
		return err
	}
	if !stampOf(info).Equal(c.info.Stamp) {
		return fmt.Errorf("%s: %w: it was replaced", c.path, ErrChanged)
	}
	return nil
}

func stampOf(info fs.FileInfo) Stamp { return Stamp{info.Size(), info.ModTime()} }

func deviceOf(info fs.FileInfo) uint64 {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(s.Dev)
	}
	return 0
}

// SourceError sorts the errors of a Source as Result.Err has them: those that concern
// the file stay as they are, and every other one is an ErrUnreachable.
func SourceError(err error) error {
	for _, known := range []error{ErrUnreachable, ErrChanged, ErrNotRegular, fs.ErrNotExist, fs.ErrPermission} {
		if errors.Is(err, known) {
			return err
		}
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}
