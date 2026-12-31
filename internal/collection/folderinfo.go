package collection

import (
	"context"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// FolderInfo is what somebody should know about a folder before a collection gets it.
type FolderInfo struct {
	Path string // absolute
	// Gone says why nobody can open the folder, such as that it does not exist. Nothing else
	// is known about it then. It is "" for every other one.
	Gone      string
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
	// TopOnly means that only the files directly in the folder are asked for.
	TopOnly bool
	// Inside are the ids of the other collections that have a folder somewhere in it. They
	// keep it.
	Inside []string
	// Refused says why a collection cannot have the folder, by the id of the collection. ""
	// is a new one. Those that can have it are missing.
	Refused map[string]string
}

// FoldersInfo is what somebody should know about folders before a collection gets all of
// them together.
type FoldersInfo struct {
	// Folders are those that count, by path. One that comes with another one of them is
	// missing: the collection has it already, so choosing both would be refused.
	Folders []FolderInfo
	// Name is one for a new collection with them, which no other collection has: that of the
	// only folder, or that of the folder directly around all of them. It is "" if there is
	// neither.
	Name string
	// Refused says why a collection cannot have them, as in FolderInfo: the reason of the
	// first folder in the way.
	Refused map[string]string
}

// FoldersInfo looks at folders that somebody wants to add together, and changes nothing. A
// folder that does not exist or cannot be opened is no error, because the others may be
// right.
func (c *Collections) FoldersInfo(ctx context.Context, folders []NewFolder) (*FoldersInfo, error) {
	var all []FolderInfo
	var paths []string // as the catalog has them, of those that are there
	seen := map[string]bool{}
	var found []NewFolder
	for _, folder := range folders {
		path, err := c.find(ctx, []NewFolder{folder})
		f, ok := errors.AsType[*fault.Error](err)
		switch {
		case ok && f.Code.Status() < http.StatusInternalServerError:
			all = append(all, FolderInfo{Path: folder.Path, Gone: f.Message, Refused: map[string]string{}})
		case err != nil:
			return nil, err
		case !seen[path[0]]:
			seen[path[0]] = true
			paths, found = append(paths, path[0]), append(found, folder)
		}
	}
	kinds, err := c.folders.Kinds(ctx, paths)
	if err != nil {
		return nil, err
	}
	var names []string
	stats := map[string]*catalog.FolderStats{}
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		names = s.names()
		if len(paths) > 0 {
			known, err := s.tx.FolderStats()
			if err != nil {
				return err
			}
			for i := range known {
				stats[known[i].Path] = &known[i]
			}
		}
		for i, path := range paths {
			info := FolderInfo{Path: s.absolute(path), MountKind: kinds[i], Refused: map[string]string{}}
			if err := s.inform(&info, path, found[i].IncludeSubfolders, stats); err != nil {
				return err
			}
			all = append(all, info)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return Together(all, c.folders.Root, names), nil
}

// Together puts what is known about each folder together. root is the storage folder, and
// taken are the names that collections have.
func Together(all []FolderInfo, root string, taken []string) *FoldersInfo {
	all = slices.Clone(all)
	slices.SortFunc(all, func(a, b FolderInfo) int { return strings.Compare(a.Path, b.Path) })
	info := &FoldersInfo{Refused: map[string]string{}}
	chosen := map[string]FolderInfo{}
	for _, f := range all {
		chosen[f.Path] = f
	}
	for _, f := range all {
		comes := false
		for up := path.Dir(f.Path); below(up, root) && !comes; up = path.Dir(up) {
			other, ok := chosen[up]
			comes = ok && f.comesWith(other)
		}
		if !comes {
			info.Folders = append(info.Folders, f)
		}
	}
	for _, f := range info.Folders {
		for id, reason := range f.Refused {
			if info.Refused[id] == "" {
				info.Refused[id] = reason
			}
		}
	}
	if len(info.Folders) == 0 {
		return info
	}
	around := info.Folders[0].Path
	if len(info.Folders) > 1 {
		around = path.Dir(around)
		for _, f := range info.Folders {
			if path.Dir(f.Path) != around {
				return info
			}
		}
	}
	if folder, ok := strings.CutPrefix(around, root+"/"); ok {
		info.Name = suggestedName("", []string{folder}, taken)
	}
	return info
}

// comesWith says whether a collection that gets another folder has this one with it. If
// something between the two belongs to somebody else or is left out, it does not.
func (f FolderInfo) comesWith(other FolderInfo) bool {
	return f.Gone == "" && other.Gone == "" && !other.TopOnly && below(f.Path, other.Path) && !below(f.Of, other.Path) && !below(f.LeftOut, other.Path)
}

// inform fills in to whom a folder belongs, and who can have it.
func (s *state) inform(info *FolderInfo, path string, includeSubfolders bool, stats map[string]*catalog.FolderStats) error {
	info.TopOnly = !includeSubfolders
	for _, row := range append(slices.Clone(s.rows), catalog.Collection{}) {
		if reason := s.fits(row, path, includeSubfolders); reason != nil {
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
		if !below(f.Path, path) {
			continue
		}
		if slug := s.row(f.Collection).Slug; slug != info.Owner && !slices.Contains(info.Inside, slug) {
			info.Inside = append(info.Inside, slug)
		}
	}
	return s.measure(info, path, owner, stats)
}

// measure fills in what the scans know.
func (s *state) measure(info *FolderInfo, path string, owner int64, stats map[string]*catalog.FolderStats) error {
	info.Deep = strings.Count(path, "/") >= catalog.StatsDepth && !s.Skipped(path)
	if f := stats[path]; f != nil {
		info.Amount, info.Details, info.ScannedAt = &f.Amount, &f.FolderDetails, &f.ScannedAt
		return nil
	}
	amounts, err := s.tx.FolderAmounts(parent(path), owner)
	if err != nil {
		return err
	}
	if a, ok := amounts[path[strings.LastIndexByte(path, '/')+1:]]; ok {
		info.Amount = &a
	}
	return nil
}
