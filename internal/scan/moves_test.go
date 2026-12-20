package scan

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

func TestARenamedFolder(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/old/x=one", "a/old/deep/y=two", "a/old/deep/LICENSE=same", "a/old/LICENSE=same", "a/old/empty=", "a/old/deep/empty=", "a/stays=three")
		r.scan()
		r.archive("a/old/x", "a/old/deep/y", "a/old/deep/LICENSE", "a/old/LICENSE", "a/old/empty", "a/old/deep/empty", "a/stays")
		if n := r.waiting(); n != 0 {
			t.Fatalf("%d files wait", n)
		}
		r.rename("a/old", "a/new")
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{New: 6, Moved: 6})
		r.want("a/old/x=moved to a/new/x", "a/old/deep/y=moved to a/new/deep/y", "a/old/deep/LICENSE=moved to a/new/deep/LICENSE",
			"a/old/LICENSE=moved to a/new/LICENSE", "a/old/empty=moved to a/new/empty", "a/old/deep/empty=moved to a/new/deep/empty",
			"a/new/x=present", "a/new/deep/y=present", "a/new/deep/LICENSE=present", "a/new/LICENSE=present", "a/new/empty=present", "a/new/deep/empty=present", "a/stays=present")
		// Nothing has to be written again.
		if n := r.waiting(); n != 0 {
			t.Errorf("%d files wait for a tape, want none", n)
		}
		for _, path := range []string{"a/new/x", "a/new/deep/LICENSE"} {
			if f := r.file(path); len(f.Versions) != 1 || f.TapeStatus(false) != catalog.OnTape {
				t.Errorf("%s is %+v", path, f)
			}
		}

		// And back again.
		r.rename("a/new", "a/old")
		r.wantChanges(r.scan(), catalog.Changes{Returned: 6, Moved: 6})
		if got := r.files("all"); got["a/new/deep/y"] != "moved to a/old/deep/y" || got["a/old/deep/y"] != "present" {
			t.Errorf("the files are %v", got)
		}
		if n := r.waiting(); n != 0 {
			t.Errorf("%d files wait for a tape, want none", n)
		}
	})
}

// Each file has its own way to be no move, or to be one that is easy to miss.
func TestMoves(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(r *rig)
		want   []string
	}{
		"renamed": {func(r *rig) { r.rename("a/x", "a/new") },
			[]string{"a/x=moved to a/new", "a/new=present", "a/y=present", "a/z=present"}},
		"a copy whose original stays": {func(r *rig) { r.write("a/copy=one") },
			[]string{"a/x=present", "a/copy=present", "a/y=present", "a/z=present"}},
		"a copy and a rename": {func(r *rig) { r.write("a/b/x=one", "a/c/other=one"); r.remove("a/x") },
			[]string{"a/x=moved to a/b/x", "a/b/x=present", "a/c/other=present", "a/y=present", "a/z=present"}},
		"two names swapped": {func(r *rig) { r.rename("a/x", "a/t"); r.rename("a/z", "a/x"); r.rename("a/t", "a/z") },
			[]string{"a/x=present", "a/y=present", "a/z=present"}},
		"the name was used again": {func(r *rig) { r.rename("a/x", "a/new"); r.write("a/x=something else") },
			[]string{"a/x=present", "a/new=present", "a/y=present", "a/z=present"}},
		"renamed over another": {func(r *rig) { r.rename("a/x", "a/y") },
			[]string{"a/x=moved to a/y", "a/y=present", "a/z=present"}},
		"renamed and changed": {func(r *rig) { r.remove("a/x"); r.write("a/new=eno") },
			[]string{"a/x=deleted", "a/new=present", "a/y=present", "a/z=present"}},
		"deleted": {func(r *rig) { r.remove("a/x") },
			[]string{"a/x=deleted", "a/y=present", "a/z=present"}},
		"out of the collection": {func(r *rig) { r.mkdir("other"); r.rename("a/x", "other/x") },
			[]string{"a/x=deleted", "a/y=present", "a/z=present"}},
	} {
		t.Run(name, func(t *testing.T) {
			test(t, func(r *rig) {
				r.write("a/x=one", "a/y=other", "a/z=three")
				r.scan()
				c.change(r)
				r.wantProblems(r.scan())
				r.want(c.want...)
				if s := r.scan(); s.Changes != (catalog.Changes{}) {
					t.Errorf("the scan after that changed %+v", s.Changes)
				}
			})
		})
	}
}

// Equal files follow the others of their folder, also if another new folder has the
// same names and comes first.
func TestEqualFilesFollowTheirFolder(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/old/1=one", "a/old/2=two", "a/old/LICENSE=same", "a/stays=three")
		r.scan()
		r.rename("a/old", "a/new")
		r.write("a/copy/LICENSE=same")
		r.scan()
		if got := r.files("all")["a/old/LICENSE"]; got != "moved to a/new/LICENSE" {
			t.Errorf("the file is %s", got)
		}
	})
}

