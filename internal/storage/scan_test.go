package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

func TestPlaces(t *testing.T) {
	n := newNAS(recorded(t))
	places, err := n.Places(t.Context())
	must(t, err)
	got := map[string]string{}
	var paths []string
	for _, p := range places {
		got[p.Path] = fmt.Sprintf("%s, %s", p.Kind, p.Disk)
		paths = append(paths, p.Path)
	}
	if !slices.IsSorted(paths) {
		t.Errorf("the paths are %q", paths)
	}
	for path, want := range map[string]string{
		"":            "local, device overlay",
		"home":        "network, server 192.168.1.20",
		"games":       "network, server 192.168.1.20",
		"retro games": "network, server 192.168.1.20",
		"cloud":       "cloud, cloud /storage/cloud",
		"projects":    "local, device /dev/nvme0n1p3",
		"docs":        "local, device /dev/nvme0n1p3",
	} {
		if got[path] != want {
			t.Errorf("%q is %q, want %q", path, got[path], want)
		}
	}
	identities := map[string]string{}
	for _, p := range places {
		if other, same := identities[p.Identity]; same && p.Path != "shared/deep" && other != "shared" {
			t.Errorf("%q and %q have the same identity %q", p.Path, other, p.Identity)
		}
		identities[p.Identity] = p.Path
	}
	if disk := diskOf(mountPoint{filesystem: "zfs", source: "tank/home/ann"}); disk != "pool tank" {
		t.Errorf("the disk of a ZFS mount is %q", disk)
	}
}

// realFolders returns the folders of this computer, and the storage folder as the
// only place.
func realFolders(t *testing.T, root string) (*Folders, Place) {
	t.Helper()
	f := New(Config{Root: root})
	places, err := f.Places(t.Context())
	must(t, err)
	if len(places) != 1 || places[0].Path != "" || places[0].Identity == "" {
		t.Fatalf("the places are %+v", places)
	}
	return f, places[0]
}

func TestReadFolder(t *testing.T) {
	root := tree(t, "storage/b.txt", "storage/C.txt", "storage/a/x", "storage/a-b", "secret/y")
	storage := root + "/storage"
	must(t, os.Symlink("b.txt", storage+"/link"))
	must(t, os.Symlink(root+"/secret", storage+"/out"))
	must(t, syscall.Mkfifo(storage+"/pipe", 0o600))
	at := time.Date(2026, 12, 18, 21, 5, 0, 123456789, time.UTC)
	must(t, os.Chtimes(storage+"/b.txt", at, at))
	f, place := realFolders(t, storage)

	entries, err := f.ReadFolder(t.Context(), place, "")
	must(t, err)
	var got []string
	for _, e := range entries {
		got = append(got, fmt.Sprintf("%s %d %d", e.Name, e.Type, e.Size))
	}
	want := []string{"C.txt 0 13", "a 1 0", "a-b 0 11", "b.txt 0 13", "link 2 0", "out 2 0", "pipe 2 0"}
	if !slices.Equal(got, want) {
		t.Errorf("the entries are %q, want %q", got, want)
	}
	if !entries[3].ModTime.Equal(at) {
		t.Errorf("the time is %v, want %v", entries[3].ModTime, at)
	}

	// More than one call of the system needs, and in the order of the bytes.
	must(t, os.Mkdir(storage+"/many", 0o755))
	for i := range 2500 {
		must(t, os.WriteFile(fmt.Sprintf("%s/many/%d", storage, i), nil, 0o644))
	}
	if entries, err = f.ReadFolder(t.Context(), place, "many"); err != nil || len(entries) != 2500 ||
		!slices.IsSortedFunc(entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) }) {
		t.Errorf("a large folder has %d entries, %v", len(entries), err)
	}

	for path, want := range map[string]Trouble{"none": NotThere, "out": NotThere, "b.txt": NotThere, "a/..": Broken} {
		if entries, err := f.ReadFolder(t.Context(), place, path); Why(err) != want || entries != nil {
			t.Errorf("%s: %v, %v, want %s", path, entries, err, want)
		}
	}
	if os.Getuid() != 0 {
		must(t, os.Chmod(storage+"/a", 0))
		t.Cleanup(func() { os.Chmod(storage+"/a", 0o755) })
		if _, err := f.ReadFolder(t.Context(), place, "a"); Why(err) != Forbidden {
			t.Errorf("a closed folder: %v", err)
		}
		if _, err := f.Missing(t.Context(), place, "a", []string{"x"}); Why(err) != Forbidden {
			t.Errorf("a file in a closed folder: %v", err)
		}
	}
}

