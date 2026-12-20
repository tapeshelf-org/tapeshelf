package collection

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// This file lists the folders of a snapshot as they were, and what the next snapshot has changed
// or deleted.

// PastFilter says what a list of a snapshot shows.
type PastFilter struct {
	AsOf   time.Time // the snapshot, as for SnapshotAt
	Only   catalog.Only
	Folder string // absolute; "" for the storage folder
	// Text limits the list to files with these words in their paths, as Search does. Then it has
	// no folders, but all files below Folder.
	Text string
	// AtOnce lists all files below Folder at once, if Only leaves out some and there are not more
	// than that. 0 never does it.
	AtOnce int
}

// PastFolder is a folder as it was.
type PastFolder struct {
	Path string // absolute
	// Amount is that of the files that the list shows, with everything below the folder, and
	// LeftOut how many were there, but are not in the snapshot.
	catalog.Amount
	LeftOut int64
}

// PastFile is a file as it was. File has only one version. If it was left out, the snapshot does
// not have it, and File is what the file is now.
type PastFile struct {
	File
	LeftOut bool
	Now     File
}

// Same says whether the file on the NAS is still as it was.
func (f PastFile) Same() bool {
	if f.LeftOut || f.Now.NAS != catalog.Present {
		return false
	}
	if f.SHA256 == nil || f.Now.SHA256 == nil {
		return f.Size == f.Now.Size && f.ModTime.Equal(f.Now.ModTime)
	}
	return *f.SHA256 == *f.Now.SHA256
}

// PastEntry is a folder or a file in a list. The other one is nil.
type PastEntry struct {
	Folder *PastFolder
	File   *PastFile
}

// PastPage is a page of a list, with what is the same on all pages.
type PastPage struct {
	Snapshot SnapshotOf
	// Here is the folder of the list. Text does not change its amount.
	Here PastFolder
	// Flat means that the files come from all folders below this one, and not only directly
	// from it.
	Flat bool
	paging.Page[PastEntry]
}

// part returns a part of a snapshot for the catalog. It needs the next snapshot for some.
func (s SnapshotOf) part(only catalog.Only) (catalog.Past, error) {
	p := catalog.Past{Snapshot: s.ID, Only: only}
	if only.ByNext() {
		if s.Next == nil {
			return p, fault.Invalid("only", "cannot be "+string(only)+", because "+s.Name+" has no snapshot after this one.")
		}
		p.Next = s.Next.ID
	}
	return p, nil
}

// snapshotAt returns the snapshot of a collection that counts for a time.
func (v files) snapshotAt(row catalog.Collection, at time.Time) (SnapshotOf, error) {
	if Kind(row.Kind) != Snapshot {
		return SnapshotOf{}, fault.Invalid("as_of", "works only for a collection of the kind Snapshot, and "+row.Name+" is of another one.")
	}
	all, err := v.tx.Snapshots(row.ID)
	if err != nil {
		return SnapshotOf{}, err
	}
	if len(all) == 0 {
		return SnapshotOf{}, fault.Invalid("as_of", "needs a snapshot, and "+row.Name+" has none yet.")
	}
	i := SnapshotFor(all, at)
	if i < 0 {
		return SnapshotOf{}, fault.Invalid("as_of", "is before the first snapshot of "+row.Name+", which was taken at "+all[len(all)-1].TakenAt.UTC().Format(time.RFC3339)+".")
	}
	return snapshotOf(row, all, i), nil
}

// SnapshotFor returns the place of the snapshot that counts for a time in a list with the newest
// first, or -1 if all are later.
func SnapshotFor(all []catalog.Snapshot, at time.Time) int {
	// Somebody who has chosen a snapshot by its time gets that one, also if a clock that was
	// wrong has given a later one an earlier time.
	i := slices.IndexFunc(all, func(s catalog.Snapshot) bool { return s.TakenAt.Equal(at) })
	if i < 0 {
		i = slices.IndexFunc(all, func(s catalog.Snapshot) bool { return !s.TakenAt.After(at) })
	}
	return i
}

