package storage

import "golang.org/x/sys/unix"

// noReplace does what renameNew says, in one step.
var noReplace = func(dir int, from, to string) error {
	return unix.RenameatxNp(dir, from, dir, to, unix.RENAME_EXCL)
}