func TestMissing(t *testing.T) {
	root := tree(t, "a/x", "a/sub/")
	must(t, os.Symlink("x", root+"/a/link"))
	f, place := realFolders(t, root)
	names := []string{"x", "y", "sub", "link"}
	if got, err := f.Missing(t.Context(), place, "a", names); err != nil || !slices.Equal(got, []bool{false, true, true, true}) {
		t.Errorf("missing: %v, %v", got, err)
	}
	if got, err := f.Missing(t.Context(), place, "none", names[:1]); err != nil || !slices.Equal(got, []bool{true}) {
		t.Errorf("in a folder that does not exist: %v, %v", got, err)
	}
}

func readAll(t *testing.T, o *OpenedFile) string {
	t.Helper()
	var all strings.Builder
	block := make([]byte, 5)
	for {
		n, err := o.Read(t.Context(), block)
		if err == io.EOF {
			return all.String()
		}
		must(t, err)
		all.Write(block[:n])
	}
}

func TestOpenFile(t *testing.T) {
	root := tree(t, "a/x", "a/y", "a/empty")
	must(t, os.Truncate(root+"/a/empty", 0))
	must(t, os.Symlink("x", root+"/a/link"))
	must(t, syscall.Mkfifo(root+"/a/pipe", 0o600))
	must(t, os.Symlink("a", root+"/b"))
	f, place := realFolders(t, root)
	for path, want := range map[string]string{"a/x": "a/x", "a/empty": ""} {
		o, err := f.OpenFile(t.Context(), place, path)
		must(t, err)
		if got := readAll(t, o); got != want || o.Size != int64(len(want)) || o.Check(t.Context()) != nil {
			t.Errorf("%s contains %q", path, got)
		}
		o.Close()
	}
	for _, path := range []string{"a/link", "a/pipe", "a", "a/none", "b/x", "none/x"} {
		if o, err := f.OpenFile(t.Context(), place, path); Why(err) != NotThere || o != nil {
			t.Errorf("%s: %v", path, err)
		}
	}

	// Not everything was read.
	o, err := f.OpenFile(t.Context(), place, "a/x")
	must(t, err)
	defer o.Close()
	if err := o.Check(t.Context()); !errors.Is(err, ErrChanged) {
		t.Errorf("after half of the file: %v", err)
	}
}

func TestCheckNoticesEveryChange(t *testing.T) {
	for name, change := range map[string]func(path string) error{
		"written in place": func(path string) error { return os.WriteFile(path, []byte("XXX"), 0o644) },
		"replaced": func(path string) error {
			return errors.Join(os.WriteFile(path+"2", []byte("new"), 0o644), os.Rename(path+"2", path))
		},
		"removed": os.Remove,
		"longer":  func(path string) error { return os.Truncate(path, 1000) },
	} {
		t.Run(name, func(t *testing.T) {
			root := tree(t, "a/x")
			path := filepath.Join(root, "a/x")
			at := time.Now().Add(-time.Hour)
			must(t, os.Chtimes(path, at, at))
			f, place := realFolders(t, root)
			o, err := f.OpenFile(t.Context(), place, "a/x")
			must(t, err)
			defer o.Close()
			readAll(t, o)
			must(t, change(path))
			if err := o.Check(t.Context()); err == nil {
				t.Error("the change was not noticed")
			}
		})
	}
}

// What another program reads is the open file, and a change is noticed without a Read.
func TestAFileForAnotherProgram(t *testing.T) {
	root := tree(t, "a/x")
	f, place := realFolders(t, root)
	o, err := f.OpenFile(t.Context(), place, "a/x")
	must(t, err)
	defer o.Close()
	content, err := os.ReadFile(o.Path())
	must(t, err)
	must(t, os.WriteFile(o.Path()+"2", []byte("another file"), 0o644))
	must(t, o.Unchanged(t.Context()))
	must(t, os.Rename(o.Path()+"2", o.Path()))
	handle, err := o.Handle()
	must(t, err)
	defer handle.Close()
	if got, err := io.ReadAll(handle); err != nil || !bytes.Equal(got, content) {
		t.Errorf("the handle has %q, want %q, %v", got, content, err)
	}
	if err := o.Unchanged(t.Context()); !errors.Is(err, ErrChanged) {
		t.Errorf("another file took its place, and Unchanged = %v", err)
	}
}

