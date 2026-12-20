package storage

import "golang.org/x/sys/unix"

// noReplace does what renameNew says, in one step.
var noReplace = func(dir int, from, to string) error {
	return unix.Renameat2(dir, from, dir, to, unix.RENAME_NOREPLACE)
}
