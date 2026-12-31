package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

// bring makes a file with a content and lets it have a name.
func bring(t *testing.T, f *Folders, at Place, name, content string, how Conflict) (string, error) {
	t.Helper()
	temp := Temporary(name, 7, 1)
	n, err := f.Create(t.Context(), at, temp, Creation{Private: true})
	if err != nil {
		return "", err
	}
	// In two parts, the last one first.
	half := len(content) / 2
	must(t, n.WriteAt(t.Context(), []byte(content[half:]), int64(half)))
	_, err = n.Writer(t.Context(), 0).Write([]byte(content[:half]))
	must(t, err)
	_, err = n.Finish(t.Context(), Details{ModTime: time.Unix(1e9, 123456789), Owner: &filemeta.Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: 0o4640}})
	must(t, err)
	must(t, f.Store(t.Context(), []*NewFile{n}))
	as, err := f.Settle(t.Context(), at, temp, name, how)
	must(t, f.SyncFolder(t.Context(), at, name))
	return as, err
}

// below returns everything in a folder with its content.
func below(t *testing.T, root string) (list []string) {
	t.Helper()
	must(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.Type()&fs.ModeSymlink != 0 {
			list = append(list, rel+" is a link")
			return nil
		}
		content, err := os.ReadFile(p)
		list = append(list, rel+"="+string(content))
		return err
	}))
	slices.Sort(list)
	return list
}

func TestNewFile(t *testing.T) {
	root := tree(t)
	f, at := realFolders(t, root)
	as, err := bring(t, f, at, "a/b/c.txt", "content", Rename)
	if err != nil || as != "a/b/c.txt" {
		t.Fatalf("the name is %q, %v", as, err)
	}
	info, err := os.Stat(root + "/a/b/c.txt")
	must(t, err)
	if !info.ModTime().Equal(time.Unix(1e9, 123456789)) || info.Mode() != 0o640 {
		t.Errorf("the file has %v and %v", info.ModTime(), info.Mode())
	}
	if got := below(t, root); !slices.Equal(got, []string{"a/b/c.txt=content"}) {
		t.Errorf("there are %q", got)
	}
}

func TestNewFileWhereOneIs(t *testing.T) {
	long := strings.Repeat("ą", 126) + "bc" // 254 bytes
	tests := []struct {
		name string
		how  Conflict
		as   string
		want []string
	}{
		{"file", Rename, "file.restored", []string{"file=old", "file.restored=new"}},
		{"file", Skip, "", []string{"file=old"}},
		{"file", Overwrite, "file", []string{"file=new"}},
		{"folder", Overwrite, "folder.restored", []string{"folder.restored=new", "folder/x=old"}},
		{"link", Overwrite, "link.restored", []string{"link is a link", "link.restored=new"}},
		{"twice", Rename, "twice.restored-2", []string{"twice=old", "twice.restored=old", "twice.restored-2=new"}},
		{long, Rename, strings.Repeat("ą", 123) + ".restored", []string{long + "=old", strings.Repeat("ą", 123) + ".restored=new"}},
	}
	for _, way := range []string{"one step", "links", "neither"} {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s %s %s", way, tt.how, tt.name[:4]), func(t *testing.T) {
				root := t.TempDir()
				switch tt.name {
				case "folder":
					must(t, os.Mkdir(root+"/folder", 0o755))
					must(t, os.WriteFile(root+"/folder/x", []byte("old"), 0o644))
				case "link":
					must(t, os.Symlink("/etc/passwd", root+"/link"))
				case "twice":
					must(t, os.WriteFile(root+"/twice.restored", []byte("old"), 0o644))
					fallthrough
				default:
					must(t, os.WriteFile(root+"/"+tt.name, []byte("old"), 0o644))
				}
				defer func(real func(int, string, string) error) { noReplace = real }(noReplace)
				if way != "one step" {
					noReplace = func(int, string, string) error { return unix.EINVAL }
				}
				if way == "neither" {
					defer func(real func(int, string, int, string, int) error) { link = real }(link)
					link = func(int, string, int, string, int) error { return unix.EPERM }
				}
				f, at := realFolders(t, root)
				as, err := bring(t, f, at, tt.name, "new", tt.how)
				if err != nil || as != tt.as {
					t.Errorf("the name is %q, %v, want %q", as, err, tt.as)
				}
				slices.Sort(tt.want)
				if got := below(t, root); !slices.Equal(got, tt.want) {
					t.Errorf("there are %q, want %q", got, tt.want)
				}
			})
		}
	}
}

