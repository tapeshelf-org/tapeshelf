package storage

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// errLink means that a part of a path is a symbolic link.
var errLink = errors.New("a symbolic link is not followed")

// openFolder opens a folder inside root, "" for root itself. It opens one name
// after the other, each in the folder that it has open already, and refuses a name
// that is a link or is not a folder. So the result is inside root, even if somebody
// replaces a folder by a link at any moment: nothing is checked first and used
// later. Only root itself may be a link.
//
// os.Root would be as safe, but it follows the links that stay inside. tapeshelf
// follows none, because a folder would then exist under two paths.
func openFolder(root, rel string) (*os.File, error) {
	fd, err := open(unix.AT_FDCWD, root, unix.O_DIRECTORY)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: root, Err: err}
	}
	if rel == "" {
		return os.NewFile(uintptr(fd), root), nil
	}
	for name := range strings.SplitSeq(rel, "/") {
		if name == "" || name == "." || name == ".." {
			unix.Close(fd)
			return nil, &fs.PathError{Op: "open", Path: rel, Err: fs.ErrInvalid}
		}
		next, err := open(fd, name, unix.O_DIRECTORY|unix.O_NOFOLLOW)
		if err != nil && isLink(fd, name) {
			err = errLink
		}
		unix.Close(fd)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: rel, Err: err}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), filepath.Join(root, rel)), nil
}

// open opens a name in an open folder for reading.
func open(folder int, name string, flags int) (int, error) {
	for {
		fd, err := unix.Openat(folder, name, flags|unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

// isLink only chooses the words of an error.
func isLink(folder int, name string) bool {
	var info unix.Stat_t
	return unix.Fstatat(folder, name, &info, unix.AT_SYMLINK_NOFOLLOW) == nil && info.Mode&unix.S_IFMT == unix.S_IFLNK
}

// names returns what is directly in a folder and passes the filter, in the order of
// the bytes. The folder itself says what is a folder and what a link, so an entry
// that is a dead mount does no harm. Only a few file systems make Go look at each
// entry for that.
func names(ctx context.Context, root, rel string, wanted func(fs.DirEntry) bool) ([]string, error) {
	f, err := openFolder(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var list []string
	// In parts, because a folder can have a million files.
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(1000)
		for _, e := range entries {
			if wanted(e) {
				list = append(list, e.Name())
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(list)
	return list, nil
}
