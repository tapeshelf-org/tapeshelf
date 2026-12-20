package scan

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// setKeep is what the user does in the settings.
func (r *rig) setKeep(k filemeta.Keep) {
	r.t.Helper()
	r.mu.Lock()
	r.keep = k
	r.mu.Unlock()
	if !k.Attributes {
		r.must(r.Catalog.ForgetAttributes(context.WithoutCancel(r.t.Context())))
	}
}

func (r *rig) chmod(path string, mode uint32) {
	r.t.Helper()
	r.must(syscall.Chmod(filepath.Join(r.root, path), mode))
}

func (r *rig) set(path, name, value string) {
	r.t.Helper()
	filemetatest.Set(r.t, filepath.Join(r.root, path), name, []byte(value))
}

// recorded returns how many files the scanner has sent to the catalog since the last call.
func (r *rig) recorded() (found, details int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.sent {
		found, details = found+len(b.Found), details+len(b.Details)
	}
	r.sent = nil
	return found, details
}

func mine(mode uint16) *filemeta.Owner {
	return &filemeta.Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: mode}
}

func (r *rig) wantOwner(path string, want *filemeta.Owner) {
	r.t.Helper()
	got := r.file(path).Owner
	// On macOS, a new file has the group of its folder.
	if want != nil && got != nil {
		got = &filemeta.Owner{UID: got.UID, GID: want.GID, Mode: got.Mode}
	}
	if !reflect.DeepEqual(got, want) {
		r.t.Errorf("%s has the owner %+v, want %+v", path, got, want)
	}
}

func TestOwnersAreNoChange(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two")
		r.chmod("a/x", 0o640)
		r.scan()
		r.archive("a/x", "a/y")
		r.wantOwner("a/x", nil)

		// Files that were there before the switch was turned on get theirs without being read.
		r.setKeep(filemeta.Keep{Owner: true})
		r.opened()
		r.recorded()
		r.wantChanges(r.scan(), catalog.Changes{})
		r.wantOwner("a/x", mine(0o640))
		r.wantOwner("a/y", mine(0o644))
		if found, details := r.recorded(); found != 0 || details != 2 || len(r.opened()) != 0 {
			t.Errorf("%d files and %d details were recorded", found, details)
		}
		r.scan()
		if found, details := r.recorded(); found+details != 0 {
			t.Errorf("without a change, %d files and %d details were recorded", found, details)
		}

		// Another mode is no other version, and nothing waits for a tape.
		r.chmod("a/x", 0o4755)
		s := r.scan()
		r.wantChanges(s, catalog.Changes{})
		r.wantProblems(s)
		r.wantOwner("a/x", mine(0o4755))
		if f := r.file("a/x"); len(f.Versions) != 1 || r.waiting() != 0 || len(r.opened()) != 0 {
			t.Errorf("the file has %d versions, and %d files wait", len(f.Versions), r.waiting())
		}
		// With a change of the content, both come at once, and the old version keeps its own.
		r.write("a/x=other")
		r.chmod("a/x", 0o600)
		r.scan()
		if f := r.file("a/x"); len(f.Versions) != 2 || f.Versions[0].Owner.Mode != 0o4755 || f.Owner.Mode != 0o600 || r.waiting() != 1 {
			t.Errorf("the versions are %+v", f.Versions)
		}

		// Switched off, the catalog keeps what it has and learns nothing more.
		r.setKeep(filemeta.Keep{})
		r.chmod("a/y", 0o600)
		r.write("a/z=new")
		r.scan()
		r.wantOwner("a/y", mine(0o644))
		r.wantOwner("a/z", nil)
	})
}

