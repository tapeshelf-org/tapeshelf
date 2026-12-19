package storage

import (
	"fmt"
	"os"
	"reflect"
	"syscall"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
)

func TestOwnersOfEntries(t *testing.T) {
	root := tree(t, "x")
	must(t, os.Chmod(root+"/x", 0o750|os.ModeSetuid))
	f, place := realFolders(t, root)
	entries, err := f.ReadFolder(t.Context(), place, "")
	must(t, err)
	info, err := os.Stat(root + "/x")
	must(t, err)
	want := filemeta.Owner{UID: info.Sys().(*syscall.Stat_t).Uid, GID: info.Sys().(*syscall.Stat_t).Gid, Mode: 0o4750}
	if len(entries) != 1 || entries[0].Owner != want {
		t.Errorf("the entries are %+v, want the owner %+v", entries, want)
	}
}

func TestAttributes(t *testing.T) {
	root := tree(t, "a/x", "a/y", "a/sub/", "secret/z")
	must(t, os.Symlink("../secret/z", root+"/a/link"))
	filemetatest.Set(t, root+"/a/x", "user.colour", []byte("red"))
	filemetatest.Set(t, root+"/secret/z", "user.colour", []byte("blue"))
	f, place := realFolders(t, root)
	got, err := f.Attributes(t.Context(), place, "a", []string{"x", "gone", "y", "link"})
	must(t, err)
	red := filemeta.Attributes{List: []filemeta.Attribute{{Name: "user.colour", Value: []byte("red")}}}
	if len(got) != 4 || !reflect.DeepEqual(got[0], &red) || got[1] != nil || got[2] == nil || !got[2].Empty() || got[3] != nil && !got[3].Empty() {
		t.Errorf("the attributes are %v", got)
	}
	if got, err := f.Attributes(t.Context(), place, "none", []string{"x"}); Why(err) != NotThere || got != nil {
		t.Errorf("in a folder that does not exist: %v, %v", got, err)
	}

	// More than one part.
	must(t, os.Mkdir(root+"/many", 0o755))
	names := make([]string, 2500)
	for i := range names {
		names[i] = fmt.Sprint(i)
		must(t, os.WriteFile(root+"/many/"+names[i], nil, 0o644))
	}
	filemetatest.Set(t, root+"/many/2400", "user.colour", []byte("red"))
	got, err = f.Attributes(t.Context(), place, "many", names)
	must(t, err)
	if len(got) != 2500 || !reflect.DeepEqual(got[2400], &red) || !got[2399].Empty() {
		t.Errorf("%d answers for a large folder", len(got))
	}
}
