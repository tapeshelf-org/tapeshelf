package scan

import (
	"cmp"
	"context"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

const (
	// statsFolders limits the number of them. Each takes about 500 bytes in the
	// catalog.
	statsFolders = 20_000
	// kindsWhileAdding and kindsStored limit the different extensions of a folder.
	kindsWhileAdding = 200
	kindsStored      = 12
)

// stats collects what lies in the folders near the top. What is further down counts
// for the folder above it. It is safe for concurrent use.
type stats struct {
	now time.Time

	mu      sync.Mutex
	folders map[string]*catalog.FolderStats
}

func newStats(now time.Time) *stats {
	return &stats{now: now, folders: map[string]*catalog.FolderStats{}}
}

func noFiles(folder string) *catalog.FolderStats {
	return &catalog.FolderStats{Path: folder, FolderDetails: catalog.FolderDetails{Kinds: map[string]catalog.Amount{}}}
}

// add counts the files directly in a folder that was listed.
func (s *stats) add(folder string, entries []storage.Entry) (found catalog.Amount) {
	s.mu.Lock()
	defer s.mu.Unlock()
	to := s.at(top(folder, catalog.StatsDepth))
	for _, e := range entries {
		if e.Type != storage.File {
			continue
		}
		one := catalog.Amount{Files: 1, Bytes: e.Size}
		found.Add(one)
		age := s.now.Sub(e.ModTime)
		if age >= 0 {
			to.Newest = max(to.Newest, e.ModTime.Unix())
		}
		to.Ages[group(catalog.AgeLimits[:], age)].Add(one)
		to.Sizes[group(catalog.SizeLimits[:], e.Size)].Add(one)
		addKind(to.Kinds, extension(e.Name), one)
	}
	to.Amount.Add(found)
	return found
}

// group returns the number of the first limit that is larger than v.
func group[T cmp.Ordered](limits []T, v T) int {
	for i, limit := range limits {
		if v < limit {
			return i
		}
	}
	return len(limits)
}

// at needs s.mu.
func (s *stats) at(folder string) *catalog.FolderStats {
	for s.folders[folder] == nil && folder != "" && len(s.folders) >= statsFolders {
		folder = parent(folder)
	}
	if s.folders[folder] == nil {
		s.folders[folder] = noFiles(folder)
	}
	return s.folders[folder]
}

func addKind(kinds map[string]catalog.Amount, kind string, a catalog.Amount) {
	if _, known := kinds[kind]; !known && len(kinds) >= kindsWhileAdding {
		kind = ""
	}
	sum := kinds[kind]
	sum.Add(a)
	kinds[kind] = sum
}

// extension returns what looks like one, in lower case.
func extension(name string) string {
	e := strings.ToLower(path.Ext(name))
	if len(e) < 2 || len(e) > 10 || len(e) == len(name) {
		return ""
	}
	for _, c := range []byte(e[1:]) {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return e
}

// top returns the first levels of a path.
func top(folder string, levels int) string {
	for i := range len(folder) {
		if folder[i] == '/' {
			if levels--; levels == 0 {
				return folder[:i]
			}
		}
	}
	return folder
}

// add adds the numbers of another folder.
func add(to, f *catalog.FolderStats) {
	to.Amount.Add(f.Amount)
	to.Newest = max(to.Newest, f.Newest)
	for i, a := range f.Ages {
		to.Ages[i].Add(a)
	}
	for i, a := range f.Sizes {
		to.Sizes[i].Add(a)
	}
	for kind, a := range f.Kinds {
		addKind(to.Kinds, kind, a)
	}
}

// listed has what was listed on all places. A folder far down counts for one above it, which can
// be on another place.
func (r *run) listed() *stats {
	all := newStats(r.started)
	for _, p := range r.places {
		for _, folder := range slices.Sorted(maps.Keys(p.stats.folders)) {
			add(all.at(folder), p.stats.folders[folder])
		}
	}
	return all
}

// result adds each folder to those above it. kept are the folders of which the numbers of an
// earlier scan stay. They are in the sums of the others and not in the result.
func (s *stats) result(kept map[string]catalog.FolderStats) []catalog.FolderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, f := range kept {
		s.folders[p] = &f
	}
	for _, p := range slices.Collect(maps.Keys(s.folders)) {
		// The folder above can be on a mount that nobody listed.
		for p != "" {
			if p = parent(p); s.folders[p] == nil {
				s.folders[p] = noFiles(p)
			}
		}
	}
	// What is below a folder comes after it in the order of the bytes.
	var all []catalog.FolderStats
	for _, p := range slices.Backward(slices.Sorted(maps.Keys(s.folders))) {
		f := s.folders[p]
		if _, whole := kept[parent(p)]; p != "" && !whole {
			add(s.folders[parent(p)], f)
		}
		if _, old := kept[p]; old {
			continue
		}
		stored := *f
		stored.Kinds = largest(f.Kinds)
		all = append(all, stored)
	}
	return all
}

// largest keeps the kinds with the most bytes and adds up the others.
func largest(kinds map[string]catalog.Amount) map[string]catalog.Amount {
	names := slices.SortedFunc(maps.Keys(kinds), func(a, b string) int {
		return cmp.Or(cmp.Compare(kinds[b].Bytes, kinds[a].Bytes), strings.Compare(a, b))
	})
	kept := map[string]catalog.Amount{}
	for i, name := range names {
		kind := name
		if i >= kindsStored {
			kind = ""
		}
		sum := kept[kind]
		sum.Add(kinds[name])
		kept[kind] = sum
	}
	return kept
}

// storeStats replaces the statistics, except those of what could not be read or was not listed
// this time. What the scan skips on purpose has none.
func (r *run) storeStats(ctx context.Context) error {
	old, err := r.Catalog.FolderStats(ctx)
	if err != nil {
		return err
	}
	now := r.listed()
	kept := r.keptStats(old, now)
	stats := now.result(kept)
	listed := map[string]bool{}
	for _, f := range stats {
		listed[f.Path] = true
	}
	var forget []string
	for _, f := range old {
		if _, stays := kept[f.Path]; !stays && !listed[f.Path] {
			forget = append(forget, f.Path)
		}
	}
	for part := range slices.Chunk(stats, batchSize) {
		if err := r.Catalog.SetFolderStats(ctx, r.id, part, nil); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(forget, batchSize) {
		if err := r.Catalog.SetFolderStats(ctx, r.id, nil, part); err != nil {
			return err
		}
	}
	return nil
}

// keptStats returns those of the old statistics that stay. If a mount stopped answering in the
// middle, they are better than what was listed before that, which is dropped from now.
func (r *run) keptStats(old []catalog.FolderStats, now *stats) map[string]catalog.FolderStats {
	unread := map[string]*place{} // with numbers that can stay
	for _, f := range old {
		p := r.placeOf(f.Path)
		why, failed := r.notRead[f.Path]
		if failed && why != storage.NotThere || f.Path == p.Path && !p.read {
			unread[f.Path] = p
		}
	}
	// What is mounted below such a folder was read on its own.
	stays := func(path string) bool {
		p := r.placeOf(path)
		for ; ; path = parent(path) {
			if unread[path] == p {
				return true
			}
			if path == p.Path || path == "" {
				return false
			}
		}
	}
	maps.DeleteFunc(now.folders, func(path string, _ *catalog.FolderStats) bool { return stays(path) })
	kept := map[string]catalog.FolderStats{}
	for _, f := range old {
		p := r.placeOf(f.Path)
		if !r.layout.Skipped(f.Path) && (stays(f.Path) || now.folders[f.Path] == nil && (!p.read || p.dead)) {
			kept[f.Path] = f
		}
	}
	return kept
}
