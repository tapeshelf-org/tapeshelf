package scan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

func TestFirstScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/sub/y=two", "a/empty=", "a/Ünïcode ☃=three", "elsewhere/z=four")
		s := r.scan()
		r.wantChanges(s, catalog.Changes{New: 4})
		r.wantProblems(s)
		if s.Found != (catalog.Amount{Files: 5, Bytes: 15}) || s.StartedAt == nil || s.FinishedAt == nil || s.ToRead.Files != 0 {
			t.Errorf("the status is %+v", s)
		}
		// The files are read afterwards, except the empty one.
		r.want("a/x=present", "a/sub/y=present", "a/empty=present", "a/Ünïcode ☃=present")
		if got := r.opened(); !slices.Equal(got, []string{"a/sub/y", "a/x", "a/Ünïcode ☃"}) {
			t.Errorf("opened %q", got)
		}
		if f := r.file("a/x"); f.Size != 3 || !f.ModTime.Equal(old) {
			t.Errorf("the file is %+v", f)
		}
		if s := r.now(); s.Unread != (catalog.Amount{}) {
			t.Errorf("unread: %+v", s.Unread)
		}
	})
}

func TestAnUnchangedTreeIsNeitherReadNorWritten(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		for i := range 300 {
			r.write(fmt.Sprintf("a/%d/%d=text %d", i%7, i, i))
		}
		r.scan()
		r.opened()
		r.sent = nil
		s := r.scan()
		r.wantChanges(s, catalog.Changes{})
		r.wantProblems(s)
		if got := r.opened(); len(got) != 0 {
			t.Errorf("opened %q", got)
		}
		if len(r.sent) != 0 {
			t.Errorf("recorded %+v", r.sent)
		}
		if s.Found.Files != 300 || s.Expected != 300 {
			t.Errorf("the status is %+v", s)
		}
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		if err != nil || sources[0].Scan != 2 {
			t.Errorf("the sources are %+v, %v", sources, err)
		}
	})
}

func TestModifiedAndDeletedFiles(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/grows=one", "a/same size=one", "a/touched=one", "a/gone=two", "a/stays=three", "a/folder/in it=four")
		r.scan()
		r.archive("a/grows", "a/same size", "a/touched", "a/gone", "a/folder/in it")
		r.opened()

		r.write("a/grows=one more", "a/same size=eno")
		r.touch("a/same size", old.Add(time.Second))
		r.touch("a/touched", old.Add(time.Nanosecond*100))
		r.remove("a/gone", "a/folder")
		s := r.scan()
		r.wantChanges(s, catalog.Changes{Changed: 2, Gone: 2})
		r.wantProblems(s)
		r.want("a/grows=present", "a/same size=present", "a/touched=present", "a/gone=deleted", "a/stays=present", "a/folder/in it=deleted")
		for path, versions := range map[string]int{"a/grows": 2, "a/same size": 2, "a/touched": 1, "a/gone": 1} {
			if f := r.file(path); len(f.Versions) != versions {
				t.Errorf("%s has %d versions, want %d", path, len(f.Versions), versions)
			}
		}
		if got := r.opened(); !slices.Equal(got, []string{"a/grows", "a/same size", "a/touched"}) {
			t.Errorf("opened %q", got)
		}
		if s.ToRead.Files != 2 || s.Read != s.ToRead {
			t.Errorf("the scan had to read %+v and has read %+v", s.ToRead, s.Read)
		}

		// A file that comes back is on tape at once.
		r.write("a/gone=two")
		waiting := r.waiting()
		r.wantChanges(r.scan(), catalog.Changes{Returned: 1})
		if got := r.waiting(); got != waiting {
			t.Errorf("%d files wait for a tape, want %d", got, waiting)
		}
	})
}

