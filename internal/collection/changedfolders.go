package collection

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// ChangedFolders are the folders directly in another one that have something new or
// changed. They make a list of a million files short enough to look at.
type ChangedFolders struct {
	// Folders are the largest ones, at most maxChangedFolders. More is how many others
	// there are.
	Folders []ChangedFolder
	More    int
}

const maxChangedFolders = 50

// ChangedFolder is a folder with what is new or changed in it and in the folders below.
type ChangedFolder struct {
	Path       string // absolute
	Collection string // slug
	catalog.Amount
}

// ChangedFolders returns where the new and changed files of a filter are. Without a folder
// in it, the folders are those of the collections.
func (c *Collections) ChangedFolders(ctx context.Context, filter ChangeFilter) (result ChangedFolders, err error) {
	var folder string
	if filter.Folder != "" && path.Clean(filter.Folder) != c.folders.Root {
		if folder, err = c.folders.Relative(filter.Folder); err != nil {
			return result, err
		}
	}
	var all []ChangedFolder
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		exists := filter.Collection == ""
		for _, row := range s.rows {
			if filter.Collection != "" && row.Slug != filter.Collection {
				continue
			}
			exists = true
			folders, err := s.waitingFolders(row, folder)
			if err != nil {
				return err
			}
			for _, f := range folders {
				all = append(all, ChangedFolder{s.absolute(f.Path), row.Slug, catalog.Amount{Files: f.WaitingFiles, Bytes: f.WaitingBytes}})
			}
		}
		if !exists {
			return fault.New(fault.NotFound, "There is no collection %s.", filter.Collection)
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	slices.SortFunc(all, func(a, b ChangedFolder) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Path, b.Path), strings.Compare(a.Collection, b.Collection))
	})
	result.Folders = all[:min(len(all), maxChangedFolders)]
	result.More = len(all) - len(result.Folders)
	return result, nil
}

func (s *state) waitingFolders(row catalog.Collection, folder string) ([]catalog.Folder, error) {
	if folder != "" {
		return s.tx.WaitingFolders(row.ID, folder)
	}
	var folders []catalog.Folder
	for _, source := range s.sources {
		if source.Collection != row.ID {
			continue
		}
		totals, err := s.tx.FolderTotals(row.ID, source.Path)
		if err != nil {
			return nil, err
		}
		if totals.WaitingFiles > 0 {
			folders = append(folders, catalog.Folder{Path: source.Path, Totals: totals})
		}
	}
	return folders, nil
}
