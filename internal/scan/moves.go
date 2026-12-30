package scan

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// missingSizes returns the sizes of the missing files that a tape or a reader knows,
// sorted. A new file can be one of them only if it is as large.
func (r *run) missingSizes(ctx context.Context) ([]int64, error) {
	var sizes []int64
	for _, region := range r.allRegions() {
		for ids := range slices.Chunk(region.missing, pageSize) {
			files, err := r.Catalog.KnownByID(ctx, ids)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if f.Content != 0 {
					sizes = append(sizes, f.Size)
				}
			}
		}
	}
	slices.Sort(sizes)
	return slices.Compact(sizes), nil
}

// settle records which of the missing files were moved and which are gone.
func (r *run) settle(ctx context.Context) error {
	for _, region := range r.allRegions() {
		if err := r.lookAgain(ctx, region); err != nil {
			return err
		}
	}
	// Only now, because a share that was unmounted a moment ago looks like a folder
	// without files.
	if err := r.samePlaces(ctx); err != nil {
		return err
	}
	var missing []int64
	var emptied []*region
	for _, region := range r.allRegions() {
		missing = append(missing, region.missing...)
		if (region.emptied || region.place.again) && len(region.missing) > 0 {
			slices.Sort(region.missing)
			emptied = append(emptied, region)
		}
	}
	slices.Sort(missing)
	m := matcher{run: r, missing: missing, emptied: emptied, writer: newWriter(r.Scanner, r.id), votes: map[[2]int64]int64{}, seen: map[int64]bool{}}
	if err := m.match(ctx); err != nil {
		return err
	}
	// Only now it is known which of these files are somewhere else.
	for _, region := range emptied {
		slices.Sort(region.held)
		if err := r.decide(ctx, region, m.writer); err != nil {
			return err
		}
	}
	return nil
}

// lookAgain keeps only the files that are certainly not there. Reading can have taken
// hours since the folders were listed, and a list of names is not exact while files
// are renamed.
func (r *run) lookAgain(ctx context.Context, region *region) error {
	certain, back := region.missing[:0], false
	for ids := range slices.Chunk(region.missing, pageSize) {
		files, err := r.Catalog.KnownByID(ctx, ids)
		if err != nil {
			return err
		}
		folders := map[int64][]catalog.Known{}
		for _, f := range files {
			folders[f.Folder] = append(folders[f.Folder], f)
		}
		for _, folder := range folders {
			path := parent(folder[0].Path)
			names := make([]string, len(folder))
			for i, f := range folder {
				names[i] = f.Path[strings.LastIndexByte(f.Path, '/')+1:]
			}
			missing, err := r.Files.Missing(ctx, region.place.Place, path, names)
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if why := storage.Why(err); why != storage.NoTrouble {
				region.broken = true
				reason, message := explain(r.absolute(path), why)
				region.place.problems.add(r.absolute(path), reason, message)
				if why == storage.NoAnswer {
					region.place.dead = true
					region.missing = nil
					return nil
				}
				continue
			}
			for i, f := range folder {
				if missing[i] {
					certain = append(certain, f.ID)
				} else {
					back = true
				}
			}
		}
	}
	region.missing = certain
	if region.emptied && (back || region.broken) {
		// It was not empty after all, so it looks as if a share has just come back.
		region.missing = nil
		if !region.broken {
			region.broken = true
			shown := r.absolute(region.at())
			region.place.problems.add(shown, Changed, "The files in "+shown+" were gone and are coming back. The next scan looks again.")
		}
	}
	return nil
}

// samePlaces forgets what is missing on mounts that are not the ones with which the
// scan began.
func (r *run) samePlaces(ctx context.Context) error {
	now, err := r.Files.Places(ctx)
	if err != nil {
		return err
	}
	same := func(p *place) bool {
		for _, n := range now {
			// Something new is mounted on it and hides the files there.
			if !r.isPlace(n.Path) && r.placeOf(n.Path) == p {
				return false
			}
		}
		return slices.ContainsFunc(now, func(n storage.Place) bool { return n.Path == p.Path && n.ID == p.ID && n.Identity == p.Identity })
	}
	reported := map[*place]bool{}
	for _, region := range r.allRegions() {
		p := region.place
		if p.skip || same(p) && !p.dead {
			continue
		}
		region.missing, region.broken = nil, true
		if !p.dead && !reported[p] {
			reported[p] = true
			p.problems.add(r.absolute(p.Path), Changed, "Something was mounted or unmounted at "+r.absolute(p.Path)+" during the scan. The next scan looks again.")
		}
	}
	return nil
}

