package relay

import (
	"cmp"
	"context"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file keeps a promise of docs/tape-format.md: of two numbers with the same path, the larger one is
// newer. Whoever has only the tape relies on that.
//
// The versions of a file do not come in the order of their age. The NAS has only the newest one and is asked
// before the other tapes, and a move reads an older copy of a volume after the volume itself. So the catalog
// says how old each version is, and a number stays free for each older one that can still come: from an old
// tape that is read later, or because the new tape lacks it and somebody can add it one day.

// versions is what the catalog knows about the files with several versions that matter for the new tape.
type versions struct {
	old, made int64 // the tapes in the table; made is 0 as long as nothing is on the new one
	of        map[int64]catalog.OneOfSeveral
	on        map[int64]map[place]int64 // for each tape, what is where
	// coming is what can still come besides what gets its name now, and lacks what the new tape
	// lacks since an earlier round.
	coming, lacks []catalog.OneOfSeveral
}

// place is where something is on a tape. An empty file has only a path.
type place struct {
	tape.Position
	empty string
}

func placeOn(f tape.File) place {
	if f.Size == 0 {
		return place{empty: ontape.Original(f.Path)}
	}
	return place{Position: f.Position}
}

func (w *Work) versions(ctx context.Context) (*versions, error) {
	tapes, err := w.Library.Tapes(ctx)
	if err != nil {
		return nil, StoreError{err}
	}
	number := func(id string) library.Tape {
		i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == id })
		if i < 0 {
			return library.Tape{}
		}
		return tapes[i]
	}
	k := &versions{old: number(w.From).Row, made: w.State.Row, of: map[int64]catalog.OneOfSeveral{}, on: map[int64]map[place]int64{}}
	rows, beside := []int64{k.old, k.made}, map[int64][]int64{}
	var later []int64
	if w.Joins != nil {
		for _, id := range w.Joins.Later {
			t := number(id)
			later = append(later, t.Row)
			for _, one := range library.Beside(tapes, t) {
				beside[t.Row] = append(beside[t.Row], one.Row)
			}
			rows = append(append(rows, t.Row), beside[t.Row]...)
		}
	}
	slices.Sort(rows)
	all, err := w.Catalog.SeveralVersions(ctx, slices.Compact(rows)...)
	if err != nil {
		return nil, StoreError{err}
	}
	by := map[int64][]catalog.OneOfSeveral{}
	for _, f := range all {
		k.of[f.ID] = f
		by[f.Tape] = append(by[f.Tape], f)
		if f.Lacks {
			continue
		}
		if k.on[f.Tape] == nil {
			k.on[f.Tape] = map[place]int64{}
		}
		at := place{Position: tape.Position{Partition: f.Partition, Block: f.Block}}
		if f.Partition == "" {
			at = place{empty: nameOf(f)}
		}
		k.on[f.Tape][at] = f.ID
	}
	lacksOf := func(row int64) (lacks []catalog.OneOfSeveral) {
		for _, f := range by[row] {
			if f.Lacks {
				lacks = append(lacks, f)
			}
		}
		return lacks
	}
	k.coming = lacksOf(k.old)
	if k.made != k.old {
		k.lacks = lacksOf(k.made)
	}
	for _, row := range later {
		// A round brings everything on its tape, and what only the tapes beside it have.
		comes, known := by[row], map[catalog.ContentOnTape]bool{}
		for _, f := range comes {
			known[f.Content()] = true
		}
		for _, other := range beside[row] {
			for _, f := range by[other] {
				if !known[f.Content()] {
					known[f.Content()], comes = true, append(comes, f)
				}
			}
		}
		k.coming = append(k.coming, comes...)
	}
	return k, nil
}

// nameOf is the path that a file has on a tape if it is the first one with it.
func nameOf(f catalog.OneOfSeveral) string {
	if f.Part {
		return ontape.PartOf(f.Path, f.PartOffset)
	}
	return f.Path
}

// unnamed is a file that needs a name on the new tape.
type unnamed struct {
	path  string  // the name that it would have as the first one with its path
	empty bool    //
	ids   []int64 // in the catalog; nothing if that does not know the file
}

// age is the number of the version, and 0 if there is only one or nobody knows it.
func (k *versions) age(f unnamed) (n int64) {
	for _, id := range f.ids {
		n = max(n, k.of[id].N)
	}
	return n
}