func TestSettleAgain(t *testing.T) {
	root := t.TempDir()
	f, at := realFolders(t, root)
	_, err := bring(t, f, at, "a", "x", Rename)
	must(t, err)
	if _, err := f.Settle(t.Context(), at, Temporary("a", 7, 1), "a", Rename); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file that has its name: %v", err)
	}
	// The power went between the two halves of linkNew.
	must(t, os.Link(root+"/a", root+"/"+Temporary("a", 7, 1)))
	if as, err := f.Settle(t.Context(), at, Temporary("a", 7, 1), "a", Rename); as != "a" || err != nil {
		t.Errorf("a file with both names: %q, %v", as, err)
	}
	if got := below(t, root); !slices.Equal(got, []string{"a=x"}) {
		t.Errorf("there are %q", got)
	}
}

func TestNewFileStaysInside(t *testing.T) {
	root := tree(t, "storage/file", "secret/keep")
	storage := root + "/storage"
	must(t, os.Symlink(root+"/secret", storage+"/out"))
	must(t, os.Symlink("sub", storage+"/in"))
	f, at := realFolders(t, storage)
	before := below(t, root)
	for name, want := range map[string]Refusal{
		"out/x": InTheWay, "in/x": InTheWay, "file/x": InTheWay, "out/../../secret/x": BadName, "../x": BadName,
		"a\x00/x": BadName, strings.Repeat("x", 256) + "/a": BadName,
	} {
		if _, err := f.Create(t.Context(), at, Temporary(name, 1, 1), Creation{}); WhyNot(err) != want {
			t.Errorf("%q: %v, want %s", name, err, want)
		}
		if as, err := f.Settle(t.Context(), at, Temporary(name, 1, 1), name, Overwrite); WhyNot(err) != want || as != "" {
			t.Errorf("the name %q: %q, %v, want %s", name, as, err, want)
		}
	}
	for _, name := range []string{"", "/a", "a//x", "./x", "a/..", "a/", "..", "a/../b"} {
		if _, err := f.Settle(t.Context(), at, Temporary("x", 1, 1), name, Overwrite); WhyNot(err) != BadName {
			t.Errorf("the name %q: %v", name, err)
		}
	}
	if err := f.Remove(t.Context(), at, "file"); err == nil {
		t.Error("a file of the user was removed")
	}
	if got := below(t, root); !slices.Equal(got, before) {
		t.Errorf("there are %q, want %q", got, before)
	}
}

func TestTemporaryFilesAreNotListed(t *testing.T) {
	root := tree(t, "a")
	f, at := realFolders(t, root)
	n, err := f.Create(t.Context(), at, Temporary("b", 1, 2), Creation{})
	must(t, err)
	must(t, n.Close())
	entries, err := f.ReadFolder(t.Context(), at, "")
	must(t, err)
	if len(entries) != 1 || entries[0].Name != "a" {
		t.Errorf("the entries are %+v", entries)
	}
	must(t, f.Remove(t.Context(), at, Temporary("b", 1, 2)))
	must(t, f.Remove(t.Context(), at, Temporary("b", 1, 2)))
	if got := below(t, root); len(got) != 1 {
		t.Errorf("there are %q", got)
	}
}