// matcher finds the new path of each missing file.
//
// One content can have several old and several new paths: duplicates, or the empty
// files of a folder that was renamed. Every new path belongs to one old path at most,
// and an old path without a new one is gone. Contents with one old and one new path
// come first, and each is a vote for the renaming of its folder. Then pair decides
// about the others.
type matcher struct {
	*run
	missing []int64 // sorted
	emptied []*region
	writer  *writer
	votes   map[[2]int64]int64 // by the old and the new folder
	// seen are contents that several missing files have. They are judged together.
	seen   map[int64]bool
	unsure []int64 // contents with several paths
}

func (m *matcher) match(ctx context.Context) error {
	for ids := range slices.Chunk(m.missing, pageSize) {
		files, err := m.Catalog.KnownByID(ctx, ids)
		if err != nil {
			return err
		}
		slices.SortFunc(files, func(a, b catalog.Known) int { return cmp.Compare(a.ID, b.ID) })
		for _, f := range files {
			if !f.Present {
				continue // it was taken out of the collection meanwhile
			}
			if f.Content == 0 {
				if err := m.gone(ctx, []catalog.Known{f}); err != nil {
					return err
				}
				continue
			}
			if m.seen[f.Content] {
				continue
			}
			before, after, err := m.paths(ctx, f.Content)
			if err != nil {
				return err
			}
			if len(before) > 1 {
				for _, other := range before {
					m.seen[other.Content] = true
				}
			}
			switch {
			case len(before) == 1 && len(after) == 1:
				m.votes[[2]int64{before[0].Folder, after[0].Folder}]++
				err = m.moved(ctx, before[0], after[0])
			case len(after) == 0:
				err = m.gone(ctx, before)
			default:
				m.unsure = append(m.unsure, f.Content)
			}
			if err != nil {
				return err
			}
		}
	}
	wentTo := winners(m.votes)
	for _, content := range m.unsure {
		before, after, err := m.paths(ctx, content)
		if err != nil {
			return err
		}
		pairs, rest := pairAll(before, after, wentTo)
		for _, p := range pairs {
			if err := m.moved(ctx, p[0], p[1]); err != nil {
				return err
			}
		}
		if err := m.gone(ctx, rest); err != nil {
			return err
		}
	}
	return m.writer.flush(ctx)
}

// paths returns the missing files with a content, and the files that have got it
// since the folders of those were scanned completely, in all collections. A duplicate
// that was there before is not where a file was moved to.
func (m *matcher) paths(ctx context.Context, content int64) (before, after []catalog.Known, err error) {
	files, err := m.Catalog.WithContent(ctx, content)
	if err != nil {
		return nil, nil, err
	}
	since := int64(-1)
	for _, f := range files {
		if _, missing := slices.BinarySearch(m.missing, f.ID); !missing || !f.Present {
			continue
		}
		before = append(before, f)
		source, _ := m.layout.Owner(parent(f.Path))
		if scan := max(source.Scan, f.ChangedBy); since < 0 || scan < since {
			since = scan
		}
	}
	for _, f := range files {
		if _, missing := slices.BinarySearch(m.missing, f.ID); !missing && f.Present && f.ChangedBy > since {
			after = append(after, f)
		}
	}
	return before, after, nil
}

func (m *matcher) moved(ctx context.Context, from, to catalog.Known) error {
	m.update(func(*Status) { m.changed[from.Collection] = true }) // the other one is that of the batch
	return m.writer.found(ctx, to.Collection, catalog.Found{Path: to.Path, Size: to.Size, ModTime: to.ModTime(), MovedFrom: from.ID})
}

// gone records files as deleted, except those of which decide has to say it.
func (m *matcher) gone(ctx context.Context, files []catalog.Known) error {
	for _, f := range files {
		if region := heldBy(m.emptied, f.ID); region != nil {
			region.held = append(region.held, f.ID)
			continue
		}
		if err := m.writer.gone(ctx, f.Collection, f.ID); err != nil {
			return err
		}
	}
	return nil
}

