package scan

import (
	"fmt"
	"io/fs"
	"syscall"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// A share that is not there must never look like deleted files, whatever the folder
// that it leaves behind shows.
func TestAVanishedMount(t *testing.T) {
	t.Parallel()
	before := []string{"a/x=present", "a/share/y=present", "a/share/deep/z=present"}
	for name, c := range map[string]struct {
		vanish   func(r *rig)
		problems []string
	}{
		"the empty mount point stays": {func(r *rig) { r.unmount("a/share"); r.remove("a/share/y", "a/share/deep") }, []string{"/storage/a/share not_mounted"}},
		"the mount point is gone too": {func(r *rig) { r.unmount("a/share"); r.remove("a/share") }, []string{"/storage/a/share not_mounted"}},
		"there are other files below": {func(r *rig) { r.unmount("a/share"); r.remove("a/share"); r.write("a/share/README=mount me") }, []string{"/storage/a/share not_mounted"}},
		"still mounted but empty":     {func(r *rig) { r.remove("a/share/y", "a/share/deep") }, []string{"/storage/a/share empty"}},
		"another empty disk":          {func(r *rig) { r.mount("a/share", "other", storage.Local); r.remove("a/share/y", "a/share/deep") }, []string{"/storage/a/share other_mount"}},
		"it does not answer":          {func(r *rig) { r.fault("a/share", syscall.ETIMEDOUT) }, []string{"/storage/a/share unreachable"}},
		"it dies in the middle":       {func(r *rig) { r.remove("a/share/y"); r.fault("a/share/deep", syscall.ETIMEDOUT) }, []string{"/storage/a/share/deep unreachable"}},
		"it may not be read":          {func(r *rig) { r.fault("a/share", fs.ErrPermission) }, []string{"/storage/a/share forbidden"}},
	} {
		t.Run(name, func(t *testing.T) {
			test(t, func(r *rig) {
				r.mount("a/share", "server:/share", storage.Network)
				r.write("a/x=one", "a/share/y=two", "a/share/deep/z=three")
				r.wantProblems(r.scan())
				r.want(before...)
				r.archive("a/share/y")

				c.vanish(r)
				for range 2 { // the second scan may not believe the first
					s := r.scan()
					r.wantProblems(s, c.problems...)
					r.wantChanges(s, catalog.Changes{})
					r.want(before...)
				}
				sources, err := r.Catalog.Sources(r.t.Context(), r.slugs["all"])
				if err != nil || sources[0].Scan != 1 {
					t.Errorf("the folder was scanned last by %+v, %v, want the first scan", sources, err)
				}

				// It comes back with one file less.
				r.mount("a/share", "server:/share", storage.Network)
				r.fault("a/share", nil)
				r.fault("a/share/deep", nil)
				r.write("a/share/deep/z=three")
				if name == "it may not be read" || name == "it does not answer" {
					r.remove("a/share/y")
				}
				if name == "there are other files below" {
					r.remove("a/share/README")
				}
				r.wantProblems(r.scan())
				r.want("a/x=present", "a/share/y=deleted", "a/share/deep/z=present")
			})
		})
	}
}

func TestTheWholeStorageIsGone(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.write("a/x=one", "b/y=two")
		r.scan()
		r.remove("a", "b")
		s := r.scan()
		r.wantProblems(s, "/storage/a missing", "/storage/b missing")
		r.want("a/x=present", "b/y=present")
		// Empty folders are no better.
		r.mkdir("a", "b")
		r.wantProblems(r.scan(), "/storage/a empty", "/storage/b empty")
		r.want("a/x=present", "b/y=present")
	})
}

