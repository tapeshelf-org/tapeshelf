package collection

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is what Files and the search ask for. The catalog has the lists; here they
// get the names that people use: absolute paths, the ids of collections and the numbers
// of tapes.

// File is a file in the catalog.
type File struct {
	catalog.File
	Path       string // absolute
	MovedTo    string // absolute; "" if it was not moved
	Collection string // slug
	TapeStatus catalog.TapeStatus
	Versions   []FileVersion // the oldest first
	Writer     *Writer       // nil if no job writes it
}

// FileVersion is a version of a file with the tapes that have it.
type FileVersion struct {
	catalog.Version
	// WrittenAt and Job are those of the first tape. They are nil and 0 for a version
	// that was never written.
	WrittenAt *time.Time
	Job       int64
	Locations []Location
	// neverHere is that of the file: Locations are where the content is under another path.
	neverHere bool
}

// Location is a place on a tape.
type Location struct {
	catalog.Location
	Tape library.Tape // without State
}

// OnTapes is how many files of a folder a tape has; see catalog.ListedFolder.Tapes.
type OnTapes struct {
	Tape library.Tape // without State
	catalog.Amount
}

// FolderEntry is a folder in a list, with the totals of everything in it.
type FolderEntry struct {
	catalog.ListedFolder
	Path   string // absolute
	Tapes  []OnTapes
	Writer *Writer // of the item that the folder is, if it is one
	// WentTo is where the first of its files is now, if all of them were moved. It is absolute,
	// and only Collections.Folder looks for it.
	WentTo string
}

// Status returns the status of the folder.
func (f FolderEntry) Status() catalog.FolderStatus { return statusOf(f.Totals, f.Writer) }

// Writer is a job in the queue or at work that is going to write what waits of an item.
type Writer struct {
	Job int64
	// Tape is its number, such as "T010", or "" as long as the job does not know it.
	Tape string
	// Begun is true if the job has made its list. Then no choice holds the item back any
	// more. Before that, the job would take the item as things are now.
	Begun bool
}

func statusOf(t catalog.Totals, by *Writer) catalog.FolderStatus {
	if status := t.Status(); status != catalog.SomeWaiting || by == nil {
		return status
	}
	return catalog.SomeQueued
}

// Entry is a folder or a file in a list. The other one is nil.
type Entry struct {
	Folder *FolderEntry
	File   *File
}

// OnTapeEntry is an entry in the list of what a tape has.
type OnTapeEntry struct {
	Entry
	// Version and Location say what of File is on the tape. If there are several versions,
	// the list by folder has the newest one. They are 0 and nil for a folder.
	Version  int64
	Location *Location
}

// Item is an item with what the tapes have of it.
type Item struct {
	catalog.Item
	Path       string // absolute
	Collection string // slug
	// Volume is the one that has most of the item, 0 if no tape that counts has anything.
	Volume int
	Tapes  []OnTapes
	Writer *Writer // nil if no job writes it
}

// Status returns the status of the item.
func (i Item) Status() catalog.FolderStatus { return statusOf(i.Totals, i.Writer) }

// relative returns a folder as the catalog names it. "" and the storage folder itself are
// "".
func (c *Collections) relative(folder string) (string, error) {
	if folder == "" || path.Clean(folder) == c.folders.Root {
		return "", nil
	}
	return c.folders.Relative(folder)
}

// files turns what the catalog returns into what people see.
type files struct {
	*state
	tapes map[int64]library.Tape // by their number in the catalog
}

// viewFiles calls do with everything that it needs to describe files, in one transaction.
func (c *Collections) viewFiles(ctx context.Context, do func(files) error) error {
	return c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		tapes, err := library.Tapes(ctx, q)
		if err != nil {
			return err
		}
		v := files{s, map[int64]library.Tape{}}
		for _, t := range tapes {
			v.tapes[t.Row] = t
		}
		return do(v)
	})
}

// collection returns the collection with a slug.
func (v files) collection(slug string) (catalog.Collection, error) {
	i := slices.IndexFunc(v.rows, func(row catalog.Collection) bool { return row.Slug == slug })
	if i < 0 {
		return catalog.Collection{}, fault.New(fault.NotFound, "There is no collection %s.", slug)
	}
	return v.rows[i], nil
}

// writers are the jobs that are going to write items, by the item.
type writers map[int64]job.Writer

