package catalog

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file lists the folders of a snapshot as they were then, and what is different between two
// snapshots that follow each other. The view snapshot_differences decides what that is, and the
// table snapshot_folders has the sums of it, so a list needs to look only at the files that it
// shows.

// Only says which files of a snapshot a list shows. The first three compare it with the snapshot
// before, and the last two with the next one: whoever looks for a deleted file wants the last
// snapshot that has it.
type Only string

const (
	AllOfSnapshot Only = ""
	OnlyNew       Only = "new"
	OnlyChanged   Only = "changed"
	OnlyLeftOut   Only = "left_out" // these cannot come back from this snapshot
	OnlyDeleted   Only = "deleted"
	OnlyReplaced  Only = "replaced" // the next snapshot has another content
)

// Onlys are all of them but AllOfSnapshot.
var Onlys = []Only{OnlyNew, OnlyChanged, OnlyLeftOut, OnlyDeleted, OnlyReplaced}

// ByNext says whether the next snapshot decides which files these are.
func (o Only) ByNext() bool { return o == OnlyDeleted || o == OnlyReplaced }

// kind is the number in the view snapshot_differences.
func (o Only) kind() int64 {
	switch o {
	case OnlyNew:
		return 1
	case OnlyChanged, OnlyReplaced:
		return 2
	case OnlyDeleted:
		return 3
	case OnlyLeftOut:
		return 4
	}
	return 0
}

// Past is what a snapshot has, or a part of it.
type Past struct {
	Snapshot int64
	Only     Only
	Next     int64 // the snapshot after it, needed only for what that decides
}

// changedIn is the snapshot whose differences the list shows.
func (p Past) changedIn() int64 {
	if p.Only.ByNext() {
		return p.Next
	}
	return p.Snapshot
}

// PastFolder is a folder as it was in a snapshot.
type PastFolder struct {
	ID     int64
	Path   string
	Amount // of the files that the list shows, with everything below the folder
	// LeftOut is how many files were there and are not in the snapshot.
	LeftOut int64
	// Different is how many files differ in any way in the snapshot that Past.Only is about.
	Different int64
}

// PastFile is a file as it was in a snapshot. File has only the version of then, except if it was
// left out: then nobody knows what it was like.
type PastFile struct {
	File
	LeftOut bool
	Now     File
}

// PastEntry is a folder or a file in a list. The other one is nil.
type PastEntry struct {
	Folder *PastFolder
	File   *PastFile
}

// FolderAsOf returns a folder of a collection as it was, "" for the storage directory.
func (t Tx) FolderAsOf(collection int64, folder string, p Past) (PastFolder, error) {
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return PastFolder{}, unlessMissing(err, "There is no such folder in the catalog.")
	}
	r, err := t.q.GetDirAsOf(t.ctx, gen.GetDirAsOfParams{Snapshot: p.Snapshot, ChangedIn: p.changedIn(), Dir: dir.ID})
	return toPastFolder(p.Only, folder, gen.ListDirsAsOfRow{
		Dir: dir, Different: r.Different, Files: r.Files, Bytes: r.Bytes, LeftOut: r.LeftOut, New: r.New, NewBytes: r.NewBytes,
		Changed: r.Changed, ChangedBytes: r.ChangedBytes, WasBytes: r.WasBytes, Deleted: r.Deleted, DeletedBytes: r.DeletedBytes,
	}), err
}

func toPastFolder(only Only, path string, r gen.ListDirsAsOfRow) PastFolder {
	f := PastFolder{ID: r.Dir.ID, Path: path, LeftOut: r.LeftOut, Different: r.Different}
	switch only {
	case OnlyNew:
		f.Amount = Amount{Files: r.New, Bytes: r.NewBytes}
	case OnlyChanged:
		f.Amount = Amount{Files: r.Changed, Bytes: r.ChangedBytes}
	case OnlyReplaced:
		f.Amount = Amount{Files: r.Changed, Bytes: r.WasBytes}
	case OnlyDeleted:
		f.Amount = Amount{Files: r.Deleted, Bytes: r.DeletedBytes}
	case OnlyLeftOut:
		f.Amount = Amount{Files: r.LeftOut}
	default:
		f.Amount = Amount{Files: r.Files, Bytes: r.Bytes}
	}
	return f
}

// namesAtOnce is how many files of a folder one query looks through for those that differ, and
// namesForPage how many one request does. That needs no more than an index, so it is much more
// than rowsForPage.
const (
	namesAtOnce  = 10_000
	namesForPage = 60_000
)

