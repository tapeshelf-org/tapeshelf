package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/media"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Folder is a directory in the tree of a collection.
type Folder struct {
	ID         int64
	Collection int64
	Path       string // "" for the storage directory, the root of the tree
	Name       string
	Totals     // of everything below it
	ItemCounts // that are the folder or below it
	// Moved is how many of Totals.Gone were moved and are not lost: their content is at another
	// path of the collection, or on a tape that counts.
	Moved int64
	// Kept is how many of Totals.Gone a tape that counts has a version of, read back, except those
	// with File.NeverHere: what a move to new tapes keeps.
	Kept int64
}

// MovedAway says that nothing of the folder is at its path any more because all of it was moved.
func (f Folder) MovedAway() bool { return f.Files == 0 && f.Gone > 0 && f.Moved == f.Gone }

// File is a path in a collection, with its current version.
type File struct {
	ID         int64
	Collection int64
	Item       int64 // 0 until it is assigned
	Path       string
	NAS        NASStatus
	MovedTo    int64 // the File that has the content now, if NAS is Moved
	// NeverHere means that the file was moved, and that no tape ever got anything under this path.
	// A tape can have the content, but it comes back where the file went. As of a snapshot it is
	// false, because the snapshot has the path.
	//
	// It is the only definition of that, together with the queries that begin with "f.nas <> 2".
	NeverHere bool
	// ChangedBy is the scan that found the file new, changed, deleted, moved or
	// back.
	ChangedBy int64
	// Version is the current one. It is the last of Versions.
	Version
	Versions []Version
	// Photo is what the current version says about itself. It is nil if the file is no
	// photo, is in a collection of another kind, or if nobody has read it yet.
	Photo *PhotoDetails

	contentOnNAS, later bool
}

// TapeStatus returns the status of the current version. queued says whether a
// job is going to write it.
func (f File) TapeStatus(queued bool) TapeStatus {
	return Facts{OnNAS: f.contentOnNAS, Copies: Copies(f.Size, f.Locations), Queued: queued, Later: f.later}.TapeStatus()
}

// Version is one content of a file. The catalog keeps the version before a
// change if a tape has it.
type Version struct {
	N         int64 // from 1 on
	Size      int64
	ModTime   time.Time // the last one that was seen with this content
	SHA256    *SHA256   // nil while nobody has read the file
	Locations []Location
	// What the user can keep. Type is "" and Owner is nil if it is not known.
	Type       string
	Owner      *filemeta.Owner
	Attributes filemeta.Attributes
}

// Folder returns the folder with a path, "" for the root.
func (c *Catalog) Folder(ctx context.Context, collection int64, path string) (folder Folder, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		row, err := findDir(ctx, q, collection, path)
		folder = toFolder(row, path)
		return unlessMissing(err, "There is no such folder in the catalog.")
	})
	return folder, err
}

func toFolder(r gen.Dir, path string) Folder {
	return Folder{
		ID: r.ID, Collection: r.CollectionID, Path: path, Name: r.Name,
		Totals: totalsOf(r), ItemCounts: countsOf(r), Moved: r.MovedFiles, Kept: r.KeptFiles,
	}
}

// Names in a cursor are []byte, because JSON replaces bytes that are not valid
// UTF-8 in a string. Each list has other field names, so that the cursor of one
// is refused by the others.
type (
	afterFolder struct {
		Folder []byte `json:"folder"`
	}
	afterName struct {
		Name []byte `json:"name"`
	}
	afterPath struct {
		Dir  int64  `json:"dir"`
		File []byte `json:"file"`
	}
	afterBlock struct {
		Partition string `json:"partition"`
		Block     int64  `json:"block"`
		TapeFile  int64  `json:"tape_file"`
		Offset    int64  `json:"offset"`
	}
	afterID struct {
		ID int64 `json:"id"`
	}
	afterItem struct {
		Item int64 `json:"item"`
	}
)

