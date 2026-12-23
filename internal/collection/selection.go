package collection

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// This file says what can come back from the tapes. A version of a file can be restored if
// tapes that count have all parts of it. What only a tape has that is marked as damaged is apart from
// that, in Rest: it comes back only if somebody has confirmed it. Of a folder, only the totals and what each tape
// has are stored, so its amounts are a good estimate and not a plan: the job that restores
// it finds the place of every file.

// Selection is what somebody wants back.
type Selection struct {
	Files   []SelectedFile
	Items   []int64
	Folders []SelectedFolder
	Photos  []SelectedPhotos
	// Snapshot is the number of a snapshot, from SnapshotAt, or 0. With it, Chosen returns the
	// files as they were then, without those that it does not have.
	Snapshot int64
	// EachRest means that Selected looks at each file of the folders and the items for their Rest, if a
	// damaged tape has something of them. Otherwise only one of which no tape that counts has anything
	// has a Rest, from the totals of the tapes.
	EachRest bool
}

// Rest is what no tape that can be used has, and what a tape has that is marked as damaged. It never
// counts as archived. A restore reads it only if somebody has confirmed that.
type Rest struct {
	catalog.Amount
	About bool // Amount is an estimate
	// Tapes are those from which it comes. Of a file in parts, there can also be one that counts.
	Tapes []OnTapes
}

// Damaged returns the numbers of the tapes in it that are marked as damaged.
func (r Rest) Damaged() (tapes []string) {
	for _, on := range r.Tapes {
		if on.Tape.Condition == library.Damaged {
			tapes = append(tapes, on.Tape.ID)
		}
	}
	return tapes
}

// SelectedFile is a version of a file.
type SelectedFile struct {
	ID      int64
	Version int64 // 0 for the current one
}

// SelectedFolder is everything that a collection has in a folder. With a snapshot, Only can make it
// a part of that.
type SelectedFolder struct {
	Collection, Path string
	Only             catalog.Only
}

// SelectedPhotos is what the page Photos shows of some months and what a tape has. An empty
// field leaves nothing out.
type SelectedPhotos struct {
	Collection            string
	FirstMonth, LastMonth string // such as "2019-12"
	Tape                  string // that of the first copy that counts, as on the page
	Except                []int64
}

// Selected is a selection with what the tapes have of it.
type Selected struct {
	// Entries are the files, then the items, the folders and the photos.
	Entries []SelectedEntry
	// Amount is what can be restored. What is selected twice counts once.
	catalog.Amount
	// About is true if Amount is an estimate, because of a folder with files that are gone
	// from the NAS or were written in several versions.
	About bool
	// Tapes are those that a restore reads, by number. Of several copies it is the one
	// where the drive is.
	Tapes []OnTapes
	Rest  Rest
	// Unknown is how many entries of the selection the catalog does not have (any more).
	Unknown int
}

// SelectedEntry is one file, item or folder of a selection, or photos. The others are nil.
type SelectedEntry struct {
	File    *File
	Version int64 // of File
	Item    *Item
	Folder  *FolderEntry
	Photos  *SelectedPhotos

	Collection string // slug
	Path       string // absolute; "" for photos
	// Only is that of the SelectedFolder. Parts are those to which File belongs, among all that
	// are selected.
	Only  catalog.Only
	Parts []catalog.Only
	// Amount is what can be restored of it. It is 0 if no tape that counts has anything.
	catalog.Amount
	About bool
	Tapes []OnTapes
	Rest  Rest
	// Within is the path of a folder that is selected too and has this already, or "".
	Within string
	// InPhotos means that File is one of the photos of another entry.
	InPhotos bool
}