func (v files) writers(items []int64) (writers, error) {
	slices.Sort(items)
	return job.WritersOf(v.ctx, v.q, slices.Compact(items))
}

// of returns the job that writes an item of a collection, or nil.
func (w writers) of(item int64, collection string) *Writer {
	j, ok := w[item]
	if !ok || j.Collection != collection { // the number of an item that is gone can be used again
		return nil
	}
	result := Writer{Job: j.ID, Begun: j.Begun}
	if len(j.Tapes) > 0 {
		result.Tape = j.Tapes[len(j.Tapes)-1] // it is done with the others
	}
	return &result
}

func (v files) all(list []catalog.File) ([]File, error) {
	var targets, items []int64
	for _, f := range list {
		if f.NAS == catalog.Present && f.TapeStatus(false) == catalog.Waiting {
			items = append(items, f.Item)
		}
		if f.MovedTo != 0 {
			targets = append(targets, f.MovedTo)
		}
	}
	paths, err := v.tx.Paths(targets)
	if err != nil {
		return nil, err
	}
	writers, err := v.writers(items)
	if err != nil {
		return nil, err
	}
	withPosition, err := v.positions()
	if err != nil {
		return nil, err
	}
	result := make([]File, len(list))
	for i, f := range list {
		slug := v.row(f.Collection).Slug
		if f.Photo != nil && !withPosition[f.Collection] {
			f.Photo.Position = nil
		}
		by := writers.of(f.Item, slug)
		result[i] = File{File: f, Path: v.absolute(f.Path), Collection: slug, TapeStatus: f.TapeStatus(f.NAS == catalog.Present && by != nil)}
		if result[i].TapeStatus == catalog.Queued {
			result[i].Writer = by
		}
		if to := paths[f.MovedTo]; to != "" {
			result[i].MovedTo = v.absolute(to)
		}
		for _, version := range f.Versions {
			one := FileVersion{Version: version, neverHere: f.NeverHere}
			for _, l := range version.Locations { // in the order in which they were written
				if one.WrittenAt == nil {
					one.WrittenAt, one.Job = &l.WrittenAt, l.Job
				}
				one.Locations = append(one.Locations, v.location(l))
			}
			result[i].Versions = append(result[i].Versions, one)
		}
	}
	return result, nil
}

func (v files) location(l catalog.Location) Location { return Location{l, v.tapes[l.Tape]} }

func (v files) onTapes(list []catalog.FolderOnTape) []OnTapes {
	result := make([]OnTapes, len(list))
	for i, t := range list {
		result[i] = OnTapes{v.tapes[t.Tape], t.Amount}
	}
	return result
}

func (v files) entries(list []catalog.Entry) ([]Entry, error) {
	var found []catalog.File
	var items []int64
	for _, e := range list {
		if e.File != nil {
			found = append(found, *e.File)
		} else if e.Folder.Item != 0 {
			items = append(items, e.Folder.Item)
		}
	}
	shown, err := v.all(found)
	if err != nil {
		return nil, err
	}
	writers, err := v.writers(items)
	if err != nil {
		return nil, err
	}
	result := make([]Entry, len(list))
	for i, e := range list {
		if e.Folder != nil {
			result[i].Folder = &FolderEntry{
				ListedFolder: *e.Folder, Path: v.absolute(e.Folder.Path), Tapes: v.onTapes(e.Folder.Tapes), Writer: writers.of(e.Folder.Item, v.row(e.Folder.Collection).Slug),
			}
		} else {
			result[i].File, shown = &shown[0], shown[1:]
		}
	}
	return result, nil
}

// FolderFilter says what a list of a folder shows.
type FolderFilter struct {
	Folder string // absolute; "" for the storage folder
	Status catalog.Filter
	// OnlyFolders leaves out the files.
	OnlyFolders bool
}

// Files returns a page of what is directly in a folder of a collection: the folders by
// name, then the files. A folder is shown if something in it matches the filter. A page
// can have fewer entries than the limit, even none, and still be followed by another
// one.
func (c *Collections) Files(ctx context.Context, id string, filter FolderFilter, page paging.Request) (result paging.Page[Entry], err error) {
	if filter.Status != catalog.AllFiles && !slices.Contains(catalog.Filters, filter.Status) {
		return result, fault.Invalid("status", "must be "+oneOf(catalog.Filters)+".")
	}
	folder, err := c.relative(filter.Folder)
	if err != nil {
		return result, err
	}
	err = c.viewFiles(ctx, func(v files) error {
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		list, err := v.tx.List(row.ID, folder, catalog.Listing{Filter: filter.Status, OnlyFolders: filter.OnlyFolders}, page)
		if err != nil {
			return err
		}
		result.Next = list.Next
		result.Items, err = v.entries(list.Items)
		return err
	})
	return result, err
}