// Subfolders returns the folders directly in a folder, by name.
func (c *Catalog) Subfolders(ctx context.Context, folder int64, page paging.Request) (paging.Page[Folder], error) {
	var after afterFolder
	if err := page.After(&after); err != nil {
		return paging.Page[Folder]{}, err
	}
	var folders []Folder
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListDirs(ctx, gen.ListDirsParams{Parent: &folder, After: string(after.Folder), Count: int64(page.Limit) + 1})
		if err != nil {
			return err
		}
		paths, err := folderPaths(ctx, q, []int64{folder})
		for _, r := range rows {
			folders = append(folders, toFolder(r, join(paths[folder], r.Name)))
		}
		return err
	})
	if err != nil {
		return paging.Page[Folder]{}, err
	}
	return paging.Cut(folders, page.Limit, func(f Folder) any { return afterFolder{[]byte(f.Name)} }), nil
}

// Files returns the files directly in a folder, by name.
func (c *Catalog) Files(ctx context.Context, folder int64, page paging.Request) (paging.Page[File], error) {
	var after afterName
	if err := page.After(&after); err != nil {
		return paging.Page[File]{}, err
	}
	var files []File
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListFiles(ctx, gen.ListFilesParams{Dir: folder, After: string(after.Name), Count: int64(page.Limit) + 1})
		if err != nil {
			return err
		}
		files, err = load(ctx, q, toRows(rows, func(r gen.ListFilesRow) row { return row(r) }))
		return err
	})
	if err != nil {
		return paging.Page[File]{}, err
	}
	return paging.Cut(files, page.Limit, func(f File) any {
		_, name := split(f.Path)
		return afterName{[]byte(name)}
	}), nil
}

// ItemFiles returns the files of an item in the order of folders.
func (c *Catalog) ItemFiles(ctx context.Context, item int64, page paging.Request) (files paging.Page[File], err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		files, err = In(ctx, q).FilesOfItem(item, page)
		return err
	})
	return files, err
}

// HasOther says whether the NAS has another file with a content in the collection of a file, as far as the last scan
// knows.
func (c *Catalog) HasOther(ctx context.Context, file int64, content SHA256) (bool, error) {
	other, err := c.store.Read().HasOtherFileWithContent(ctx, gen.HasOtherFileWithContentParams{File: file, Sha256: content[:]})
	return other != 0, err
}

func ignoreMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// WaitingFiles returns the files below a folder that wait for a tape, as in
// Totals.WaitingFiles, in the order of folders.
func (c *Catalog) WaitingFiles(ctx context.Context, folder int64, page paging.Request) (paging.Page[File], error) {
	return c.walk(ctx, folder, gen.ListFilesParams{Waiting: 1}, page)
}

// LaterFiles returns the files below a folder that no readable tape has and that are kept
// for later, in the order of folders.
func (c *Catalog) LaterFiles(ctx context.Context, folder int64, page paging.Request) (paging.Page[File], error) {
	return c.walk(ctx, folder, gen.ListFilesParams{Later: 1}, page)
}

// PresentFiles returns the files below a folder that are on the NAS, in the order
// of folders.
func (c *Catalog) PresentFiles(ctx context.Context, folder int64, page paging.Request) (paging.Page[File], error) {
	return c.walk(ctx, folder, gen.ListFilesParams{Present: 1}, page)
}

// TapeFiles returns the files below a folder that were written to a tape, in the
// order of folders. Locations says which versions are there.
func (c *Catalog) TapeFiles(ctx context.Context, tape, folder int64, page paging.Request) (paging.Page[File], error) {
	return c.walk(ctx, folder, gen.ListFilesParams{Tape: tape}, page)
}

// walk returns the files below a folder that filter selects, in the order of
// folders. It goes from directory to directory, each with a lookup in an index,
// and skips those whose totals say that there is nothing to find.
func (c *Catalog) walk(ctx context.Context, folder int64, filter gen.ListFilesParams, page paging.Request) (found paging.Page[File], err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		found, err = walk(ctx, q, folder, filter, page)
		return err
	})
	return found, err
}