// ListAsOf returns what was directly in a folder of a collection, "" for the storage directory:
// the folders by name, then the files. It shows only the folders with files that belong to the
// list. A page can have fewer entries than the limit, even none, and still be followed by another
// one.
func (t Tx) ListAsOf(collection int64, folder string, p Past, page paging.Request) (paging.Page[PastEntry], error) {
	none := paging.Page[PastEntry]{}
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return none, unlessMissing(err, "There is no such folder in the catalog.")
	}
	list := fmt.Sprint(dir.ID, " ", p.Snapshot, " ", p.Only)
	at := afterListed{List: list}
	if err := page.After(&at); err != nil {
		return none, err
	}
	if at.List != list {
		return none, fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	result := paging.Fill[PastEntry](page)
	for rows := rowsForPage; !at.Files; {
		count := page.Limit + 1
		dirs, err := t.q.ListDirsAsOf(t.ctx, gen.ListDirsAsOfParams{
			Snapshot: p.Snapshot, ChangedIn: p.changedIn(), Parent: &dir.ID, After: string(at.Folder), Count: int64(count),
		})
		if err != nil {
			return none, err
		}
		for _, r := range dirs {
			at.Folder = []byte(r.Dir.Name)
			f := toPastFolder(p.Only, join(folder, r.Dir.Name), r)
			if f.Files == 0 && (p.Only != AllOfSnapshot || f.LeftOut == 0) {
				continue
			}
			if !result.Add(PastEntry{Folder: &f}, at) {
				return result.Stop(at), nil
			}
		}
		if len(dirs) < count {
			at.Files, at.Folder = true, nil
		} else if rows -= count; rows <= 0 {
			return result.Stop(at), nil
		}
	}
	for read := 0; read < namesForPage; {
		files, last, looked, err := t.readAsOf(dir.ID, at.Name, p, page.Limit+1)
		if err != nil {
			return none, err
		}
		for i := range files {
			_, name := split(files[i].Path)
			at.Name = []byte(name)
			if !result.Add(PastEntry{File: &files[i]}, at) {
				return result.Stop(at), nil
			}
		}
		if last == nil {
			return result.End(), nil
		}
		at.Name = last
		read += looked
	}
	return result.Stop(at), nil
}

// readAsOf looks through the next files directly in a folder and returns those that the list has,
// by name. last is the name of the last one that it has looked at, or nil if there are no more.
// looked says how much work that was, in names.
func (t Tx) readAsOf(dir int64, after []byte, p Past, count int) (files []PastFile, last []byte, looked int, err error) {
	var ids []int64
	if p.Only == AllOfSnapshot {
		count = max(count, 250) // because some came later, or were deleted before
		rows, err := t.q.ListFilesIn(t.ctx, gen.ListFilesInParams{Dir: dir, After: string(after), Count: int64(count)})
		if err != nil {
			return nil, nil, 0, err
		}
		for _, r := range rows {
			ids = append(ids, r.File.ID)
		}
		if len(rows) == count {
			last = []byte(rows[count-1].File.Name)
		}
		looked = count * namesForPage / rowsForPage
	} else {
		rows, err := t.q.ListDifferencesIn(t.ctx, gen.ListDifferencesInParams{
			Dir: dir, After: string(after), ReadAtOnce: namesAtOnce, Snapshot: p.changedIn(), Kind: p.Only.kind(),
		})
		if err != nil {
			return nil, nil, 0, err
		}
		looked = namesAtOnce
		if len(rows) > count {
			rows = rows[:count]
			last = []byte(rows[count-1].Name)
		} else {
			name, err := t.q.GetFileNameAhead(t.ctx, gen.GetFileNameAheadParams{Dir: dir, After: string(after), Skip: namesAtOnce - 1})
			if err == nil {
				last = []byte(name)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, nil, 0, err
			}
		}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
	}
	files, err = t.pastFiles(ids, p.Snapshot)
	return files, last, looked, err
}

// pastFiles returns files as they were in a snapshot, by their paths, without those that were not
// there.
func (t Tx) pastFiles(ids []int64, snapshot int64) ([]PastFile, error) {
	var result []PastFile
	for part := range slices.Chunk(ids, atOnce) {
		now, err := t.FilesByID(part)
		if err != nil {
			return nil, err
		}
		files, err := t.PastFiles(snapshot, now)
		if err != nil {
			return nil, err
		}
		result = append(result, files...)
	}
	slices.SortFunc(result, func(a, b PastFile) int { return comparePaths(a.Path, b.Path) })
	return result, nil
}

