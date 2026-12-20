package scan

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// recovered does what the recovery of the catalog does: no scan has seen the folders since.
func (r *rig) recovered() {
	r.t.Helper()
	r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error { return q.SetAllFoldersUnseen(r.t.Context()) }))
}

// wantUnseen compares the folders whose files nobody has found since.
func (r *rig) wantUnseen(want ...string) {
	r.t.Helper()
	layout, err := r.collections.Layout(r.t.Context())
	r.must(err)
	var got []string
	for _, s := range layout.Sources() {
		if s.Unseen {
			got = append(got, s.Path)
		}
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("unseen are %q, want %q", got, want)
	}
}

// After a recovery, files that are not there count as deleted only if somebody says so, also if
// tapes have all of them. It does not matter how often a scan looks, and when they are back,
// nothing has happened.
func TestTheNASIsNotThereAfterARecovery(t *testing.T) {
	t.Parallel()
	names := []string{"a/1", "a/2", "a/3", "a/sub/4", "a/sub/5"}
	for name, c := range map[string]struct {
		lose  func(r *rig)
		says  string
		files int64
	}{
		"empty":       {func(r *rig) { r.remove("a/1", "a/2", "a/3", "a/sub") }, "/storage/a has no files, and the catalog that came back from the tapes has 5 more there. Tapes have all of them.", 5},
		"no folder":   {func(r *rig) { r.remove("a") }, "There is no folder /storage/a, ", 5},
		"most":        {func(r *rig) { r.remove("a/1", "a/2", "a/3") }, "Most of the files are not in /storage/a, and the catalog that came back from the tapes has 3 more there.", 3},
		"other files": {func(r *rig) { r.write("a/1=other", "a/2=other"); r.remove("a/3", "a/sub") }, "has 3 more there", 3},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				var made []string
				for _, n := range names {
					made = append(made, n+"="+strings.Repeat("x", len(n))+n)
				}
				r.write(made...)
				r.scan()
				r.archive(names...)
				r.recovered()
				c.lose(r)
				var s Status
				for range 3 {
					s = r.scan()
					r.wantProblems(s, "/storage/a mostly_gone")
					r.wantUnseen("a")
				}
				if len(s.Problems) == 0 {
					return
				}
				p := s.Problems[0]
				if !strings.Contains(p.Message, c.says) || p.Deletion == nil || p.Deletion.Files != c.files || p.Deletion.NotOnTape.Files != 0 {
					r.t.Errorf("the problem is %q with %+v", p.Message, p.Deletion)
				}
				for path, state := range r.files("all") {
					if state != "present" {
						r.t.Errorf("%s is %s", path, state)
					}
				}
				if name != "other files" {
					// The user says that the files were deleted.
					s = r.confirm(s)
					r.wantProblems(s)
					r.wantUnseen()
					if int64(s.Changes.Gone) != c.files || len(s.Emptied) != 1 {
						r.t.Errorf("%+v", s.Report)
					}
					return
				}
				r.write(made...)
				s = r.scan()
				r.wantProblems(s)
				r.wantUnseen()
				if r.waiting() != 0 {
					r.t.Errorf("%d files wait for a tape", r.waiting())
				}
			})
		})
	}
}

// If most files are there, the others count as deleted, as always. None of those that are there
// is read.
func TestTheNASIsThereAfterARecovery(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1=one", "a/2=two", "a/3=three")
		r.scan()
		r.recovered()
		r.opened()
		r.remove("a/3")
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{Gone: 1})
		r.wantUnseen()
		if got := r.opened(); len(got) != 0 {
			r.t.Errorf("the files %q were read", got)
		}
	})
}

// Each folder is judged on its own, and a share that is not mounted is no answer.
func TestSomeFoldersAreNotThereAfterARecovery(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("other", "b")
		r.source("shared", "c")
		r.mount("c", "server:/c", storage.Network)
		r.write("a/1=one", "b/2=two", "c/3=three")
		r.scan()
		r.archive("a/1")
		r.recovered()
		r.remove("a/1", "c/3")
		r.unmount("c")
		s := r.scan()
		r.wantProblems(s, "/storage/a mostly_gone", "/storage/c not_mounted")
		r.wantUnseen("a", "c")
		r.mount("c", "server:/c", storage.Network)
		r.write("a/1=one", "c/3=three")
		s = r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{})
		r.wantUnseen()
		// From now on, the usual rules count.
		r.remove("a/1")
		s = r.scan()
		r.wantProblems(s)
		r.wantEmptied(s, "/storage/a 1/3")
	})
}

// The share is mounted at another path. Whoever adds that folder gets the files as moved.
func TestAnotherPathAfterARecovery(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1=one", "a/2=twice", "a/3=three")
		r.scan()
		r.archive("a/1", "a/2", "a/3")
		r.recovered()
		r.mkdir("new")
		r.rename("a", "new/a")
		r.wantProblems(r.scan(), "/storage/a mostly_gone")
		r.source("all", "new/a")
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{New: 3, Moved: 3})
		r.wantUnseen()
		if r.waiting() != 0 {
			r.t.Errorf("%d files wait for a tape", r.waiting())
		}
	})
}

// A scan that was cancelled has seen nothing.
func TestACancelledScanAfterARecovery(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		for i := range 5 {
			r.write(fmt.Sprintf("a/%d=%d", i, i))
		}
		r.scan()
		r.recovered()
		r.nas.onList = r.once("a", func() {
			_, err := r.Cancel(r.t.Context())
			r.must(err)
		})
		if s := r.scan(); s.Result != Cancelled {
			r.t.Errorf("the scan ended %s", s.Result)
		}
		r.wantUnseen("a")
		r.scan()
		r.wantUnseen()
	})
}

// After the loss of the whole NAS, another one is mounted, which is empty. Each folder is judged
// on its own then, and as soon as files are there, they are the ones of the catalog.
func TestAnotherNASAfterARecovery(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("other", "b")
		r.mount("", "old:/", storage.Network)
		r.write("a/1=one", "a/2=two", "b/3=three")
		r.scan()
		r.archive("a/1", "a/2")
		r.recovered()
		r.mount("", "new:/", storage.Network)
		r.remove("a", "b")
		r.wantProblems(r.scan(), "/storage/a mostly_gone", "/storage/b mostly_gone")
		r.want("a/1=present", "a/2=present")
		r.write("a/1=one")
		r.wantProblems(r.scan(), "/storage/b mostly_gone")
		r.wantUnseen("b")
		r.want("a/1=present", "a/2=deleted")
		// One folder was seen, so another mount is a surprise again.
		r.mount("", "third:/", storage.Network)
		r.remove("a")
		s := r.scan()
		if len(s.Problems) != 1 || s.Problems[0].Reason != OtherMount {
			r.t.Errorf("the problems are %+v", s.Problems)
		}
	})
}
