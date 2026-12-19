package collection

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// This file says what can come back from the tapes. A version of a file can be restored if
// tapes that count have all parts of it. Of a folder, only the totals and what each tape
// has are stored, so its amounts are a good estimate and not a plan: the job that restores
// it finds the place of every file.

// Selection is what somebody wants back.
type Selection struct {
	Files   []SelectedFile
	Items   []int64
	Folders []SelectedFolder
}

// SelectedFile is a version of a file.
type SelectedFile struct {
	ID      int64
	Version int64 // 0 for the current one
}

// SelectedFolder is everything that a collection has in a folder.
type SelectedFolder struct{ Collection, Path string }

// Selected is a selection with what the tapes have of it.
type Selected struct {
	// Entries are the files, then the items, then the folders.
	Entries []SelectedEntry
	// Amount is what can be restored. What is selected twice counts once.
	catalog.Amount
	// About is true if Amount is an estimate, because of a folder with files that are gone
	// from the NAS or were written in several versions.
	About bool
	// Tapes are those that a restore reads, by number. Of several copies it is the one
	// where the drive is.
	Tapes []OnTapes
	// Unknown is how many files, items and folders the catalog does not have (any more).
	Unknown int
}

// SelectedEntry is one file, item or folder of a selection. The others are nil.
type SelectedEntry struct {
	File    *File
	Version int64 // of File
	Item    *Item
	Folder  *FolderEntry

	Collection string // slug
	Path       string // absolute
	// Amount is what can be restored of it. It is 0 if no tape that counts has anything.
	catalog.Amount
	About bool
	Tapes []OnTapes
	// Within is the path of a folder that is selected too and has this already, or "".
	Within string
}

// Selected looks up everything in a selection.
func (c *Collections) Selected(ctx context.Context, selection Selection) (result Selected, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		home, err := library.Home(ctx, v.q)
		if err != nil {
			return err
		}
		for _, one := range selection.Files {
			found, err := v.tx.FileByID(one.ID)
			if missing(err) {
				result.Unknown++
				continue
			} else if err != nil {
				return err
			}
			shown, err := v.all([]catalog.File{found})
			if err != nil {
				return err
			}
			entry, ok := shown[0].Select(one.Version, home)
			if !ok {
				result.Unknown++
				continue
			}
			result.Entries = append(result.Entries, entry)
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
			result.Entries = append(result.Entries, items[0].Select(home))
		}
		for _, one := range selection.Folders {
			folder, err := c.relative(one.Path)
			if err == nil {
				var row catalog.Collection
				if row, err = v.collection(one.Collection); err == nil {
					var entry FolderEntry
					if entry, err = v.folder(row, folder); err == nil {
						result.Entries = append(result.Entries, entry.Select(one.Collection, home))
					}
				}
			}
			if missing(err) {
				result.Unknown++
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Selected{}, err
	}
	result.Sum()
	return result, nil
}

// missing says whether an error only means that something in a selection does not exist.
func missing(err error) bool {
	var f *fault.Error
	return errors.As(err, &f) && (f.Code == fault.NotFound || f.Code == fault.BadRequest)
}

// Restorable says whether the version can be restored.
func (v FileVersion) Restorable() bool { return v.from("") != nil }

// from returns a tape for each part of the version, or nil if a part is missing. It takes
// tapes at home before others, and otherwise the one with the lowest number.
func (v FileVersion) from(home string) (tapes []OnTapes) {
	for at := int64(0); at < v.Size || len(tapes) == 0; {
		var best *Location
		for i, l := range v.Locations {
			if l.Readable && l.PartOffset <= at && (at < l.PartOffset+l.Size || v.Size == 0) && (best == nil || nearer(l.Tape, best.Tape, home) < 0) {
				best = &v.Locations[i]
			}
		}
		if best == nil {
			return nil
		}
		end := best.PartOffset + best.Size
		one := catalog.Amount{Files: 1, Bytes: end - at}
		if slices.ContainsFunc(tapes, func(t OnTapes) bool { return t.Tape.ID == best.Tape.ID }) {
			one.Files = 0 // another piece of the same file
		}
		tapes = add(tapes, OnTapes{best.Tape, one})
		at = end
	}
	return tapes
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
	if version == 0 {
		version = f.N
	}
	i := slices.IndexFunc(f.Versions, func(v FileVersion) bool { return v.N == version })
	if i < 0 {
		return SelectedEntry{}, false
	}
	v := f.Versions[i]
	entry = SelectedEntry{File: &f, Version: version, Collection: f.Collection, Path: f.Path, Tapes: v.from(home)}
	if entry.Tapes != nil {
		entry.Amount = catalog.Amount{Files: 1, Bytes: v.Size}
	}
	return entry, true
}

// Select returns the entry for an item.
func (i Item) Select(home string) SelectedEntry {
	return selectMany(SelectedEntry{Item: &i, Collection: i.Collection, Path: i.Path}, i.Totals, i.Tapes, home)
}

// Select returns the entry for a folder of a collection.
func (f FolderEntry) Select(collection, home string) SelectedEntry {
	return selectMany(SelectedEntry{Folder: &f, Collection: collection, Path: f.Path}, f.Totals, f.Tapes, home)
}

func selectMany(entry SelectedEntry, t catalog.Totals, all []OnTapes, home string) SelectedEntry {
	type volume struct {
		collection string
		number     int
	}
	best := map[volume]OnTapes{} // one copy of each volume
	for _, on := range all {
		if on.Tape.Condition != library.OK {
			continue
		}
		key := volume{on.Tape.Collection, on.Tape.Volume}
		if known, ok := best[key]; !ok || nearer(on.Tape, known.Tape, home) < 0 {
			best[key] = on
		}
	}
	var written catalog.Amount
	for _, on := range best {
		entry.Tapes = append(entry.Tapes, on)
		written.Add(on.Amount)
	}
	slices.SortFunc(entry.Tapes, func(a, b OnTapes) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
	if len(entry.Tapes) == 0 {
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
	s.Amount, s.About, s.Tapes = catalog.Amount{}, false, nil
	for i := range s.Entries {
		e := &s.Entries[i]
		e.Within = ""
		for j, other := range s.Entries {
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
	}
	slices.SortFunc(s.Tapes, func(a, b OnTapes) int { return cmp.Compare(a.Tape.ID, b.Tape.ID) })
}

// in says whether a folder or an item has the entry too. An old version of a file is in
// none, because they come back as they were last.
func (e SelectedEntry) in(folder SelectedEntry) bool {
	if folder.File != nil || folder.Files == 0 || e.Collection != folder.Collection {
		return false
	}
	if e.File != nil && e.Version != e.File.N {
		return false
	}
	return e.Path == folder.Path || strings.HasPrefix(e.Path, strings.TrimSuffix(folder.Path, "/")+"/")
}
