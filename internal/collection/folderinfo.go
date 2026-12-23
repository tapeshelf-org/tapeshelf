package collection

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// FolderInfo is what somebody should know about a folder before a collection gets it.
type FolderInfo struct {
	Path string // absolute
	// Name is one for a new collection with the folder, which no other collection has.
	Name      string
	MountKind storage.Kind
	// Amount is nil if no scan has seen the folder, or if it is too far down: below
	// catalog.StatsDepth only the folders of collections are counted one by one. Deep says
	// that it is there.
	Amount *catalog.Amount
	Deep   bool
	// Details are there only for a folder near the top that was scanned.
	Details   *catalog.FolderDetails
	ScannedAt *time.Time // the time of Details

	// Owner is the id of the collection that has the files directly in the folder, or "".
	// Of is the folder of that collection, which is Path itself or one above it.
	Owner, Of string
	// LeftOut is the folder that is left out on purpose and has this one in it, or is this
	// one, or "".
	LeftOut string
	// Inside are the ids of the other collections that have a folder somewhere in it. They
	// keep it.
	Inside []string
	// Refused says why a collection cannot have the folder, by the id of the collection. ""
	// is a new one. Those that can have it are missing.
	Refused map[string]string
}

// FolderInfo looks at a folder that somebody wants to add, and changes nothing. A folder
// that does not exist or cannot be opened is an error, as in AddFolder.
func (c *Collections) FolderInfo(ctx context.Context, folder NewFolder) (*FolderInfo, error) {
	paths, err := c.find(ctx, []NewFolder{folder})
	if err != nil {
		return nil, err
	}
	path := paths[0]
	kinds, err := c.folders.Kinds(ctx, paths)
	if err != nil {
		return nil, err
	}
	info := &FolderInfo{MountKind: kinds[0], Refused: map[string]string{}}
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		info.Path, info.Name = s.absolute(path), suggestedName("", []string{path}, s.names())
		for _, row := range append(s.rows, catalog.Collection{}) {
			if reason := s.fits(row, path, folder.IncludeSubfolders); reason != nil {
				info.Refused[row.Slug] = reason.Message
			}
		}
		var owner int64
		if f := s.nearest(path); f != nil {
			owner = f.Collection
			info.Owner, info.Of = s.row(owner).Slug, s.absolute(f.Path)
		} else if at := s.leftOutAt(path); at != "" {
			info.LeftOut = s.absolute(at)
		}
		for _, f := range s.sources {
			if slug := s.row(f.Collection).Slug; below(f.Path, path) && slug != info.Owner && !slices.Contains(info.Inside, slug) {
				info.Inside = append(info.Inside, slug)
			}
		}
		return s.measure(info, path, owner)
	})
	if err != nil {
		return nil, err
	}
	return info, nil
}

// measure fills in what the scans know.
func (s *state) measure(info *FolderInfo, path string, owner int64) error {
	info.Deep = strings.Count(path, "/") >= catalog.StatsDepth && !s.Skipped(path)
	stats, err := s.tx.FolderStats()
	if err != nil {
		return err
	}
	for _, f := range stats {
		if f.Path == path {
			info.Amount, info.Details, info.ScannedAt = &f.Amount, &f.FolderDetails, &f.ScannedAt
			return nil
		}
	}
	amounts, err := s.tx.FolderAmounts(above(path), owner)
	if err != nil {
		return err
	}
	if a, ok := amounts[path[strings.LastIndexByte(path, '/')+1:]]; ok {
		info.Amount = &a
	}
	return nil
}
