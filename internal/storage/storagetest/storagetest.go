// Package storagetest takes a picture of a folder tree and says what has changed in it, for the
// tests that prove that tapeshelf never deletes or changes a file on the NAS (docs/product.md,
// "Writing and verifying").
//
// The picture has everything that a job could change by mistake: the names, the type and the
// permissions, the owner, the size and the content, the time of the last change, the target of a
// link, and the extended attributes where the file system has them. It also has the number of
// the inode, the number of its links and the time at which the inode itself last changed. So a
// file that somebody replaced by a copy, or whose mode or time was changed and set back, differs
// too, although its content is the same.
//
// A test takes a picture before the jobs and one after them. What the test itself has changed in
// between, as a user would, it takes again with Retake.
package storagetest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Entry is what a picture has of one file, folder or link.
type Entry struct {
	Mode    fs.FileMode
	Owner   string // uid:gid
	Size    int64  // of a regular file or a link
	ModTime time.Time
	// SHA256 is that of the content of a regular file, in hex, or what kept the test from reading it.
	SHA256 string
	Target string // of a link
	// Attributes are the extended attributes, each with the SHA-256 of its value.
	Attributes map[string]string
	Inode      uint64
	Links      uint64
	// Changed is the time at which the inode itself last changed: any change of the content, the
	// mode, the owner, the times, the links or the attributes sets it.
	Changed time.Time
}

// Tree is a picture of a folder, by the paths below it with slashes. The folder itself is ".".
type Tree map[string]Entry

// Take returns a picture of what is below root now. It does not follow links. What goes away while
// it looks is left out.
func Take(t testing.TB, root string) Tree {
	t.Helper()
	tree := Tree{}
	err := filepath.WalkDir(root, func(name string, _ fs.DirEntry, err error) error {
		if err != nil && (name == root || !errors.Is(err, fs.ErrNotExist)) {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		e, err := look(name)
		if errors.Is(err, fs.ErrNotExist) && name != root {
			return nil // something that runs meanwhile has taken it away
		} else if err != nil {
			return err
		}
		tree[filepath.ToSlash(rel)] = e
		return nil
	})
	if err != nil {
		t.Fatalf("take a picture of %s: %v", root, err)
	}
	return tree
}

// Retake takes the given paths again, with everything below them and the folders above them, after
// the test itself has changed them. A path that is not there any more leaves the picture.
func (tree Tree) Retake(t testing.TB, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		name = path.Clean(filepath.ToSlash(name))
		for below := range tree {
			if below == name || strings.HasPrefix(below, name+"/") || name == "." {
				delete(tree, below)
			}
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name))); err == nil {
			for below, e := range Take(t, filepath.Join(root, filepath.FromSlash(name))) {
				tree[path.Join(name, below)] = e
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		for above := path.Dir(name); name != "."; above = path.Dir(above) {
			e, err := look(filepath.Join(root, filepath.FromSlash(above)))
			if err != nil {
				t.Fatal(err)
			}
			tree[above] = e
			if above == "." {
				break
			}
		}
	}
}

// Change is a difference between two pictures.
type Change struct {
	Path string
	// Before and After are nil where the path was not there.
	Before, After *Entry
}

// Fields returns the names of what is different, such as "content" or "mode". It is "new" or
// "gone" for a path that only one of the pictures has.
func (c Change) Fields() []string {
	switch {
	case c.Before == nil:
		return []string{"new"}
	case c.After == nil:
		return []string{"gone"}
	}
	a, b := *c.Before, *c.After
	var fields []string
	for _, f := range []struct {
		name string
		same bool
	}{
		{"mode", a.Mode == b.Mode},
		{"owner", a.Owner == b.Owner},
		{"size", a.Size == b.Size},
		{"time", a.ModTime.Equal(b.ModTime)},
		{"content", a.SHA256 == b.SHA256},
		{"target", a.Target == b.Target},
		{"attributes", maps(a.Attributes, b.Attributes)},
		{"inode", a.Inode == b.Inode},
		{"links", a.Links == b.Links},
		{"changed", a.Changed.Equal(b.Changed)},
	} {
		if !f.same {
			fields = append(fields, f.name)
		}
	}
	return fields
}

func (c Change) String() string { return c.Path + ": " + strings.Join(c.Fields(), ", ") }

