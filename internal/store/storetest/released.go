package storetest

import (
	"compress/gzip"
	"embed"
	"io"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/store"
)

// released has the databases of the data directory as releases have written them, each in a
// folder with the name of the version. "Databases of a release" in AGENTS.md says how one is made.
//
//go:embed released
var released embed.FS

// Releases returns the versions whose databases are here.
func Releases(t testing.TB) (versions []string) {
	t.Helper()
	entries, err := released.ReadDir("released")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		versions = append(versions, e.Name())
	}
	if len(versions) == 0 {
		t.Fatal("there is no database of a release")
	}
	return versions
}

// Released puts the databases that a version has written into a new data directory.
func Released(t testing.TB, version string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for _, name := range []string{store.FileName, store.PreviewsFileName} {
		file, err := released.Open(path.Join("released", version, name+".gz"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		unpacked, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(unpacked)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name), content, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