// winners returns for each old folder the new one with the most votes.
func winners(votes map[[2]int64]int64) map[int64]int64 {
	wentTo := map[int64]int64{}
	for v, n := range votes {
		from, to := v[0], v[1]
		best, ok := wentTo[from]
		if most := votes[[2]int64{from, best}]; !ok || n > most || n == most && to < best {
			wentTo[from] = to
		}
	}
	return wentTo
}

// pairAll is pair for paths of several collections. A file goes to a new path in its
// own collection first.
func pairAll(before, after []catalog.Known, wentTo map[int64]int64) (pairs [][2]catalog.Known, rest []catalog.Known) {
	collections := map[int64][2][]catalog.Known{}
	for i, files := range [][]catalog.Known{before, after} {
		for _, f := range files {
			both := collections[f.Collection]
			both[i] = append(both[i], f)
			collections[f.Collection] = both
		}
	}
	taken := map[int64]bool{}
	for _, collection := range slices.Sorted(maps.Keys(collections)) {
		both := collections[collection]
		found, left := pair(both[0], both[1], wentTo)
		pairs, rest = append(pairs, found...), append(rest, left...)
		for _, p := range found {
			taken[p[1].ID] = true
		}
	}
	found, rest := pair(rest, slices.DeleteFunc(slices.Clone(after), func(f catalog.Known) bool { return taken[f.ID] }), wentTo)
	return append(pairs, found...), rest
}

// pair decides which old path of a content became which new one, and returns the old
// paths that are left over. wentTo is from winners. The result does not depend on the
// order of the arguments:
//
//  1. the same name in the folder to which most other files of the old folder went;
//  2. the longest common end of the path, so that a/x/LICENSE and a/y/LICENSE keep
//     their folders when a becomes b;
//  3. whatever is left, in the order of the paths.
//
// It takes one pass for each step and not a comparison of all pairs, because a folder
// can have 100,000 empty files.
func pair(before, after []catalog.Known, wentTo map[int64]int64) (pairs [][2]catalog.Known, rest []catalog.Known) {
	byPath := func(a, b catalog.Known) int { return strings.Compare(a.Path, b.Path) }
	before, after = slices.SortedFunc(slices.Values(before), byPath), slices.SortedFunc(slices.Values(after), byPath)

	// step pairs the paths with the same key, in their order. "" is no key.
	step := func(oldKey, newKey func(catalog.Known) string) {
		waiting := map[string][]int{}
		for i, f := range after {
			if key := newKey(f); key != "" {
				waiting[key] = append(waiting[key], i)
			}
		}
		taken := make([]bool, len(after))
		before = slices.DeleteFunc(before, func(f catalog.Known) bool {
			key := oldKey(f)
			if key == "" || len(waiting[key]) == 0 {
				return false
			}
			i := waiting[key][0]
			waiting[key] = waiting[key][1:]
			taken[i] = true
			pairs = append(pairs, [2]catalog.Known{f, after[i]})
			return true
		})
		i := -1
		after = slices.DeleteFunc(after, func(catalog.Known) bool { i++; return taken[i] })
	}

	inFolder := func(folder int64, f catalog.Known) string {
		return strconv.FormatInt(folder, 10) + "/" + end(f.Path, 1)
	}
	step(func(f catalog.Known) string {
		if folder, ok := wentTo[f.Folder]; ok {
			return inFolder(folder, f)
		}
		return ""
	}, func(f catalog.Known) string { return inFolder(f.Folder, f) })

	deepest := 0
	for _, f := range before {
		deepest = max(deepest, strings.Count(f.Path, "/")+1)
	}
	for names := deepest; names > 0 && len(before) > 0 && len(after) > 0; names-- {
		key := func(f catalog.Known) string { return end(f.Path, names) }
		step(key, key)
	}
	all := func(catalog.Known) string { return "any" }
	step(all, all)
	return pairs, before
}

// end returns the last names of a path, or "" if it has fewer.
func end(path string, names int) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			if names--; names == 0 {
				return path[i+1:]
			}
		}
	}
	if names == 1 {
		return path
	}
	return ""
}