// A time in the future is a time like any other.
func TestTimesInTheFuture(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.touch("a/x", time.Date(2150, 1, 1, 0, 0, 0, 0, time.UTC))
		r.scan()
		r.opened()
		if s := r.scan(); s.Changes != (catalog.Changes{}) || len(r.opened()) != 0 {
			t.Errorf("the second scan is %+v", s)
		}
	})
}

// Only regular files count, and no link leads anywhere.
func TestWhatIsNotARegularFile(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "outside/y=two")
		for link, to := range map[string]string{"a/link": "x", "a/folder": "../outside", "a/loop": "loop", "a/up": ".."} {
			r.must(os.Symlink(to, filepath.Join(r.root, link)))
		}
		r.must(syscall.Mkfifo(filepath.Join(r.root, "a/pipe"), 0o600))
		r.must(os.Link(filepath.Join(r.root, "a/x"), filepath.Join(r.root, "a/hard link")))
		r.wantProblems(r.scan())
		r.want("a/x=present", "a/hard link=present")

		// A file that becomes a link is gone.
		r.remove("a/x")
		r.must(os.Symlink("hard link", filepath.Join(r.root, "a/x")))
		r.scan()
		r.want("a/x=deleted", "a/hard link=present")
	})
}

func TestAFileThatChangesWhileItIsRead(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(r *rig){
		"it grows":     func(r *rig) { r.write("a/x=two more") },
		"its time":     func(r *rig) { r.touch("a/x", old.Add(time.Hour)) },
		"replaced":     func(r *rig) { r.write("a/new=two"); r.touch("a/new", old.Add(time.Hour)); r.rename("a/new", "a/x") },
		"removed":      func(r *rig) { r.remove("a/x") },
		"a link there": func(r *rig) { r.remove("a/x"); r.must(os.Symlink("y", filepath.Join(r.root, "a/x"))) },
	} {
		t.Run(name, func(t *testing.T) {
			test(t, func(r *rig) {
				r.write("a/x=one", "a/y=other")
				r.scan()
				r.archive("a/x")
				r.touch("a/x", old.Add(time.Minute)) // so it must be read
				changed := false
				r.nas.onOpen = func(path string) {
					if path == "a/x" && !changed {
						changed = true
						change(r)
					}
				}
				s := r.scan()
				r.wantProblems(s, "/storage/a/x changed")
				r.want("a/x=present", "a/y=present")
				if f := r.file("a/x"); len(f.Versions) != 1 || !f.ModTime.Equal(old) {
					t.Errorf("the file is %+v, want the version before", f)
				}
				if name == "removed" || name == "a link there" {
					r.scan()
					r.want("a/x=deleted", "a/y=present")
				}
			})
		})
	}
}

// A file can come and go at any moment.
func TestFilesThatAppearAndVanishDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y=two", "a/3/z=three")
		r.scan()
		r.nas.onList = func(path string) {
			switch path {
			case "a/1": // after the names in a were read
				r.remove("a/2")
			case "a/3":
				r.write("a/1/late=four")
			}
		}
		s := r.scan()
		r.nas.onList = nil
		r.wantProblems(s, "/storage/a/2 changed")
		r.want("a/1/x=present", "a/2/y=present", "a/3/z=present")
		r.wantProblems(r.scan())
		r.want("a/1/x=present", "a/1/late=present", "a/2/y=deleted", "a/3/z=present")
	})
}

// A file that is back before the scan ends was never gone.
func TestMissingFilesAreLookedForAgain(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y=two")
		r.scan()
		r.remove("a/1/x")
		r.nas.onList = func(path string) {
			if path == "a/2" {
				r.write("a/1/x=one")
			}
		}
		r.wantChanges(r.scan(), catalog.Changes{})
		r.want("a/1/x=present", "a/2/y=present")
	})
}

func TestNamesAreBytes(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/Z=1", "a/a=22", "a/a b=333", "a/a/b=4444"[:0]+"a/ab/c=4444", "a/é=55555", "a/e\u0301x=666666", "a/new\nline=7777777")
		s := r.scan()
		again := r.scan()
		if s.Changes.New != 7 || again.Changes != (catalog.Changes{}) {
			t.Errorf("the first scan found %+v, the second %+v", s.Changes, again.Changes)
		}
	})
}

