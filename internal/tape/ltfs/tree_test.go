package ltfs

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// attributes is a kernel that knows the attributes of the files below /mnt, by "name of the file/name".
type attributes struct {
	kernel
	of map[string]string
}

func (a attributes) getxattr(path, name string) (string, error) {
	if value, ok := a.of[filepath.Base(path)+"/"+name]; ok {
		return value, nil
	}
	return "", syscall.ENODATA
}

// LTFS 2.4.9.0 answers ENODATA for the place of a file that has a size but no data, and still has the
// volume there. testSparse in hw_drive_test.go shows that with the real one.
func TestPositionOfAFile(t *testing.T) {
	tree := mountedTree{dir: "/mnt", kernel: attributes{of: map[string]string{
		"full/user.ltfs.partition": "b", "full/user.ltfs.startblock": "7", "full/user.ltfs.volumeUUID": "u",
		"sparse/user.ltfs.volumeUUID": "u",
	}}}
	for name, want := range map[string]tape.Position{"full": {Partition: "b", Block: 7}, "sparse": {}} {
		if got, err := tree.position(name); got != want || err != nil {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
	}
	if got, err := tree.position("after the mount has gone"); !errors.Is(err, syscall.ENODATA) {
		t.Errorf("without a mount: %+v, %v", got, err)
	}
}

// A file that this program has written must have a place after a sync.
func TestWrittenFileWithoutAPlace(t *testing.T) {
	r, v := mountedRig(t)
	r.write(v, "a", "x")
	v.(*mountedVolume).t = nowhere{v.(*mountedVolume).t}
	r.want("Sync", v.Sync(), tape.ErrMedia)
	_ = v.Unmount()
}

type nowhere struct{ tree }

func (nowhere) position(string) (tape.Position, error) { return tape.Position{}, nil }