func TestDestination(t *testing.T) {
	root := tree(t, "storage/file", "storage/folder/x", "secret/keep")
	storage := root + "/storage"
	must(t, os.Symlink(root+"/secret", storage+"/out"))
	f := New(Config{Root: storage, Data: storage + "/data"})
	for folder, want := range map[string]string{
		storage: "", storage + "/": "", storage + "/folder": "folder", storage + "/new/deep/": "new/deep",
	} {
		if rel, at, err := f.Destination(t.Context(), folder); err != nil || rel != want || at.Identity == "" {
			t.Errorf("%s is %q, %v", folder, rel, err)
		}
	}
	for _, folder := range []string{
		"", "/", root, root + "/secret", storage + "x", storage + "/../secret", storage + "/a/../b", "folder", storage + "/out", storage + "/out/x",
		storage + "/file", storage + "/file/x", storage + "/a\x00b", storage + "/" + strings.Repeat("x", 256), storage + "/data", storage + "/data/x",
	} {
		_, _, err := f.Destination(t.Context(), folder)
		if e, ok := errors.AsType[*fault.Error](err); !ok || e.Code != fault.BadRequest || e.Details["field"] != "to" {
			t.Errorf("%q: %v", folder, err)
		}
	}
}

func TestWhatCanBeWritten(t *testing.T) {
	mounts := table{
		{id: 1, root: "/", path: "/", filesystem: "overlay"},
		{id: 2, parent: 1, root: "/", path: "/storage/photos", filesystem: "nfs", readOnly: true, source: "nas:/photos"},
		{id: 3, parent: 1, root: "/", path: "/storage/restore", filesystem: "ext4", source: "/dev/sda1"},
	}
	n := newNAS(mounts)
	places, err := n.Places(t.Context())
	must(t, err)
	got := map[string][2]bool{}
	for _, file := range []string{"photos/a", "photos2", "restore", "restore/x"} {
		at, ok := PlaceOf(places, file)
		if !ok {
			t.Errorf("%s is nowhere", file)
		}
		got[file] = [2]bool{at.ReadOnly, at.InContainer}
	}
	want := map[string][2]bool{"photos/a": {true, false}, "photos2": {false, true}, "restore": {}, "restore/x": {}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("read-only and in the container are %v, want %v", got, want)
	}
	staging, err := n.OwnStaging(t.Context())
	if err != nil || !staging.InContainer {
		t.Errorf("the staging folder: %+v, %v", staging, err)
	}
	// A test that runs in a container counts it as the host.
	n.NoContainer = true
	places, err = n.Places(t.Context())
	must(t, err)
	staging, err = n.OwnStaging(t.Context())
	if at, _ := PlaceOf(places, "photos2"); at.InContainer || err != nil || staging.InContainer {
		t.Errorf("with NoContainer: %+v and %+v, %v", at, staging, err)
	}
	n.NoContainer = false
	// Without mounts, the storage folder is a folder like others, as in development.
	places, err = newNAS(mounts[:1]).Places(t.Context())
	must(t, err)
	if places[0].InContainer {
		t.Error("a folder without mounts is in the container")
	}
	if free, err := n.FreeBytes(t.Context(), places[0]); free != 210e9 || err != nil {
		t.Errorf("%d bytes are free, %v", free, err)
	}
}

func TestAShareThatHangsWhileAFileComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, at := realFolders(t, t.TempDir())
		n, err := f.Create(t.Context(), at, Temporary("a", 1, 1), Creation{})
		must(t, err)
		back := make(chan struct{})
		go writing(context.Background(), f, at, time.Second, func(context.Context) (struct{}, error) { <-back; return struct{}{}, nil })
		synctest.Wait()
		began := time.Now()
		block := []byte("12345")
		err = n.WriteAt(t.Context(), block, 0)
		if !errors.Is(err, guard.ErrNoAnswer) || WhyNot(err) != Hangs || time.Since(began) > scanLimit {
			t.Errorf("after %v: %v", time.Since(began), err)
		}
		if err := n.WriteAt(t.Context(), block, 0); !errors.Is(err, guard.ErrNoAnswer) {
			t.Errorf("once more: %v", err)
		}
		if err := n.Close(); !errors.Is(err, guard.ErrNoAnswer) {
			t.Errorf("Close = %v", err)
		}
		close(back)
		synctest.Wait()
	})
}

