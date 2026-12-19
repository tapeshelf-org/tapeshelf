package collection

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Layout says which folder belonged to whom at one moment. All its paths are as the
// catalog has them.
type Layout struct {
	sources  []catalog.Source
	excluded []string
}

func layoutIn(tx catalog.Tx) (Layout, error) {
	sources, err := tx.Sources()
	excluded, err2 := tx.Exclusions()
	return Layout{sources, excluded}, errors.Join(err, err2)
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
// collection has them, because the nearest of the folders that count is an exclusion.
func (l *Layout) LeftOut(folder string) bool { return l.leftOutAt(folder) != "" }

// leftOutAt returns that exclusion, or "".
func (l *Layout) leftOutAt(folder string) string {
	for path := folder; path != ""; path = path[:max(strings.LastIndexByte(path, '/'), 0)] {
		if f := l.at(path); f != nil && (path == folder || f.IncludeSubfolders) {
			return ""
		}
		if slices.Contains(l.excluded, path) {
			return path
		}
	}
	return ""
}

// SameIn says whether a folder and everything inside it belong to the same
// collections in another Layout.
func (l *Layout) SameIn(folder string, other *Layout) bool {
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
			if (path == folder || below(path, folder)) && !slices.Contains(b.excluded, path) {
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
		return func(folder string) (func(string) (string, error), error) {
			s := layout.nearest(folder)
			if s == nil || s.Collection != collection {
				return nil, nil
			}
			return func(name string) (string, error) { return items.of(s.Path, folder, name) }, nil
		}, later, nil
	}
}
