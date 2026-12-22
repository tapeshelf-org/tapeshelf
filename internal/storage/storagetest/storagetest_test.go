package storagetest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta/filemetatest"
)

// tree makes a small NAS: files, a link, an empty folder and a file with an attribute.
func tree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	old := time.Date(2019, 5, 1, 12, 0, 0, 0, time.UTC)
	for name, content := range map[string]string{"a/one": "one", "a/two": "two", "b/c/three": "three", "top": ""} {
		name = filepath.Join(root, name)
		must(t, os.MkdirAll(filepath.Dir(name), 0o755))
		must(t, os.WriteFile(name, []byte(content), 0o640))
		must(t, os.Chtimes(name, old, old))
	}
	must(t, os.Mkdir(filepath.Join(root, "empty"), 0o700))
	must(t, os.Symlink("../top", filepath.Join(root, "a/link")))
	filemetatest.Set(t, filepath.Join(root, "a/one"), "user.colour", []byte("red"))
	// The link and the folders are old too, so that what a test changes gets another time. Linux
	// takes the time from a clock that moves only every few milliseconds, so a change soon after
	// would often keep it.
	at := []unix.Timespec{unix.NsecToTimespec(old.UnixNano()), unix.NsecToTimespec(old.UnixNano())}
	for _, name := range []string{"a/link", "a", "b/c", "b", "empty", "."} { // a folder after what is in it
		must(t, unix.UtimesNanoAt(unix.AT_FDCWD, filepath.Join(root, name), at, unix.AT_SYMLINK_NOFOLLOW))
	}
	return root
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Every way to change a file shows, also one that leaves its size, its time and its content.
func TestDiff(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(root string) error
		want   string // the changes, one in each line
	}{
		{"nothing", func(string) error { return nil }, ""},
		{"another content of the same size and time", func(root string) error {
			name := filepath.Join(root, "a/two")
			info, err := os.Stat(name)
			if err != nil {
				return err
			}
			if err := os.WriteFile(name, []byte("TWO"), 0); err != nil {
				return err
			}
			return os.Chtimes(name, info.ModTime(), info.ModTime())
		}, "a/two: content"},
		{"another mode", func(root string) error { return os.Chmod(filepath.Join(root, "a/two"), 0o600) }, "a/two: mode"},
		{"another time", func(root string) error {
			return os.Chtimes(filepath.Join(root, "top"), time.Now(), time.Now())
		}, "top: time"},
		{"a copy in its place", func(root string) error {
			name := filepath.Join(root, "b/c/three")
			info, err := os.Stat(name)
			if err != nil {
				return err
			}
			copied := filepath.Join(root, "b/c/.copy")
			if err := os.WriteFile(copied, []byte("three"), 0o640); err != nil {
				return err
			}
			if err := os.Chtimes(copied, info.ModTime(), info.ModTime()); err != nil {
				return err
			}
			return os.Rename(copied, name)
		}, "b/c: time\nb/c/three: inode"},
		{"another attribute", func(root string) error {
			filemetatest.Set(t, filepath.Join(root, "a/one"), "user.colour", []byte("blue"))
			return nil
		}, "a/one: attributes"},
		{"another target of a link", func(root string) error {
			// As ln -sf does. Removing the link first would let Linux give the new one the number
			// of its inode, which only APFS never does.
			name, made := filepath.Join(root, "a/link"), filepath.Join(root, "a/.link")
			return errors.Join(os.Symlink("../empty", made), os.Rename(made, name))
		}, "a: time\na/link: size, time, target, inode"},
		{"a file is gone and another one is new", func(root string) error {
			return os.Rename(filepath.Join(root, "a/one"), filepath.Join(root, "empty/one"))
		}, "a: time\na/one: gone\nempty: time\nempty/one: new"},
		{"a folder is gone", func(root string) error { return os.RemoveAll(filepath.Join(root, "b")) }, ".: time\nb: gone\nb/c: gone\nb/c/three: gone"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := tree(t)
			before := Take(t, root)
			must(t, tt.change(root))
			var got []string
			for _, c := range Diff(before, Take(t, root)) {
				fields := c.Fields()
				// The time of a change of the inode follows a clock that Linux moves only every few
				// milliseconds, and only some file systems count the entries of a folder in its
				// size or links.
				dir := c.After != nil && c.After.Mode.IsDir()
				fields = slices.DeleteFunc(fields, func(f string) bool { return f == "changed" || dir && (f == "size" || f == "links") })
				got = append(got, c.Path+": "+strings.Join(fields, ", "))
			}
			if got := strings.Join(got, "\n"); got != tt.want {
				t.Errorf("the changes are\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// What the test changes itself is taken again, and then nothing else is different.
func TestRetake(t *testing.T) {
	t.Parallel()
	root := tree(t)
	before := Take(t, root)
	must(t, os.WriteFile(filepath.Join(root, "a/new"), []byte("new"), 0o600))
	must(t, os.RemoveAll(filepath.Join(root, "b")))
	must(t, os.Chmod(filepath.Join(root, "top"), 0o600))
	before.Retake(t, root, "a/new", "b", "top")
	if changes := Diff(before, Take(t, root)); len(changes) > 0 {
		t.Errorf("after Retake, these differ: %v", changes)
	}
	if _, ok := before["b/c/three"]; ok {
		t.Error("a file that is gone is still in the picture")
	}
}

// A restore may add files and folders, and nothing else.
func TestOnlyNew(t *testing.T) {
	t.Parallel()
	root := tree(t)
	before := Take(t, root)
	must(t, os.MkdirAll(filepath.Join(root, "restore/a"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, "restore/a/one"), []byte("one"), 0o640))
	must(t, os.WriteFile(filepath.Join(root, "a/one.restored"), []byte("one"), 0o640))
	if added := OnlyNew(t, root, before, "restore", "a"); !slices.Equal(added, []string{"a/one.restored", "restore", "restore/a", "restore/a/one"}) {
		t.Errorf("the new paths are %q", added)
	}

	// Anything else is a failure.
	must(t, os.WriteFile(filepath.Join(root, "a/two"), []byte("TWO"), 0o640))
	inner := &testing.T{}
	var failed []string
	recorder := recording{TB: inner, lines: &failed}
	OnlyNew(recorder, root, before, "restore", "a")
	if len(failed) != 1 || !strings.Contains(failed[0], "\na/two: time, content") || strings.Contains(failed[0], "restore") {
		t.Errorf("the failure says %q", failed)
	}
}

// recording is a test that only notes its failures.
type recording struct {
	testing.TB
	lines *[]string
}

func (recording) Helper() {}

func (r recording) Errorf(format string, args ...any) {
	*r.lines = append(*r.lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

// A file that was changed and set back still differs in the time at which its inode was changed.
func TestChangedAndSetBack(t *testing.T) {
	t.Parallel()
	now := time.Now()
	before := Entry{Mode: 0o640, Owner: "1000:100", ModTime: now, SHA256: "x", Inode: 7, Links: 1, Changed: now}
	after := before
	after.Changed = now.Add(time.Millisecond)
	if got := Diff(Tree{"f": before}, Tree{"f": after}); len(got) != 1 || got[0].String() != "f: changed" {
		t.Errorf("the changes are %v", got)
	}
}
