package scan

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// patterns replaces the patterns of names.
func (r *rig) patterns(list ...string) {
	r.t.Helper()
	_, err := r.collections.SetPatterns(r.t.Context(), append([]string{}, list...))
	r.must(err)
}

// disk describes every file in the storage folder with its content and time, to show that
// nothing there has changed.
func (r *rig) disk() map[string]string {
	r.t.Helper()
	all := map[string]string{}
	r.must(filepath.WalkDir(r.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		info, err2 := d.Info()
		if err == nil && err2 == nil {
			all[path] = string(content) + " " + info.ModTime().String() + " " + info.Mode().String()
		}
		return err
	}))
	return all
}

func amounts(s Status) map[string]catalog.Amount {
	if s.Counted == nil {
		return nil
	}
	all := map[string]catalog.Amount{}
	for _, p := range s.Counted.Patterns {
		all[p.Pattern] = p.Amount
	}
	return all
}

// A scan records nothing that a pattern matches, and counts it everywhere except in the
// folders that are left out on purpose.
func TestPatternsInAScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/keep=k", "a/x.tmp=tmp", "a/node_modules/m=mm", "a/sub/node_modules/deep/d=ddd", "a/sub/node_modules/n.tmp=n",
			"b/y.tmp=yy", "b/node_modules/z=z", "out/q.tmp=qqqq", "out/node_modules/w=w", "out/in/node_modules/v=v")
		_, err := r.collections.SetExclusions(r.t.Context(), []string{r.root + "/out"})
		r.must(err)
		r.source("in", "out/in")
		if s := r.now(); s.Counted != nil {
			t.Errorf("before the first scan, the count is %+v", s.Counted)
		}
		s := r.scan()
		r.wantProblems(s)
		r.want("a/keep=present")
		if got := r.files("in"); len(got) != 0 {
			t.Errorf("the collection in has %v", got)
		}
		want := map[string]catalog.Amount{
			// In a folder that a pattern leaves out, everything counts for it, also a.tmp.
			"node_modules/": {Files: 5, Bytes: 8},
			".cache/":       {}, ".Trash*/": {}, "Thumbs.db": {}, ".DS_Store": {},
			"*.tmp": {Files: 2, Bytes: 5},
		}
		if got := amounts(s); !maps.Equal(got, want) || !s.Counted.At.Equal(*s.StartedAt) {
			t.Errorf("counted %v at %v, want %v at %v", got, s.Counted, want, s.StartedAt)
		}
		if order := s.Counted.Patterns; order[0].Pattern != "node_modules/" || order[5].Pattern != ".DS_Store" {
			t.Errorf("the order is %+v", order)
		}
		// The folders still have everything, for the suggestions.
		if got := r.totals("", "a", "b"); got != "a=5/10 b=2/3" {
			t.Errorf("the totals are %s", got)
		}

		// What a pattern does not match any more is found as new.
		before := r.disk()
		r.patterns("*.tmp")
		if s := r.now(); !maps.Equal(amounts(s), want) {
			t.Errorf("the count has changed before a scan: %v", amounts(s))
		}
		s = r.scan()
		r.wantChanges(s, catalog.Changes{New: 3})
		r.want("a/keep=present", "a/node_modules/m=present", "a/sub/node_modules/deep/d=present")
		if got := r.files("in"); !maps.Equal(got, map[string]string{"out/in/node_modules/v": "present"}) {
			t.Errorf("the collection in has %v", got)
		}
		if got := amounts(s); !maps.Equal(got, map[string]catalog.Amount{"*.tmp": {Files: 3, Bytes: 6}}) {
			t.Errorf("counted %v", got)
		}

		// What a new pattern matches leaves the collection. What a tape has stays, as a file
		// that is not in the collection any more.
		r.archive("a/node_modules/m")
		r.patterns("*.tmp", "node_modules/", "keep")
		r.want("a/keep=present", "a/node_modules/m=present", "a/sub/node_modules/deep/d=present")
		s = r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{})
		r.want("a/node_modules/m=left")
		if n := r.waiting(); n != 0 {
			t.Errorf("%d files wait", n)
		}
		if after := r.disk(); !maps.Equal(after, before) {
			t.Errorf("the NAS has changed:\n%v\nbefore:\n%v", after, before)
		}

		// And it comes back when the pattern is gone.
		r.patterns()
		r.wantChanges(r.scan(), catalog.Changes{New: 5, Returned: 1}) // with out/in/node_modules/v
		r.want("a/keep=present", "a/x.tmp=present", "a/node_modules/m=present", "a/sub/node_modules/deep/d=present", "a/sub/node_modules/n.tmp=present")
		if n := r.waiting(); n != 4 {
			t.Errorf("%d files wait, want those that the tape does not have", n)
		}
		if s := r.now(); s.Counted == nil || len(s.Counted.Patterns) != 0 {
			t.Errorf("without patterns, the count is %+v", s.Counted)
		}
	})
}

// A folder that the catalog has, and that is not there any more, is not missing when a new
// pattern matches it: it leaves the collection.
func TestAPatternForAFolderThatIsGone(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.patterns()
		r.write("a/keep=k", "a/cache/x=one", "a/cache/y=two")
		r.scan()
		r.archive("a/cache/x")
		r.remove("a/cache")
		r.patterns("cache/")
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{})
		r.want("a/keep=present", "a/cache/x=left")
	})
}

// The count of the last scan that has one stays: after a restart, and after a scan that
// was cancelled.
func TestTheCountStays(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1/x=one", "a/2/y.tmp=two", "a/3/z=three")
		first := r.scan().Counted
		if first == nil || !slices.ContainsFunc(first.Patterns, func(p LeftOut) bool { return p.Pattern == "*.tmp" && p.Files == 1 }) {
			t.Fatalf("counted %+v", first)
		}
		r.end()
		r.make()
		r.run()
		if got := r.now().Counted; got == nil || !got.At.Equal(first.At.Truncate(1e9)) || !slices.Equal(got.Patterns, first.Patterns) {
			t.Errorf("after a restart: %+v, want %+v", got, first)
		}

		release := r.hold("a/3")
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		_, err = r.Cancel(r.t.Context())
		r.must(err)
		release()
		settle()
		if s := r.now(); s.Result != Cancelled || s.Counted == nil || !slices.Equal(s.Counted.Patterns, first.Patterns) {
			t.Errorf("after a cancelled scan: %+v", s.Counted)
		}
		r.end()
		r.make()
		r.run()
		if got := r.now().Counted; got == nil || !slices.Equal(got.Patterns, first.Patterns) {
			t.Errorf("after a cancelled scan and a restart: %+v", got)
		}
	})
}

// A change of the patterns in the middle of a scan leads to another one, as a change of
// the folders does.
func TestAPatternThatChangesDuringTheScan(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/in/x=one", "a/z last/w.iso=four")
		changed := false
		r.nas.onList = func(path string) {
			if path == "a/z last" && !changed {
				changed = true
				r.patterns("*.iso")
			}
		}
		r.wantProblems(r.scan())
		r.want("a/in/x=present")
	})
}
