//go:build scale

package recovery

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// now is the time outside of the bubble.
func now() time.Duration {
	var t syscall.Timeval
	syscall.Gettimeofday(&t)
	return time.Duration(t.Nano())
}

// room watches how much a folder takes.
type room struct {
	dir  atomic.Pointer[string]
	now  atomic.Int64
	most atomic.Int64
}

func (r *room) watch(stop <-chan struct{}) {
	for {
		if dir := r.dir.Load(); dir != nil {
			var size int64
			filepath.WalkDir(*dir, func(_ string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil // it was deleted meanwhile
				}
				if info, err := d.Info(); err == nil && !d.IsDir() {
					size += info.Size()
				}
				return nil
			})
			r.now.Store(size)
			r.most.Store(max(r.most.Load(), size))
		}
		select {
		case <-stop:
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// A catalog with a million files comes back from a tape and is compared with a NAS that has a
// small part of them. None of these is read.
func TestRecoverAMillionFiles(t *testing.T) {
	const files, limit = 1_000_000, 3_000_000_000
	var used room
	stop := make(chan struct{})
	defer close(stop)
	go used.watch(stop)
	with(t, func(r *rig) {
		began := now()
		step := func(what string) {
			r.Helper()
			took := now() - began
			r.Logf("%-40s %6.1f s, %4d MB in the data folder at most, %4d MB now", what, took.Seconds(), used.most.Load()/1e6, used.now.Load()/1e6)
			used.most.Store(used.now.Load())
			began = now()
		}
		lost := r.data
		used.dir.Store(&lost)
		r.put(map[string]string{"letters/one.txt": "Hello"})
		made := catalogtest.Fill(r, r.store, files)
		r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
			for _, path := range []string{"games", "photos", "projects", "docs"} {
				if _, err := q.AddFolder(r.Context(), gen.AddFolderParams{CollectionID: made.Collection, Path: path, IncludeSubfolders: 1}); err != nil {
					return err
				}
			}
			return nil
		}))
		tapes, err := r.library.Tapes(r.Context())
		r.must(err)
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error {
			for _, one := range tapes {
				if err := tx.Fill(one.ID); err != nil {
					return err
				}
			}
			return nil
		}))
		step("make the catalog")

		there := 0
		for f := range catalogtest.Files(files) {
			if f.Path[:5] != "docs/" {
				continue
			}
			path := filepath.Join(r.nas, f.Path)
			r.must(os.MkdirAll(filepath.Dir(path), 0o755))
			r.must(os.WriteFile(path, nil, 0o600))
			r.must(os.Truncate(path, f.Size)) // it takes no room
			r.must(os.Chtimes(path, f.ModTime, f.ModTime))
			there++
		}
		step("put files on the NAS")
		there++ // of the next collection

		tape, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 1e9})
		r.must(err)
		r.archive("letters", tape)
		step("write the tape")

		r.compares, r.room = true, limit
		r.lose()
		r.must(os.RemoveAll(lost))
		data := r.data
		used.dir.Store(&data)
		used.most.Store(0)
		began = now()
		r.read(tape)
		step("read the tape, replace, compare")
		// The scan has run in that moment. Another one does the same and shows how long it takes.
		state, err := r.recovery.State(r.Context())
		r.must(err)
		if !state.Compared {
			r.Error("the catalog was not compared with the NAS")
		}
		_, err = r.scanner.Start(r.Context(), scan.Options{})
		r.must(err)
		s := scan.Status{}
		for s.State != scan.Idle {
			r.wait(time.Second)
			s, err = r.scanner.Status(r.Context())
			r.must(err)
		}
		step("compare again")
		if int(s.Found.Files) != there || s.ToRead.Files != 0 || s.Unread.Files != 0 || s.Changes != (catalog.Changes{}) || len(s.Problems) != 3 {
			r.Errorf("the scan has found %+v", s)
		}
	})
}
