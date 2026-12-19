package e2e

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// nas is the storage folder. Its paths are relative to it, with slashes. What the
// methods below write depends only on the paths and sizes, so every run has the same
// files.
type nas struct {
	t    *testing.T
	root string
}

func newNAS(t *testing.T) *nas { return &nas{t, t.TempDir()} }

// path returns the path on this computer, for os.Rename and the like.
func (n *nas) path(name string) string { return filepath.Join(n.root, filepath.FromSlash(name)) }

func (n *nas) must(err error) {
	if err != nil {
		n.t.Helper()
		n.t.Fatal(err)
	}
}

// write creates or replaces a file, as a user does now.
func (n *nas) write(name string, content []byte) {
	n.t.Helper()
	n.must(os.MkdirAll(filepath.Dir(n.path(name)), 0o755))
	n.must(os.WriteFile(n.path(name), content, 0o644))
	n.must(os.Chtimes(n.path(name), time.Now(), time.Now()))
}

func (n *nas) read(name string) []byte {
	n.t.Helper()
	content, err := os.ReadFile(n.path(name))
	n.must(err)
	return content
}

// before is the time of the files that were there before tapeshelf.
var before = time.Date(1999, 12, 24, 18, 30, 0, 123456789, time.UTC)

// tree writes files that are older than the scenario and counts them.
type tree struct {
	n *nas
	catalog.Amount
}

func (t *tree) add(name string, content []byte) {
	t.n.t.Helper()
	t.n.write(name, content)
	t.n.must(os.Chtimes(t.n.path(name), before, before))
	t.Files++
	t.Bytes += int64(len(content))
}

// noise returns size bytes that cannot be compressed, other ones for each name.
func noise(name string, size int) []byte {
	content := make([]byte, size)
	rand.NewChaCha8(sha256.Sum256([]byte(name))).Read(content) // never fails
	return content
}

func (t *tree) noise(name string, size int) {
	t.n.t.Helper()
	t.add(name, noise(name, size))
}

// games is an archive with small files: each game is a folder with one image of 1.1
// MB, which is too large for a pack, and 20 small files of up to 4 KB, one of them
// empty.
func (n *nas) games(folder string, games int) catalog.Amount {
	n.t.Helper()
	t := &tree{n: n}
	for g := range games {
		game := fmt.Sprintf("%s/Game %02d (Europe)", folder, g+1)
		t.noise(game+"/disc.iso", 1_100_000)
		for i := range 19 {
			t.noise(fmt.Sprintf("%s/media/screenshot-%02d.png", game, i+1), 100+i*211)
		}
		t.noise(game+"/.nomedia", 0)
	}
	return t.Amount
}

// photos is a folder for each event with 8 photos of 60 KB and a sidecar file next
// to each.
func (n *nas) photos(folder string, events int) catalog.Amount {
	n.t.Helper()
	t := &tree{n: n}
	for e := range events {
		for i := range 8 {
			name := fmt.Sprintf("%s/%d/%02d-trip/DSC_%04d", folder, 2010+e/12, e%12+1, e*8+i+1)
			t.noise(name+".NEF", 60_000)
			t.noise(name+".xmp", 900)
		}
	}
	return t.Amount
}

// projects is a tree for snapshots, with what is easy to get wrong: 60 tiny files in
// deep folders, two files with the same content, an empty one, an empty folder, and
// names with spaces and letters outside of ASCII.
func (n *nas) projects(folder string) catalog.Amount {
	n.t.Helper()
	t := &tree{n: n}
	for i := range 60 {
		t.noise(fmt.Sprintf("%s/app/src/%c/%c/module%02d.go", folder, 'a'+i%3, 'x'+i%2, i), 50+i*17)
	}
	licence := noise("licence", 1070)
	t.add(folder+"/app/LICENSE", licence)
	t.add(folder+"/library/LICENSE", licence)
	t.noise(folder+"/app/src/empty.go", 0)
	t.noise(folder+"/dokumenty/umowa najmu – zażółć.pdf", 20_000)
	n.must(os.MkdirAll(n.path(folder+"/app/build/cache"), 0o755))
	return t.Amount
}
