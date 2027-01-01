package catalog_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// wantOnly compares OnlyOn with a text such as "3 files, 1 unsure".
func (l *library) wantOnly(when string, tape int64, d catalog.Doubts, want string) {
	l.t.Helper()
	only, err := l.OnlyOn(l.t.Context(), tape, d)
	l.must(err)
	if got := fmt.Sprintf("%d files, %d unsure", only.Files, only.Elsewhere); got != want || (only.Bytes > 0) != (only.Files > 0) {
		l.t.Errorf("%s: only on tape %d are %s (%d bytes), want %s", when, tape, got, only.Bytes, want)
	}
}

// What exists only on a tape is what the page about a lost tape counts as nowhere else.
func TestOnlyOn(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	sure := catalog.Doubts{}
	l.record(found("a/kept", "kept", 0), found("a/gone", "gone!", 0), found("b/copied", "copied", 0), found("b/changed", "before", 0), found("b/moved", "moved", 0))
	for path, text := range map[string]string{"a/kept": "kept", "a/gone": "gone!", "b/copied": "copied", "b/changed": "before", "b/moved": "moved"} {
		l.archive(1, path, text)
	}
	l.wantOnly("everything is on the NAS", 1, sure, "0 files, 0 unsure")
	l.wantOnly("an empty tape", 2, catalog.Doubts{Everything: true}, "0 files, 0 unsure")

	// An older version counts, and a file that is under another path now does not.
	l.gone(l.at("a/gone").ID, l.at("b/copied").ID, l.at("b/moved").ID)
	l.record(found("b/changed", "after", 5), found("c/moved", "moved", 0))
	l.wantOnly("without another tape", 1, sure, "3 files, 0 unsure")
	unverified := l.write(2, "b/copied", "copied")
	l.wantOnly("nobody has read the copy back", 1, sure, "3 files, 0 unsure")
	l.verified(unverified)
	l.wantOnly("another tape has one", 1, sure, "2 files, 0 unsure")

	// A tape that must be checked itself is a doubt. One that is lost does not count at all.
	now := catalogtest.Now.Unix()
	l.state(2, "ok", &now)
	l.wantOnly("the other tape is suspect", 1, sure, "3 files, 1 unsure")
	l.state(2, "ok", nil)
	l.setReadable(2, false)
	l.wantOnly("the other tape is lost", 1, sure, "3 files, 0 unsure")

	// What was not read back does not count, so a power cut takes nothing away with it. A tape that is not relied on
	// any more, such as an old one in whose place another one is, still has what counted once.
	l.write(1, "b/changed", "after")
	l.wantOnly("with a file that nobody has read back", 1, sure, "3 files, 0 unsure")
	l.setReadable(1, false)
	l.wantOnly("nothing on it can be read", 1, sure, "0 files, 0 unsure")
	l.state(1, "replaced", nil)
	l.wantOnly("another tape is in its place", 1, sure, "3 files, 0 unsure")
}

// state changes the condition of a tape, and since when it must be checked.
func (l *library) state(tape int64, condition string, suspect *int64) {
	l.t.Helper()
	l.must(l.store.WriteTx(l.t.Context(), func(q *gen.Queries) error {
		all, err := q.ListTapes(l.t.Context())
		if err != nil {
			return err
		}
		t := all[slices.IndexFunc(all, func(t gen.Tape) bool { return t.ID == tape })]
		return q.SetTape(l.t.Context(), gen.SetTapeParams{ID: t.ID, Copy: t.Copy, Condition: condition, SuspectAt: suspect, CapacityBytes: t.CapacityBytes, UsedBytes: t.UsedBytes, Place: t.Place, Version: t.Version})
	}))
}

// A file counts as on the NAS only if the last scan could look at it there.
func TestOnlyOnWithDoubts(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	sources := map[string]int64{}
	l.change(func(tx catalog.Tx) (err error) {
		for _, path := range []string{"a", "a/inside", "b"} {
			if sources[path], err = tx.AddSource(l.collection, path, true); err != nil {
				return err
			}
		}
		return nil
	})
	l.record(found("a/one", "one", 0), found("a/deep/two", "two", 0), found("a/inside/three", "three", 0), found("b/four", "four", 0), found("a/same", "same", 0), found("b/same", "same", 0))
	for path, text := range map[string]string{"a/one": "one", "a/deep/two": "two", "a/inside/three": "three", "b/four": "four", "a/same": "same"} {
		l.archive(1, path, text)
	}
	for _, tt := range []struct {
		when string
		d    catalog.Doubts
		want string
	}{
		{"none", catalog.Doubts{}, "0 files, 0 unsure"},
		{"the last scan has not come to its end", catalog.Doubts{Everything: true}, "5 files, 5 unsure"},
		{"the storage folder", catalog.Doubts{Paths: []string{""}}, "5 files, 5 unsure"},
		{"a folder of the collection, with one that is inside", catalog.Doubts{Paths: []string{"a"}}, "3 files, 3 unsure"},
		{"a folder below it", catalog.Doubts{Paths: []string{"a/deep"}}, "1 files, 1 unsure"},
		{"one file", catalog.Doubts{Paths: []string{"a/one"}}, "1 files, 1 unsure"},
		{"both folders with the same content", catalog.Doubts{Paths: []string{"a/same", "b"}}, "2 files, 2 unsure"},
		{"what the catalog does not have", catalog.Doubts{Paths: []string{"c", "a/three", "a/deep/none/at/all"}}, "0 files, 0 unsure"},
	} {
		l.wantOnly(tt.when, 1, tt.d, tt.want)
	}
	// After a recovery, until a scan has found the folders.
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(t.Context()) }))
	l.wantOnly("after a recovery", 1, catalog.Doubts{}, "5 files, 5 unsure")
	l.must(l.SetSeen(t.Context(), []int64{sources["b"], sources["a/inside"]}))
	l.wantOnly("a was not seen", 1, catalog.Doubts{}, "2 files, 2 unsure")
}