func snapshotOf(row catalog.Collection, all []catalog.Snapshot, i int) SnapshotOf {
	s := SnapshotOf{Snapshot: all[i], Collection: row.Slug, Name: row.Name}
	if i > 0 {
		s.Next = &all[i-1]
	}
	if i+1 < len(all) {
		s.Before = &all[i+1]
	}
	return s
}

// partOf returns a part of a snapshot by its number.
func (v files) partOf(row catalog.Collection, snapshot int64, only catalog.Only) (catalog.Past, error) {
	if !only.ByNext() {
		return catalog.Past{Snapshot: snapshot, Only: only}, nil
	}
	all, err := v.tx.Snapshots(row.ID)
	if err != nil {
		return catalog.Past{}, err
	}
	i := slices.IndexFunc(all, func(s catalog.Snapshot) bool { return s.ID == snapshot })
	if i < 0 {
		return catalog.Past{}, fault.New(fault.NotFound, "There is no such snapshot.")
	}
	return snapshotOf(row, all, i).part(only)
}

// Past returns a page of a list of a snapshot: what was directly in a folder, or with Text or
// AtOnce the files in it and below it. A page can have fewer entries than the limit, even none, and
// still be followed by another one.
func (c *Collections) Past(ctx context.Context, id string, filter PastFilter, page paging.Request) (result PastPage, err error) {
	if filter.Only != catalog.AllOfSnapshot && !slices.Contains(catalog.Onlys, filter.Only) {
		return result, fault.Invalid("only", "must be "+oneOf(catalog.Onlys)+".")
	}
	folder, err := c.relative(filter.Folder)
	if err != nil {
		return result, err
	}
	err = c.viewFiles(ctx, func(v files) error {
		result = PastPage{}
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		if result.Snapshot, err = v.snapshotAt(row, filter.AsOf); err != nil {
			return err
		}
		part, err := result.Snapshot.part(filter.Only)
		if err != nil {
			return err
		}
		here, err := v.tx.FolderAsOf(row.ID, folder, part)
		if err != nil {
			return err
		}
		result.Here = v.pastFolder(here)
		if strings.TrimSpace(filter.Text) != "" {
			result.Flat = true
			return c.searchPast(v, row, part, folder, filter.Text, page, &result)
		}
		if filter.AtOnce > 0 && page.Cursor == "" {
			files, ok, err := v.tx.AllDifferent(row.ID, folder, part, filter.AtOnce)
			if err != nil {
				return err
			}
			if result.Flat = ok; ok {
				return v.addPast(&result, files)
			}
		}
		list, err := v.tx.ListAsOf(row.ID, folder, part, page)
		if err != nil {
			return err
		}
		result.Next = list.Next
		var files []catalog.PastFile
		for _, e := range list.Items {
			if e.Folder != nil {
				result.Items = append(result.Items, PastEntry{Folder: new(v.pastFolder(*e.Folder))})
			} else {
				files = append(files, *e.File) // they come after the folders
			}
		}
		return v.addPast(&result, files)
	})
	if err != nil {
		return PastPage{}, err
	}
	return result, nil
}

func (v files) pastFolder(f catalog.PastFolder) PastFolder {
	return PastFolder{Path: strings.TrimSuffix(v.absolute(f.Path), "/"), Amount: f.Amount, LeftOut: f.LeftOut}
}

// addPast adds files to a page.
func (v files) addPast(page *PastPage, list []catalog.PastFile) error {
	then, now := make([]catalog.File, len(list)), make([]catalog.File, len(list))
	for i, f := range list {
		then[i], now[i] = f.File, f.Now
	}
	shown, err := v.all(then)
	if err != nil {
		return err
	}
	current, err := v.all(now)
	if err != nil {
		return err
	}
	for i, f := range list {
		page.Items = append(page.Items, PastEntry{File: &PastFile{File: shown[i], LeftOut: f.LeftOut, Now: current[i]}})
	}
	return nil
}

// searches is how often one request asks the index, because many files that it finds can be ones
// that the snapshot does not have.
const searches = 5

