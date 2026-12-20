package restoring

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// hash is that of a file in a tree, "-" if it is not there.
func hash(file string) string { return strings.Fields(file + " -")[0] }

// partOf returns the files of a part of snapshot i, as somebody finds them who compares the folders.
func partOf(all []taken, i int, only catalog.Only) map[string]string {
	none := map[string]string{}
	here, before, next := all[i].tree, none, none
	if i > 0 {
		before = all[i-1].tree
	}
	if i+1 < len(all) {
		next = all[i+1].tree
	}
	part := maps.Clone(here)
	maps.DeleteFunc(part, func(name, file string) bool {
		switch only {
		case catalog.OnlyNew:
			return before[name] != ""
		case catalog.OnlyChanged:
			return before[name] == "" || hash(before[name]) == hash(file)
		case catalog.OnlyDeleted:
			return next[name] != ""
		case catalog.OnlyReplaced:
			return next[name] == "" || hash(next[name]) == hash(file)
		}
		return false
	})
	return part
}

// What a snapshot has deleted is found without a name, and only that comes back, as it was before.
// So does what it has changed, and what the one before had added.
func TestAPartOfASnapshot(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		c, all := r.versions()
		r.scan()
		r.insert(c.tape)
		for i := range all {
			for _, only := range []catalog.Only{catalog.OnlyNew, catalog.OnlyChanged, catalog.OnlyDeleted, catalog.OnlyReplaced} {
				what, params := fmt.Sprintf("%s of snapshot %d", only, i+1), r.folderOf("d", all[i].at)
				params["folders"].([]object)[0]["only"] = only
				params["to"] = r.path("back")
				want := partOf(all, i, only)
				list, err := r.collections.Past(t.Context(), "d", collection.PastFilter{AsOf: all[i].at, Only: only, AtOnce: 200}, paging.Request{Limit: 10})
				if only.ByNext() && i+1 == len(all) {
					_, planned := r.engine.DryRun(t.Context(), r.spec(params))
					for _, err := range []error{err, planned} {
						if f, ok := errors.AsType[*fault.Error](err); !ok || f.Details["field"] != "only" || !strings.Contains(f.Message, "no snapshot after this one") {
							t.Errorf("%s: %v", what, err)
						}
					}
					continue
				}
				r.must(err)
				var found []string
				for _, e := range list.Items {
					found = append(found, e.File.File.File.Path)
					if then := all[i].tree[e.File.File.File.Path]; e.File.LeftOut || e.File.Same() != (hash(r.docs("d")[e.File.File.File.Path]) == hash(then)) {
						t.Errorf("%s: the list says of %s: left out %v, the same %v", what, e.File.Path, e.File.LeftOut, e.File.Same())
					}
				}
				if !list.Flat || list.Here.Files != int64(len(want)) || !slices.Equal(slices.Sorted(slices.Values(found)), slices.Sorted(maps.Keys(want))) {
					t.Errorf("%s: the list has %q, want %q", what, found, slices.Sorted(maps.Keys(want)))
				}
				if len(want) == 0 {
					if _, err := r.engine.DryRun(t.Context(), r.spec(params)); err == nil {
						t.Errorf("%s: nothing can come back", what)
					}
					continue
				}
				if p := r.plan(params); p.Files != list.Here.Files || p.Bytes != list.Here.Bytes || p.About || p.Title != "Restore "+partNames[only]+" d as of "+all[i].at.Format(time.DateOnly) {
					t.Errorf("%s: the plan is %+v, and the list has %+v", what, p, list.Here)
				}
				r.until(r.queue(params), job.Done)
				r.wantBack(what, "back", want)
			}
		}

		// The same file in several entries comes back once. If nobody can say how many are the same
		// without looking at each of them, the plan is about that much.
		part := func(folder string, only catalog.Only) object {
			return object{"collection": "d", "path": r.path(folder), "only": only}
		}
		old, main := r.known("d/notes/old.txt"), r.known("d/app/main.go")
		for what, one := range map[string]struct {
			params object
			files  int64
			about  bool
		}{
			"a file and its part":              {object{"folders": []object{part("d", catalog.OnlyDeleted)}, "files": []object{{"id": old.ID}}}, 2, false},
			"a file of another part":           {object{"folders": []object{part("d", catalog.OnlyDeleted)}, "files": []object{{"id": main.ID}}}, 3, false},
			"a part twice":                     {object{"folders": []object{part("d", catalog.OnlyDeleted), part("d/notes", catalog.OnlyDeleted)}}, 2, false},
			"a part and everything":            {object{"folders": []object{part("d", catalog.OnlyDeleted), part("d/notes", "")}}, 5, true},
			"two parts with the same files":    {object{"folders": []object{part("d", catalog.OnlyNew), part("d", catalog.OnlyDeleted)}}, 10, true},
			"parts of folders next to another": {object{"folders": []object{part("d/app", catalog.OnlyReplaced), part("d/notes", catalog.OnlyDeleted)}}, 4, false},
		} {
			one.params["as_of"], one.params["to"] = all[0].at, r.path("back")
			if p := r.plan(one.params); p.Files != one.files || p.About != one.about {
				t.Errorf("%s: the plan has %d files, about %v, want %d, %v", what, p.Files, p.About, one.files, one.about)
			} else if s := r.selectedPast(one.params); s.Amount != p.Amount || s.About != p.About || s.Unknown != 0 {
				t.Errorf("%s: the page says %+v, about %v, and the plan %+v", what, s.Amount, s.About, p.Amount)
			}
		}

		// What was not there then is in the selection, but nothing of it comes back.
		later := r.known("d/new/one.txt")
		s := r.selectedPast(object{"files": []object{{"id": later.ID}, {"id": 999_999}}, "folders": []object{part("none", "")}, "as_of": all[0].at})
		if len(s.Entries) != 1 || s.Files != 0 || s.Entries[0].File.ID != later.ID || s.Unknown != 2 {
			t.Errorf("a later file is %+v", s)
		}

		for what, params := range map[string]object{
			"no snapshot": {"folders": []object{part("d", catalog.OnlyDeleted)}},
			"no part":     {"folders": []object{part("d", "gone")}, "as_of": all[0].at},
			"left out":    {"folders": []object{part("d", catalog.OnlyLeftOut)}, "as_of": all[0].at},
		} {
			if _, err := r.engine.Queue(t.Context(), r.spec(params)); cmp.Or(err, errors.New("it is taken")).Error() == "it is taken" {
				t.Errorf("%s: it can be restored", what)
			}
		}
		r.must(os.RemoveAll(r.path("back")))
	})
}

// selectedPast is what a page says of the selection of a request, without its plan.
func (r *rig) selectedPast(params object) collection.Selected {
	r.t.Helper()
	var ask Request
	r.must(json.Unmarshal(r.spec(params).Params, &ask))
	snapshot, err := r.collections.SnapshotAt(r.t.Context(), ask.Selection(), *ask.AsOf)
	r.must(err)
	s, err := r.collections.SelectedPast(r.t.Context(), asOf(ask, snapshot.ID))
	r.must(err)
	return s
}
