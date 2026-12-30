//go:build !linux

package storage

import "os"

// makeExactly is only for Linux. A Mac gives a new folder the group of the one above it without
// setgid.
func makeExactly(*os.File, string, uint32) bool { return false }
