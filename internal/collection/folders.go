package collection

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Folder is a folder that belongs to a collection.
type Folder struct {
	ID                int64
	Path              string // absolute, such as "/storage/games"
	IncludeSubfolders bool
	// Size of the files that the collection has in it. It is nil before the first
	// complete scan.
	Size      *int64
	MountKind storage.Kind
	// Unseen means that the catalog came back from the tapes, and that no scan has found the
	// files of the folder since.
	Unseen bool
	// ScannedAt is when the last complete scan of the folder began. Every file in it that is
	// on the NAS was seen then or later. It is nil before the first one.
	ScannedAt *time.Time

	relative string // as the catalog has it
}

// NewFolder is a folder to add.
type NewFolder struct {
	Path              string // absolute
	IncludeSubfolders bool
}

// AddFolder adds a folder to a collection.
//
// A folder belongs to one collection at most. Inside a folder of one collection,
// there can be a folder of another one: the files belong to the nearest folder
// above them, so they change the collection. The other collection keeps in the
// catalog what is on its tapes.
func (c *Collections) AddFolder(ctx context.Context, id string, folder NewFolder) (*Folder, error) {
	added, err := c.AddFolders(ctx, id, []NewFolder{folder})
	if err != nil {
		return nil, err
	}
	return &added[0], nil
}

// AddFolders adds several folders to a collection, with the rules of AddFolder: all of them,
// or none if one is refused.
func (c *Collections) AddFolders(ctx context.Context, id string, folders []NewFolder) (added []Folder, err error) {
	if len(folders) == 0 {
		return nil, fault.Invalid("folders", "must have at least one folder.")
	}
	paths, err := c.find(ctx, folders)
	if err != nil {
		return nil, err
	}
	var others []string
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		added = nil
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		for i, folder := range folders {
			source, err := s.add(row, paths[i], folder.IncludeSubfolders)
			if err != nil {
				return err
			}
			view, err := s.folder(source)
			if err != nil {
				return err
			}
			added = append(added, view)
		}
		others = s.changed
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.publish(append(others, id)...)
	return added, c.withKinds(ctx, added)
}

// RemoveFolder removes a folder from a collection. Nothing of it waits for a tape
// any more. What is on tape stays in the catalog, with the status catalog.Left.
func (c *Collections) RemoveFolder(ctx context.Context, id string, folder int64) error {
	var changed []string
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, row, err := c.one(ctx, q, id)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(s.sources, func(f catalog.Source) bool { return f.ID == folder && f.Collection == row.ID })
		if at < 0 {
			return fault.New(fault.NotFound, "There is no folder %d in %s.", folder, row.Name)
		}
		path := s.sources[at].Path
		if err := s.tx.RemoveSource(folder); err != nil {
			return err
		}
		s.sources, s.index = slices.Delete(s.sources, at, at+1), nil
		// Another folder of the collection can be above this one, with the folder of
		// another collection in between that is gone now. Then the files stay, and their
		// items begin further up.
		if err := s.tx.ItemsChanged(row.ID); err != nil {
			return err
		}
		err = s.leave(path)
		changed = s.changed
		return err
	})
	if err != nil {
		return err
	}
	c.publish(changed...)
	if !slices.Contains(changed, id) {
		c.publish(id)
	}
	c.arrangeSoon()
	return nil
}

// Exclusions returns the folders that are left out on purpose, by path.
func (c *Collections) Exclusions(ctx context.Context) ([]string, error) {
	paths, err := c.store.Read().ListExclusions(ctx)
	for i, path := range paths {
		paths[i] = c.folders.Root + "/" + path
	}
	return paths, err
}

// SetExclusions replaces the folders that are left out on purpose, and returns
// them as Exclusions does. They need not exist.
//
// An exclusion works like a folder of a collection that nobody archives: it can
// be inside a folder of a collection, and a folder of a collection inside it. A
// folder cannot be both.
func (c *Collections) SetExclusions(ctx context.Context, folders []string) ([]string, error) {
	paths := make([]string, len(folders))
	for i, folder := range folders {
		var err error
		paths[i], err = c.folders.Relative(folder)
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return nil, fault.Invalid("paths", "has "+strconv.Quote(folder)+". The "+f.Message)
		}
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)

	var changed []string
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		for _, path := range paths {
			if f := s.at(path); f != nil {
				return fault.New(fault.Conflict, "%s belongs to %s. Remove it there first.", s.absolute(path), s.row(f.Collection).Name)
			}
		}
		before := s.excluded
		s.excluded, s.index = paths, nil
		if err := s.tx.SetExclusions(paths); err != nil {
			return err
		}
		for _, path := range paths {
			if _, known := slices.BinarySearch(before, path); known {
				continue
			}
			if err := s.leave(path); err != nil {
				return err
			}
		}
		changed = s.changed
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.publish(changed...)
	// The pages that list the folders without a collection change also if no collection does.
	c.bus.Publish(events.SetupUpdated{})
	return c.Exclusions(ctx)
}

