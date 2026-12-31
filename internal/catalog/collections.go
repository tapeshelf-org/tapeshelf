package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Collection is a collection as it is stored. The package collection has the
// rules for all of it.
type Collection struct {
	ID        int64
	Slug      string // its id in URLs
	Name      string
	Kind      string // archive, snapshot or photos
	State     string // active, later or stopped; "" is active in AddCollection
	LabelName string
	Copies    int    // 0 is 1 in AddCollection
	Colour    string // on labels, a name of the palette in the package label
	Settings  string // a JSON object that the catalog does not look into; "" is {}
	Version   int64  // of everything above
	CreatedAt time.Time
	// ItemsBehind is above 0 while the files are not in the items that the settings and
	// the markers ask for. Every change that matters adds 1.
	ItemsBehind int64
	// StartOn is the generation of tapes on which the next volume begins however little waits, or
	// 0. See Tx.StartOn.
	StartOn int
	// Statistics are as they were before the transaction.
	Statistics Statistics
}

// Tx reads and changes collections in a transaction of somebody else. So the
// package collection can look at everything that a rule depends on and store the
// change, with nothing in between.
type Tx struct {
	ctx context.Context
	q   *gen.Queries
}

// In returns the collections for the queries that store.WriteTx or ReadTx gives.
func In(ctx context.Context, q *gen.Queries) Tx { return Tx{ctx, q} }

// read runs f in a transaction that only reads, and write in one that writes.
func read[T any](ctx context.Context, c *Catalog, f func(Tx) (T, error)) (result T, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		result, err = f(In(ctx, q))
		return err
	})
	return result, err
}

func write[T any](ctx context.Context, c *Catalog, f func(Tx) (T, error)) (result T, err error) {
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		result, err = f(In(ctx, q))
		return err
	})
	return result, err
}

// Collections returns all collections, the oldest first.
func (t Tx) Collections() ([]Collection, error) {
	rows, err := t.q.ListCollections(t.ctx)
	if err != nil {
		return nil, err
	}
	all := make([]Collection, len(rows))
	for i, r := range rows {
		c := r.Collection
		all[i] = Collection{
			ID: c.ID, Slug: c.Slug, Name: c.Name, Kind: c.Kind, State: c.State, LabelName: c.LabelName, Copies: int(c.Copies),
			Colour: c.Color, Settings: c.Settings, Version: c.Version, CreatedAt: time.Unix(c.CreatedAt, 0), ItemsBehind: c.ItemsBehind, StartOn: int(c.StartOn),
			Statistics: statisticsOf(r.Dir, c.OnTapeBytes),
		}
	}
	return all, nil
}

// Add stores a collection with an empty tree and returns the number by which the
// catalog knows it. Its version is 1.
func (t Tx) Add(c Collection) (int64, error) {
	if c.State == "" {
		c.State = "active"
	}
	if c.Settings == "" {
		c.Settings = "{}"
	}
	id, err := t.q.AddCollection(t.ctx, gen.AddCollectionParams{
		Slug: c.Slug, Name: c.Name, Kind: c.Kind, State: c.State, LabelName: c.LabelName, Copies: int64(max(c.Copies, 1)),
		Color: c.Colour, Settings: c.Settings, CreatedAt: c.CreatedAt.Unix(),
	})
	if err != nil {
		return 0, err
	}
	return id, t.q.AddRootDir(t.ctx, id)
}

// Set stores everything that can change in a collection, with its version.
func (t Tx) Set(c Collection) error {
	return t.q.SetCollection(t.ctx, gen.SetCollectionParams{
		ID: c.ID, Name: c.Name, Kind: c.Kind, State: c.State, LabelName: c.LabelName, Copies: int64(c.Copies),
		Color: c.Colour, Settings: c.Settings, Version: c.Version,
	})
}

// StartOn says that the next volume of a collection begins with whatever waits, if it is on a tape of
// a generation. With 0, enough has to wait for it as always.
func (t Tx) StartOn(collection int64, generation int) error {
	return t.q.SetCollectionStartOn(t.ctx, gen.SetCollectionStartOnParams{StartOn: int64(generation), ID: collection})
}

