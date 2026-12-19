package ltfs

import (
	"io/fs"
	"syscall"
)

// fileNumber returns the number that LTFS gives every new file. It shows it as the inode
// (ltfs_fuse.c, and the option use_ino in main.c).
func fileNumber(info fs.FileInfo) uint64 {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return s.Ino
	}
	return 0
}