func walk(ctx context.Context, q *gen.Queries, folder int64, filter gen.ListFilesParams, page paging.Request) (paging.Page[File], error) {
	at := afterPath{Dir: folder}
	if err := page.After(&at); err != nil {
		return paging.Page[File]{}, err
	}
	rows, err := walkFrom(ctx, q, folder, at, filter, page.Limit+1)
	if err != nil {
		return paging.Page[File]{}, err
	}
	files, err := load(ctx, q, rows)
	if err != nil {
		return paging.Page[File]{}, err
	}
	dirs := make(map[int64]int64, len(rows))
	for _, r := range rows {
		dirs[r.File.ID] = r.File.DirID
	}
	return paging.Cut(files, page.Limit, func(f File) any {
		_, name := split(f.Path)
		return afterPath{Dir: dirs[f.ID], File: []byte(name)}
	}), nil
}

// FilesBelow returns every file that a collection has or ever had in a folder and below it,
// in the order of folders.
func (t Tx) FilesBelow(collection int64, folder string, page paging.Request) (paging.Page[File], error) {
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return paging.Page[File]{}, unlessMissing(err, "There is no such folder in the catalog.")
	}
	return walk(t.ctx, t.q, dir.ID, gen.ListFilesParams{}, page)
}

// FilesOfItem returns every file that an item has or ever had, in the order of folders.
func (t Tx) FilesOfItem(item int64, page paging.Request) (paging.Page[File], error) {
	r, err := t.q.GetItem(t.ctx, item)
	if err != nil {
		return paging.Page[File]{}, unlessMissing(err, "There is no such item.")
	}
	if r.Name == "" {
		return walk(t.ctx, t.q, r.DirID, gen.ListFilesParams{Item: item}, page)
	}
	f, err := t.q.FindFile(t.ctx, gen.FindFileParams{DirID: r.DirID, Name: r.Name})
	if err != nil || value(f.ItemID) != item {
		return paging.Page[File]{}, ignoreMissing(err)
	}
	files, err := load(t.ctx, t.q, []row{{f, r.CollectionID}})
	return paging.Page[File]{Items: files}, err
}

// FileAt returns the file that a collection has or ever had at a path.
func (t Tx) FileAt(collection int64, file string) (File, error) {
	const unknown = "There is no such file in the catalog."
	folder, name := path.Split(file)
	dir, err := findDir(t.ctx, t.q, collection, strings.TrimSuffix(folder, "/"))
	if err != nil {
		return File{}, unlessMissing(err, unknown)
	}
	found, err := t.q.FindFile(t.ctx, gen.FindFileParams{DirID: dir.ID, Name: name})
	if err != nil {
		return File{}, unlessMissing(err, unknown)
	}
	files, err := load(t.ctx, t.q, []row{{found, collection}})
	if err != nil {
		return File{}, err
	}
	return files[0], nil
}

// walkFrom returns the first files of a walk below top that come after a place.
func walkFrom(ctx context.Context, q *gen.Queries, top int64, after afterPath, filter gen.ListFilesParams, count int) (rows []row, err error) {
	filter.Dir, filter.After = after.Dir, string(after.File)
	for {
		filter.Count = int64(count - len(rows))
		found, err := q.ListFiles(ctx, filter)
		if err != nil {
			return nil, err
		}
		rows = append(rows, toRows(found, func(r gen.ListFilesRow) row { return row(r) })...)
		if len(rows) >= count {
			return rows, nil
		}
		filter.Dir, err = nextDir(ctx, q, top, filter)
		if errors.Is(err, sql.ErrNoRows) {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		filter.After = ""
	}
}

// nextDir returns the directory below top that comes after filter.Dir in the
// order of folders, or sql.ErrNoRows.
func nextDir(ctx context.Context, q *gen.Queries, top int64, filter gen.ListFilesParams) (int64, error) {
	return climb(ctx, q, top, filter.Dir, func(parent int64, after string) (int64, error) {
		return q.NextDir(ctx, gen.NextDirParams{Parent: &parent, After: after, Present: filter.Present, Waiting: filter.Waiting, Later: filter.Later, Tape: filter.Tape})
	})
}

// climb is nextDir for any condition. inside returns the first directory directly in
// another one that comes after a name and has something to find.
func climb(ctx context.Context, q *gen.Queries, top, dir int64, inside func(parent int64, after string) (int64, error)) (int64, error) {
	after := ""
	for {
		next, err := inside(dir, after)
		if !errors.Is(err, sql.ErrNoRows) || dir == top {
			return next, err
		}
		// Nothing below dir is left, so go on behind it.
		r, err := q.GetDir(ctx, dir)
		if err != nil {
			return 0, err
		}
		if r.ParentID == nil {
			return 0, sql.ErrNoRows // a cursor from elsewhere
		}
		dir, after = *r.ParentID, r.Name
	}
}

// TapeEntry is one version of a file on a tape.
type TapeEntry struct {
	File     File
	N        int64 // the version
	Location Location
}

// TapeEntries returns what was written to a tape, in the order of its place
// there. The members of a pack follow each other.
func (c *Catalog) TapeEntries(ctx context.Context, tape int64, page paging.Request) (paging.Page[TapeEntry], error) {
	var after afterBlock
	if err := page.After(&after); err != nil {
		return paging.Page[TapeEntry]{}, err
	}
	var entries []TapeEntry
	err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		entries, _, err = tapeEntries(ctx, q, tape, after, int64(page.Limit)+1)
		return err
	})
	if err != nil {
		return paging.Page[TapeEntry]{}, err
	}
	return paging.Cut(entries, page.Limit, func(e TapeEntry) any { return behind(e) }), nil
}

