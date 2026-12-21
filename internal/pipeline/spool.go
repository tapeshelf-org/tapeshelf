package pipeline

import (
	"errors"
	"hash/maphash"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// spool is a buffer on a disk: blocks go in at one end and come out at the other in the same
// order, and both can happen at the same time. It is one file that is used in circles, so it never
// gets larger than its limit. It knows nothing about tapes and speeds; pour.go decides who may
// write and read, and when.
//
// The name of the file is removed as soon as it is open, so the system frees the room even if the
// process is killed, and no other process ever uses what was in it.
type spool struct {
	file   *os.File
	device uint64
	// writeAt and readAt are those of file, unless a test lets them fail or take time.
	writeAt, readAt func(f *os.File, p []byte, at int64) (int, error)
	seed            maphash.Seed

	// The fields below are guarded by flow.mu. Only the reader puts chunks in, and only the
	// goroutine of flow.pour takes them out.

	chunks queue[chunk]
	size   int64 // of the file
	// What is in use lies between tail and head, or from tail to the end of the file and then
	// from its beginning to head. bytes is how much that is.
	tail, head, bytes int64
	files             int // whose names are in memory for the chunks
}

// chunk is a block of a file in the spool, or the news that the file has failed.
type chunk struct {
	*item
	at, size            int64
	sum                 uint64 // of the content, because a disk can return something else
	files               int32  // that begin with this chunk
	first, last, failed bool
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
	return &spool{file: f, device: deviceOf(info), writeAt: p.spool, readAt: p.unspool, seed: maphash.MakeSeed()}, nil
}

func remove(name string) error {
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// place returns where a chunk can go, if the file may grow to limit. A chunk that does not fit
// before the end of the file goes to its beginning as a whole.
func (s *spool) place(size, limit int64) (at int64, ok bool) {
	switch {
	case s.bytes == 0:
		return 0, size <= limit
	case s.head > s.tail && s.head+size <= limit:
		return s.head, true
	case s.head > s.tail:
		return 0, size <= s.tail
	}
	return s.head, s.head+size <= s.tail
}

func (s *spool) push(c chunk) {
	if c.size > 0 {
		if s.bytes == 0 {
			s.tail = c.at
		}
		s.head = c.at + c.size
		s.bytes += c.size
		s.size = max(s.size, s.head)
	}
	s.files += int(c.files)
	s.chunks.push(c)
}

func (s *spool) pop() {
	c := s.chunks.pop()
	if c.size > 0 {
		s.tail = c.at + c.size
		s.bytes -= c.size
	}
	s.files -= int(c.files)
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
	return freeSpaceOf(s), nil
}

// freeSpaceOf leaves room for other programs, also when the disk has less than the reserve.
func freeSpaceOf(s unix.Statfs_t) int64 {
	return max(0, int64(s.Bavail)*int64(s.Bsize)-StagingReserve)
}