// namesFor chooses names for files that go on a tape. With once, there is only one empty file for each path,
// because the catalog has it only once.
func (w *Work) namesFor(ctx context.Context, v view, k *versions, files []unnamed, once bool) ([]string, error) {
	names, err := namesOn(ctx, v)
	if err != nil {
		return nil, err
	}
	there, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	n := &numbers{naming: names, k: k, files: files, names: make([]string, len(files)), paths: map[string]*versionsOf{}, empty: map[string]string{}, once: once}
	mine := map[int64]bool{}
	same := map[catalog.ContentOnTape]bool{}
	for _, f := range files {
		if k.age(f) == 0 {
			continue
		}
		n.paths[f.path] = &versionsOf{}
		for _, id := range f.ids {
			mine[id], same[k.of[id].Content()] = true, true
		}
	}
	for i, f := range files {
		if of := n.paths[f.path]; of != nil {
			of.files = append(of.files, i)
		}
	}
	for _, f := range there {
		if ontape.Own(f.Path) {
			continue
		}
		file, number := ontape.Version(f.Path)
		if f.Size == 0 {
			n.empty[file] = f.Path
		}
		if of := n.paths[file]; of != nil {
			// Nobody knows how old a file is that is not in the catalog. Its name is in use.
			if id, ok := k.on[k.made][placeOn(f)]; ok {
				of.there = append(of.there, aged{number, k.of[id].N})
				same[k.of[id].Content()] = true
			}
		}
	}
	for _, f := range k.coming {
		if of := n.paths[nameOf(f)]; of != nil && !mine[f.ID] {
			of.coming = append(of.coming, f.N)
			same[f.Content()] = true
		}
	}
	for _, f := range k.lacks {
		if of := n.paths[nameOf(f)]; of != nil && !mine[f.ID] && !same[f.Content()] {
			of.coming = append(of.coming, f.N)
		}
	}
	for i, f := range files {
		switch of := n.paths[f.path]; {
		case n.names[i] != "":
		case pack.IsName(path.Base(f.path)):
			n.names[i] = names.Pack(strings.TrimPrefix(path.Dir(f.path), "."))
		case of == nil:
			n.names[i] = n.name(f, func() string { return names.File(f.path) })
		case !n.number(f.path, of):
			w.Log.WarnContext(ctx, "an older version of a file gets a larger number than a newer one that was on the tape already", "job", w.Run.ID, "tape", w.State.Tape)
		}
	}
	return n.names, nil
}

// numbers is one call of namesFor.
type numbers struct {
	naming
	k     *versions
	files []unnamed
	names []string // of files
	paths map[string]*versionsOf
	empty map[string]string // the names of the empty files, by their paths
	once  bool
}

// versionsOf is everything with one path of which there were several versions.
type versionsOf struct {
	files  []int   // that need a name
	there  []aged  // on the tape
	coming []int64 // the ages of those that can still come
}

type aged struct {
	number int
	age    int64
}

func (n *numbers) name(f unnamed, choose func() string) string {
	if !f.empty || !n.once {
		return choose()
	}
	if n.empty[f.path] == "" {
		n.empty[f.path] = choose()
	}
	return n.empty[f.path]
}

// number gives all files with a path their names, each between the older and the newer ones. kept is false if
// one of them has no number there. It gets the next one after all others then.
func (n *numbers) number(file string, of *versionsOf) (kept bool) {
	type one struct {
		age int64
		i   int // in files, or -1 for one that can still come
	}
	var all []one
	for _, age := range of.coming {
		all = append(all, one{age, -1})
	}
	for _, i := range of.files {
		all = append(all, one{cmp.Or(n.k.age(n.files[i]), math.MaxInt64), i})
	}
	slices.SortStableFunc(all, func(a, b one) int { return cmp.Compare(a.age, b.age) })
	last, kept := 0, true
	for _, f := range all {
		from, to, end := last, math.MaxInt, last
		for _, t := range of.there {
			if end = max(end, t.number); t.age <= f.age {
				from = max(from, t.number)
			} else {
				to = min(to, t.number)
			}
		}
		number := n.Next(file, from)
		if number > to {
			if f.i < 0 {
				continue
			}
			kept, number = false, n.Next(file, end)
		}
		choose := func() string {
			name, _ := n.After(file, number-1)
			last = number
			return name
		}
		if f.i < 0 {
			choose()
		} else {
			n.names[f.i] = n.name(n.files[f.i], choose)
		}
	}
	return kept
}

// OrderVersions gives the files in the folder that are versions of the same one their names in the order of
// their age. It is for a new tape that takes the place of the one From. Call it when everything is there.
func (w *Work) OrderVersions(ctx context.Context) error {
	k, err := w.versions(ctx)
	if err != nil {
		return err
	}
	others, some := newFolder(""), []unnamed{}
	for _, f := range w.Files.Files {
		if one := unnamedOf(f); k.age(one) > 0 {
			some = append(some, one)
		} else {
			others.add(f)
		}
	}
	if len(some) == 0 {
		return nil
	}
	names, err := w.namesFor(ctx, onTape{others}, k, some, false)
	if err != nil {
		return err
	}
	return w.Files.rename(func(f *File) string {
		if others.named[f.Name] == f {
			return f.Name
		}
		name := names[0]
		names = names[1:]
		return name
	})
}

func unnamedOf(f *File) unnamed {
	return unnamed{path: ontape.Original(f.Name), empty: f.Size == 0, ids: f.IDs}
}

// nameFolder gives everything in the folder the names on a tape that has files already.
func (w *Work) nameFolder(ctx context.Context, v tape.Volume) error {
	k, err := w.versions(ctx)
	if err != nil {
		return err
	}
	all := make([]unnamed, len(w.Files.Files))
	for i, f := range w.Files.Files {
		all[i] = unnamedOf(f)
	}
	names, err := w.namesFor(ctx, v, k, all, w.Joins != nil)
	if err != nil {
		return err
	}
	return w.Files.rename(func(*File) string {
		name := names[0]
		names = names[1:]
		return name
	})
}
