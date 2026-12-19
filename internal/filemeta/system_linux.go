package filemeta

import (
	"strconv"

	"golang.org/x/sys/unix"
)

const noAttribute = unix.ENODATA

// file is a file whose attributes are read. It is not opened: that would cost two more
// questions to the server of a share. The path goes through the open folder, so nothing
// above the file can be exchanged, and these calls do not follow a link at its end.
type file string

func openFile(folder int, name string) (file, error) {
	return file("/proc/self/fd/" + strconv.Itoa(folder) + "/" + name), nil
}

func (f file) list(to []byte) (int, error)             { return unix.Llistxattr(string(f), to) }
func (f file) get(name string, to []byte) (int, error) { return unix.Lgetxattr(string(f), name, to) }
func (file) close()                                    {}