func behind(e TapeEntry) afterBlock {
	return afterBlock{e.Location.Partition, e.Location.Block, e.Location.TapeFile, e.Location.Offset}
}

// tapeEntries returns the next entries of a tape, and for each the number of its content.
func tapeEntries(ctx context.Context, q *gen.Queries, tape int64, after afterBlock, count int64) ([]TapeEntry, []int64, error) {
	written, err := q.ListWritten(ctx, gen.ListWrittenParams{
		Tape: tape, Partition: after.Partition, StartBlock: after.Block, ID: after.TapeFile, Offset: after.Offset, Count: count,
	})
	if err != nil {
		return nil, nil, err
	}
	ids, contents := make([]int64, len(written)), make([]int64, len(written))
	for i, w := range written {
		// Of each pair, one is 0.
		ids[i] = value(w.TapeFile.FileID) + value(w.MemberFile)
		contents[i] = value(w.TapeFile.ContentID) + value(w.MemberContent)
	}
	rows, err := q.ListFilesByID(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	files, err := loadFor(ctx, q, toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }), tape)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[int64]File, len(files))
	for _, f := range files {
		byID[f.ID] = f
	}
	entries := make([]TapeEntry, len(written))
	for i, w := range written {
		l := toLocation(w.TapeFile, value(w.MemberOffset), ids[i])
		e := TapeEntry{File: byID[ids[i]], Location: l}
		for _, v := range e.File.Versions {
			at := slices.IndexFunc(v.Locations, func(o Location) bool { return o.TapeFile == l.TapeFile && o.Offset == l.Offset })
			if at >= 0 {
				e.N, e.Location = v.N, v.Locations[at]
			}
		}
		entries[i] = e
	}
	return entries, contents, nil
}

// File returns a file with all its versions.
func (c *Catalog) File(ctx context.Context, id int64) (file File, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		r, err := q.GetFile(ctx, id)
		if err != nil {
			return unlessMissing(err, "There is no such file in the catalog.")
		}
		files, err := load(ctx, q, []row{row(r)})
		if err == nil {
			file = files[0]
		}
		return err
	})
	return file, err
}

// FilesAt returns the files that a collection has at some paths, by their path, also those
// that are not on the NAS any more. A path without one is missing.
func (c *Catalog) FilesAt(ctx context.Context, slug string, paths []string) (files map[string]File, err error) {
	files = make(map[string]File, len(paths))
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		collections, err := In(ctx, q).Collections()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(collections, func(c Collection) bool { return c.Slug == slug })
		if i < 0 {
			return nil
		}
		dirs := map[string]int64{} // 0 for one that is not there
		var ids []int64
		for _, path := range paths {
			folder, name := split(path)
			dir, known := dirs[folder]
			if !known {
				found, err := findDir(ctx, q, collections[i].ID, folder)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				dir, dirs[folder] = found.ID, found.ID
			}
			if dir == 0 {
				continue
			}
			f, err := q.FindFile(ctx, gen.FindFileParams{DirID: dir, Name: name})
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			ids = append(ids, f.ID)
		}
		for part := range slices.Chunk(ids, paging.MaxLimit) {
			some, err := In(ctx, q).FilesByID(part)
			if err != nil {
				return err
			}
			for _, f := range some {
				files[f.Path] = f
			}
		}
		return nil
	})
	return files, err
}

