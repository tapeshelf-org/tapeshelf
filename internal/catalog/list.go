package catalog

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file lists what is directly in a folder: first the folders, then the files, each
// by name.
//
// Totals say at once whether a folder has files that wait for a tape, are kept for later or
// were written to a tape. Nothing says it for those that are deleted or only on a tape,
// because that depends on the other files with the same content. So the list looks into each folder
// that has files which are gone, until it finds one. That can take long, and so can a
// folder with a million files of which a few match. So a request reads only a certain
// number of rows, and the cursor says where the next one goes on.

// Listing says what a list shows.
type Listing struct {
	Filter Filter
	// Tape limits the list to what was written to a tape under the path that it shows.
	// 0 is for all.
	Tape int64
	// OnlyFolders leaves out the files.
	OnlyFolders bool
}

// Entry is a folder or a file in a list. The other one is nil.
type Entry struct {
	Folder *ListedFolder
	File   *File
}

// ListedFolder is a folder with what a list shows of it.
type ListedFolder struct {
	Folder
	Item       int64 // the item that is this folder, or 0
	HasFolders bool
	// Tapes have what can come back under this path: what was written under it, also in an
	// earlier version, and what was written under another one before it was moved here, or
	// because it has the same content. It is here too if it was not read back or the tape
	// does not count any more. In the list of one tape, they have only what was written under
	// this path, because that is what the tape shows.
	Tapes []FolderOnTape
}

// FolderOnTape is how much of a folder a tape has.
type FolderOnTape struct {
	Tape int64
	Amount
}

// afterListed is a place in a list.
type afterListed struct {
	List string `json:"entries"`
	// Folder is the last one that was decided.
	Folder []byte `json:"folder,omitempty"`
	// Dir and Name are how far the search in the folder behind it got.
	Dir  int64  `json:"dir,omitempty"`
	Name []byte `json:"name,omitempty"`
	// Files is true behind the last folder, and then Name is that of a file.
	Files bool `json:"files,omitempty"`
}

// rowsForPage is how many files one request reads at most to fill a page.
const rowsForPage = 5000

type lister struct {
	Tx
	Listing
	folder Folder
	result *paging.Filler[Entry]
	rows   int // that may still be read
}

// List returns what is directly in a folder of a collection, "" for the storage
// directory. A page can have fewer entries than the limit, even none, and still be
// followed by another one.
func (t Tx) List(collection int64, folder string, listing Listing, page paging.Request) (paging.Page[Entry], error) {
	none := paging.Page[Entry]{}
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return none, unlessMissing(err, "There is no such folder in the catalog.")
	}
	list := fmt.Sprint(dir.ID, " ", listing.Filter, " ", listing.Tape, " ", listing.OnlyFolders)
	at := afterListed{List: list}
	if err := page.After(&at); err != nil {
		return none, err
	}
	if at.List != list {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	l := lister{t, listing, toFolder(dir, folder), paging.Fill[Entry](page), rowsForPage}
	if most, _ := listing.Filter.count(l.folder.Totals); most == 0 {
		return none, nil
	}
	next, err := l.folders(&at, page.Limit)
	if err == nil && next && !listing.OnlyFolders {
		next, err = l.files(&at, page.Limit)
	}
	if err != nil {
		return none, err
	}
	if !next {
		return l.result.Stop(at), nil
	}
	return l.result.End(), nil
}

// ListedFolder returns a folder of a collection as the list of the folder above it shows it,
// "" for the storage directory.
func (t Tx) ListedFolder(collection int64, path string) (ListedFolder, error) {
	dir, err := findDir(t.ctx, t.q, collection, path)
	if err != nil {
		return ListedFolder{}, unlessMissing(err, "There is no such folder in the catalog.")
	}
	l := lister{Tx: t}
	listed, err := l.complete([]gen.Dir{dir})
	if err != nil {
		return ListedFolder{}, err
	}
	listed[0].Path = path
	return listed[0], nil
}

// mostMoves is how often a file can have been moved before nobody follows it any more.
const mostMoves = 20

