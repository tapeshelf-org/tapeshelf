//go:build !linux

package storage

import "golang.org/x/sys/unix"

// sameFile leaves out the time of the last access, which only Linux can keep.
func sameFile(a, b unix.Stat_t) bool {
	return a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim && a.Mode == b.Mode
}