// Diff returns what is different in after, in the order of the paths.
func Diff(before, after Tree) []Change {
	var all []Change
	for name, b := range before {
		if a, ok := after[name]; !ok {
			all = append(all, Change{Path: name, Before: &b})
		} else if c := (Change{name, &b, &a}); len(c.Fields()) > 0 {
			all = append(all, c)
		}
	}
	for name, a := range after {
		if _, ok := before[name]; !ok {
			all = append(all, Change{Path: name, After: &a})
		}
	}
	slices.SortFunc(all, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return all
}

// Same fails the test if root is not what the picture has.
func Same(t testing.TB, root string, before Tree) {
	t.Helper()
	OnlyNew(t, root, before)
}

// OnlyNew fails the test if root differs from the picture in anything but new files and folders
// below the given ones, and the times of the folders that got them. It returns the new paths.
func OnlyNew(t testing.TB, root string, before Tree, below ...string) (added []string) {
	t.Helper()
	changes := Diff(before, Take(t, root))
	in := func(name string) bool {
		return slices.ContainsFunc(below, func(b string) bool { return name == b || strings.HasPrefix(name, b+"/") || b == "." })
	}
	grown := map[string]bool{} // folders in which something is new
	for _, c := range changes {
		if c.Before == nil && in(c.Path) {
			added = append(added, c.Path)
			grown[path.Dir(c.Path)] = true
		}
	}
	var wrong []string
	for _, c := range changes {
		switch {
		case c.Before == nil && in(c.Path):
		case c.Before != nil && c.After != nil && grown[c.Path] && c.After.Mode.IsDir() && onlyTimes(c):
		default:
			wrong = append(wrong, c.String())
		}
	}
	if len(wrong) > 0 {
		t.Errorf("below %s, %d things have changed that must stay as they were:\n%s", root, len(wrong), strings.Join(wrong, "\n"))
	}
	return added
}

// onlyTimes says whether a folder differs only in what a new entry changes.
func onlyTimes(c Change) bool {
	for _, f := range c.Fields() {
		if f != "time" && f != "changed" && f != "size" && f != "links" {
			return false
		}
	}
	return true
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// look returns the entry of one path, without following a link.
func look(name string) (Entry, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return Entry{}, err
	}
	var st unix.Stat_t
	if err := unix.Lstat(name, &st); err != nil {
		return Entry{}, fmt.Errorf("stat %s: %w", name, err)
	}
	e := Entry{
		Mode: info.Mode(), Owner: fmt.Sprintf("%d:%d", st.Uid, st.Gid), ModTime: info.ModTime(),
		Inode: uint64(st.Ino), Links: uint64(st.Nlink), Changed: time.Unix(st.Ctim.Unix()),
	}
	switch {
	case info.Mode().IsRegular():
		e.Size = info.Size()
		e.SHA256 = hash(name)
	case info.Mode()&fs.ModeSymlink != 0:
		e.Size = info.Size()
		if e.Target, err = os.Readlink(name); err != nil {
			return Entry{}, err
		}
	}
	if e.Attributes, err = attributes(name); err != nil {
		return Entry{}, fmt.Errorf("extended attributes of %s: %w", name, err)
	}
	return e, nil
}

// hash returns the SHA-256 of a file, or why it cannot be read, such as for a file without the
// permission to read it.
func hash(name string) string {
	f, err := os.Open(name)
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return "unreadable: " + pathErr.Err.Error()
	} else if err != nil {
		return "unreadable: " + err.Error()
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "unreadable: " + err.Error()
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// attributes returns the extended attributes of a path, of every namespace that it may read, or
// nil if its file system has none.
func attributes(name string) (map[string]string, error) {
	list := make([]byte, 64<<10)
	n, err := unix.Llistxattr(name, list)
	switch {
	case errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var all map[string]string
	for one := range strings.SplitSeq(strings.TrimRight(string(list[:n]), "\x00"), "\x00") {
		if one == "" {
			continue
		}
		value := make([]byte, 64<<10)
		size, err := unix.Lgetxattr(name, one, value)
		if err != nil {
			value, size = []byte(err.Error()), len(err.Error())
		}
		if all == nil {
			all = map[string]string{}
		}
		sum := sha256.Sum256(value[:size])
		all[one] = hex.EncodeToString(sum[:])
	}
	return all, nil
}