// Selected looks up everything in a selection. better compares two tapes that have the same: the
// one that comes first is taken. If it is nil, that is the nearer one.
func (c *Collections) Selected(ctx context.Context, selection Selection, better func(a, b library.Tape) int) (result Selected, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		if better == nil {
			home, err := library.Home(ctx, v.q)
			if err != nil {
				return err
			}
			better = Nearer(home)
		}
		for part := range slices.Chunk(selection.Files, selectAtOnce) {
			known, _, err := v.byID(part, 0)
			if err != nil {
				return err
			}
			for _, one := range part {
				f, ok := known[one.ID]
				if !ok {
					result.Unknown++
					continue
				}
				entry, ok := f.choose(one.Version, better)
				if !ok {
					result.Unknown++
					continue
				}
				result.Entries = append(result.Entries, entry)
			}
		}
		for _, id := range selection.Items {
			found, err := v.tx.ItemByID(id)
			if missing(err) {
				result.Unknown++
				continue
			} else if err != nil {
				return err
			}
			items, err := v.items([]catalog.Item{found})
			if err != nil {
				return err
			}
			entry := items[0].choose(better)
			if selection.EachRest {
				if err := v.eachRest(&entry, items[0].Tapes, func() (catalog.Scope, error) { return v.tx.InItem(id) }, better); err != nil {
					return err
				}
			}
			result.Entries = append(result.Entries, entry)
		}
		for _, one := range selection.Folders {
			folder, err := c.relative(one.Path)
			if err == nil {
				var row catalog.Collection
				if row, err = v.collection(one.Collection); err == nil {
					var entry FolderEntry
					if entry, err = v.folder(row, folder); err == nil {
						chosen := entry.choose(one.Collection, better)
						if selection.EachRest {
							err = v.eachRest(&chosen, entry.Tapes, func() (catalog.Scope, error) { return v.tx.InFolder(row.ID, folder) }, better)
						}
						result.Entries = append(result.Entries, chosen)
					}
				}
			}
			if missing(err) {
				result.Unknown++
			} else if err != nil {
				return err
			}
		}
		return v.selectPhotos(selection.Photos, better, &result)
	})
	if err != nil {
		return Selected{}, err
	}
	result.Sum()
	return result, nil
}

// eachRest fills in the Rest of a folder or an item from its files, if a tape that is marked as damaged has
// something of it. on are all of its tapes.
func (v files) eachRest(entry *SelectedEntry, on []OnTapes, scope func() (catalog.Scope, error), better func(a, b library.Tape) int) error {
	if !slices.ContainsFunc(on, func(t OnTapes) bool { return t.Tape.Condition == library.Damaged }) {
		return nil
	}
	in, err := scope()
	if err != nil {
		return err
	}
	parts, split, err := v.tx.RestBelow(in)
	if err != nil {
		return err
	}
	found := SelectedEntry{}
	for _, p := range parts {
		one := snapshotPart{p.Amount, v.tapesOf(p.Counts, library.OK), v.tapesOf(p.Others, library.OK), v.tapesOf(p.Others, library.Damaged)}
		one.addTo(&found, better)
	}
	for some := range slices.Chunk(split, selectAtOnce) {
		list := make([]SelectedFile, len(some))
		for i, id := range some {
			list[i].ID = id
		}
		known, _, err := v.byID(list, 0)
		if err != nil {
			return err
		}
		for _, f := range known {
			for _, version := range slices.Backward(f.Versions) {
				if version.ReadsDamaged(func(Location) bool { return true }, better) == nil {
					continue
				}
				if version.Restorable() {
					break
				}
				rest := version.rest(better)
				found.Rest.Add(rest.Amount)
				for _, t := range rest.Tapes {
					if t.Tape.Condition == library.Damaged { // what others have is in their totals already
						found.Rest.Tapes = add(found.Rest.Tapes, t)
					}
				}
				break
			}
		}
	}
	entry.Rest = found.Rest
	return nil
}