func TestTypesComeWithTheHash(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		const png = "\x89PNG\r\n\x1a\n and more"
		r.write("a/before=text")
		r.scan()
		r.setKeep(filemeta.Keep{Type: true})
		r.write("a/picture.txt="+png, "a/note=żółw", "a/empty=")
		r.opened()
		r.scan()
		wantType := func(path, want string) {
			t.Helper()
			if got := r.file(path).Type; got != want {
				t.Errorf("%s has the type %q, want %q", path, got, want)
			}
		}
		wantType("a/picture.txt", "image/png") // whatever its name says
		wantType("a/note", "text/plain")
		wantType("a/empty", "")
		wantType("a/before", "")
		if got := r.opened(); len(got) != 2 {
			t.Errorf("opened %q", got) // and not a/before
		}
		// It is read again because of its time, and then the type comes along.
		r.touch("a/before", old.AddDate(0, 0, 1))
		r.wantChanges(r.scan(), catalog.Changes{})
		wantType("a/before", "text/plain")

		r.setKeep(filemeta.Keep{})
		r.write("a/late=" + png + "!")
		r.scan()
		wantType("a/late", "")
		wantType("a/note", "text/plain")
	})
}

func TestAttributesOfFiles(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two", "photos/z=three")
		r.set("a/x", "user.colour", "red\x00")
		want := func(path string, name, value string) {
			t.Helper()
			var want filemeta.Attributes
			if name != "" {
				want.List = []filemeta.Attribute{{Name: name, Value: []byte(value)}}
			}
			if got := r.file(path).Attributes; !reflect.DeepEqual(got, want) {
				t.Errorf("%s has %v, want %v", path, got, want)
			}
		}
		r.scan()
		want("a/x", "", "")
		if len(r.nas.asked) != 0 {
			t.Errorf("somebody asked for %v", r.nas.asked)
		}
		r.archive("a/x", "a/y")
		r.setKeep(filemeta.Keep{Attributes: true})
		r.opened()
		r.wantChanges(r.scan(), catalog.Changes{})
		want("a/x", "user.colour", "red\x00")
		// Nobody asks in folders that belong to no collection.
		if !reflect.DeepEqual(r.nas.asked, map[string]int{"a": 1}) || len(r.opened()) != 0 {
			t.Errorf("somebody asked for %v", r.nas.asked)
		}

		// A change that shows in neither the size nor the time.
		r.set("a/x", "user.colour", "blue")
		r.set("a/y", "user.colour", "blue")
		r.recorded()
		r.wantChanges(r.scan(), catalog.Changes{})
		want("a/x", "user.colour", "blue")
		want("a/y", "user.colour", "blue")
		if found, details := r.recorded(); found != 0 || details != 2 || r.waiting() != 0 {
			t.Errorf("%d files and %d details were recorded, and %d files wait", found, details, r.waiting())
		}
		r.scan()
		if found, details := r.recorded(); found+details != 0 {
			t.Errorf("without a change, %d files and %d details were recorded", found, details)
		}

		// Files that cannot be asked keep what they have.
		r.nas.mu.Lock()
		r.nas.plain = true
		r.nas.mu.Unlock()
		r.write("a/sub/new=new")
		r.nas.asked = map[string]int{}
		r.wantProblems(r.scan())
		want("a/x", "user.colour", "blue")
		if !reflect.DeepEqual(r.nas.asked, map[string]int{"a": 1}) {
			t.Errorf("a file system without attributes was asked for %v", r.nas.asked)
		}

		r.setKeep(filemeta.Keep{})
		want("a/x", "", "")
	})
}

// The user switches them off while a scan has some in its hands. They must not come back.
func TestAttributesSwitchedOffDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=two")
		r.scan()
		r.set("a/x", "user.secret", "1")
		r.write("a/z=three")
		r.set("a/z", "user.secret", "2")
		r.setKeep(filemeta.Keep{Attributes: true})
		r.nas.onOpen = func(string) { r.setKeep(filemeta.Keep{}) } // a/z, after the folder was read
		r.scan()
		for _, path := range []string{"a/x", "a/z"} {
			if got := r.file(path).Attributes; !got.Empty() {
				t.Errorf("%s has %v", path, got)
			}
		}
		r.want("a/x=present", "a/y=present", "a/z=present")
	})
}

func TestACloudIsNotAskedForAttributes(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a/cloud", "rclone", storage.Cloud)
		r.write("a/x=one", "a/cloud/y=two")
		r.setKeep(filemeta.Keep{Owner: true, Type: true, Attributes: true})
		r.scan()
		if !reflect.DeepEqual(r.nas.asked, map[string]int{"a": 1}) {
			t.Errorf("somebody asked for %v", r.nas.asked)
		}
		r.wantOwner("a/cloud/y", mine(0o644))
	})
}