// Folder returns a folder of a collection with the totals of everything in it, "" for the
// storage folder.
func (c *Collections) Folder(ctx context.Context, id, folder string) (entry FolderEntry, err error) {
	folder, err = c.relative(folder)
	if err != nil {
		return entry, err
	}
	err = c.viewFiles(ctx, func(v files) error {
		row, err := v.collection(id)
		if err != nil {
			return err
		}
		entry, err = v.folder(row, folder)
		return err
	})
	return entry, err
}

func (v files) folder(row catalog.Collection, folder string) (FolderEntry, error) {
	listed, err := v.tx.ListedFolder(row.ID, folder)
	if err != nil {
		return FolderEntry{}, err
	}
	writers, err := v.writers([]int64{listed.Item})
	if err != nil {
		return FolderEntry{}, err
	}
	entry := FolderEntry{ListedFolder: listed, Path: strings.TrimSuffix(v.absolute(folder), "/"), Tapes: v.onTapes(listed.Tapes), Writer: writers.of(listed.Item, row.Slug)}
	to, err := v.tx.WentTo(listed.Folder)
	if to != "" {
		entry.WentTo = v.absolute(to)
	}
	return entry, err
}

// TapeFiles returns a page of what was written to a tape: what is directly in a folder,
// as Files does, or with inOrder every file in the folder and below it, in the order in
// which it lies on the tape.
func (c *Collections) TapeFiles(ctx context.Context, id, folder string, inOrder bool, page paging.Request) (result paging.Page[OnTapeEntry], err error) {
	folder, err = c.relative(folder)
	if err != nil {
		return result, err
	}
	err = c.viewFiles(ctx, func(v files) error {
		var tape library.Tape
		for _, t := range v.tapes {
			if t.ID == id {
				tape = t
			}
		}
		if tape.Row == 0 {
			return fault.New(fault.NotFound, "There is no tape %s.", id)
		}
		row, err := v.collection(tape.Collection)
		if err != nil {
			return err
		}
		if inOrder {
			result, err = v.tapeInOrder(tape, folder, page)
			return err
		}
		list, err := v.tx.List(row.ID, folder, catalog.Listing{Tape: tape.Row}, page)
		if err != nil {
			return err
		}
		entries, err := v.entries(list.Items)
		result.Next = list.Next
		for _, e := range entries {
			result.Items = append(result.Items, newestOn(tape, e))
		}
		return err
	})
	return result, err
}

// newestOn finds the newest version of a file that was written to a tape under its path.
func newestOn(tape library.Tape, e Entry) OnTapeEntry {
	result := OnTapeEntry{Entry: e}
	if e.File == nil {
		return result
	}
	for _, version := range e.File.Versions {
		for i, l := range version.Locations {
			if l.Tape.Row == tape.Row && l.WrittenAs == e.File.ID && version.N > result.Version {
				result.Version, result.Location = version.N, &version.Locations[i]
			}
		}
	}
	return result
}

func (v files) tapeInOrder(tape library.Tape, folder string, page paging.Request) (result paging.Page[OnTapeEntry], err error) {
	list, err := v.tx.TapeEntries(tape.Row, folder, page)
	if err != nil {
		return result, err
	}
	found := make([]catalog.File, len(list.Items))
	for i, e := range list.Items {
		found[i] = e.File
	}
	shown, err := v.all(found)
	if err != nil {
		return result, err
	}
	result.Next = list.Next
	for i, e := range list.Items {
		at := v.location(e.Location)
		result.Items = append(result.Items, OnTapeEntry{Entry: Entry{File: &shown[i]}, Version: e.N, Location: &at})
	}
	return result, nil
}

// File returns a file with all its versions and where they are.
func (c *Collections) File(ctx context.Context, id int64) (file File, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		found, err := v.tx.FileByID(id)
		if err != nil {
			return err
		}
		shown, err := v.all([]catalog.File{found})
		if err == nil {
			file = shown[0]
		}
		return err
	})
	return file, err
}