// AtPath returns what a restore gets for a path: a file or a folder that is on the NAS or
// ever was on a tape. The path is absolute, or begins below the storage folder. Of a file it
// is the newest version that can be restored. If none can, it is the newest one with a Rest, or else
// the last one.
//
// Several collections can know a path, because a file can go to another one. Then it is the
// one whose tapes have it, and of these the one to which the path belongs now.
func (c *Collections) AtPath(ctx context.Context, name string) (entry SelectedEntry, err error) {
	if !path.IsAbs(name) {
		name = path.Join(c.folders.Root, name)
	}
	unknown := fault.New(fault.NotFound, "The catalog has no such file or folder.")
	at, err := c.relative(name)
	if err != nil || at == "" {
		return entry, unknown
	}
	err = c.viewFiles(ctx, func(v files) error {
		home, err := library.Home(ctx, v.q)
		if err != nil {
			return err
		}
		owner, _ := v.Owner(at)
		best := -1
		for _, row := range v.rows {
			one, err := v.atPath(row, at, home)
			if missing(err) {
				continue
			} else if err != nil {
				return err
			}
			good := 0
			if one.Files > 0 {
				good = 4
			} else if one.Rest.Files > 0 {
				good = 2
			}
			if owner.Collection == row.ID {
				good++
			}
			if good > best {
				entry, best = one, good
			}
		}
		if best < 0 {
			return unknown
		}
		return nil
	})
	return entry, err
}

