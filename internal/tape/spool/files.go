package spool

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// files is what the spool does on its disk. Any call can fail and any can hang, so all of them go
// through store. Tests have another one.
type files interface {
	// Names returns the size of everything in the folder, which it makes if it is missing. The
	// folder above it must be there: otherwise a disk is not mounted.
	Names() (map[string]int64, error)
	// Create makes a file that does not exist yet.
	Create(name string) (file, error)
	Open(name string) (file, error)
	Remove(name string) error
	// Free is how much can still be written to the disk.
	Free() (int64, error)
}

type file interface {
	io.ReaderAt
	io.WriterAt
	io.Closer
}

// folder is the real one.
type folder string

func (f folder) Names() (map[string]int64, error) {
	if err := os.Mkdir(string(f), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	entries, err := os.ReadDir(string(f))
	if err != nil {
		return nil, err
	}
	names := make(map[string]int64, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			names[e.Name()] = info.Size()
		}
	}
	return names, nil
}

func (f folder) Create(name string) (file, error) {
	return opened(os.OpenFile(filepath.Join(string(f), name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600))
}

func (f folder) Open(name string) (file, error) {
	return opened(os.Open(filepath.Join(string(f), name)))
}

// opened keeps a nil pointer from becoming a file that is not nil.
func opened(f *os.File, err error) (file, error) {
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (f folder) Remove(name string) error { return os.Remove(filepath.Join(string(f), name)) }

func (f folder) Free() (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(string(f), &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}