// Delete removes a collection with everything that the catalog knows of it. It
// fails if the collection has a tape.
func (t Tx) Delete(collection int64) error {
	root, err := t.q.GetRootDir(t.ctx, collection)
	if err != nil {
		return err
	}
	tree, err := t.q.ListDirTree(t.ctx, gen.ListDirTreeParams{Dir: root.ID})
	if err != nil {
		return err
	}
	dirs := make([]int64, len(tree))
	for i, d := range tree {
		dirs[i] = d.ID
	}
	if err := t.Leave(dirs); err != nil {
		return err
	}
	// The lowest first, because each refers to the one above.
	slices.Reverse(dirs)
	for part := range slices.Chunk(dirs, atOnce) {
		if err := t.q.DeleteItemsIn(t.ctx, part); err != nil {
			return err
		}
		if err := t.q.DeleteDirs(t.ctx, part); err != nil {
			return err
		}
	}
	return t.q.DeleteCollection(t.ctx, collection)
}

// Sources returns the folders of all collections, the oldest first.
func (t Tx) Sources() ([]Source, error) {
	rows, err := t.q.ListAllFolders(t.ctx)
	if err != nil {
		return nil, err
	}
	sources := make([]Source, len(rows))
	for i, r := range rows {
		sources[i] = toSource(gen.ListFoldersRow(r))
	}
	return sources, nil
}

// AddSource adds a folder to a collection.
func (t Tx) AddSource(collection int64, path string, includeSubfolders bool) (int64, error) {
	if err := checkPath(path); err != nil {
		return 0, err
	}
	return t.q.AddFolder(t.ctx, gen.AddFolderParams{CollectionID: collection, Path: path, IncludeSubfolders: number(includeSubfolders)})
}

// RemoveSource removes a folder from its collection. Its files need Leave.
func (t Tx) RemoveSource(id int64) error { return t.q.DeleteFolder(t.ctx, id) }

// Exclusions returns the folders that are left out on purpose, by path.
func (t Tx) Exclusions() ([]string, error) { return t.q.ListExclusions(t.ctx) }

// SetExclusions replaces the folders that are left out. None may come twice.
func (t Tx) SetExclusions(paths []string) error {
	if err := t.q.DeleteExclusions(t.ctx); err != nil {
		return err
	}
	for _, path := range paths {
		if err := checkPath(path); err != nil {
			return err
		}
		if err := t.q.AddExclusion(t.ctx, path); err != nil {
			return err
		}
	}
	return nil
}

// Patterns returns the patterns of names that are always left out, in their order.
// The package collection checks them and knows what they mean.
func (t Tx) Patterns() ([]string, error) { return t.q.ListLeftOutPatterns(t.ctx) }

// SetPatterns replaces the patterns of names. None may come twice.
func (t Tx) SetPatterns(patterns []string) error {
	if err := t.q.DeleteLeftOutPatterns(t.ctx); err != nil {
		return err
	}
	for i, p := range patterns {
		if err := t.q.AddLeftOutPattern(t.ctx, gen.AddLeftOutPatternParams{Position: int64(i + 1), Pattern: p}); err != nil {
			return err
		}
	}
	return nil
}

// FilesOnTapes is Tx.FilesOnTapes in a transaction of its own.
func (c *Catalog) FilesOnTapes(ctx context.Context) (map[int64]int64, error) {
	return read(ctx, c, Tx.FilesOnTapes)
}

// FilesOnTapes returns how many files are on each tape, by its number in the
// catalog.
func (t Tx) FilesOnTapes() (map[int64]int64, error) {
	rows, err := t.q.CountFilesOnTapes(t.ctx)
	files := map[int64]int64{}
	for _, r := range rows {
		files[r.TapeID] += r.Files
	}
	return files, err
}

// GoneOnTape returns how many files of a collection are gone from the NAS while a tape that counts
// has a version of them, read back. A file with File.NeverHere is not among them. It is
// Folder.Kept of the root, which triggers keep, so it takes no longer for millions of files.
func (t Tx) GoneOnTape(collection int64) (int64, error) {
	root, err := t.q.GetRootDir(t.ctx, collection)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return root.KeptFiles, err
}