// WentTo returns the path to which the first file of a folder was moved, and "" for a folder that is
// not MovedAway. It reads one row for each folder on the way to this file, however many there are.
func (t Tx) WentTo(folder Folder) (string, error) {
	if !folder.MovedAway() {
		return "", nil
	}
	// Every file in it was moved, so the first one that is looked at will do.
	file, err := t.q.FirstMovedFile(t.ctx, folder.ID)
	for dir := folder.ID; errors.Is(err, sql.ErrNoRows); file, err = t.q.FirstMovedFile(t.ctx, dir) {
		if dir, err = t.q.FirstDirWithMoved(t.ctx, &dir); err != nil {
			return "", ignoreMissing(err)
		}
	}
	if err != nil {
		return "", err
	}
	for range mostMoves {
		if file.Nas != 2 || file.MovedTo == nil {
			break
		}
		next, err := t.q.GetFile(t.ctx, *file.MovedTo)
		if err != nil {
			return "", err
		}
		file = next.File
	}
	paths, err := t.Paths([]int64{file.ID})
	return paths[file.ID], err
}

// folders adds the folders. It returns false if it had to stop before the last one.
func (l *lister) folders(at *afterListed, limit int) (bool, error) {
	for !at.Files {
		count := limit + 1
		dirs, err := l.q.ListDirs(l.ctx, gen.ListDirsParams{Parent: &l.folder.ID, After: string(at.Folder), Count: int64(count)})
		if err != nil {
			return false, err
		}
		listed, err := l.complete(dirs)
		if err != nil {
			return false, err
		}
		l.rows -= len(dirs) / 10 // they are read much faster than files
		for i := range listed {
			shown, decided, err := l.shows(&listed[i], at)
			if err != nil || !decided {
				return false, err
			}
			at.Folder, at.Dir, at.Name = []byte(dirs[i].Name), 0, nil
			if shown && !l.result.Add(Entry{Folder: &listed[i]}, *at) {
				return false, nil
			}
		}
		if len(dirs) < count {
			at.Files, at.Folder = true, nil
		} else if l.rows <= 0 {
			return false, nil
		}
	}
	return true, nil
}

