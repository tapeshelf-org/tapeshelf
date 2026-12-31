package catalog_test

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// After a recovery, the files of a folder count as on the NAS until a scan has found it. Those are told apart,
// for the folder in which they are, and not for the one from which they were written.
func TestElsewhereNotSeen(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	sources := map[string]int64{}
	l.change(func(tx catalog.Tx) (err error) {
		for _, path := range []string{"a", "a/inside", "b", "never"} {
			if sources[path], err = tx.AddSource(l.collection, path, true); err != nil {
				return err
			}
		}
		return nil
	})
	l.record(found("a/one", "one", 0), found("a/deep/two", "two", 0), found("a/inside/three", "three", 0),
		found("b/four", "four", 0), found("a/same", "same", 0), found("b/same", "same", 0), found("a/gone", "gone", 0))
	for path, text := range map[string]string{"a/one": "one", "a/deep/two": "two", "a/inside/three": "three", "b/four": "four", "a/same": "same", "a/gone": "gone"} {
		l.archive(1, path, text)
	}
	l.archive(2, "a/one", "one")
	l.gone(l.at("a/gone").ID)
	want := func(when string, tape, files int64) {
		t.Helper()
		l.read(func(tx catalog.Tx) error {
			e, err := tx.Elsewhere(tape)
			if e.NotSeen.Files != files || (e.NotSeen.Bytes > 0) != (files > 0) || e.NotSeen.Files > e.OnNAS.Files {
				t.Errorf("%s: %+v of %+v on tape %d are not seen, want %d", when, e.NotSeen, e.OnNAS, tape, files)
			}
			return err
		})
	}
	seen := func(path string) { l.must(l.SetSeen(t.Context(), []int64{sources[path]})) }
	want("without a recovery", 1, 0)
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(t.Context()) }))
	want("after it", 1, 5)
	want("after it", 2, 1)
	want("after it", 3, 0)
	seen("b") // with the file that is in both
	want("b was seen", 1, 3)
	seen("a/inside")
	want("a/inside was seen", 1, 2)
	seen("a")
	want("only an empty folder is left", 1, 0)
}