// FolderTree returns a folder of a collection and all folders below it, of the
// totals only Files. It is empty if the collection never had a file there.
func (t Tx) FolderTree(collection int64, path string) ([]Folder, error) {
	dir, err := findDir(t.ctx, t.q, collection, path)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := t.q.ListDirTree(t.ctx, gen.ListDirTreeParams{Dir: dir.ID, Path: path})
	if err != nil {
		return nil, err
	}
	folders := make([]Folder, len(rows))
	for i, r := range rows {
		folders[i] = Folder{ID: r.ID, Collection: collection, Path: r.Path, Totals: Totals{Files: r.Files}}
	}
	return folders, nil
}

// FolderTotals returns the totals of a folder of a collection. They are 0 if the
// collection never had a file there.
func (t Tx) FolderTotals(collection int64, path string) (Totals, error) {
	folder, err := t.FolderAt(collection, path)
	return folder.Totals, err
}

// atOnce is how many rows a statement with a list of ids gets.
const atOnce = 500

// Leave records that the files directly in some folders do not belong to their
// collection any more, although they may still be on the NAS.
//
// What a tape has stays in the catalog, in the newest version that a tape has,
// with the status Left. Nothing else is worth keeping: if the files come back, a
// scan finds them again. So nothing here waits for a tape any more.
func (t Tx) Leave(folders []int64) error {
	for dirs := range slices.Chunk(folders, atOnce) {
		if err := t.leave(dirs, nil); err != nil {
			return err
		}
	}
	return nil
}

// LeaveFiles is Leave for single files of a collection, by their numbers, such as those
// that a pattern of names leaves out. Only the files are taken whose name leaves says
// yes to; one that is not there any more, or in another collection now, does not
// matter. It returns how many it has taken.
func (t Tx) LeaveFiles(collection int64, ids []int64, leaves func(name string) bool) (int, error) {
	taken := 0
	for part := range slices.Chunk(ids, atOnce) {
		rows, err := t.q.ListFilesByID(t.ctx, part)
		if err != nil {
			return taken, err
		}
		var files []int64
		dirs := map[int64]bool{}
		for _, r := range rows {
			if r.CollectionID == collection && leaves(r.File.Name) {
				files, dirs[r.File.DirID] = append(files, r.File.ID), true
			}
		}
		if len(files) == 0 {
			continue
		}
		if err := t.leave(slices.Collect(maps.Keys(dirs)), files); err != nil {
			return taken, err
		}
		taken += len(files)
	}
	return taken, nil
}

// leave does the work of Leave for the files in dirs, or of LeaveFiles for those in
// only if it is not nil. There are at most atOnce of each.
func (t Tx) leave(dirs, only []int64) error {
	which := int64(0)
	if only != nil {
		which = 1
	}
	if err := t.backToTape(dirs, which, only); err != nil {
		return err
	}
	if err := t.q.ForgetMovesWithoutTape(t.ctx, gen.ForgetMovesWithoutTapeParams{Dirs: dirs, Only: which, Files: only}); err != nil {
		return err
	}
	deleted, err := t.q.DeleteFilesWithoutTape(t.ctx, gen.DeleteFilesWithoutTapeParams{Dirs: dirs, Only: which, Files: only})
	if err != nil {
		return err
	}
	if err := t.q.SetFilesLeft(t.ctx, gen.SetFilesLeftParams{Dirs: dirs, Only: which, Files: only}); err != nil {
		return err
	}
	contents, items := map[int64]bool{}, map[int64]bool{}
	for _, f := range deleted {
		contents[value(f.ContentID)], items[value(f.ItemID)] = true, true
	}
	if err := inParts(t.ctx, contents, t.q.DeleteUnusedContents); err != nil {
		return err
	}
	return inParts(t.ctx, items, t.q.DeleteItemsWithoutFiles)
}

