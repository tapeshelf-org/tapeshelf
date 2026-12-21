package archiving

import (
	"os"
	"reflect"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestSnapshotsAfterAnEmptiedFolderReturns(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/one", 60_000)
		r.put("docs/sub/two", 70_000)
		r.docs(collection.SnapshotChanges{})
		tp := r.blank()
		r.insert(tp)
		first := r.takes()
		data := func() []tape.File {
			t.Helper()
			files := must(tp.Files())
			var kept []tape.File
			for _, f := range files {
				if !ontape.Own(f.Path) {
					kept = append(kept, f)
				}
			}
			return kept
		}
		original := data()
		if len(original) != 2 {
			t.Fatalf("initial data on tape: %+v", original)
		}

		// A share has lost its disk but still presents the same empty mount point.
		r.must(os.Rename(r.path("docs"), r.path(".away")))
		r.must(os.Mkdir(r.path("docs"), 0o755))
		r.scan()
		status := must(r.scanner.Status(t.Context()))
		if status.Result != scan.Complete || status.Changes.Gone != 2 || len(status.Emptied) != 1 || status.Emptied[0].Files != 2 {
			t.Fatalf("scan did not count the emptied folder as deleted: %+v", status)
		}
		r.finish(r.queueSnapshot())
		r.check(tp, first, map[string]string{})
		if got := data(); !reflect.DeepEqual(got, original) {
			t.Errorf("empty snapshot changed tape data: %+v, want %+v", got, original)
		}

		r.must(os.Remove(r.path("docs")))
		r.must(os.Rename(r.path(".away"), r.path("docs")))
		r.scan()
		r.finish(r.queueSnapshot())
		r.check(tp, first, map[string]string{}, first)
		all := r.snapshots()
		if len(all) != 3 {
			t.Fatalf("snapshots: %+v", all)
		}
		for i, want := range [][5]int64{{2, 2, 0, 0, 0}, {0, 0, 0, 2, 0}, {2, 2, 0, 0, 0}} {
			if got := counts(all[i]); got != want {
				t.Errorf("snapshot %d: counts %v, want %v", i+1, got, want)
			}
		}
		if all[1].Bytes != 0 || all[2].Bytes != 0 {
			t.Errorf("files written again: %+v", all)
		}
		if got := data(); !reflect.DeepEqual(got, original) {
			t.Errorf("returned files changed tape data: %+v, want %+v", got, original)
		}
		var recorded int
		r.must(r.catalog.Recorded(t.Context(), r.tapes()[0].Row, func(f catalog.Recorded) error {
			if f.Verified {
				recorded++
			}
			return nil
		}))
		if recorded != 2 {
			t.Errorf("catalog has %d verified tape files, want the original two", recorded)
		}
	})
}
