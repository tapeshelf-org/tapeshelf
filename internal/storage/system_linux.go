package storage

import (
	"os"

	"golang.org/x/sys/unix"
)

func readTable() (table, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseMountinfo(f)
}

// blockSize is the unit of the block counts in s. For FUSE and some shares, it is
// not Bsize.
func blockSize(s *unix.Statfs_t) int64 {
	if s.Frsize > 0 {
		return int64(s.Frsize)
	}
	return int64(s.Bsize)
}

// openForTest opens a file whose reading is measured. It must not be a link, and
// opening a pipe must not wait for a writer.
func openForTest(folder int, name string) (int, error) {
	const flags = unix.O_NOFOLLOW | unix.O_NONBLOCK
	// Without O_NOATIME, the file system would note the time of the test on a mount
	// that is writable. Only the owner and root may ask for that.
	fd, err := open(folder, name, flags|unix.O_NOATIME)
	if err == unix.EPERM {
		return open(folder, name, flags)
	}
	return fd, err
}

// forget drops a part of a file from the memory. It changes nothing on the disk.
func forget(fd int, offset, length int64) {
	if length > 0 { // 0 would mean up to the end
		_ = unix.Fadvise(fd, offset, length, unix.FADV_DONTNEED) // only an advice
	}
}
