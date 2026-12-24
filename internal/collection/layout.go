package collection

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Layout says which folder belonged to whom at one moment. All its paths are as the
// catalog has them.
type Layout struct {
	sources  []catalog.Source
	excluded []string
	patterns []pattern // of names; see patterns.go
	// index is where a path is in the two lists, because both can have thousands and pages ask
	// about each folder near the top. Whoever changes a list sets it to nil, and then at and
	// isExcluded look through the lists.
	index *layoutIndex
}

type layoutIndex struct {
	sources  map[string]int
	excluded map[string]bool
}

func newIndex(sources []catalog.Source, excluded []string) *layoutIndex {
	index := &layoutIndex{make(map[string]int, len(sources)), make(map[string]bool, len(excluded))}
	for i, s := range sources {
		index.sources[s.Path] = i
	}
	for _, path := range excluded {
		index.excluded[path] = true
	}
	return index
}

// isExcluded says whether exactly this folder is left out on purpose.
func (l *Layout) isExcluded(path string) bool {
	if l.index != nil {
		return l.index.excluded[path]
	}
	return slices.Contains(l.excluded, path)
}

func layoutIn(tx catalog.Tx) (Layout, error) {
	sources, err := tx.Sources()
	excluded, err2 := tx.Exclusions()
	texts, err3 := tx.Patterns()
	patterns := make([]pattern, len(texts))
	for i, text := range texts {
		patterns[i] = patternOf(text)
	}
	return Layout{sources, excluded, patterns, newIndex(sources, excluded)}, errors.Join(err, err2, err3)
}

// Layout returns the folders of all collections, for work that takes long and goes
// through many folders. They can change meanwhile, so store results with Owns.
func (c *Collections) Layout(ctx context.Context) (layout Layout, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		layout, err = layoutIn(catalog.In(ctx, q))
		return err
	})
	return layout, err
}

// Sources returns the folders of all collections, the oldest first.
func (l *Layout) Sources() []catalog.Source { return l.sources }

// Owner returns the folder of a collection to which the files directly in a folder
// belong.
func (l *Layout) Owner(folder string) (catalog.Source, bool) {
	if s := l.nearest(folder); s != nil {
		return *s, true
	}
	return catalog.Source{}, false
}

// LeftOut says whether the files directly in a folder are left out on purpose: no
// collection has them, because the nearest of the folders that count is an exclusion, or
// one that a pattern of names matches.
func (l *Layout) LeftOut(folder string) bool { return l.leftOutAt(folder) != "" }

// LeftOutBy returns the pattern of names that leaves out the files directly in a folder, or
// "" if none does: then they are in a collection, in none, or left out on purpose by an
// exclusion that is nearer.
func (l *Layout) LeftOutBy(folder string) string {
	if at := l.leftOutAt(folder); at != "" && !l.isExcluded(at) {
		return l.folderPattern(at)
	}
	return ""
}

// leftOutAt returns that exclusion or folder, or "".
func (l *Layout) leftOutAt(folder string) string {
	for path := folder; path != ""; path = path[:max(strings.LastIndexByte(path, '/'), 0)] {
		if f := l.at(path); f != nil && (path == folder || f.IncludeSubfolders) {
			return ""
		}
		if l.leavesOut(path) {
			return path
		}
	}
	return ""
}

// Excluded says whether a folder is inside one that is left out on purpose, or is one: no
// folder of a collection in between has it. Patterns of names do not count there.
func (l *Layout) Excluded(folder string) bool {
	for path := folder; path != ""; path = path[:max(strings.LastIndexByte(path, '/'), 0)] {
		if f := l.at(path); f != nil && (path == folder || f.IncludeSubfolders) {
			return false
		}
		if l.isExcluded(path) {
			return true
		}
	}
	return false
}

// leavesOut says whether a folder is left out on purpose, or by a pattern of names, unless
// a collection has it.
func (l *Layout) leavesOut(folder string) bool {
	return l.isExcluded(folder) || l.folderPattern(folder) != ""
}

// SameIn says whether a folder and everything inside it belong to the same
// collections in another Layout. Other patterns of names can change that anywhere.
func (l *Layout) SameIn(folder string, other *Layout) bool {
	if !slices.Equal(l.patterns, other.patterns) {
		return false
	}
	has := func(a, b *Layout) bool {
		for _, s := range a.sources {
			if s.Path != folder && !below(s.Path, folder) {
				continue
			}
			t := b.at(s.Path)
			if t == nil || s.ID != t.ID || s.Collection != t.Collection || s.IncludeSubfolders != t.IncludeSubfolders {
				return false
			}
		}
		for _, path := range a.excluded {
			if (path == folder || below(path, folder)) && !b.isExcluded(path) {
				return false
			}
		}
		return true
	}
	return has(l, other) && has(other, l)
}

// Owns makes the function for catalog.Batch.Belongs.
func Owns(collection int64) func(catalog.Tx) (catalog.Belongs, bool, error) {
	return func(tx catalog.Tx) (_ catalog.Belongs, later bool, err error) {
		layout, err := layoutIn(tx)
		if err != nil {
			return nil, false, err
		}
		rows, err := tx.Collections()
		if err != nil {
			return nil, false, err
		}
		items := itemsIn{tx: tx, collection: collection, known: map[string]pathLevel{}}
		for _, row := range rows {
			if row.ID == collection {
				settings, err := decode(Kind(row.Kind), row.Settings)
				if err != nil {
					return nil, false, err
				}
				items.depth, later = settings.Items().Depth, settings.newItemsLater()
			}
		}
		return func(folder, name string) (func() (string, error), error) {
			s := layout.nearest(folder)
			if s == nil || s.Collection != collection || layout.FileLeftOut(name) != "" {
				return nil, nil
			}
			return func() (string, error) { return items.of(s.Path, folder, name) }, nil
		}, later, nil
	}
}
