package catalog

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is what the package collection needs to put the files into their items, and
// to say what other settings would do. It decides which item a file belongs to.

// Marker is the name of the file that makes a folder an item. Triggers have it too.
const Marker = ".tapeshelf-item"

// ItemFolder is a folder on the way to the files of an item.
type ItemFolder struct {
	ID     int64 // 0 if the collection never had a file there
	Name   string
	Marked bool // it has a Marker on the NAS
}

// ItemFolders returns the folders directly in a folder that have files on the NAS, by
// name.
func (t Tx) ItemFolders(folder int64) ([]ItemFolder, error) {
	rows, err := t.q.ListItemDirs(t.ctx, &folder)
	folders := make([]ItemFolder, len(rows))
	for i, r := range rows {
		folders[i] = ItemFolder{r.ID, r.Name, r.Marked != 0}
	}
	return folders, err
}

// ItemFolder returns the folder with a name in another one.
func (t Tx) ItemFolder(folder int64, name string) (ItemFolder, error) {
	if folder == 0 {
		return ItemFolder{Name: name}, nil
	}
	r, err := t.q.FindItemDir(t.ctx, gen.FindItemDirParams{ParentID: &folder, Name: name})
	return ItemFolder{r.ID, name, r.Marked != 0}, ignoreMissing(err)
}

// ItemFolderAt returns the folder with a path in the tree of a collection.
func (t Tx) ItemFolderAt(collection int64, path string) (ItemFolder, error) {
	root, err := t.q.GetRootDir(t.ctx, collection)
	if err != nil || path == "" {
		return ItemFolder{ID: root.ID}, err
	}
	above, name := split(path)
	dir, err := findDir(t.ctx, t.q, collection, above)
	if err != nil {
		return ItemFolder{Name: name}, ignoreMissing(err)
	}
	return t.ItemFolder(dir.ID, name)
}

// ItemPlace is where an item is.
type ItemPlace struct {
	// Folder is the item, or with Name the folder in which the item, a file, lies.
	Folder int64
	Name   string
}

// Misplaced is a file that should be in another item.
type Misplaced struct {
	File   int64
	Name   string
	Item   int64     // in which it is, or 0
	Target ItemPlace // in which it should be
}

// Misplaced returns the files on the NAS directly in a folder that are not in the item
// to which they belong, by name, from the first one after a name. The item is a folder,
// or with 0 each file is one of its own. It leaves out the files of an item that a tape
// has, because they stay in it.
func (t Tx) Misplaced(folder, item int64, after string, limit int) ([]Misplaced, error) {
	ask := gen.ListMisplacedFilesParams{Dir: folder, After: after, ItemDir: item, Count: int64(limit)}
	if item == 0 {
		ask.ItemDir, ask.Single = folder, 1
	}
	rows, err := t.q.ListMisplacedFiles(t.ctx, ask)
	files := make([]Misplaced, len(rows))
	for i, r := range rows {
		files[i] = Misplaced{File: r.ID, Name: r.Name, Item: value(r.ItemID), Target: ItemPlace{Folder: ask.ItemDir}}
		if item == 0 {
			files[i].Target.Name = r.Name
		}
	}
	return files, err
}

// PutIntoItems puts files into the items to which they belong, and deletes the items
// that are empty then. A file of an item that a tape has got meanwhile stays.
//
// An item is kept for later from then on if one of those was whose files it gets. later is
// the choice of a new item with files that were in none.
func (t Tx) PutIntoItems(collection int64, files []Misplaced, later bool) error {
	targets := map[ItemPlace]int64{}
	left := map[int64]bool{}
	items := newItems{later: later, from: map[int64]bool{}}
	for _, f := range files {
		item, ok := targets[f.Target]
		if !ok {
			var err error
			if item, err = items.rebuilt(t.ctx, t.q, collection, f.Target); err != nil {
				return err
			}
			targets[f.Target] = item
		}
		if f.Item != 0 {
			if err := items.replaces(t.ctx, t.q, item, f.Item); err != nil {
				return err
			}
		}
		if err := t.q.SetFileItem(t.ctx, gen.SetFileItemParams{Item: &item, ID: f.File}); err != nil {
			return err
		}
		left[f.Item], left[item] = true, true // the new one is empty if the file has stayed
	}
	if err := items.inherit(t.ctx, t.q); err != nil {
		return err
	}
	return inParts(t.ctx, left, t.q.DeleteItemsWithoutFiles)
}

// ItemsChanged notes that something has changed on which the items of a collection
// depend. Markers do it by themselves.
func (t Tx) ItemsChanged(collection int64) error { return t.q.SetItemsBehind(t.ctx, collection) }

// ItemsCurrent notes that all files are in their items. It says no if something has
// changed since ItemsBehind had the value behind.
func (t Tx) ItemsCurrent(collection, behind int64) (bool, error) {
	n, err := t.q.SetItemsCurrent(t.ctx, gen.SetItemsCurrentParams{ID: collection, ItemsBehind: behind})
	return n == 1, err
}

// ItemToPlan is what waits of an item, as far as the planner of volumes needs it.
type ItemToPlan struct {
	ID     int64
	Folder int64 // the item, or the folder in which a Single one lies
	Files  int64 // that wait
	Bytes  int64
	Single bool // the item is a file
	OnTape bool // something of it was written
}