// add puts a folder into a collection and returns it.
func (s *state) add(row catalog.Collection, path string, includeSubfolders bool) (catalog.Source, error) {
	added := catalog.Source{Collection: row.ID, Path: path, IncludeSubfolders: includeSubfolders}
	if err := s.fits(row, path, includeSubfolders); err != nil {
		return added, err
	}
	s.sources, s.index = append(s.sources, added), nil
	var err error
	if added.ID, err = s.tx.AddSource(row.ID, path, includeSubfolders); err != nil {
		return added, err
	}
	s.sources[len(s.sources)-1] = added
	return added, s.leave(path)
}

// fits returns the error that says why a collection cannot have a folder, or nil.
func (s *state) fits(row catalog.Collection, path string, includeSubfolders bool) *fault.Error {
	if f := s.at(path); f != nil {
		if f.Collection == row.ID {
			return fault.New(fault.Conflict, "%s is already in %s.", s.absolute(path), row.Name)
		}
		return fault.New(fault.Conflict, "%s belongs to %s. Remove it there first.", s.absolute(path), s.row(f.Collection).Name)
	}
	if s.isExcluded(path) {
		return fault.New(fault.Conflict, "%s is left out on purpose. Take it off the list of those folders first.", s.absolute(path))
	}
	if f := s.nearest(path); f != nil && f.Collection == row.ID {
		return fault.New(fault.Conflict, "%s is already in %s, as a part of %s.", s.absolute(path), row.Name, s.absolute(f.Path))
	}
	// The same rule the other way round: the new folder must not cover one that the
	// collection already has.
	var then *Layout // with the new folder, once there is a reason to look
	for _, inside := range s.sources {
		if inside.Collection != row.ID || !below(inside.Path, path) {
			continue
		}
		if then == nil {
			added := catalog.Source{Collection: row.ID, Path: path, IncludeSubfolders: includeSubfolders}
			then = &Layout{sources: append(slices.Clone(s.sources), added), excluded: s.excluded, patterns: s.patterns}
		}
		if f := then.above(inside.Path); f != nil && f.Path == path {
			return fault.New(fault.Conflict, "%s is already in %s. Remove it before you add the folder around it.", s.absolute(inside.Path), row.Name)
		}
	}
	return nil
}

// at returns the folder of a collection with exactly this path, or nil.
func (l *Layout) at(path string) *catalog.Source {
	if l.index != nil {
		if i, ok := l.index.sources[path]; ok {
			return &l.sources[i]
		}
		return nil
	}
	for i := range l.sources {
		if l.sources[i].Path == path {
			return &l.sources[i]
		}
	}
	return nil
}

// nearest returns the folder to which the files directly in path belong, or nil:
// path itself, or the nearest folder above with its subfolders. An exclusion in
// between ends the search, and so does a folder that a pattern of names matches.
func (l *Layout) nearest(path string) *catalog.Source {
	if f := l.at(path); f != nil {
		return f
	}
	if l.leavesOut(path) {
		return nil
	}
	return l.above(path)
}

// above is nearest without path itself.
func (l *Layout) above(path string) *catalog.Source {
	for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path, '/') {
		path = path[:i]
		if f := l.at(path); f != nil && f.IncludeSubfolders {
			return f
		}
		if l.leavesOut(path) {
			return nil
		}
	}
	return nil
}

// below compares whole names, so "games2" is not below "games".
func below(path, folder string) bool { return strings.HasPrefix(path, folder+"/") }

// leave takes the files in path from every collection to which they do not belong
// any more. Call it after a change of the folders.
func (s *state) leave(path string) error {
	for _, row := range s.rows {
		if _, err := s.leaveIn(row, path); err != nil {
			return err
		}
	}
	return nil
}