// FindSHA256 returns the files of a collection that have a content now or had it
// in a version that is on tape, the oldest entry first.
func (c *Catalog) FindSHA256(ctx context.Context, collection int64, hash SHA256, page paging.Request) (paging.Page[File], error) {
	var after afterID
	if err := page.After(&after); err != nil {
		return paging.Page[File]{}, err
	}
	var files []File
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		content, err := q.FindContent(ctx, gen.FindContentParams{CollectionID: collection, Sha256: hash[:]})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := q.ListFilesWithContent(ctx, gen.ListFilesWithContentParams{Content: &content.ID, After: after.ID, Count: int64(page.Limit) + 1})
		if err != nil {
			return err
		}
		files, err = load(ctx, q, toRows(rows, func(r gen.ListFilesWithContentRow) row { return row(r) }))
		return err
	})
	if err != nil {
		return paging.Page[File]{}, err
	}
	return paging.Cut(files, page.Limit, func(f File) any { return afterID{f.ID} }), nil
}

// Item is what is never split across tapes: a folder with everything below it,
// or a single file. A folder that is an item of its own does not belong to the
// item around it.
type Item struct {
	ID         int64
	Collection int64
	Path       string
	Totals
	// Later is the choice of the item: nothing of it that waits is written before the user
	// ticks it. An item that is completely on tape has none to make.
	Later bool
	// Single says that the item is a file and not a folder.
	Single bool
	// ChangedAt is the newest time of modification that a file of it ever had.
	ChangedAt time.Time
}

// Open says whether something of the item is on no readable tape, so that it has a choice.
func (i Item) Open() bool { return i.WaitingFiles+i.LaterFiles > 0 }

// Item returns an item.
func (c *Catalog) Item(ctx context.Context, id int64) (item Item, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		r, err := q.GetItem(ctx, id)
		if err != nil {
			return unlessMissing(err, "There is no such item.")
		}
		items, err := toItems(ctx, q, []gen.Item{r})
		if err == nil {
			item = items[0]
		}
		return err
	})
	return item, err
}

// WaitingItems returns the items of a collection with files that wait for a tape,
// the oldest first.
func (c *Catalog) WaitingItems(ctx context.Context, collection int64, page paging.Request) (paging.Page[Item], error) {
	var after afterItem
	if err := page.After(&after); err != nil {
		return paging.Page[Item]{}, err
	}
	var items []Item
	err := c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListWaitingItems(ctx, gen.ListWaitingItemsParams{Collection: collection, After: after.Item, Count: int64(page.Limit) + 1})
		if err != nil {
			return err
		}
		items, err = toItems(ctx, q, rows)
		return err
	})
	if err != nil {
		return paging.Page[Item]{}, err
	}
	return paging.Cut(items, page.Limit, func(i Item) any { return afterItem{i.ID} }), nil
}

func toItems(ctx context.Context, q *gen.Queries, rows []gen.Item) ([]Item, error) {
	dirs := make([]int64, len(rows))
	for i, r := range rows {
		dirs[i] = r.DirID
	}
	paths, err := folderPaths(ctx, q, dirs)
	if err != nil {
		return nil, err
	}
	items := make([]Item, len(rows))
	for i, r := range rows {
		path := paths[r.DirID]
		if r.Name != "" {
			path = join(path, r.Name)
		}
		items[i] = Item{
			ID: r.ID, Collection: r.CollectionID, Path: path,
			Totals: Totals{r.Files, r.Bytes, r.WaitingFiles, r.WaitingBytes, r.LaterFiles, r.LaterBytes, r.GoneFiles},
			Later:  r.Later != 0, Single: r.Name != "", ChangedAt: time.Unix(0, r.Changed),
		}
	}
	return items, nil
}