// ItemsToPlan returns the items of a collection with files that wait for a tape, by their
// number, from the first one after a number. The oldest item has the smallest number.
func (t Tx) ItemsToPlan(collection, after int64, limit int) ([]ItemToPlan, error) {
	rows, err := t.q.ListItemsToPlan(t.ctx, gen.ListItemsToPlanParams{Collection: collection, After: after, Count: int64(limit)})
	items := make([]ItemToPlan, len(rows))
	for i, r := range rows {
		items[i] = ItemToPlan{r.ID, r.DirID, r.WaitingFiles, r.WaitingBytes, r.Single != 0, r.OnTape != 0}
	}
	return items, err
}

// TapesOfFolders returns for each folder the tapes, by their numbers in the catalog, that
// have something of what is in it.
func (t Tx) TapesOfFolders(folders []int64) (map[int64][]int64, error) {
	tapes := map[int64][]int64{}
	for part := range slices.Chunk(folders, atOnce) {
		rows, err := t.q.ListTapesOfDirs(t.ctx, part)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			tapes[r.DirID] = append(tapes[r.DirID], r.TapeID)
		}
	}
	return tapes, nil
}

// Unverified returns how much of what waits of each item a tape has already. A job has
// written it, and nobody has read it back yet.
func (t Tx) Unverified(tape int64) (map[int64]Amount, error) {
	rows, err := t.q.SumUnverifiedByItem(t.ctx, tape)
	items := make(map[int64]Amount, len(rows))
	for _, r := range rows {
		items[r.ItemID] = Amount{r.Files, r.Bytes}
	}
	return items, err
}

// WaitAgain returns the items with files that were read back on a tape and wait now, because no tape that
// counts has them.
func (c *Catalog) WaitAgain(ctx context.Context, tape int64) ([]int64, error) {
	return c.store.Read().ListItemsWaitingAgain(ctx, tape)
}

// Part is the beginning of a file that tapes have.
type Part struct {
	Bytes int64
	Tape  int64 // that has the end of it
	// Unread means that nobody has read back what Tape has last.
	Unread bool
	// HashState is the state of a SHA-256 over these bytes, as Written.HashState. It is nil
	// if nobody has stored it.
	HashState []byte
}

// Begun returns how far tapes have the files that are items by themselves, as they are now.
// What was not read back yet counts only on the tapes for which unread says so: those that a
// job can go on with. A file of which no tape has the beginning is missing.
func (t Tx) Begun(items []int64, unread func(tape int64) bool) (map[int64]Part, error) {
	begun := map[int64]Part{}
	for some := range slices.Chunk(items, atOnce) {
		rows, err := t.q.ListPartsOfItems(t.ctx, some)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(rows, func(a, b gen.ListPartsOfItemsRow) int {
			return cmp.Or(cmp.Compare(a.PartOffset, b.PartOffset), cmp.Compare(a.TapeID, b.TapeID))
		})
		for _, r := range rows {
			if r.Readable == 0 && !unread(r.TapeID) {
				continue
			}
			if so := begun[r.ID]; r.PartOffset <= so.Bytes && r.PartOffset+r.Size > so.Bytes {
				begun[r.ID] = Part{r.PartOffset + r.Size, r.TapeID, r.Readable == 0, r.HashState}
			}
		}
	}
	return begun, nil
}

// Begun says how far the tapes have an item that is a file by itself. What was not read back
// yet counts only on the given tape.
func (c *Catalog) Begun(ctx context.Context, item, tape int64) (part Part, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		begun, err := In(ctx, q).Begun([]int64{item}, func(t int64) bool { return t == tape })
		part = begun[item]
		return err
	})
	return part, err
}

// ItemPath returns the path of an item.
func (t Tx) ItemPath(id int64) (string, error) {
	row, err := t.q.GetItem(t.ctx, id)
	if err != nil {
		return "", err
	}
	items, err := toItems(t.ctx, t.q, []gen.Item{row})
	if err != nil {
		return "", err
	}
	return items[0].Path, nil
}

// PreviewFile is a file as far as a preview of other settings needs it.
type PreviewFile struct {
	Name    string
	Size    int64
	Unsaved bool // no readable tape has its content
	// Later is the choice of the item in which the file is now, or nil.
	Later *bool
	// Keeps is the item in which the file stays because a tape has something of it, or
	// nil.
	Keeps *ItemPlace
}

// PreviewFiles returns the files on the NAS directly in a folder, by name, from the
// first one after a name.
func (t Tx) PreviewFiles(folder int64, after string, limit int) ([]PreviewFile, error) {
	rows, err := t.q.ListFilesToPreview(t.ctx, gen.ListFilesToPreviewParams{Dir: folder, After: after, Count: int64(limit)})
	files := make([]PreviewFile, len(rows))
	for i, r := range rows {
		files[i] = PreviewFile{Name: r.Name, Size: r.Size, Unsaved: r.Unsaved != 0}
		if r.Later >= 0 {
			files[i].Later = new(r.Later != 0)
		}
		if r.ItemDir != nil {
			files[i].Keeps = &ItemPlace{Folder: *r.ItemDir, Name: *r.ItemName}
		}
	}
	return files, err
}

// FolderStats is Catalog.FolderStats in the transaction.
func (t Tx) FolderStats() ([]FolderStats, error) { return folderStats(t.ctx, t.q) }

// FolderSums is FolderStats without the details of each folder, which take most of its time.
func (t Tx) FolderSums() ([]FolderStats, error) {
	rows, err := t.q.ListFolderSums(t.ctx)
	if err != nil {
		return nil, err
	}
	all := make([]FolderStats, len(rows))
	for i, r := range rows {
		all[i] = FolderStats{Path: join(r.Parent, r.Name), ScannedAt: time.Unix(r.StartedAt, 0), Amount: Amount{r.Files, r.Bytes}}
	}
	return all, nil
}
