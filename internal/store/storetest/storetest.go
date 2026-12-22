// Package storetest provides databases for tests.
package storetest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// template returns the content of an empty database with all migrations. Each
// test binary migrates only once.
var template = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "tapeshelf-store")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	s, err := store.Open(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	// After this, the database is one file without a log.
	if err := s.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, store.FileName))
})

// New returns an empty store with all migrations. It is closed and deleted when
// the test ends.
func New(t testing.TB) *store.Store {
	t.Helper()
	return Open(t, t.TempDir())
}

// Open returns the store in the data directory of a whole application. If there is
// none, it is like New. It is closed when the test ends, if not before.
func Open(t testing.TB, dir string) *store.Store {
	t.Helper()
	Prepare(t, dir)
	return open(t, dir)
}

// Prepare puts an empty database with all migrations into the data directory of an application that a
// test starts, unless there is one. The migrations take 0.1 seconds, but more than 3 under the race
// detector, all of it computing, and an application would do them again at each first start.
func Prepare(t testing.TB, dir string) {
	t.Helper()
	name := filepath.Join(dir, store.FileName)
	if _, err := os.Stat(name); errors.Is(err, fs.ErrNotExist) {
		content, err := template()
		if err != nil {
			t.Fatalf("create the template database: %v", err)
		}
		if err := os.WriteFile(name, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// directories has the data directory of every open store.
var directories sync.Map // *store.Store to string

func open(t testing.TB, dir string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	directories.Store(s, dir)
	t.Cleanup(func() {
		directories.Delete(s)
		if err := s.Close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	return s
}

// AfterCrash returns the store that the next process would find if this one
// died now: with every transaction that was committed, and nothing else. s, a
// store from this package, stays open and does not matter any more. Nothing may
// write to it during the call.
func AfterCrash(t testing.TB, s *store.Store) *store.Store {
	t.Helper()
	from, ok := directories.Load(s)
	if !ok {
		t.Fatal("storetest: this store is not from storetest, or it is closed")
	}
	// Copying the files of an open database is wrong everywhere else, see
	// store.Store. Here no other process uses it, and the log is copied too.
	to := t.TempDir()
	for _, name := range []string{store.FileName, store.FileName + "-wal"} {
		content, err := os.ReadFile(filepath.Join(from.(string), name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // nothing was written since the log was emptied
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(to, name), content, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return open(t, to)
}

// WithOneReader runs f while one connection is left to read. It fails the test if f needs
// two at the same time: transactions that have one each and want another one wait for ever.
func WithOneReader(t testing.TB, s *store.Store, f func()) {
	t.Helper()
	var hold func(left int) error
	hold = func(left int) error {
		if left == 0 {
			f()
			return nil
		}
		return s.ReadTx(t.Context(), func(*gen.Queries) error { return hold(left - 1) })
	}
	ended := make(chan error, 1)
	go func() { ended <- hold(store.Readers - 1) }()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("this needs a second connection to read while it has one; see \"Database\" in AGENTS.md")
	}
}

// Unpacked returns the store that a copy of the catalog becomes when it is put into a
// new data directory. It fails the test if SQLite finds anything wrong in the copy.
func Unpacked(t testing.TB, database []byte) *store.Store {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, store.FileName), database, 0o600); err != nil {
		t.Fatal(err)
	}
	checkIntegrity(t, dir)
	return open(t, dir)
}
