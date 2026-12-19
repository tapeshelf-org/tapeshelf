//go:build !linux

package storage

import "golang.org/x/sys/unix"

// tapeshelf runs on other systems only while it is developed, so this is just
// enough to see something there.

// readTable says that there is only the disk of the computer.
func readTable() (table, error) { return table{{id: 1, root: "/", path: "/"}}, nil }

func blockSize(s *unix.Statfs_t) int64 { return int64(s.Bsize) }

// openForTest opens a file whose reading is measured. The result can be the speed
// of the memory.
func openForTest(folder int, name string) (int, error) {
	return open(folder, name, unix.O_NOFOLLOW|unix.O_NONBLOCK)
}

func forget(int, int64, int64) {}
