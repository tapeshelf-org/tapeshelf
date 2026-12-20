package pipeline

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// spool is the file in the staging folder that holds the files from a slow source
// one behind the other. Its name is removed as soon as it is open, so the system
// frees the room even if the process is killed.
type spool struct {
	file   *os.File
	size   int64
	device uint64
	// writeAt is file.WriteAt, unless a test lets it fail.
	writeAt func(f *os.File, p []byte, at int64) (int, error)
}

const (
	spoolPattern = "tapeshelf-write-*.tmp"
	// StagingReserve stays free, for the other programs that use the disk.
	StagingReserve = 1e9
)

func (p *Pipeline) newSpool(dir string) (*spool, error) {
	// A name is only left when a process ended in the moment after creating it.
	// Removing the one that another Pipeline has just created does no harm,
	// because it is going to do the same.
	names, err := filepath.Glob(filepath.Join(dir, spoolPattern))
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := remove(name); err != nil {
			return nil, err
		}
	}
	f, err := os.CreateTemp(dir, spoolPattern)
	if err != nil {
		return nil, err
	}
	// Some network shares cannot do this. They are no place for staging.
	if err := remove(f.Name()); err != nil {
		f.Close()
		_ = remove(f.Name())
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &spool{file: f, device: deviceOf(info), writeAt: p.spool}, nil
}

func remove(name string) error {
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (s *spool) write(p []byte) error {
	n, err := s.writeAt(s.file, p, s.size)
	s.size += int64(n)
	return err
}

// cut forgets everything from an offset on. If that fails, the room is free when
// the file is closed.
func (s *spool) cut(size int64) {
	s.size = size
	_ = s.file.Truncate(size)
}

// discard frees the room while the reader hangs somewhere else.
func (s *spool) discard() { _ = s.file.Truncate(0) }

func (s *spool) close() { s.file.Close() }

// freeSpace returns how much may still be written to the disk of a file.
func freeSpace(f *os.File) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &s); err != nil {
		return 0, err
	}
	return max(0, int64(s.Bavail)*int64(s.Bsize)-StagingReserve), nil
}