// AtPaths returns what a restore gets for some paths of a collection, as AtPath does. They are
// below the storage folder. The entry for a path that the collection does not have is empty.
func (c *Collections) AtPaths(ctx context.Context, id string, paths []string) (entries []SelectedEntry, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		entries = make([]SelectedEntry, len(paths))
		home, err := library.Home(ctx, v.q)
		if err != nil {
			return err
		}
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		for i, at := range paths {
			if entries[i], err = v.atPath(row, at, home); missing(err) {
				entries[i] = SelectedEntry{}
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	return entries, err
}

func (v files) atPath(row catalog.Collection, at, home string) (entry SelectedEntry, err error) {
	found, err := v.tx.FileAt(row.ID, at)
	if missing(err) {
		folder, err := v.folder(row, at)
		if err != nil {
			return entry, err
		}
		return folder.Select(row.Slug, home), nil
	} else if err != nil {
		return entry, err
	}
	shown, err := v.all([]catalog.File{found})
	if err != nil {
		return entry, err
	}
	entry, _ = shown[0].Select(shown[0].Newest(), home)
	return entry, nil
}

// Held is a tape that has something of an entry. It can also be lost or damaged.
type Held struct {
	OnTapes
	// Counts means that it can be read, as far as tapeshelf knows.
	Counts bool
}

// Held returns every tape that has something of the file, in the version of the entry, or of the
// folder or the item. Those that count come first, each kind by number.
func (e SelectedEntry) Held() (tapes []Held) {
	on := func(one OnTapes, counts bool) {
		i := slices.IndexFunc(tapes, func(t Held) bool { return t.Tape.ID == one.Tape.ID })
		if i < 0 {
			tapes = append(tapes, Held{one, counts})
			return
		}
		tapes[i].Bytes += one.Bytes // another piece of the same file
		tapes[i].Counts = tapes[i].Counts || counts
	}
	switch {
	case e.File != nil:
		for _, v := range e.File.Versions {
			for _, l := range v.Locations {
				if v.N == e.Version && !v.neverHere {
					on(OnTapes{l.Tape, catalog.Amount{Files: 1, Bytes: l.Size}}, l.Readable)
				}
			}
		}
	case e.Item != nil:
		for _, t := range e.Item.Tapes {
			on(t, t.Tape.Condition == library.OK)
		}
	case e.Folder != nil:
		for _, t := range e.Folder.Tapes {
			on(t, t.Tape.Condition == library.OK)
		}
	}
	slices.SortFunc(tapes, func(a, b Held) int {
		if a.Counts != b.Counts {
			if a.Counts {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Tape.ID, b.Tape.ID)
	})
	return tapes
}

const selectAtOnce = 500

// byID returns the files of a part of a selection. With a snapshot, they are as they were
// then, and leftOut are those that were there but are not in it.
func (v files) byID(list []SelectedFile, snapshot int64) (known map[int64]File, leftOut []catalog.File, err error) {
	ids := make([]int64, len(list))
	for i, one := range list {
		ids[i] = one.ID
	}
	found, err := v.tx.FilesByID(ids)
	if err == nil && snapshot != 0 {
		found, leftOut, err = v.tx.AsOf(snapshot, found)
	}
	if err != nil {
		return nil, nil, err
	}
	shown, err := v.all(found)
	known = make(map[int64]File, len(shown))
	for _, f := range shown {
		known[f.ID] = f
	}
	return known, leftOut, err
}

// SelectionCursor is how far somebody is with the files of a selection. The zero value is the
// beginning. It can be stored.
type SelectionCursor struct {
	// Entry counts the files, then the items, the folders and the photos.
	Entry int    `json:",omitempty"`
	Page  string `json:",omitempty"` // in that entry
	// Done means that there are no more.
	Done bool `json:",omitempty"`
}

// ChosenFile is a file of a selection.
type ChosenFile struct {
	File
	// Chosen is the version that somebody has asked for, or 0: then it is the last one that a
	// tape has.
	Chosen int64
}

// Chosen returns the next files of a selection, about as many as limit, and where to go on.
// So nobody needs all of them in memory. A file can come twice, if it is in two entries.
// unknown is how many entries the catalog does not have (any more).
func (c *Collections) Chosen(ctx context.Context, selection Selection, at SelectionCursor, limit int) (list []ChosenFile, next SelectionCursor, unknown int, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		list, next, unknown = nil, at, 0
		if next.Entry < len(selection.Files) {
			part := selection.Files[next.Entry:min(next.Entry+limit, len(selection.Files))]
			known, _, err := v.byID(part, selection.Snapshot)
			if err != nil {
				return err
			}
			for _, one := range part {
				f, ok := known[one.ID]
				if !ok {
					unknown++
					continue
				}
				if one.Version == 0 {
					one.Version = f.N
				}
				list = append(list, ChosenFile{f, one.Version})
			}
			next.Entry += len(part)
		}
		for !next.Done && len(list) < limit {
			var page paging.Page[catalog.File]
			request := paging.Request{Limit: limit - len(list), Cursor: next.Page}
			items := next.Entry - len(selection.Files)
			folders := items - len(selection.Items)
			photos := folders - len(selection.Folders)
			var err error
			switch {
			case items < len(selection.Items):
				page, err = v.tx.FilesOfItem(selection.Items[items], request)
			case folders < len(selection.Folders):
				page, err = c.inFolder(v, selection.Folders[folders], selection.Snapshot, request)
			case photos < len(selection.Photos):
				page, err = v.inPhotos(selection.Photos[photos], request)
			default:
				next.Done = true
				return nil
			}
			if missing(err) {
				unknown++
			} else if err != nil {
				return err
			}
			if selection.Snapshot != 0 {
				if page.Items, _, err = v.tx.AsOf(selection.Snapshot, page.Items); err != nil {
					return err
				}
			}
			shown, err := v.all(page.Items)
			if err != nil {
				return err
			}
			for _, f := range shown {
				if !f.NeverHere { // it comes back where it was moved to
					list = append(list, ChosenFile{File: f})
				}
			}
			if next.Page = page.Next; next.Page == "" {
				next.Entry++
			}
		}
		return nil
	})
	return list, next, unknown, err
}

func (c *Collections) inFolder(v files, one SelectedFolder, snapshot int64, page paging.Request) (paging.Page[catalog.File], error) {
	folder, err := c.relative(one.Path)
	if err != nil {
		return paging.Page[catalog.File]{}, err
	}
	row, err := v.collection(one.Collection)
	if err != nil {
		return paging.Page[catalog.File]{}, err
	}
	if snapshot == 0 || one.Only == catalog.AllOfSnapshot {
		return v.tx.FilesBelow(row.ID, folder, page)
	}
	part, err := v.partOf(row, snapshot, one.Only)
	if err != nil {
		return paging.Page[catalog.File]{}, err
	}
	return v.tx.FilesOfPast(row.ID, folder, part, page)
}

// FilesByID returns files of the catalog, by their ids. One that does not exist is missing.
// With the number of a snapshot, each has only the version that it had then.
func (c *Collections) FilesByID(ctx context.Context, ids []int64, snapshot int64) (known map[int64]File, err error) {
	list := make([]SelectedFile, len(ids))
	for i, id := range ids {
		list[i].ID = id
	}
	err = c.viewFiles(ctx, func(v files) (err error) {
		known, _, err = v.byID(list, snapshot)
		return err
	})
	return known, err
}

// missing says whether an error only means that something in a selection does not exist.
func missing(err error) bool {
	var f *fault.Error
	return errors.As(err, &f) && (f.Code == fault.NotFound || f.Code == fault.BadRequest)
}

// Restorable says whether the version can be restored. One with
// catalog.File.NeverHere cannot, because it comes back where the file went.
func (v FileVersion) Restorable() bool { return v.from(Nearer("")) != nil }

// InRest says whether only a tape that is marked as damaged still has the version; see Rest.
func (v FileVersion) InRest() bool { return !v.Restorable() && v.rest(Nearer("")).Files > 0 }

// Newest returns the number of the newest version that can be restored. If none can, it is the newest one
// that is InRest, or 0 if there is none either.
func (f File) Newest() int64 {
	for _, can := range []func(FileVersion) bool{FileVersion.Restorable, FileVersion.InRest} {
		for _, v := range slices.Backward(f.Versions) {
			if can(v) {
				return v.N
			}
		}
	}
	return 0
}

// DamagedLast is better with all tapes that are marked as damaged behind the others.
func DamagedLast(better func(a, b library.Tape) int) func(a, b library.Tape) int {
	damaged := func(t library.Tape) int {
		if t.Condition == library.Damaged {
			return 1
		}
		return 0
	}
	return func(a, b library.Tape) int { return cmp.Or(cmp.Compare(damaged(a), damaged(b)), better(a, b)) }
}

// ReadsDamaged is Reads for somebody who has confirmed that tapes are read that are marked as damaged. Each
// part comes from such a tape only if no other place has it that usable accepts. A lost, a replaced and a
// retired tape is never one of them.
func (v FileVersion) ReadsDamaged(usable func(Location) bool, better func(a, b library.Tape) int) []Location {
	return v.Reads(func(l Location) bool {
		return (l.Tape.Condition == library.OK || l.Tape.Condition == library.Damaged) && usable(l)
	}, DamagedLast(better))
}

// rest is the Rest of a version of which tapes that count do not have everything.
func (v FileVersion) rest(better func(a, b library.Tape) int) (r Rest) {
	places := v.ReadsDamaged(func(Location) bool { return true }, better)
	if !slices.ContainsFunc(places, func(l Location) bool { return l.Tape.Condition == library.Damaged }) {
		return r
	}
	r.Amount = catalog.Amount{Files: 1, Bytes: v.Size}
	r.Tapes = onEach(places)
	return r
}

// Reads returns the places from which all of the version can be read, the beginning of the
// file first, or nil if a part is missing. Only places that usable accepts count. better
// compares two tapes that have the same: the one that comes first is taken. It is nil too for
// catalog.File.NeverHere.
func (v FileVersion) Reads(usable func(Location) bool, better func(a, b library.Tape) int) (places []Location) {
	if v.neverHere {
		return nil
	}
	for at := int64(0); at < v.Size || len(places) == 0; {
		var best *Location
		for i, l := range v.Locations {
			if usable(l) && l.PartOffset <= at && (at < l.PartOffset+l.Size || v.Size == 0) && (best == nil || better(l.Tape, best.Tape) < 0) {
				best = &v.Locations[i]
			}
		}
		if best == nil {
			return nil
		}
		places = append(places, *best)
		at = best.PartOffset + best.Size
	}
	return places
}

// from returns a tape for each part of the version, or nil if a part is missing.
func (v FileVersion) from(better func(a, b library.Tape) int) (tapes []OnTapes) {
	return onEach(v.Reads(func(l Location) bool { return l.Readable }, better))
}

// onEach adds up what of a version is read from each tape.
func onEach(places []Location) (tapes []OnTapes) {
	at := int64(0)
	for _, l := range places {
		end := l.PartOffset + l.Size
		one := catalog.Amount{Files: 1, Bytes: end - at}
		if slices.ContainsFunc(tapes, func(t OnTapes) bool { return t.Tape.ID == l.Tape.ID }) {
			one.Files = 0 // another piece of the same file
		}
		tapes = add(tapes, OnTapes{l.Tape, one})
		at = end
	}
	return tapes
}

// Nearer compares two tapes for somebody who wants to read one of them: those at home come
// first, and then the one with the lower number.
func Nearer(home string) func(a, b library.Tape) int {
	return func(a, b library.Tape) int { return nearer(a, b, home) }
}

func nearer(a, b library.Tape, home string) int {
	away := func(t library.Tape) int {
		if t.Place == home && t.Trip == 0 {
			return 0
		}
		return 1
	}
	return cmp.Or(cmp.Compare(away(a), away(b)), cmp.Compare(a.ID, b.ID))
}

// add adds what is on a tape to a list with an entry for each tape.
func add(tapes []OnTapes, one OnTapes) []OnTapes {
	i := slices.IndexFunc(tapes, func(t OnTapes) bool { return t.Tape.ID == one.Tape.ID })
	if i < 0 {
		return append(tapes, one)
	}
	tapes[i].Add(one.Amount)
	return tapes
}

// Select returns the entry for a version of a file, 0 for the current one. home is the place
// with the drive. ok is false if the file has no such version.
func (f File) Select(version int64, home string) (entry SelectedEntry, ok bool) {
	return f.choose(version, Nearer(home))
}

func (f File) choose(version int64, better func(a, b library.Tape) int) (entry SelectedEntry, ok bool) {
	if version == 0 {
		version = f.N
	}
	i := slices.IndexFunc(f.Versions, func(v FileVersion) bool { return v.N == version })
	if i < 0 {
		return SelectedEntry{}, false
	}
	v := f.Versions[i]
	entry = SelectedEntry{File: &f, Version: version, Collection: f.Collection, Path: f.Path, Tapes: v.from(better)}
	if entry.Tapes != nil {
		entry.Amount = catalog.Amount{Files: 1, Bytes: v.Size}
	} else {
		entry.Rest = v.rest(better)
	}
	return entry, true
}

// Select returns the entry for an item.
func (i Item) Select(home string) SelectedEntry { return i.choose(Nearer(home)) }

func (i Item) choose(better func(a, b library.Tape) int) SelectedEntry {
	return selectMany(SelectedEntry{Item: &i, Collection: i.Collection, Path: i.Path}, i.Totals, i.Tapes, better)
}

// Select returns the entry for a folder of a collection.
func (f FolderEntry) Select(collection, home string) SelectedEntry {
	return f.choose(collection, Nearer(home))
}

func (f FolderEntry) choose(collection string, better func(a, b library.Tape) int) SelectedEntry {
	return selectMany(SelectedEntry{Folder: &f, Collection: collection, Path: f.Path}, f.Totals, f.Tapes, better)
}

func selectMany(entry SelectedEntry, t catalog.Totals, all []OnTapes, better func(a, b library.Tape) int) SelectedEntry {
	type volume struct {
		collection string
		number     int
	}
	// one copy of each volume
	choose := func(is library.Condition) (tapes []OnTapes, written catalog.Amount) {
		best := map[volume]OnTapes{}
		for _, on := range all {
			if on.Tape.Condition != is {
				continue
			}
			key := volume{on.Tape.Collection, on.Tape.Volume}
			if known, ok := best[key]; !ok || better(on.Tape, known.Tape) < 0 {
				best[key] = on
			}
		}
		for _, on := range best {
			tapes = append(tapes, on)
			written.Add(on.Amount)
		}
		slices.SortFunc(tapes, func(a, b OnTapes) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
		return tapes, written
	}
	var written catalog.Amount
	if entry.Tapes, written = choose(library.OK); len(entry.Tapes) == 0 {
		entry.Rest.Tapes, entry.Rest.Amount = choose(library.Damaged)
		entry.Rest.About = entry.Rest.Files > 0
		return entry
	}
	entry.Amount = catalog.Amount{Files: t.Files - t.WaitingFiles - t.LaterFiles, Bytes: t.Bytes - t.WaitingBytes - t.LaterBytes}
	if t.Gone > 0 || written.Files > entry.Files {
		// Tapes have files that are gone, and old versions. Nothing says how many of each.
		entry.About = true
		entry.Files = max(entry.Files, min(written.Files, t.Files+t.Gone))
		entry.Bytes = max(entry.Bytes, written.Bytes)
	}
	return entry
}

// Sum fills in everything that follows from the entries.
func (s *Selected) Sum() {
	s.Amount, s.About, s.Tapes, s.Rest = catalog.Amount{}, false, nil, Rest{}
	var around []int // the entries that can have others in them
	for i, e := range s.Entries {
		if e.File == nil && e.Photos == nil {
			around = append(around, i)
		}
	}
	for i := range s.Entries {
		e := &s.Entries[i]
		e.Within = ""
		if e.InPhotos {
			continue
		}
		if e.Photos != nil && slices.ContainsFunc(s.Entries[:i], func(other SelectedEntry) bool { return e.Photos.mayOverlap(other) }) {
			s.About = true
		}
		if slices.ContainsFunc(s.Entries[:i], e.mayShare) {
			s.About = true
		}
		for _, j := range around {
			other := s.Entries[j]
			if i != j && e.Within == "" && e.in(other) && (!other.in(*e) || j < i) {
				e.Within = other.Path
			}
		}
		if e.Within != "" {
			continue
		}
		s.Add(e.Amount)
		s.About = s.About || e.About
		for _, on := range e.Tapes {
			s.Tapes = add(s.Tapes, on)
		}
		s.Rest.Add(e.Rest.Amount)
		s.Rest.About = s.Rest.About || e.Rest.About
		for _, on := range e.Rest.Tapes {
			s.Rest.Tapes = add(s.Rest.Tapes, on)
		}
	}
	for _, tapes := range [][]OnTapes{s.Tapes, s.Rest.Tapes} {
		slices.SortFunc(tapes, func(a, b OnTapes) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
	}
}

// WithRest adds the Rest of each entry to what comes back, for somebody who has confirmed it. Rest stays as
// it is.
func (s *Selected) WithRest() {
	for i := range s.Entries {
		e := &s.Entries[i]
		e.Add(e.Rest.Amount)
		e.About = e.About || e.Rest.About
		e.Tapes = slices.Clone(e.Tapes)
		for _, on := range e.Rest.Tapes {
			e.Tapes = add(e.Tapes, on)
		}
	}
	s.Sum()
}

// in says whether a folder or an item has the entry too. An old version of a file is in
// none, because they come back as they were last.
func (e SelectedEntry) in(folder SelectedEntry) bool {
	if folder.File != nil || e.Photos != nil || folder.Files+folder.Rest.Files == 0 || e.Collection != folder.Collection {
		return false
	}
	if e.File != nil && e.Version != e.File.N {
		return false
	}
	return folder.has(e)
}

// has says whether everything of another entry of the same collection is in this one.
func (e SelectedEntry) has(other SelectedEntry) bool {
	if e.Only != catalog.AllOfSnapshot && e.Only != other.Only && !slices.Contains(other.Parts, e.Only) {
		return false
	}
	return e.Path == other.Path || e.File == nil && below(other.Path, strings.TrimSuffix(e.Path, "/"))
}

// mayShare says whether a part of a snapshot can have files in common with another entry, but
// neither has all of the other one.
func (e SelectedEntry) mayShare(other SelectedEntry) bool {
	return e.Only != other.Only && e.File == nil && other.File == nil && e.Collection == other.Collection && !e.has(other) && !other.has(e) &&
		(e.Path == other.Path || below(e.Path, other.Path) || below(other.Path, e.Path))
}
