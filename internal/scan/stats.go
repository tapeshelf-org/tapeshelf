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

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

const (
	// statsDepth is how far down a folder has statistics of its own: three levels are
	// /storage/home/ann/Downloads.
	statsDepth = 3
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
	to := s.at(top(folder, statsDepth))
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

// result adds each folder to those above it.
func (s *stats) result() []catalog.FolderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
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
		if p != "" {
			above := s.folders[parent(p)]
			above.Amount.Add(f.Amount)
			above.Newest = max(above.Newest, f.Newest)
			for i, a := range f.Ages {
				above.Ages[i].Add(a)
			}
			for i, a := range f.Sizes {
				above.Sizes[i].Add(a)
			}
			for kind, a := range f.Kinds {
				addKind(above.Kinds, kind, a)
			}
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

// storeStats replaces the statistics, except those of folders on a mount that was
// not listed this time.
func (r *run) storeStats(ctx context.Context) error {
	stats := r.stats.result()
	listed := map[string]bool{}
	for _, f := range stats {
		listed[f.Path] = true
	}
	old, err := r.Catalog.FolderStats(ctx)
	if err != nil {
		return err
	}
	var forget []string
	for _, f := range old {
		if p := r.placeOf(f.Path); !listed[f.Path] && p.read && !p.dead {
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