// row is a file as every query returns it.
type row struct {
	File         gen.File
	CollectionID int64
}

func toRows[T any](rows []T, convert func(T) row) []row {
	result := make([]row, len(rows))
	for i, r := range rows {
		result[i] = convert(r)
	}
	return result
}

// load completes files with their paths, versions and locations. The number of
// queries does not depend on the number of files.
func load(ctx context.Context, q *gen.Queries, rows []row) ([]File, error) {
	return loadFor(ctx, q, rows, 0)
}

// loadFor is load for something about one tape, which is among the places of the files also if it does
// not count yet.
func loadFor(ctx context.Context, q *gen.Queries, rows []row, tape int64) ([]File, error) {
	var dirs, changed, contents, items, photos, owners, attributes []int64
	seen := func(owner, set *int64) {
		if owner != nil {
			owners = append(owners, *owner)
		}
		if set != nil {
			attributes = append(attributes, *set)
		}
	}
	for _, r := range rows {
		seen(r.File.OwnerID, r.File.AttributesID)
		dirs, items = append(dirs, r.File.DirID), append(items, value(r.File.ItemID))
		if r.File.N > 1 {
			changed = append(changed, r.File.ID)
		}
		if r.File.ContentID != nil {
			contents = append(contents, *r.File.ContentID)
			if media.KindOf(r.File.Name) != media.Other {
				photos = append(photos, *r.File.ContentID)
			}
		}
	}
	paths, err := folderPaths(ctx, q, dirs)
	if err != nil {
		return nil, err
	}
	past := map[int64][]gen.PastVersion{}
	if len(changed) > 0 {
		versions, err := q.ListPastVersions(ctx, changed)
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			past[v.FileID] = append(past[v.FileID], v)
			contents = append(contents, v.ContentID)
			seen(v.OwnerID, v.AttributesID)
		}
	}
	metas, err := loadMeta(ctx, q, owners, attributes)
	if err != nil {
		return nil, err
	}
	known, err := loadContentsFor(ctx, q, contents, tape)
	if err != nil {
		return nil, err
	}
	later, err := q.ListLaterItems(ctx, distinct(items))
	if err != nil {
		return nil, err
	}
	details, err := photoDetails(ctx, q, distinct(photos))
	if err != nil {
		return nil, err
	}

	files := make([]File, len(rows))
	for i, r := range rows {
		f := r.File
		file := File{
			ID: f.ID, Collection: r.CollectionID, Item: value(f.ItemID), Path: join(paths[f.DirID], f.Name),
			NAS: nasStatuses[f.Nas], MovedTo: value(f.MovedTo), ChangedBy: f.ScanID,
		}
		for _, v := range past[f.ID] {
			version := known[v.ContentID].version(v.N, v.Size, v.Mtime)
			metas.addTo(&version, v.OwnerID, v.AttributesID)
			file.Versions = append(file.Versions, version)
		}
		current := known[value(f.ContentID)]
		file.Version = current.version(f.N, f.Size, f.Mtime)
		metas.addTo(&file.Version, f.OwnerID, f.AttributesID)
		file.Versions = append(file.Versions, file.Version)
		if d, ok := details[value(f.ContentID)]; ok && media.KindOf(f.Name) != media.Other {
			file.Photo = &d
		}
		file.contentOnNAS = file.NAS == Present || current.onNAS
		// The catalog keeps an earlier version only if a tape has it, so the path had its time.
		file.NeverHere = file.NAS == Moved && len(past[f.ID]) == 0 && !slices.ContainsFunc(current.locations, func(l Location) bool { return l.WrittenAs == f.ID })
		// Of a file that is gone, others have the content, and one that is ticked is enough.
		file.later = file.NAS != Present && !current.chosen || file.NAS == Present && slices.Contains(later, file.Item)
		files[i] = file
	}
	return files, nil
}

// content is what the catalog knows about a content. The zero value stands for
// one that nobody has read.
type content struct {
	hash      *SHA256
	kind      string // the MIME type
	size      int64
	onNAS     bool
	chosen    bool // a file on the NAS has it whose item is not kept for later
	locations []Location
}