// Of three equal files, one is renamed and two are deleted.
func TestMoreOldPathsThanNewOnes(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/1=same", "a/2=same", "a/3=same", "a/stays=three")
		r.scan()
		r.rename("a/2", "a/sub2")
		r.remove("a/1", "a/3")
		r.wantChanges(r.scan(), catalog.Changes{New: 1, Moved: 1, Gone: 2})
		r.want("a/1=moved to a/sub2", "a/2=deleted", "a/3=deleted", "a/sub2=present", "a/stays=present")
	})
}

// Of two equal files, one is deleted. The other was there before, so nobody moved it.
func TestADuplicateIsNoMove(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one", "a/y=one", "a/z=two")
		r.scan()
		r.remove("a/x")
		r.wantChanges(r.scan(), catalog.Changes{Gone: 1})
		r.want("a/x=deleted", "a/y=present", "a/z=present")
	})
}

// The file is found again by the first scan that can look, although it was seen at
// its new path before its old folder could be read.
func TestAMoveOverTwoScans(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.write("a/x=one", "a/y=two", "b/z=three")
		r.scan()
		r.rename("a/x", "b/x")
		r.fault("a", fmt.Errorf("a cable is loose"))
		r.wantProblems(r.scan(), "/storage/a unreachable")
		r.want("a/x=present", "a/y=present", "b/z=present", "b/x=present")
		r.fault("a", nil)
		r.wantChanges(r.scan(), catalog.Changes{Moved: 1})
		r.want("a/x=moved to b/x", "a/y=present", "b/z=present", "b/x=present")
	})
}

func TestPair(t *testing.T) {
	t.Parallel()
	list := func(paths string) (all []catalog.Known) {
		folders := map[string]int64{}
		for i, p := range strings.Fields(paths) {
			if folders[parent(p)] == 0 {
				folders[parent(p)] = int64(len(folders) + 1)
			}
			all = append(all, catalog.Known{ID: int64(i + 1), Folder: folders[parent(p)], Path: p})
		}
		return all
	}
	for name, c := range map[string]struct {
		before, after string
		wentTo        map[int64]int64 // folders in the order in which the lists name them
		want, rest    string
	}{
		"the same name in another folder":     {"a/x a/y", "b/y b/x", nil, "a/x:b/x a/y:b/y", ""},
		"the longest common end":              {"a/p/L a/q/L", "b/q/L b/p/L", nil, "a/p/L:b/p/L a/q/L:b/q/L", ""},
		"where the others went wins":          {"a/L", "b/L c/L", map[int64]int64{1: 2}, "a/L:c/L", ""},
		"other names in the order of paths":   {"a/1 a/2", "a/4 a/3", nil, "a/1:a/3 a/2:a/4", ""},
		"more old than new":                   {"a/1 a/2 a/3", "b/2", nil, "a/2:b/2", "a/1 a/3"},
		"more new than old":                   {"a/2", "b/1 b/2 b/3", nil, "a/2:b/2", ""},
		"a file in the storage folder itself": {"x", "a/x a/y", nil, "x:a/x", ""},
	} {
		t.Run(name, func(t *testing.T) {
			before, after := list(c.before), list(c.after)
			for range 5 {
				pairs, rest := pair(before, after, c.wentTo)
				var got, left []string
				for _, p := range pairs {
					got = append(got, p[0].Path+":"+p[1].Path)
				}
				for _, f := range rest {
					left = append(left, f.Path)
				}
				slices.Sort(got)
				if strings.Join(got, " ") != c.want || strings.Join(left, " ") != c.rest {
					t.Fatalf("paired %v and left %v, want %s and %s", got, left, c.want, c.rest)
				}
				rand.Shuffle(len(before), func(i, j int) { before[i], before[j] = before[j], before[i] })
				rand.Shuffle(len(after), func(i, j int) { after[i], after[j] = after[j], after[i] })
			}
		})
	}
}

// A renamed folder can have very many equal files.
func TestPairIsNotQuadratic(t *testing.T) {
	t.Parallel()
	var before, after []catalog.Known
	for i := range 100_000 {
		before = append(before, catalog.Known{ID: int64(i), Folder: 1, Path: fmt.Sprintf("a/old/%d/empty", i)})
		after = append(after, catalog.Known{ID: int64(i), Folder: 2, Path: fmt.Sprintf("a/new/%d/empty", i)})
	}
	pairs, rest := pair(before, after, nil)
	if len(pairs) != len(before) || len(rest) != 0 {
		t.Fatalf("%d pairs, %d left", len(pairs), len(rest))
	}
	for _, p := range pairs {
		if p[0].ID != p[1].ID {
			t.Fatalf("%s became %s", p[0].Path, p[1].Path)
		}
	}
}
