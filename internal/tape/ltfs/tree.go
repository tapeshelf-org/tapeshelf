package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// tree is the mounted files. Paths are relative to the root of the volume.
type tree interface {
	// create makes a new file for writing and fails if there is one.
	create(path string) (file, error)
	open(path string) (file, error)
	mkdir(path string) error
	remove(path string) error // a file or an empty folder
	rename(from, to string) error
	setTime(path string, t time.Time) error
	// walk lists everything below the root, a folder before what is in it.
	walk(ctx context.Context, f func(path string, info fs.FileInfo) error) error
	// position returns where the data of a file begins. It is the zero Position if the file has a size
	// but nothing on the tape, as another program can make it with truncate: it reads as zeros.
	position(path string) (tape.Position, error)
	close() error
}

type file interface {
	io.Writer
	io.ReaderAt
	io.Closer
}

// mountedTree uses everything that changes the tape through a handle of the root
// folder that was opened while the tape was mounted. So a write after LTFS has gone
// fails: by its path it would reach the directory below the mountpoint and fill the
// disk of the NAS. Reading goes by the path, which is faster, and does no harm there.
type mountedTree struct {
	dir    string
	root   *os.Root
	kernel kernel
}

// files opens the root folder and makes sure that it is the one of the tape.
func (m *Mount) files() (tree, error) {
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return nil, m.explain(err, nil)
	}
	t := mountedTree{dir: m.dir, root: root, kernel: m.d.kernel}
	if err := errors.Join(t.sameFolder(), m.check(context.Background())); err != nil {
		root.Close()
		return nil, err
	}
	return t, nil
}

// sameFolder compares the handle with what is at the mountpoint now.
func (t mountedTree) sameFolder() error {
	opened, err1 := t.root.Stat(".")
	current, err2 := os.Stat(t.dir)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	if !os.SameFile(opened, current) {
		return fmt.Errorf("the mountpoint %s was changed: %w", t.dir, tape.ErrUnmounted)
	}
	return nil
}

func (t mountedTree) create(path string) (file, error) {
	return opened(t.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644))
}

func (t mountedTree) open(path string) (file, error) { return opened(t.root.Open(path)) }

func opened(f *os.File, err error) (file, error) {
	if err != nil {
		return nil, err // not f, which would be an interface that is not nil
	}
	return f, nil
}

func (t mountedTree) mkdir(path string) error      { return t.root.Mkdir(path, 0o755) }
func (t mountedTree) remove(path string) error     { return t.root.Remove(path) }
func (t mountedTree) rename(from, to string) error { return t.root.Rename(from, to) }
func (t mountedTree) close() error                 { return t.root.Close() }

func (t mountedTree) setTime(path string, when time.Time) error {
	return t.root.Chtimes(path, when, when)
}

func (t mountedTree) walk(ctx context.Context, f func(string, fs.FileInfo) error) error {
	return filepath.WalkDir(t.dir, func(path string, entry fs.DirEntry, err error) error {
		if err := cmp.Or(err, ctx.Err()); err != nil || path == t.dir {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(t.dir, path)
		if err != nil {
			return err
		}
		return f(filepath.ToSlash(relative), info)
	})
}

func (t mountedTree) position(path string) (tape.Position, error) {
	full := filepath.Join(t.dir, path)
	partition, err := t.kernel.getxattr(full, attributePrefix+"partition")
	if errors.Is(err, syscall.ENODATA) {
		// After the end of the mount, the folder on the disk says the same, but has no volume.
		if _, gone := t.kernel.getxattr(full, attributePrefix+"volumeUUID"); gone == nil {
			return tape.Position{}, nil
		}
	}
	if err != nil {
		return tape.Position{}, err
	}
	start, err := t.kernel.getxattr(full, attributePrefix+"startblock")
	if err != nil {
		return tape.Position{}, err
	}
	block, err := strconv.ParseInt(start, 10, 64)
	if err != nil {
		return tape.Position{}, fmt.Errorf("the block of a file on the tape: %w", err)
	}
	return tape.Position{Partition: partition, Block: block}, nil
}