func (c content) version(n, size, mtime int64) Version {
	return Version{N: n, Size: size, ModTime: time.Unix(0, mtime), SHA256: c.hash, Type: c.kind, Locations: c.locations}
}

func loadContents(ctx context.Context, q *gen.Queries, ids []int64) (map[int64]content, error) {
	return loadContentsFor(ctx, q, ids, 0)
}

func loadContentsFor(ctx context.Context, q *gen.Queries, ids []int64, tape int64) (map[int64]content, error) {
	known := map[int64]content{}
	ids = distinct(ids)
	if len(ids) == 0 {
		return known, nil
	}
	nullable := make([]*int64, len(ids))
	for i := range ids {
		nullable[i] = &ids[i]
	}
	rows, err := q.ListContents(ctx, ids)
	if err != nil {
		return nil, err
	}
	types := map[int64]string{}
	for _, r := range rows {
		if r.Content.TypeID != nil {
			types[*r.Content.TypeID] = ""
		}
	}
	if len(types) > 0 {
		names, err := q.ListContentTypes(ctx, slices.Collect(maps.Keys(types)))
		if err != nil {
			return nil, err
		}
		for _, t := range names {
			types[t.ID] = t.Name
		}
	}
	for _, r := range rows {
		hash := SHA256(r.Content.Sha256)
		known[r.Content.ID] = content{hash: &hash, kind: types[value(r.Content.TypeID)], size: r.Content.Size, onNAS: r.OnNas != 0, chosen: r.Chosen != 0}
	}
	add := func(id int64, l Location) {
		c := known[id]
		c.locations = append(c.locations, l)
		known[id] = c
	}
	direct, err := q.ListDirectLocations(ctx, gen.ListDirectLocationsParams{Contents: nullable, Tape: tape})
	if err != nil {
		return nil, err
	}
	for _, t := range direct {
		add(value(t.ContentID), toLocation(t, 0, value(t.FileID)))
	}
	packed, err := q.ListPackLocations(ctx, gen.ListPackLocationsParams{Contents: ids, Tape: tape})
	if err != nil {
		return nil, err
	}
	for _, p := range packed {
		add(p.ContentID, toLocation(p.TapeFile, p.Offset, p.FileID))
	}
	for _, c := range known {
		for i, l := range c.locations {
			if l.Pack != 0 {
				c.locations[i].PackSize, c.locations[i].Size = l.Size, c.size // and not that of the pack
			}
		}
		slices.SortFunc(c.locations, func(a, b Location) int { return cmp.Compare(a.TapeFile, b.TapeFile) })
	}
	return known, nil
}

func toLocation(t gen.TapeFile, offset, file int64) Location {
	return Location{
		TapeFile: t.ID, Tape: t.TapeID, Partition: t.Partition, Block: t.StartBlock,
		Pack: value(t.PackID), Offset: offset, PartOffset: t.PartOffset, Size: t.Size, PartSHA256: hashOf(t.PartSha256),
		WrittenAs: file, Job: value(t.JobID), WrittenAt: time.Unix(t.WrittenAt, 0), VerifiedAt: unixOrNil(t.VerifiedAt),
		Readable: t.Readable != 0, Name: t.Name,
	}
}

func hashOf(sum []byte) *SHA256 {
	if sum == nil {
		return nil
	}
	return new(SHA256(sum))
}

// folderPaths returns the paths of directories.
func folderPaths(ctx context.Context, q *gen.Queries, dirs []int64) (map[int64]string, error) {
	names, err := q.ListDirNames(ctx, distinct(dirs))
	if err != nil {
		return nil, err
	}
	// The names further up are in front.
	slices.SortFunc(names, func(a, b gen.ListDirNamesRow) int { return cmp.Compare(b.Depth, a.Depth) })
	paths := map[int64]string{}
	for _, n := range names {
		paths[n.DirID] = join(paths[n.DirID], n.Name)
	}
	return paths, nil
}

func distinct(ids []int64) []int64 {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	return slices.Compact(ids)
}

var errNoSuchFile = fault.New(fault.NotFound, "There is no such file in the catalog.")
