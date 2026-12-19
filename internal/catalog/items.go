package catalog

import "github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"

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
func (t Tx) PutIntoItems(collection int64, files []Misplaced) error {
	targets := map[ItemPlace]int64{}
	left := map[int64]bool{}
	for _, f := range files {
		item, ok := targets[f.Target]
		if !ok {
			var err error
			if item, err = itemIn(t.ctx, t.q, collection, f.Target.Folder, f.Target.Name); err != nil {
				return err
			}
			targets[f.Target] = item
		}
		if err := t.q.SetFileItem(t.ctx, gen.SetFileItemParams{Item: &item, ID: f.File}); err != nil {
			return err
		}
		left[f.Item], left[item] = true, true // the new one is empty if the file has stayed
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

// PreviewFile is a file as far as a preview of other settings needs it.
type PreviewFile struct {
	Name    string
	Size    int64
	Waiting bool // no readable tape has its content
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
		files[i] = PreviewFile{Name: r.Name, Size: r.Size, Waiting: r.Waiting != 0}
		if r.ItemDir != nil {
			files[i].Keeps = &ItemPlace{Folder: *r.ItemDir, Name: *r.ItemName}
		}
	}
	return files, err
}

// FolderStats is Catalog.FolderStats in the transaction.
func (t Tx) FolderStats() ([]FolderStats, error) { return folderStats(t.ctx, t.q) }