// backToTape undoes the changes of files since they were written to a tape.
func (t Tx) backToTape(dirs []int64, only int64, files []int64) error {
	changed, err := t.q.ListChangedSinceWritten(t.ctx, gen.ListChangedSinceWrittenParams{Dirs: dirs, Only: only, Files: files})
	if err != nil {
		return err
	}
	for _, f := range changed {
		for recorded := int64(0); recorded == 0; {
			v, err := t.q.GetNewestPastVersion(t.ctx, f.ID)
			if errors.Is(err, sql.ErrNoRows) {
				break // no tape has any version
			}
			if err != nil {
				return err
			}
			if recorded, err = t.q.ContentIsRecorded(t.ctx, &v.ContentID); err != nil {
				return err
			}
			before := f
			f.N, f.Size, f.Mtime, f.ContentID = v.N, v.Size, v.Mtime, &v.ContentID
			if err := t.q.TakePastDetails(t.ctx, gen.TakePastDetailsParams{File: v.FileID, N: v.N}); err != nil {
				return err
			}
			if err := t.q.DeletePastVersion(t.ctx, gen.DeletePastVersionParams{FileID: v.FileID, N: v.N}); err != nil {
				return err
			}
			if err := setFile(t.ctx, t.q, f); err != nil {
				return err
			}
			if err := dropUnused(t.ctx, t.q, before, f); err != nil {
				return err
			}
		}
	}
	return nil
}

func inParts(ctx context.Context, ids map[int64]bool, do func(context.Context, []int64) error) error {
	delete(ids, 0) // stands for none
	var part []int64
	for id := range ids {
		if part = append(part, id); len(part) == atOnce {
			if err := do(ctx, part); err != nil {
				return err
			}
			part = part[:0]
		}
	}
	return do(ctx, part)
}

// findDir returns sql.ErrNoRows if the collection never had a file there.
func findDir(ctx context.Context, q *gen.Queries, collection int64, path string) (gen.Dir, error) {
	dir, err := q.GetRootDir(ctx, collection)
	if path == "" || err != nil {
		return dir, err
	}
	for name := range strings.SplitSeq(path, "/") {
		if dir, err = q.FindDir(ctx, gen.FindDirParams{ParentID: &dir.ID, Name: name}); err != nil {
			return gen.Dir{}, err
		}
	}
	return dir, nil
}

// SlugsOf returns the slugs of some collections, the oldest first.
func (c *Catalog) SlugsOf(ctx context.Context, ids map[int64]bool) (slugs []string, err error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := c.store.Read().ListCollections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the collections: %w", err)
	}
	for _, r := range rows {
		if ids[r.Collection.ID] {
			slugs = append(slugs, r.Collection.Slug)
		}
	}
	return slugs, nil
}

// AddCollection stores a collection in a transaction of its own. See Tx.Add.
func (c *Catalog) AddCollection(ctx context.Context, col Collection) (int64, error) {
	return write(ctx, c, func(t Tx) (int64, error) { return t.Add(col) })
}

// AddSource adds a folder to a collection in a transaction of its own.
func (c *Catalog) AddSource(ctx context.Context, collection int64, path string, includeSubfolders bool) (int64, error) {
	return write(ctx, c, func(t Tx) (int64, error) { return t.AddSource(collection, path, includeSubfolders) })
}

// Accepted is a collection that came from a suggestion.
type Accepted struct {
	Collection int64
	Suggestion string // its id
	Details    string // a JSON object that the catalog does not look into
}

// Accepted returns the collections that came from a suggestion, the oldest first.
func (t Tx) Accepted() ([]Accepted, error) {
	rows, err := t.q.ListAcceptedSuggestions(t.ctx)
	all := make([]Accepted, len(rows))
	for i, r := range rows {
		all[i] = Accepted{r.CollectionID, r.Suggestion, r.Details}
	}
	return all, err
}

// Accept remembers from which suggestion a collection came. Delete forgets it.
func (t Tx) Accept(a Accepted) error {
	return t.q.AddAcceptedSuggestion(t.ctx, gen.AddAcceptedSuggestionParams{CollectionID: a.Collection, Suggestion: a.Suggestion, Details: a.Details})
}
