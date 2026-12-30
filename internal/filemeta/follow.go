package filemeta

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// Follow is for a restored file that goes to another folder than the one where it was, after
// Apply. If the file did not get its owner, because the system refused that or because o is
// nil, it belongs to tapeshelf, and permissions such as 0600 would close it to the person who
// wanted it back. So it gets the group of the folder, and that group may do what the owner of
// the file could. Nobody gets more than the folder lets them do, and only the owner and the
// group can ever write. A file that has its owner stays as it is.
func Follow(f *os.File, o *Owner, folder Owner) (refused []string, err error) {
	var info unix.Stat_t
	fd := int(f.Fd())
	stat := func() error {
		if err := unix.Fstat(fd, &info); err != nil {
			return &os.PathError{Op: "stat", Path: f.Name(), Err: err}
		}
		return nil
	}
	if err := stat(); err != nil {
		return nil, err
	}
	was := uint32(0o666)
	if o != nil {
		if info.Uid == o.UID {
			return nil, nil
		}
		was = o.Permissions()
	}
	if info.Gid != folder.GID && Chown(fd, -1, int(folder.GID)) == nil {
		if err := stat(); err != nil {
			return nil, err
		}
	}
	lets := uint32(folder.Mode)
	group := was & 0o070
	if info.Gid == folder.GID {
		group = was & 0o700 >> 3
	}
	mode := was&0o700 | group&lets | was&lets&0o005
	if uint32(info.Mode)&modeBits == mode {
		return nil, nil
	}
	if err := unix.Fchmod(fd, mode); notAllowed(err) {
		return []string{"permissions"}, nil
	} else if err != nil {
		return nil, fmt.Errorf("set the permissions of %s: %w", f.Name(), err)
	}
	return nil, nil
}

// Chown gives an open file or folder to a user and a group; -1 leaves one of them as it is. It
// is an error if the system says that it did it and has not, as some shares do.
//
// In a container without power on the computer, every user that it does not know has the same
// number, mostly 65534. That is no number to give a file to: it can belong to a stranger there.
func Chown(fd, uid, gid int) error {
	users, groups := strangers()
	if uid >= 0 && uid == users || gid >= 0 && gid == groups {
		return unix.EINVAL
	}
	if err := unix.Fchown(fd, uid, gid); err != nil {
		return err
	}
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return err
	}
	if uid >= 0 && int(info.Uid) != uid || gid >= 0 && int(info.Gid) != gid {
		return unix.EPERM
	}
	return nil
}

// strangers returns the numbers that stand for every user and every group that this process
// does not know, or -1 if it knows all.
var strangers = sync.OnceValues(func() (users, groups int) {
	read := func(name string) string {
		content, _ := os.ReadFile("/proc/" + name) // only Linux has it
		return string(content)
	}
	return stranger(read("self/uid_map"), read("sys/kernel/overflowuid")), stranger(read("self/gid_map"), read("sys/kernel/overflowgid"))
})

// stranger reads a map of user_namespaces(7), whose lines have the first number inside, the
// first one outside, and how many there are.
func stranger(known, number string) int {
	count := uint64(0)
	for line := range strings.Lines(known) {
		if fields := strings.Fields(line); len(fields) == 3 {
			n, _ := strconv.ParseUint(fields[2], 10, 64)
			count += n
		}
	}
	if known == "" || count >= 1<<32-1 {
		return -1
	}
	if n, err := strconv.Atoi(strings.TrimSpace(number)); err == nil {
		return n
	}
	return 65534
}