// A share that hangs holds up nobody for longer than the limit, and is asked once.
func TestAShareThatHangsDuringAScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := tree(t, "a/x")
		f := New(Config{Root: root})
		place := Place{ID: 7, root: root}
		hangs := make(chan struct{})
		go guard.Within(t.Context(), &f.guard, "scan 7", scanLimit, func(context.Context) (int, error) { <-hangs; return 0, nil })
		synctest.Wait()
		start := time.Now()
		for range 3 {
			if _, err := f.ReadFolder(t.Context(), place, "a"); Why(err) != NoAnswer {
				t.Errorf("a folder that hangs: %v", err)
			}
		}
		if took := time.Since(start); took != scanLimit {
			t.Errorf("that took %v, want %v", took, scanLimit)
		}
		if _, err := f.ReadFolder(t.Context(), Place{ID: 8, root: root}, "a"); err != nil {
			t.Errorf("another share: %v", err)
		}
		close(hangs)
		synctest.Wait()
		if _, err := f.ReadFolder(t.Context(), place, "a"); err != nil {
			t.Errorf("after the share has come back: %v", err)
		}
	})
}

// The number of a file that is still in use must not go to another file.
func TestCloseWaitsForACallThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := tree(t, "a/x")
		f := New(Config{Root: root})
		o, err := f.OpenFile(t.Context(), Place{ID: 7, root: root}, "a/x")
		must(t, err)
		hangs := make(chan struct{})
		go guard.Within(t.Context(), &f.guard, o.key, scanLimit, func(context.Context) (int, error) { <-hangs; return 0, nil })
		synctest.Wait()
		if _, err := o.Read(t.Context(), make([]byte, 5)); Why(err) != NoAnswer {
			t.Errorf("a read that hangs: %v", err)
		}
		o.Close()
		synctest.Wait()
		var info unix.Stat_t
		if err := unix.Fstat(o.fd, &info); err != nil {
			t.Errorf("the file was closed although it is in use: %v", err)
		}
		close(hangs)
		synctest.Wait()
		if err := unix.Fstat(o.fd, &info); err != unix.EBADF {
			t.Errorf("the file was never closed: %v", err)
		}
	})
}

// The same for a file that comes back, whose owner and rights are set by its number.
func TestCloseOfANewFileWaitsForACallThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := t.TempDir()
		f := New(Config{Root: root})
		at := Place{ID: 7, root: root}
		n, err := f.Create(t.Context(), at, Temporary("a", 1, 1), Creation{Private: true})
		must(t, err)
		fd := int(n.file.Fd())
		hangs := make(chan struct{})
		go guard.Within(t.Context(), &f.guard, writingKey(at), scanLimit, func(context.Context) (int, error) { <-hangs; return 0, nil })
		synctest.Wait()
		if err := n.WriteAt(t.Context(), []byte("x"), 0); Why(err) != NoAnswer {
			t.Errorf("a write that hangs: %v", err)
		}
		if err := n.Close(); !errors.Is(err, guard.ErrNoAnswer) {
			t.Errorf("Close = %v", err)
		}
		synctest.Wait()
		var info unix.Stat_t
		if err := unix.Fstat(fd, &info); err != nil {
			t.Errorf("the file was closed although it is in use: %v", err)
		}
		close(hangs)
		synctest.Wait()
		if err := unix.Fstat(fd, &info); err != unix.EBADF {
			t.Errorf("the file was never closed: %v", err)
		}
	})
}

func TestWhy(t *testing.T) {
	for err, want := range map[error]Trouble{
		nil: NoTrouble, guard.ErrNoAnswer: NoAnswer, fs.ErrPermission: Forbidden, unix.EACCES: Forbidden, unix.ENOENT: NotThere, unix.ENOTDIR: NotThere,
		ErrNotRegular: NotThere, unix.ENOTCONN: NoAnswer, &fs.PathError{Op: "open", Err: unix.ETIMEDOUT}: NoAnswer, unix.EIO: Broken, unix.ESTALE: Broken,
	} {
		if got := Why(err); got != want {
			t.Errorf("%v is %q, want %q", err, got, want)
		}
	}
}

func TestMeasuring(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNAS(threeShares)
		defer n.run(t)()
		if n.Measuring() {
			t.Error("a speed is measured before anybody asked")
		}
		_, err := n.Check(t.Context())
		must(t, err)
		if !n.Measuring() {
			t.Error("nothing is measured after the check has begun")
		}
		time.Sleep(time.Hour)
		if n.Measuring() {
			t.Error("the check does not end")
		}
	})
}