// comparePaths sorts by folder and then by name, as ListAsOf does in one folder.
func comparePaths(a, b string) int {
	folderA, nameA := split(a)
	folderB, nameB := split(b)
	return cmp.Or(cmp.Compare(folderA, folderB), cmp.Compare(nameA, nameB))
}

// PastFiles is AsOf with what the files are now.
func (t Tx) PastFiles(snapshot int64, files []File) ([]PastFile, error) {
	had, leftOut, err := t.AsOf(snapshot, files)
	if err != nil {
		return nil, err
	}
	now := make(map[int64]File, len(files))
	for _, f := range files {
		now[f.ID] = f
	}
	result := make([]PastFile, 0, len(had)+len(leftOut))
	for _, f := range had {
		result = append(result, PastFile{File: f, Now: now[f.ID]})
	}
	for _, f := range leftOut {
		result = append(result, PastFile{File: f, LeftOut: true, Now: f})
	}
	return result, nil
}

// ThoseOf returns those of some files that belong to a part of a snapshot.
func (t Tx) ThoseOf(p Past, files []File) ([]File, error) {
	if p.Only == AllOfSnapshot || len(files) == 0 {
		return files, nil
	}
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	rows, err := t.q.ListDifferencesOf(t.ctx, gen.ListDifferencesOfParams{Snapshot: p.changedIn(), Kind: p.Only.kind(), Files: ids})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(files), func(f File) bool { return !slices.Contains(rows, f.ID) }), nil
}

// atMostForAll is how many files or differences AllDifferent looks at for one answer.
const atMostForAll = 20_000

// AllDifferent returns all files of a part of a snapshot in a folder and below it at once, by
// their paths. ok is false if there are more than limit, or if finding them would take too long.
func (t Tx) AllDifferent(collection int64, folder string, p Past, limit int) (files []PastFile, ok bool, err error) {
	here, err := t.FolderAsOf(collection, folder, p)
	if err != nil || p.Only == AllOfSnapshot || here.Files > int64(limit) {
		return nil, false, err
	}
	// Either few folders have such files, or the snapshot has not changed much. If neither is
	// true, only a look at very many files would find them.
	ids, err := t.q.ListDifferencesInTree(t.ctx, gen.ListDifferencesInTreeParams{Snapshot: p.changedIn(), Kind: p.Only.kind(), Dir: here.ID, ReadAtOnce: atMostForAll})
	if err != nil {
		return nil, false, err
	}
	if int64(len(ids)) < here.Files {
		all, err := t.FolderAsOf(collection, "", Past{Snapshot: p.changedIn()})
		if err != nil || all.Different > atMostForAll {
			return nil, false, err
		}
		ids, err = t.q.ListDifferencesBelow(t.ctx, gen.ListDifferencesBelowParams{Snapshot: p.changedIn(), Kind: p.Only.kind(), Dir: here.ID, Count: int64(limit)})
		if err != nil {
			return nil, false, err
		}
	}
	files, err = t.pastFiles(ids, p.Snapshot)
	return files, true, err
}

// FilesOfPast returns the files of a part of a snapshot in a folder and below it, as they are now
// and by their numbers. AllOfSnapshot has FilesBelow for that.
func (t Tx) FilesOfPast(collection int64, folder string, p Past, page paging.Request) (paging.Page[File], error) {
	none := paging.Page[File]{}
	dir, err := findDir(t.ctx, t.q, collection, folder)
	if err != nil {
		return none, unlessMissing(err, "There is no such folder in the catalog.")
	}
	var after struct {
		File int64 `json:"different"`
	}
	if err := page.After(&after); err != nil {
		return none, err
	}
	ids, err := t.q.ListDifferencesBelow(t.ctx, gen.ListDifferencesBelowParams{
		Snapshot: p.changedIn(), After: after.File, Kind: p.Only.kind(), Dir: dir.ID, Count: int64(page.Limit + 1),
	})
	if err != nil {
		return none, err
	}
	cut := paging.Cut(ids, page.Limit, func(id int64) any {
		after.File = id
		return after
	})
	files, err := t.FilesByID(cut.Items)
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.ID, b.ID) })
	return paging.Page[File]{Items: files, Next: cut.Next}, err
}