// complete adds to folders what the list shows besides their totals.
func (l *lister) complete(dirs []gen.Dir) ([]ListedFolder, error) {
	ids, listed := make([]int64, len(dirs)), make([]ListedFolder, len(dirs))
	place := map[int64]*ListedFolder{}
	for i, d := range dirs {
		ids[i], listed[i].Folder = d.ID, toFolder(d, join(l.folder.Path, d.Name))
		place[d.ID] = &listed[i]
	}
	if len(ids) == 0 {
		return nil, nil
	}
	tapes, err := l.tapesIn(ids, l.Tape == 0)
	if err != nil {
		return nil, err
	}
	for dir, on := range tapes {
		place[dir].Tapes = on
	}
	items, err := l.q.ListItemsAtDirs(l.ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, i := range items {
		place[i.DirID].Item = i.ID
	}
	parents, err := l.q.ListDirsWithDirs(l.ctx, ids)
	for _, id := range parents {
		place[id].HasFolders = true
	}
	return listed, err
}

// tapesIn returns what the tapes have of directories, by tape. Without moved, it is only what was
// written under their paths.
func (t Tx) tapesIn(dirs []int64, moved bool) (map[int64][]FolderOnTape, error) {
	written, err := t.q.ListTapesIn(t.ctx, dirs)
	if err != nil {
		return nil, err
	}
	tapes := map[int64][]FolderOnTape{}
	for _, r := range written {
		tapes[r.DirID] = append(tapes[r.DirID], FolderOnTape{r.TapeID, Amount{Files: r.Files, Bytes: r.Bytes}})
	}
	if !moved {
		return tapes, nil
	}
	others, err := t.q.ListMovedTapesIn(t.ctx, dirs)
	for _, r := range others {
		tapes[r.DirID] = addToTape(tapes[r.DirID], r.TapeID, Amount{Files: r.Files, Bytes: r.Bytes})
	}
	return tapes, err
}

// addToTape adds something to a list by tape.
func addToTape(tapes []FolderOnTape, tape int64, n Amount) []FolderOnTape {
	i, known := slices.BinarySearchFunc(tapes, tape, func(on FolderOnTape, tape int64) int { return cmp.Compare(on.Tape, tape) })
	if !known {
		tapes = slices.Insert(tapes, i, FolderOnTape{Tape: tape})
	}
	tapes[i].Add(n)
	return tapes
}

// onTapes returns what the tapes have of a file, as ListedFolder.Tapes counts it.
func (f File) onTapes() (tapes []FolderOnTape) {
	if f.NeverHere {
		return nil
	}
	var seen []SHA256
	for _, v := range f.Versions {
		if v.SHA256 == nil || slices.Contains(seen, *v.SHA256) {
			continue
		}
		seen = append(seen, *v.SHA256)
		moved := map[int64]int64{} // how many bytes of it a tape has, written under another path
		for n, l := range v.Locations {
			if l.WrittenAs != f.ID {
				moved[l.Tape] = min(v.Size, moved[l.Tape]+l.Size)
				continue
			}
			amount := Amount{Files: 1, Bytes: l.Size}
			if n > 0 && l.PartSHA256 != nil && v.Locations[n-1].Tape == l.Tape {
				amount.Files = 0 // one more piece of the same file
			}
			tapes = addToTape(tapes, l.Tape, amount)
		}
		for tape, bytes := range moved {
			here := slices.ContainsFunc(v.Locations, func(l Location) bool { return l.Tape == tape && l.WrittenAs == f.ID })
			if !here && v.Size > 0 {
				tapes = addToTape(tapes, tape, Amount{Files: 1, Bytes: bytes})
			}
		}
	}
	return tapes
}

// shows says whether the list has a folder. It is not decided if that would take too
// long; then at is how far it got.
func (l *lister) shows(f *ListedFolder, at *afterListed) (shown, decided bool, err error) {
	if l.Tape != 0 && !slices.ContainsFunc(f.Tapes, func(t FolderOnTape) bool { return t.Tape == l.Tape }) {
		return false, true, nil
	}
	if most, known := l.Filter.count(f.Totals); known || most == 0 {
		return most > 0, true, nil
	}
	if at.Dir == 0 {
		at.Dir = f.ID
	}
	for l.rows > 0 {
		const count = 250
		files, last, err := l.read(at.Dir, at.Name, count)
		if err != nil || len(files) > 0 {
			return len(files) > 0, true, err
		}
		if last != nil {
			at.Name = last
			continue
		}
		at.Name = nil
		l.rows -= 20 // finding the next folder takes about as long
		at.Dir, err = climb(l.ctx, l.q, f.ID, at.Dir, func(parent int64, after string) (int64, error) {
			return l.q.NextDirWithGone(l.ctx, gen.NextDirWithGoneParams{Parent: &parent, After: after})
		})
		if errors.Is(err, sql.ErrNoRows) {
			return false, true, nil
		}
		if err != nil {
			return false, false, err
		}
	}
	return false, false, nil
}

// read reads some files directly in a folder and returns those that the list has. last is
// the name of the last one that it has read, or nil if there are no more.
func (l *lister) read(dir int64, after []byte, count int) (files []File, last []byte, err error) {
	rows, err := l.q.ListFilesIn(l.ctx, gen.ListFilesInParams{Dir: dir, After: string(after), Count: int64(count)})
	if err != nil {
		return nil, nil, err
	}
	l.rows -= len(rows)
	var candidates []row
	for _, r := range rows {
		if l.Filter.mayShow(r.File.Nas, r.Archived != 0) {
			candidates = append(candidates, row{r.File, r.CollectionID})
		}
	}
	if len(rows) == count {
		last = []byte(rows[count-1].File.Name)
	}
	if len(candidates) == 0 {
		return nil, last, nil
	}
	files, err = load(l.ctx, l.q, candidates)
	return slices.DeleteFunc(files, func(f File) bool { return !l.Filter.shows(f) || l.Tape != 0 && !f.writtenTo(l.Tape) }), last, err
}

// writtenTo says whether a version of the file was written to a tape under this path.
func (f File) writtenTo(tape int64) bool {
	return slices.ContainsFunc(f.Versions, func(v Version) bool {
		return slices.ContainsFunc(v.Locations, func(l Location) bool { return l.Tape == tape && l.WrittenAs == f.ID })
	})
}

// files adds the files. It returns false if it had to stop before the last one.
func (l *lister) files(at *afterListed, limit int) (bool, error) {
	count := limit + 1
	if l.Filter != AllFiles || l.Tape != 0 {
		count = max(count, 250) // because some are left out
	}
	for l.rows > 0 {
		files, last, err := l.read(l.folder.ID, at.Name, count)
		if err != nil {
			return false, err
		}
		for i := range files {
			_, name := split(files[i].Path)
			at.Name = []byte(name)
			if !l.result.Add(Entry{File: &files[i]}, *at) {
				return false, nil
			}
		}
		if last == nil {
			return true, nil
		}
		at.Name = last
	}
	return false, nil
}

// TapeEntries returns what was written to a tape from a folder and all folders below it,
// in the order of its place there. A page can have fewer entries than the limit, even
// none, and still be followed by another one.
func (t Tx) TapeEntries(tape int64, folder string, page paging.Request) (paging.Page[TapeEntry], error) {
	none := paging.Page[TapeEntry]{}
	var at afterBlock
	if err := page.After(&at); err != nil {
		return none, err
	}
	count := page.Limit + 1
	if folder != "" {
		count = max(count, 250) // because some are left out
	}
	result := paging.Fill[TapeEntry](page)
	for read := 0; read < rowsForPage; read += count {
		entries, _, err := tapeEntries(t.ctx, t.q, tape, at, int64(count))
		if err != nil {
			return none, err
		}
		for _, e := range entries {
			at = behind(e)
			if (folder == "" || strings.HasPrefix(e.File.Path, folder+"/")) && !result.Add(e, at) {
				return result.Stop(at), nil
			}
		}
		if len(entries) < count {
			return result.End(), nil
		}
	}
	return result.Stop(at), nil
}

// ItemByID returns an item.
func (t Tx) ItemByID(id int64) (Item, error) {
	r, err := t.q.GetItem(t.ctx, id)
	if err != nil {
		return Item{}, unlessMissing(err, "There is no such item.")
	}
	items, err := toItems(t.ctx, t.q, []gen.Item{r})
	if err != nil {
		return Item{}, err
	}
	return items[0], nil
}

// ItemTapes returns the tapes that have something of some items, as ListedFolder.Tapes
// does. The number of queries does not depend on the number of items.
func (t Tx) ItemTapes(ids []int64) (map[int64][]FolderOnTape, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := t.q.ListItemsByID(t.ctx, ids)
	if err != nil {
		return nil, err
	}
	var dirs []int64
	itemAt := map[int64]int64{}
	for _, i := range items {
		if i.Name == "" {
			dirs, itemAt[i.DirID] = append(dirs, i.DirID), i.ID
		}
	}
	result := map[int64][]FolderOnTape{}
	if len(dirs) > 0 {
		tapes, err := t.tapesIn(dirs, true)
		if err != nil {
			return nil, err
		}
		for dir, on := range tapes {
			result[itemAt[dir]] = on
		}
	}
	if len(dirs) == len(items) {
		return result, nil
	}
	// The others are single files, and nothing counts what the tapes have of these.
	rows, err := t.q.ListFilesThatAreItems(t.ctx, ids)
	if err != nil {
		return nil, err
	}
	files, err := load(t.ctx, t.q, toRows(rows, func(r gen.ListFilesThatAreItemsRow) row { return row{r.File, r.CollectionID} }))
	if err != nil {
		return nil, err
	}
	for at, f := range files {
		result[rows[at].AsItem] = f.onTapes()
	}
	return result, nil
}

// FileByID returns a file with all its versions.
func (t Tx) FileByID(id int64) (File, error) {
	r, err := t.q.GetFile(t.ctx, id)
	if err != nil {
		return File{}, unlessMissing(err, errNoSuchFile.Message)
	}
	files, err := load(t.ctx, t.q, []row{row(r)})
	if err != nil {
		return File{}, err
	}
	return files[0], nil
}

// FilesByID returns files with all their versions, in no order. One that does not exist is
// missing. The number of queries does not depend on the number of files.
func (t Tx) FilesByID(ids []int64) ([]File, error) {
	rows, err := t.q.ListFilesByID(t.ctx, distinct(ids))
	if err != nil {
		return nil, err
	}
	return load(t.ctx, t.q, toRows(rows, func(r gen.ListFilesByIDRow) row { return row(r) }))
}

// Paths returns the paths of files by their ids.
func (t Tx) Paths(files []int64) (map[int64]string, error) { return filePaths(t.ctx, t.q, files) }