func TestAFolderThatMayNotBeRead(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/open/x=one", "a/closed/y=two", "a/closed/deep/z=three", "a/gone=four")
		r.scan()
		r.fault("a/closed", fs.ErrPermission)
		r.remove("a/gone")
		s := r.scan()
		r.wantProblems(s, "/storage/a/closed forbidden")
		// What was read to the end counts.
		r.want("a/open/x=present", "a/closed/y=present", "a/closed/deep/z=present", "a/gone=deleted")
		sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
		if err != nil || sources[0].Scan != 1 {
			t.Errorf("the folder was scanned last by %+v, %v, want the first scan", sources, err)
		}
	})
}

func TestAReadErrorInTheMiddle(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		for i := range 9 {
			r.write(fmt.Sprintf("a/%d/x=text %d", i, i))
		}
		r.scan()
		r.remove("a/0/x")
		for i := 4; i < 9; i++ {
			r.fault(fmt.Sprintf("a/%d", i), syscall.EIO)
		}
		s := r.scan()
		// After three errors in a row, nothing on the mount is sure.
		r.wantProblems(s, "/storage/a/4 unreachable", "/storage/a/5 unreachable", "/storage/a/6 unreachable")
		r.wantChanges(s, catalog.Changes{})
		if r.nas.lists["a/8"] != 1 || len(r.nas.looks) != 0 {
			t.Error("a dead mount was asked again and again")
		}
	})
}

// A share can also die when the names are known and the files are read.
func TestAShareThatDiesWhileItsFilesAreRead(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1=one", "a/2=two", "a/3=three", "a/gone=four")
		r.scan()
		r.opened()
		for _, path := range []string{"a/1", "a/2", "a/3"} {
			r.touch(path, old.Add(time.Hour))
			r.fault(path, syscall.ETIMEDOUT)
		}
		r.remove("a/gone")
		s := r.scan()
		r.wantProblems(s, "/storage/a/1 unreachable")
		r.wantChanges(s, catalog.Changes{})
		if got := r.opened(); !slices.Equal(got, []string{"a/1"}) {
			t.Errorf("opened %q", got)
		}
		r.want("a/1=present", "a/2=present", "a/3=present", "a/gone=present")
	})
}

// The file system shows a name, but not what it is.
func TestAFileWithoutASize(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two")
		r.scan()
		r.nas.noSize["a/x"] = true
		s := r.scan()
		r.wantProblems(s, "/storage/a/x unreachable")
		r.wantChanges(s, catalog.Changes{})
		r.want("a/x=present", "a/y=present")
	})
}

// Between two scans, only the file that the scan has seen is read.
func TestAFileThatChangesBeforeItIsRead(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1=one", "a/2=two")
		r.nas.onOpen = func(path string) {
			if path == "a/1" {
				r.write("a/2=two more")
			}
		}
		r.scan()
		r.want("a/1=present", "a/2=unread")
		if f := r.file("a/2"); f.Size != 3 || r.now().Unread.Files != 1 {
			t.Errorf("the file is %+v, unread are %+v", f, r.now().Unread)
		}
		r.scan()
		r.want("a/1=present", "a/2=present")
	})
}