// A share that has a new name but the same files is accepted, and so are files that
// moved from a share to a folder of the same name.
func TestAMountThatIsReplaced(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a/share", "server:/old", storage.Network)
		r.write("a/x=one", "a/share/1=1", "a/share/2=22", "a/share/3=333", "a/share/s/4=4444")
		r.scan()
		r.mount("a/share", "server:/new", storage.Network)
		r.remove("a/share/1")
		r.wantProblems(r.scan())
		r.want("a/x=present", "a/share/1=deleted", "a/share/2=present", "a/share/3=present", "a/share/s/4=present")

		r.unmount("a/share")
		r.remove("a/share/2")
		r.wantProblems(r.scan())
		r.want("a/x=present", "a/share/1=deleted", "a/share/2=deleted", "a/share/3=present", "a/share/s/4=present")

		// Now it is an ordinary folder, which can be deleted.
		r.remove("a/share")
		r.wantProblems(r.scan())
		r.want("a/x=present", "a/share/1=deleted", "a/share/2=deleted", "a/share/3=deleted", "a/share/s/4=deleted")
	})
}

// A share can be unmounted after its folder was listed as empty.
func TestAMountThatVanishesDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a/share", "server:/share", storage.Network)
		r.write("a/x=one", "a/share/y=two", "a/share/z=three")
		r.scan()
		r.remove("a/share/y")
		r.nas.onList = func(path string) {
			if path == "a/share" {
				r.unmount("a/share")
			}
		}
		r.wantProblems(r.scan(), "/storage/a/share changed")
		r.want("a/x=present", "a/share/y=present", "a/share/z=present")
	})
}

// The same share is mounted again, so its files may have been away for a moment.
func TestAMountThatComesBackDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a/share", "server:/share", storage.Network)
		r.write("a/x=one", "a/share/y=two", "a/share/z=three")
		r.scan()
		r.remove("a/share/y")
		r.nas.onList = func(path string) {
			if path == "a/share" {
				r.mount("a/share", "server:/share", storage.Network)
			}
		}
		r.wantProblems(r.scan(), "/storage/a/share changed")
		r.want("a/x=present", "a/share/y=present", "a/share/z=present")
	})
}

// An empty share can be mounted over a folder with files.
func TestAMountThatAppearsDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/sub/y=two")
		r.scan()
		r.nas.onList = func(path string) {
			if path == "a/sub" {
				r.mount("a/sub", "server:/share", storage.Network)
				r.remove("a/sub/y")
			}
		}
		r.wantProblems(r.scan(), "/storage changed")
		r.want("a/x=present", "a/sub/y=present")
	})
}

// A collection has a folder on a mount of its own, inside the folder of another.
func TestCollectionsInsideEachOther(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("inner", "a/b/c")
		r.write("a/x=one", "a/b/y=two", "a/b/c/z=three", "a/b/c/d/w=four")
		r.wantChanges(r.scan(), catalog.Changes{New: 4})
		r.want("a/x=present", "a/b/y=present")
		if got := r.files("inner"); len(got) != 2 {
			t.Errorf("the inner collection has %v", got)
		}
		r.remove("a/b/c/z")
		r.rename("a/b/y", "a/b/c/y") // to another collection
		r.wantChanges(r.scan(), catalog.Changes{New: 1, Moved: 1, Gone: 1})
		r.want("a/x=present", "a/b/y=moved to a/b/c/y")

		r.remove("a/b/c")
		r.wantProblems(r.scan(), "/storage/a/b/c missing")
		if got := r.files("inner"); got["a/b/c/d/w"] != "present" {
			t.Errorf("the inner collection has %v", got)
		}
	})
}

func TestManyProblems(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		for i := range maxProblems + 5 {
			for _, in := range []string{"a", "rest", "out"} {
				path := fmt.Sprintf("%s/%03d", in, i)
				r.mkdir(path)
				r.fault(path, fs.ErrPermission)
			}
		}
		_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/out"})
		r.must(err)
		s := r.scan()
		if len(s.Problems) != maxProblems || s.Problems[0].Path != "/storage/a/000" || s.MoreProblems != 5 {
			t.Errorf("%d problems and %d more, the first is %+v", len(s.Problems), s.MoreProblems, s.Problems[0])
		}
		// Those that are left out take no room from the others, and nobody has to know how many they are.
		if n := s.NotRead; len(n) != 2*maxProblems || n[0].Path != "/storage/rest/000" || n[maxProblems].Path != "/storage/out/000" || s.MoreNotRead != 5 {
			t.Errorf("%d folders in no collection and %d more, the first is %+v", len(n), s.MoreNotRead, n[0])
		}
	})
}
