package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
)

// rightsOf returns whose something is, and its mode.
func rightsOf(t *testing.T, path string) filemeta.Owner {
	t.Helper()
	var info unix.Stat_t
	if err := unix.Lstat(path, &info); err != nil {
		t.Fatal(path, err)
	}
	return filemeta.OwnerOf(&info)
}

// comesBack restores a file, and returns what the system did not allow for its folders.
func comesBack(t *testing.T, f *Folders, at Place, name string, owner *filemeta.Owner, follow bool) map[string]int64 {
	t.Helper()
	temp := Temporary(name, 7, 1)
	n, err := f.Create(t.Context(), at, temp, Creation{Private: owner != nil, Follow: follow})
	must(t, err)
	_, err = n.Finish(t.Context(), Details{ModTime: time.Unix(1e9, 0), Owner: owner, Follow: follow})
	must(t, err)
	must(t, f.Store(t.Context(), []*NewFile{n}))
	_, err = f.Settle(t.Context(), at, temp, name, Rename)
	must(t, err)
	return n.Refused
}

// New folders are as open as the one above them, but nobody else ever gets the right to write.
func TestFoldersFollowTheOneAbove(t *testing.T) {
	root := tree(t, "to/")
	f, at := realFolders(t, root)
	to := root + "/to"
	me := rightsOf(t, to)
	for above, want := range map[uint32]uint16{0o755: 0o2755, 0o775: 0o2775, 0o770: 0o2770, 0o750: 0o2750, 0o700: 0o2700, 0o777: 0o2775, 0o1777: 0o2775, 0o2770: 0o2770} {
		must(t, unix.Chmod(to, above))
		if refused := comesBack(t, f, at, "to/a/b/file", nil, true); len(refused) > 0 {
			t.Errorf("below %#o, the system refuses %v", above, refused)
		}
		for _, folder := range []string{"/a", "/a/b"} {
			if got := rightsOf(t, to+folder); got != (filemeta.Owner{UID: me.UID, GID: me.GID, Mode: want}) {
				t.Errorf("below %#o, %s has %s %s, want %#o", above, folder, got.Numbers(), got.Octal(), want)
			}
		}
		if got := rightsOf(t, to); uint32(got.Mode) != above {
			t.Errorf("the folder above had %#o and has %s", above, got.Octal())
		}
		must(t, os.RemoveAll(to+"/a"))
	}
}

// A folder that is there keeps its rights, and what is made in it follows it.
func TestAFolderThatExistsKeepsItsRights(t *testing.T) {
	root := tree(t, "to/a/")
	f, at := realFolders(t, root)
	must(t, unix.Chmod(root+"/to", 0o775))
	must(t, unix.Chmod(root+"/to/a", 0o710))
	for _, name := range []string{"to/a/one/file", "to/a/one/two/file"} { // the second time, one exists
		comesBack(t, f, at, name, nil, true)
	}
	for folder, want := range map[string]uint16{"to": 0o775, "to/a": 0o710, "to/a/one": 0o2710, "to/a/one/two": 0o2710} {
		if got := rightsOf(t, filepath.Join(root, folder)); got.Mode != want {
			t.Errorf("%s has %s, want %#o", folder, got.Octal(), want)
		}
	}
}

// Where the files were, a folder is made as every program makes one.
func TestFoldersAtTheOriginalPlace(t *testing.T) {
	root := tree(t, "to/")
	f, at := realFolders(t, root)
	must(t, unix.Chmod(root+"/to", 0o770))
	must(t, os.Mkdir(root+"/to/usual", 0o777))
	comesBack(t, f, at, "to/a/file", nil, false)
	if got, want := rightsOf(t, root+"/to/a"), rightsOf(t, root+"/to/usual"); got != want {
		t.Errorf("the folder has %+v, want %+v", got, want)
	}
}
