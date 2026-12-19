package storage

import "golang.org/x/sys/unix"

// sameFile compares everything, also the time of the last access.
func sameFile(a, b unix.Stat_t) bool { return a == b }