func (c *Collections) searchPast(v files, row catalog.Collection, part catalog.Past, folder, text string, page paging.Request, result *PastPage) error {
	look := catalog.Search{Text: strings.Join(c.words(text), " "), Gone: true, Collection: row.ID}
	result.Next = page.Cursor
	for range searches {
		found, err := v.tx.Search(look, paging.Request{Limit: page.Limit - len(result.Items), Cursor: result.Next})
		if err != nil {
			return err
		}
		result.Next = found.Next
		inside := slices.DeleteFunc(found.Items, func(f catalog.File) bool { return folder != "" && !strings.HasPrefix(f.Path, folder+"/") })
		those, err := v.tx.ThoseOf(part, inside)
		if err != nil {
			return err
		}
		files, err := v.tx.PastFiles(part.Snapshot, those)
		if err != nil {
			return err
		}
		slices.SortFunc(files, func(a, b catalog.PastFile) int { return strings.Compare(a.Path, b.Path) })
		if err := v.addPast(result, files); err != nil {
			return err
		}
		if result.Next == "" || len(result.Items) >= page.Limit {
			return nil
		}
	}
	return nil
}

// SelectedPast is Selected for the snapshot of the selection: what that has of each entry. It
// only uses the counts of the folders, so a page can ask after every click. Of a folder, it does
// not know the tapes, nor whether they have all of it. SelectedAsOf does, for the plan.
func (c *Collections) SelectedPast(ctx context.Context, selection Selection) (result Selected, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		result = Selected{}
		home, err := library.Home(ctx, v.q)
		if err != nil {
			return err
		}
		var all []snapshotEntry
		var parts []catalog.Past
		for some := range slices.Chunk(selection.Files, selectAtOnce) {
			found, err := v.filesAsOf(selection.Snapshot, some)
			if err != nil {
				return err
			}
			result.Unknown += len(some) - len(found)
			all = append(all, found...)
		}
		for _, id := range selection.Items {
			item, err := v.tx.ItemByID(id)
			if err == nil {
				var in catalog.Scope
				if in, err = v.tx.InItem(id); err == nil {
					if all, err = v.scopeAsOf(selection.Snapshot, all, v.row(item.Collection).Slug, v.absolute(item.Path), in); err == nil {
						all[len(all)-1].Item = &Item{Item: item}
					}
				}
			}
			if missing(err) {
				result.Unknown++
			} else if err != nil {
				return err
			}
		}
		for i := range all {
			e := &all[i]
			for _, p := range e.parts {
				if from := p.from(); len(from) > 0 {
					e.Add(p.Amount)
					e.Tapes = add(e.Tapes, OnTapes{slices.MinFunc(from, Nearer(home)), p.Amount})
				}
			}
		}
		for _, one := range selection.Folders {
			e, part, err := c.folderPast(v, selection.Snapshot, one)
			if missing(err) {
				result.Unknown++
				continue
			} else if err != nil {
				return err
			}
			if one.Only != catalog.AllOfSnapshot {
				parts = append(parts, part)
			}
			all = append(all, snapshotEntry{SelectedEntry: e})
		}
		if err := v.findParts(all, parts); err != nil {
			return err
		}
		for _, e := range all {
			result.Entries = append(result.Entries, e.SelectedEntry)
		}
		result.Sum()
		return nil
	})
	if err != nil {
		return Selected{}, err
	}
	return result, nil
}

func (c *Collections) folderPast(v files, snapshot int64, one SelectedFolder) (e SelectedEntry, part catalog.Past, err error) {
	folder, err := c.relative(one.Path)
	if err != nil {
		return e, part, err
	}
	row, err := v.collection(one.Collection)
	if err != nil {
		return e, part, err
	}
	if part, err = v.partOf(row, snapshot, one.Only); err != nil {
		return e, part, err
	}
	was, err := v.tx.FolderAsOf(row.ID, folder, part)
	return SelectedEntry{Collection: row.Slug, Path: v.pastFolder(was).Path, Only: one.Only, Amount: was.Amount}, part, err
}