func TestFolderStatistics(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x.JPG=one", "a/b/c/d/deep.jpg=four4", "rest/y.tar.gz=two", "rest/noext=1", "top=22")
		r.touch("rest/y.tar.gz", old.AddDate(-5, 0, 0))
		r.scan()
		stats := func() map[string]catalog.FolderStats {
			all, err := r.Catalog.FolderStats(r.t.Context())
			r.must(err)
			byPath := map[string]catalog.FolderStats{}
			for _, f := range all {
				byPath[f.Path] = f
			}
			return byPath
		}
		got := stats()
		for path, want := range map[string]catalog.Amount{"": {Files: 5, Bytes: 14}, "a": {Files: 2, Bytes: 8}, "a/b": {Files: 1, Bytes: 5}, "a/b/c": {Files: 1, Bytes: 5}, "rest": {Files: 2, Bytes: 4}} {
			if got[path].Amount != want {
				t.Errorf("%q has %+v, want %+v", path, got[path].Amount, want)
			}
		}
		if len(got) != 5 {
			t.Errorf("%d folders have statistics: %v", len(got), got)
		}
		root := got[""]
		if root.Kinds[".jpg"].Files != 2 || root.Kinds[".gz"].Files != 1 || root.Kinds[""].Files != 2 {
			t.Errorf("the kinds are %v", root.Kinds)
		}
		if root.Ages[0].Files != 4 || root.Ages[len(root.Ages)-1].Files != 1 || root.Sizes[0].Files != 5 || root.Newest != old.Unix() {
			t.Errorf("the details are %+v", root.FolderDetails)
		}
		if got := r.totals("", "a", "rest", "nowhere"); got != "a=2/8 rest=2/4 nowhere=?" {
			t.Errorf("the folders have %s", got)
		}
		// Further down, the collection knows it.
		if got := r.totals("a/b/c", "d"); got != "d=1/5" {
			t.Errorf("the folders have %s", got)
		}
		// Nothing about single files outside of the collections.
		r.want("a/x.JPG=present", "a/b/c/d/deep.jpg=present")

		r.remove("rest")
		r.scan()
		if got := stats(); got["rest"].Files != 0 || got[""].Files != 3 || len(got) != 4 {
			t.Errorf("after a folder was removed: %v", got)
		}
	})
}

func TestACloudMount(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a/cloud", "rclone", storage.Cloud)
		r.mount("photos", "onedrive", storage.Cloud)
		r.write("a/x=one", "a/cloud/y=two", "photos/z=three", "a/stays=")
		s := r.scan()
		// The folders of a collection are listed, and no file is read.
		r.want("a/x=present", "a/cloud/y=unread", "a/stays=present")
		if got := r.opened(); !slices.Equal(got, []string{"a/x"}) || r.nas.lists["photos"] != 0 || s.Found.Files != 3 {
			t.Errorf("opened %q, listed %v", got, r.nas.lists)
		}
		if r.now().Unread != (catalog.Amount{Files: 1, Bytes: 3}) {
			t.Errorf("unread: %+v", r.now().Unread)
		}
		if s = r.scan(Options{IncludeCloud: true}); r.nas.lists["photos"] != 1 || s.Found.Files != 4 {
			t.Errorf("listed %v", r.nas.lists)
		}
		// The next scan without it forgets nothing.
		r.scan()
		if got := r.totals("", "photos"); got != "photos=1/5" || r.nas.lists["photos"] != 1 {
			t.Errorf("the folders have %s, listed %v", got, r.nas.lists)
		}
		// A file that can be a missing one is read, also there.
		r.archive("a/x")
		r.rename("a/x", "a/cloud/x")
		r.wantChanges(r.scan(), catalog.Changes{New: 1, Moved: 1})
	})
}

// Who makes the previews must not read while the scanner does.
func TestQuiet(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		if !r.Quiet() {
			t.Error("not quiet without anything to do")
		}
		r.write("a/x=one")
		during := true
		r.nas.onOpen = func(string) { during = r.Quiet() }
		r.job = 57
		r.scan()
		if r.Quiet() {
			t.Error("quiet although a file still has to be read after the job")
		}
		r.mu.Lock()
		r.job = 0
		r.mu.Unlock()
		time.Sleep(waitFor)
		settle()
		if during || !r.Quiet() {
			t.Errorf("quiet while it read: %v, and afterwards: %v", during, r.Quiet())
		}
	})
}