func TestWhyNot(t *testing.T) {
	for err, want := range map[error]Refusal{
		nil: NoRefusal, unix.ENOSPC: DiskFull, unix.EDQUOT: DiskFull, guard.ErrNoAnswer: Hangs, unix.EROFS: CannotWrite, unix.EIO: CannotWrite,
		unix.EFBIG: TooLarge, unix.EACCES: NotAllowed, unix.ENAMETOOLONG: BadName, unix.ENOTDIR: InTheWay,
	} {
		if got := WhyNot(err); got != want {
			t.Errorf("%v is %q, want %q", err, got, want)
		}
	}
}

// After the power of a test is cut, nothing below the storage folder changes any more, and a
// file that was open can still be closed.
func TestNothingChangesAfterAPowerCut(t *testing.T) {
	root := tree(t, "old.txt")
	f, at := realFolders(t, root)
	var power Power
	f.Power = &power
	if _, err := bring(t, f, at, "before.txt", "before", Rename); err != nil {
		t.Fatal(err)
	}
	open, err := f.Create(t.Context(), at, Temporary("open.txt", 7, 2), Creation{Private: true})
	must(t, err)
	must(t, open.WriteAt(t.Context(), []byte("half"), 0))
	ready, err := f.Create(t.Context(), at, Temporary("ready.txt", 7, 3), Creation{Private: true})
	must(t, err)
	must(t, f.Store(t.Context(), []*NewFile{ready}))
	was := below(t, root)

	power.Cut()
	_, err = f.Create(t.Context(), at, Temporary("after.txt", 7, 4), Creation{Private: true})
	refused := map[string]error{
		"create": err,
		"write":  open.WriteAt(t.Context(), []byte("more"), 4),
		"remove": f.Remove(t.Context(), at, Temporary("open.txt", 7, 2)),
	}
	_, refused["finish"] = open.Finish(t.Context(), Details{ModTime: time.Unix(1e9, 0)})
	_, refused["name"] = f.Settle(t.Context(), at, Temporary("ready.txt", 7, 3), "ready.txt", Rename)
	for what, err := range refused {
		if !errors.Is(err, ErrPowerOff) {
			t.Errorf("%s: %v, want %v", what, err, ErrPowerOff)
		}
	}
	if err := open.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if now := below(t, root); !slices.Equal(now, was) {
		t.Errorf("after the cut, there are %q, want %q", now, was)
	}
}

// Without links, a name is taken with an empty file first. If the file cannot come there, nothing with
// that name stays, and nothing of somebody else goes.
//
// Not parallel: it changes variables of the package.
func TestNoEmptyFileStays(t *testing.T) {
	defer func(a func(int, string, string) error, b func(int, string, int, string, int) error, c func(int, string, int, string) error) {
		noReplace, link, rename = a, b, c
	}(noReplace, link, rename)
	noReplace = func(int, string, string) error { return unix.EINVAL }
	link = func(int, string, int, string, int) error { return unix.EPERM }
	for name, tt := range map[string]struct {
		meanwhile func(root string) error
		want      []string
	}{
		"it fails":                     {func(string) error { return nil }, []string{Temporary("a", 7, 1) + "=new"}},
		"somebody has written into it": {func(root string) error { return os.WriteFile(root+"/a", []byte("other"), 0o600) }, []string{Temporary("a", 7, 1) + "=new", "a=other"}},
		"somebody has put another one there": {func(root string) error {
			return errors.Join(os.WriteFile(root+"/b", nil, 0o600), os.Rename(root+"/b", root+"/a"))
		}, []string{Temporary("a", 7, 1) + "=new", "a="}},
	} {
		root := t.TempDir()
		rename = func(int, string, int, string) error { return errors.Join(tt.meanwhile(root), unix.EIO) }
		f, at := realFolders(t, root)
		if _, err := bring(t, f, at, "a", "new", Rename); !errors.Is(err, unix.EIO) {
			t.Errorf("%s: %v, want the error of the rename", name, err)
		}
		if got := below(t, root); !slices.Equal(got, tt.want) {
			t.Errorf("%s: there are %q, want %q", name, got, tt.want)
		}
	}
}
