//go:build !linux

package filemeta

import "golang.org/x/sys/unix"

const noAttribute = unix.ENOATTR

// file is a file whose attributes are read. tapeshelf runs on other systems only while it
// is developed, so it does not matter that the file is opened.
type file int

func openFile(folder int, name string) (file, error) {
	fd, err := unix.Openat(folder, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	return file(fd), err
}

func (f file) list(to []byte) (int, error)             { return unix.Flistxattr(int(f), to) }
func (f file) get(name string, to []byte) (int, error) { return unix.Fgetxattr(int(f), name, to) }
func (f file) close()                                  { unix.Close(int(f)) }