// leaveIn is leave for one collection. It says whether the collection has lost files.
func (s *state) leaveIn(row catalog.Collection, path string) (bool, error) {
	tree, err := s.tx.FolderTree(row.ID, path)
	if err != nil {
		return false, err
	}
	var lost []int64
	files := false
	for _, folder := range tree {
		if f := s.nearest(folder.Path); f == nil || f.Collection != row.ID {
			lost = append(lost, folder.ID)
			files = files || folder.Files > 0
		}
	}
	if !files {
		return false, nil
	}
	// A job that writes has already listed the files and records them later.
	if err := s.withoutJobs(row, true, "change the folders"); err != nil {
		return false, err
	}
	if err := s.tx.Leave(lost); err != nil {
		return false, err
	}
	if !slices.Contains(s.changed, row.Slug) {
		s.changed = append(s.changed, row.Slug)
	}
	return true, nil
}

func (s *state) folder(source catalog.Source) (Folder, error) {
	folder := Folder{ID: source.ID, Path: s.absolute(source.Path), IncludeSubfolders: source.IncludeSubfolders, Unseen: source.Unseen, ScannedAt: source.ScannedAt, relative: source.Path}
	if source.ScannedAt != nil {
		totals, err := s.tx.FolderTotals(source.Collection, source.Path)
		if err != nil {
			return Folder{}, err
		}
		folder.Size = &totals.Bytes
	}
	return folder, nil
}

func (s *state) absolute(path string) string { return s.storage + "/" + path }

// row returns the collection with a number.
func (s *state) row(collection int64) catalog.Collection {
	i := slices.IndexFunc(s.rows, func(row catalog.Collection) bool { return row.ID == collection })
	return s.rows[i] // a foreign key makes sure that it exists
}

// find returns the paths of folders as the catalog has them, and makes sure that
// they exist. This is the only access to the files of the user here.
func (c *Collections) find(ctx context.Context, folders []NewFolder) ([]string, error) {
	paths := make([]string, len(folders))
	for i, folder := range folders {
		var err error
		paths[i], err = c.folders.Find(ctx, folder.Path)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
			// The path is in the body of the request, so this is not a 404.
			err = &fault.Error{Code: fault.BadRequest, Message: f.Message, Details: map[string]any{"field": "path"}, Cause: f.Cause}
		}
		if err != nil {
			return nil, err
		}
	}
	return paths, nil
}

// withKinds adds to folders on what they lie.
func (c *Collections) withKinds(ctx context.Context, folders []Folder) error {
	paths := make([]string, len(folders))
	for i, f := range folders {
		paths[i] = f.relative
	}
	kinds, err := c.folders.Kinds(ctx, paths)
	for i, kind := range kinds {
		folders[i].MountKind = kind
	}
	return err
}

// Known is a storage.Known.
func (c *Collections) Known(ctx context.Context, folder string, names []string) (map[string]storage.Facts, error) {
	known := make(map[string]storage.Facts, len(names))
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		var owner int64
		if f := s.nearest(folder); f != nil {
			owner = f.Collection
		}
		amounts, err := s.tx.FolderAmounts(folder, owner)
		if err != nil {
			return err
		}
		inside := map[string][]string{} // the collections with a folder in one of these, by its name
		for _, f := range s.sources {
			in, ok := f.Path, true
			if folder != "" {
				in, ok = strings.CutPrefix(f.Path, folder+"/")
			}
			name, _, deeper := strings.Cut(in, "/")
			if slug := s.row(f.Collection).Slug; ok && deeper && !slices.Contains(inside[name], slug) {
				inside[name] = append(inside[name], slug)
			}
		}
		for _, name := range names {
			path := strings.TrimPrefix(folder+"/"+name, "/")
			var facts storage.Facts
			if a, ok := amounts[name]; ok {
				facts.Totals = &storage.Totals{Bytes: a.Bytes, Files: a.Files}
			}
			if f := s.nearest(path); f != nil {
				facts.Collection = s.row(f.Collection).Slug
			}
			for _, other := range inside[name] {
				if other != facts.Collection {
					facts.CollectionsInside = append(facts.CollectionsInside, other)
				}
			}
			known[name] = facts
		}
		return nil
	})
	return known, err
}
