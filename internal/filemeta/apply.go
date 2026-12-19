package filemeta

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// Apply gives a restored file the owner, the permissions and the extended attributes that
// it had, as far as they are known: o can be nil and a empty. Call it when the content is
// written. f must be the file itself, opened with O_EXCL or O_NOFOLLOW; with an open file,
// nobody can put a link in its place.
//
// What the system does not allow or the file system cannot keep is no error. refused names
// it, such as "owner" or "user.comment", and everything else is done all the same. Without
// root, the owner is nearly always among it.
//
// The file never gets setuid, setgid or the sticky bit, and loses them if it has them. An
// attribute that does not begin with "user." is refused, whoever says that it was there.
func Apply(f *os.File, o *Owner, a Attributes) (refused []string, err error) {
	var info unix.Stat_t
	fd := int(f.Fd())
	if err := unix.Fstat(fd, &info); err != nil {
		return nil, &os.PathError{Op: "stat", Path: f.Name(), Err: err}
	}
	if uint32(info.Mode)&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("%s is not a regular file", f.Name())
	}
	try := func(what string, change func() error) {
		switch e := change(); {
		case e == nil:
		case notAllowed(e):
			refused = append(refused, what)
		default:
			err = errors.Join(err, fmt.Errorf("restore %s of %s: %w", what, f.Name(), e))
		}
	}
	// The attributes first: without root, only the owner who may write can set them.
	for _, one := range a.List {
		if !wanted(one.Name) {
			refused = append(refused, one.Name)
			continue
		}
		try(one.Name, func() error { return unix.Fsetxattr(fd, one.Name, one.Value, 0) })
	}
	if o != nil {
		// The permissions last. Otherwise, the old owner would have those of the new one for
		// a moment.
		try("owner", func() error { return unix.Fchown(fd, int(o.UID), int(o.GID)) })
		try("permissions", func() error { return unix.Fchmod(fd, o.Permissions()) })
	}
	return refused, err
}

// notAllowed says whether an error is about this one property, and not about the file.
func notAllowed(err error) bool {
	if errors.Is(err, os.ErrPermission) || errors.Is(err, errors.ErrUnsupported) {
		return true
	}
	// A user that a container without root does not know, and attributes for which the file
	// system has no room.
	for _, known := range []error{unix.EINVAL, unix.E2BIG, unix.ERANGE, unix.ENOSPC, unix.EDQUOT} {
		if errors.Is(err, known) {
			return true
		}
	}
	return false
}