// Item returns an item.
func (c *Collections) Item(ctx context.Context, id int64) (item Item, err error) {
	err = c.viewFiles(ctx, func(v files) error {
		found, err := v.tx.ItemByID(id)
		if err != nil {
			return err
		}
		items, err := v.items([]catalog.Item{found})
		if err == nil {
			item = items[0]
		}
		return err
	})
	return item, err
}

// items adds to items what the tapes have of them.
func (v files) items(list []catalog.Item) ([]Item, error) {
	ids := make([]int64, len(list))
	for i := range list {
		ids[i] = list[i].ID
	}
	tapes, err := v.tx.ItemTapes(ids)
	if err != nil {
		return nil, err
	}
	writers, err := v.writers(ids)
	if err != nil {
		return nil, err
	}
	result := make([]Item, len(list))
	for i, item := range list {
		on, slug := v.onTapes(tapes[item.ID]), v.row(item.Collection).Slug
		result[i] = Item{item, v.absolute(item.Path), slug, 0, on, writers.of(item.ID, slug)}
		counts := slices.DeleteFunc(slices.Clone(on), func(t OnTapes) bool { return t.Tape.Condition != library.OK })
		if len(counts) > 0 {
			result[i].Volume = slices.MaxFunc(counts, func(a, b OnTapes) int {
				return cmp.Or(cmp.Compare(a.Bytes, b.Bytes), cmp.Compare(a.Files, b.Files), cmp.Compare(b.Tape.Volume, a.Tape.Volume))
			}).Tape.Volume
		}
	}
	return result, nil
}

// Search says which files to look for.
type Search struct {
	// Text has the words, which can also be absolute paths.
	Text       string
	Collection string // "" for all
	// Gone is true to find also files that are not at their path on the NAS any more.
	Gone bool
	// Folder is an absolute path. Only files in it are found, "" for all.
	Folder string
	// Tape is the number of a tape. Only files are found that were written to it, "" for
	// all. The pages can then be short, because the index does not know the tapes.
	Tape string
}

// Search returns a page of the files whose paths have all words of the text, the one that
// was found first on the NAS first. A page can have fewer files than the limit, even
// none, and still be followed by another one.
func (c *Collections) Search(ctx context.Context, search Search, page paging.Request) (result paging.Page[File], err error) {
	words := c.words(search.Text)
	folder, err := c.relative(search.Folder)
	if err != nil {
		return result, err
	}
	if folder != "" && len(words) > 0 {
		// The index finds the files in the folder faster with the end of its path. How much
		// of it fits does not matter, because the whole path is compared below.
		letters := []rune(folder + "/")
		room := catalog.MaxSearch - utf8.RuneCountInString(strings.Join(words, " ")) - 1
		if room >= len(letters) || room > 20 {
			words = append(words, string(letters[max(0, len(letters)-room):]))
		}
	}
	err = c.viewFiles(ctx, func(v files) error {
		look := catalog.Search{Text: strings.Join(words, " "), Gone: search.Gone}
		if search.Collection != "" {
			row, err := v.collection(search.Collection)
			if err != nil {
				return err
			}
			look.Collection = row.ID
		}
		found, err := v.tx.Search(look, page)
		if err != nil {
			return err
		}
		result.Next = found.Next
		all, err := v.all(found.Items)
		for _, f := range all {
			if (folder == "" || strings.HasPrefix(f.File.Path, folder+"/")) && (search.Tape == "" || f.onTape(search.Tape)) {
				result.Items = append(result.Items, f)
			}
		}
		return err
	})
	return result, err
}

// words are those of a search. Somebody can paste a path from here, and the catalog does
// not know the storage folder.
func (c *Collections) words(text string) []string {
	words := strings.Fields(text)
	for i, word := range words {
		if rest, ok := strings.CutPrefix(word, c.folders.Root); ok && (rest == "" || rest[0] == '/') {
			words[i] = cmp.Or(rest, "/")
		}
	}
	return words
}

// onTape says whether a version of the file was written to a tape.
func (f File) onTape(tape string) bool {
	return slices.ContainsFunc(f.Versions, func(v FileVersion) bool {
		return slices.ContainsFunc(v.Locations, func(l Location) bool { return l.Tape.ID == tape })
	})
}
