// Package filemetatest gives files extended attributes, for tests.
package filemetatest

import (
	"errors"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// Set gives a file an extended attribute. If its file system has none, the test says so and
// is skipped; on Linux that is a failure, so that the checks in the container cannot be left
// out without anybody noticing.
func Set(t testing.TB, path, name string, value []byte) {
	t.Helper()
	err := unix.Setxattr(path, name, value, 0)
	if errors.Is(err, errors.ErrUnsupported) {
		const why = "the file system of the folder for temporary files has no extended attributes"
		if runtime.GOOS == "linux" {
			t.Fatalf("%s. Set TMPDIR to a folder on ext4, xfs, btrfs or a newer tmpfs.", why)
		}
		t.Skipf("%s, so this is only checked in the Linux container", why)
	}
	if err != nil {
		t.Fatalf("set %s: %v", name, err)
	}
}
