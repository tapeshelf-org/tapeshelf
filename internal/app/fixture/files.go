package fixture

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
)

// This file has the folders and files of the collections. Only those that a mockup shows,
// and the neighbours that make a list worth looking at, are written down, in
// files_data.go. The others are made up when somebody opens their folder, so that the
// numbers of every folder are right and add up to those of the household.

// facts are what a folder has.
type facts struct {
	on             []share
	waiting, later contents
	// gone are the files on the tapes that the NAS does not have at their path any more.
	// moved are those of them that it has somewhere else.
	gone, moved int64
	// old are more versions of the same files on the first of the tapes.
	old contents
}

// share is what a tape has.
type share struct {
	tape string
	contents
}

func onto(tape string, bytes, items, files int64) facts {
	return facts{on: []share{{tape, contents{bytes, items, files}}}}
}

func waits(bytes, items, files int64) facts {
	return facts{waiting: contents{bytes, items, files}}
}

func (c contents) minus(o contents) contents {
	return contents{c.bytes - o.bytes, c.items - o.items, c.files - o.files}
}

// plus adds facts. With the sign -1 it takes them away.
func (f facts) plus(o facts, sign int64) facts {
	signed := func(c contents) contents { return contents{sign * c.bytes, sign * c.items, sign * c.files} }
	f.on = slices.Clone(f.on)
	for _, s := range o.on {
		i := slices.IndexFunc(f.on, func(one share) bool { return one.tape == s.tape })
		if i < 0 {
			i, f.on = len(f.on), append(f.on, share{tape: s.tape})
		}
		f.on[i].contents = f.on[i].plus(signed(s.contents))
	}
	f.waiting, f.later, f.old = f.waiting.plus(signed(o.waiting)), f.later.plus(signed(o.later)), f.old.plus(signed(o.old))
	f.gone, f.moved = f.gone+sign*o.gone, f.moved+sign*o.moved
	return f
}

// all is everything that the folder ever had.
func (f facts) all() contents {
	sum := f.waiting.plus(f.later)
	for _, s := range f.on {
		sum = sum.plus(s.contents)
	}
	return sum
}

// node is a folder.
type node struct {
	name string
	facts
	item   bool
	inside []node
	files  []leaf
	// rest names what inside and files do not have, with a verb for the number.
	rest string
	// month is set for a folder with photos. It says when they were taken, and photos.go
	// makes up those that files does not have.
	month time.Time
}

// leaf is a file. Its size and state are those of facts with one file.
type leaf struct {
	name string
	facts
	movedTo  string
	offset   int64   // in its pack, if it is not made up
	versions []int64 // on the tapes, if that is not only the current one
	current  int64   // 0 for 1
	modified time.Time
}

// contains fills in the numbers of a folder that has nothing made up.
func contains(n node) node {
	for _, one := range n.inside {
		n.facts = n.plus(one.facts, 1)
	}
	for _, one := range n.files {
		n.facts = n.plus(one.facts, 1)
	}
	return n
}

// children returns everything directly in the folder, by name.
func (n node) children() ([]node, []leaf) {
	left := n.facts
	for _, one := range n.inside {
		left = left.plus(one.facts, -1)
	}
	for _, one := range n.files {
		left = left.plus(one.facts, -1)
	}
	folders, files := slices.Clone(n.inside), slices.Clone(n.files)
	number := 0
	name := func() string {
		number++
		return fmt.Sprintf(cmp.Or(n.rest, "file-%06d.bin"), number)
	}
	// fill makes up what is left of one kind.
	fill := func(sum contents, as func(contents) facts, onTape bool) {
		count := sum.files
		if !n.item && sum.items > 0 {
			count = sum.items
		}
		if count == sum.files {
			files = slices.Grow(files, int(count))
		}
		for i := range count {
			part := func(all int64) int64 { return all*(i+1)/count - all*i/count }
			one := as(contents{part(sum.bytes), part(sum.items), part(sum.files)})
			if onTape && left.gone > 0 {
				one.gone = min(left.gone, part(sum.files))
				left.gone -= one.gone
			}
			if part(sum.files) > 1 {
				title := name()
				folders = append(folders, node{name: strings.TrimSuffix(title, path.Ext(title)), facts: one, item: true})
			} else {
				files = append(files, leaf{name: name(), facts: one})
			}
		}
	}
	if !n.month.IsZero() {
		return folders, sorted(append(files, taken(left, n.month)...))
	}
	fill(left.waiting, func(c contents) facts { return facts{waiting: c} }, false)
	fill(left.later, func(c contents) facts { return facts{later: c} }, false)
	for _, s := range left.on {
		fill(s.contents, func(c contents) facts { return facts{on: []share{{s.tape, c}}} }, true)
	}
	slices.SortFunc(folders, func(a, b node) int { return cmp.Compare(a.name, b.name) })
	return folders, sorted(files)
}

func sorted(files []leaf) []leaf {
	slices.SortFunc(files, func(a, b leaf) int { return cmp.Compare(a.name, b.name) })
	return files
}

// The numbers of the files follow from the order of the folders: those of a folder are one
// after the other, so a file is found by its number without looking at the others.
const (
	filesOfCollection = 1_000_000
	firstItem         = 1_000_000_000
)

// They are always the same, and nothing changes them.
var (
	foldersToday    = sync.OnceValue(func() map[string]map[string]node { return sampleFolders(true) })
	foldersFirstDay = sync.OnceValue(func() map[string]map[string]node { return sampleFolders(false) })
)

// tree returns the storage folder as a collection has it, and the number before its first
// file.
func (a *App) tree(id string) (root node, before int64, err error) {
	i := slices.IndexFunc(a.home.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		return node{}, 0, noCollection(id)
	}
	folders := foldersToday
	if a.scenario == FreshInstall {
		folders = foldersFirstDay
	}
	ofCollection := folders()[id]
	for _, at := range slices.Sorted(maps.Keys(ofCollection)) {
		root = put(root, strings.Split(strings.TrimPrefix(at, storageDir+"/"), "/"), ofCollection[at])
	}
	return root, int64(i+1) * filesOfCollection, nil
}

// put puts a folder into another one, and creates those between them.
func put(n node, names []string, folder node) node {
	n.facts = n.plus(folder.facts, 1)
	i := slices.IndexFunc(n.inside, func(one node) bool { return one.name == names[0] })
	if i < 0 {
		i, n.inside = len(n.inside), append(n.inside, node{name: names[0]})
	}
	if len(names) == 1 {
		folder.name = names[0]
		n.inside[i] = folder
	} else {
		n.inside[i] = put(n.inside[i], names[1:], folder)
	}
	return n
}

// found is a folder or a file in its place.
type found struct {
	collection string
	path       string
	before     int64 // the number before the first file in it
	item       int64 // that it belongs to, or 0
	node       *node
	leaf       *leaf
}

// list returns what is directly in a folder: the folders, then the files.
func (f found) list() []found {
	folders, files := f.node.children()
	all := make([]found, 0, len(folders)+len(files))
	before := f.before
	for i := range folders {
		one := &folders[i]
		child := found{collection: f.collection, path: f.path + "/" + one.name, before: before, item: f.item, node: one}
		if one.item {
			child.item = firstItem + before
		}
		all = append(all, child)
		before += one.all().files
	}
	for i := range files {
		one := &files[i]
		child := found{collection: f.collection, path: f.path + "/" + one.name, before: before, item: f.item, leaf: one}
		if child.item == 0 && one.all().items > 0 {
			child.item = firstItem + before
		}
		all = append(all, child)
		before++
	}
	return all
}

func (a *App) folderAt(id, folder string) (found, error) {
	root, before, err := a.tree(id)
	if err != nil {
		return found{}, err
	}
	at := found{collection: id, path: storageDir, before: before, node: &root}
	for name := range strings.SplitSeq(strings.Trim(strings.TrimPrefix(path.Clean("/"+folder), storageDir), "/"), "/") {
		if name == "" {
			continue
		}
		inside := at.list()
		i := slices.IndexFunc(inside, func(one found) bool { return one.node != nil && one.node.name == name })
		if i < 0 {
			return found{}, fault.New(fault.NotFound, "There is no such folder in the catalog.")
		}
		at = inside[i]
	}
	return at, nil
}

// byNumber finds the file with a number, or the item that begins with it.
func (a *App) byNumber(number int64, item bool) (found, error) {
	missing := fault.New(fault.NotFound, "There is no such file.")
	i := number/filesOfCollection - 1
	if i < 0 || i >= int64(len(a.home.collections)) {
		return found{}, missing
	}
	root, before, err := a.tree(a.home.collections[i].ID)
	at := found{collection: a.home.collections[i].ID, path: storageDir, before: before, node: &root}
	for err == nil {
		if item && at.item == firstItem+number && at.before == number || at.leaf != nil {
			return at, nil
		}
		inside := at.list()
		last := slices.IndexFunc(inside, func(one found) bool {
			size := int64(1)
			if one.node != nil {
				size = one.node.all().files
			}
			return number < one.before+size
		})
		if last < 0 {
			break
		}
		at = inside[last]
	}
	return found{}, cmp.Or(err, error(missing))
}

func (f facts) totals() (t catalog.Totals, i catalog.ItemCounts) {
	all := f.all()
	t = catalog.Totals{
		Files: all.files - f.gone, Bytes: all.bytes, Gone: f.gone, WaitingFiles: f.waiting.files, WaitingBytes: f.waiting.bytes,
		LaterFiles: f.later.files, LaterBytes: f.later.bytes,
	}
	if t.Files == 0 {
		t.Bytes = 0
	}
	return t, catalog.ItemCounts{Items: all.items, WaitingItems: f.waiting.items, LaterItems: f.later.items}
}

// copies returns the tapes with the same files as a tape, the original first.
func (h *household) copiesOf(id string) []library.Tape {
	all := []library.Tape{*h.tape(id)}
	for _, t := range h.tapes {
		if t.Copy > 1 && h.original(t) == id {
			all = append(all, t)
		}
	}
	return all
}

func (h *household) tapesWith(f facts) []collection.OnTapes {
	var all []collection.OnTapes
	for i, s := range f.on {
		if s.files == 0 {
			continue
		}
		sum := s.contents
		if i == 0 {
			sum = sum.plus(f.old)
		}
		for _, t := range h.copiesOf(s.tape) {
			all = append(all, collection.OnTapes{Tape: t, Amount: amount(sum)})
		}
	}
	return all
}

func (a *App) entry(f found) collection.Entry {
	if f.leaf != nil {
		file := a.file(f)
		return collection.Entry{File: &file}
	}
	folder := a.folder(f)
	return collection.Entry{Folder: &folder}
}

func (a *App) folder(f found) collection.FolderEntry {
	entry := collection.FolderEntry{Path: f.path, Tapes: a.home.tapesWith(f.node.facts)}
	entry.ID, entry.Folder.Path, entry.Name = f.before, strings.TrimPrefix(f.path, storageDir+"/"), f.node.name
	entry.Totals, entry.ItemCounts = f.node.totals()
	if f.node.item {
		entry.ListedFolder.Item = f.item
		if entry.WaitingFiles > 0 {
			entry.Writer = a.home.writer(f.collection)
		}
	}
	folders, _ := f.node.children()
	entry.HasFolders = len(folders) > 0
	return entry
}

// wroteBy is the job that wrote the first files of a tape.
var wroteBy = map[string]int64{
	"T001": 2, "T002": 4, "T003": 12, "T004": 6, "T005": 14, "T006": 8, "T007": 31, "T008": 33, "T009": 35, "T101": 45, "T102": 46,
}

// packBelow is the limit for small files, as in the settings of the household.
const packBelow = 1 << 20

func (a *App) file(f found) collection.File {
	l, all := f.leaf, f.leaf.all()
	size := all.bytes
	result := collection.File{Path: f.path, Collection: f.collection}
	result.ID, result.File.Path, result.File.Item = f.before+1, strings.TrimPrefix(f.path, storageDir+"/"), f.item
	result.NAS = catalog.Present
	switch {
	case l.movedTo != "":
		result.NAS, result.MovedTo = catalog.Moved, l.movedTo
	case l.gone > 0:
		result.NAS = catalog.Deleted
	}
	modified := l.modified
	if modified.IsZero() {
		modified = at(2018, time.August, 14, 21, 40).AddDate(0, 0, int(f.before%700))
		if l.waiting.files > 0 && a.scenario != FreshInstall {
			modified = at(2026, time.December, 11, 18, 20).AddDate(0, 0, -int(f.before%40))
		}
	}
	if a.home.collection(f.collection).Kind == collection.Photos {
		result.Photo = detailsOf(result.ID, f.path, modified)
	}
	current := max(l.current, 1)
	onTapes := l.versions
	if onTapes == nil && len(l.on) > 0 {
		onTapes = []int64{1}
	}
	copies := 0
	for n := int64(1); n <= current; n++ {
		sum := catalog.SHA256(sha256.Sum256(fmt.Appendf(nil, "%s %d", f.path, n)))
		v := collection.FileVersion{Version: catalog.Version{N: n, Size: size, ModTime: modified.AddDate(0, int(3*(n-current)), 0), SHA256: &sum, Type: typeOf(f.path), Owner: owner()}}
		if slices.Contains(onTapes, n) {
			for _, t := range a.home.copiesOf(cmp.Or(l.tapeOf(), "T009")) {
				at := t.FormattedAt.AddDate(0, int(3*(n-1)), 0)
				local := f.before % filesOfCollection
				one := collection.Location{Tape: t, Location: catalog.Location{
					Tape: t.Row, Partition: "b", Block: 400 + 4*local + n, Size: size, WrittenAs: result.ID, Job: wroteBy[t.ID] + n - 1,
					WrittenAt: at, VerifiedAt: &at, Readable: t.Condition == library.OK,
				}}
				if size < packBelow && size > 0 {
					one.Block = 400 + 4*(local-local%64)
					one.Pack, one.Offset = 1+one.Block, cmp.Or(l.offset, 1024*(1+local%64))
				}
				v.Locations = append(v.Locations, one)
				if one.Readable && n == current {
					copies++
				}
			}
			v.WrittenAt, v.Job = &v.Locations[0].WrittenAt, v.Locations[0].Job
		}
		result.Versions = append(result.Versions, v)
		result.Version = v.Version
	}
	switch {
	case l.later.files > 0:
		result.TapeStatus = catalog.Later
	case copies == 0 && a.home.writer(f.collection) != nil:
		result.TapeStatus, result.Writer = catalog.Queued, a.home.writer(f.collection)
	case copies == 0:
		result.TapeStatus = catalog.Waiting
	case copies == 1 && result.NAS == catalog.Deleted:
		result.TapeStatus = catalog.OnlyCopy
	default:
		result.TapeStatus = catalog.OnTape
	}
	return result
}

// tapeOf returns the tape of a file, or "".
func (f facts) tapeOf() string {
	if len(f.on) == 0 {
		return ""
	}
	return f.on[0].tape
}

// writer returns the job that is going to write what waits in a collection, or nil.
func (h *household) writer(id string) *collection.Writer {
	for _, j := range h.jobs {
		if j.Collection == id && j.Kind == collection.WriteJob && (j.State == job.Queued || j.State == job.Running) {
			return &collection.Writer{Job: j.ID, Tape: j.Tapes[0], Begun: j.ItemsFixed}
		}
	}
	return nil
}

func shows(filter catalog.Filter, f facts) bool {
	switch filter {
	case catalog.NotOnTape:
		return f.waiting.files+f.later.files > 0
	case catalog.KeptForLater:
		return f.later.files > 0
	case catalog.OnlyOnTape, catalog.DeletedFiles:
		return f.gone > f.moved
	}
	return true
}

// afterListed is the number of an entry in the whole list.
type afterListed struct {
	Entry int `json:"entry"`
}

func cutList[T any](all []T, page paging.Request) (paging.Page[T], error) {
	var after afterListed
	if err := page.After(&after); err != nil {
		return paging.Page[T]{}, err
	}
	from := min(max(after.Entry, 0), len(all))
	return paging.Cut(all[from:], page.Limit, func(T) any { return afterListed{from + page.Limit} }), nil
}

// Files returns what is directly in a folder.
func (a *App) Files(_ context.Context, id string, filter collection.FolderFilter, page paging.Request) (result paging.Page[collection.Entry], err error) {
	folder, err := a.folderAt(id, filter.Folder)
	if err != nil {
		return result, err
	}
	list := slices.DeleteFunc(folder.list(), func(f found) bool {
		if f.node != nil {
			return !shows(filter.Status, f.node.facts)
		}
		return filter.OnlyFolders || !shows(filter.Status, f.leaf.facts)
	})
	cut, err := cutList(list, page)
	result.Next = cut.Next
	for _, one := range cut.Items {
		result.Items = append(result.Items, a.entry(one))
	}
	return result, err
}

// Folder returns a folder with its totals.
func (a *App) Folder(_ context.Context, id, folder string) (collection.FolderEntry, error) {
	f, err := a.folderAt(id, folder)
	if err != nil {
		return collection.FolderEntry{}, err
	}
	return a.folder(f), nil
}

// File returns one file.
func (a *App) File(_ context.Context, id int64) (collection.File, error) {
	f, err := a.byNumber(id-1, false)
	if err != nil {
		return collection.File{}, err
	}
	return a.file(f), nil
}

// Item returns one item.
func (a *App) Item(_ context.Context, id int64) (collection.Item, error) {
	f, err := a.byNumber(id-firstItem, true)
	if err != nil {
		return collection.Item{}, err
	}
	what := facts{}
	if f.leaf != nil {
		what = f.leaf.facts
	} else {
		what = f.node.facts
	}
	i := collection.Item{Path: f.path, Collection: f.collection, Tapes: a.home.tapesWith(what)}
	i.ID, i.Item.Path, i.Later = id, strings.TrimPrefix(f.path, storageDir+"/"), what.later.files > 0
	i.Totals, _ = what.totals()
	if len(i.Tapes) > 0 {
		i.Volume = i.Tapes[0].Tape.Volume
	}
	return i, nil
}

// TapeFiles returns what a tape has in a folder, or everything below it as it lies there.
func (a *App) TapeFiles(_ context.Context, id, folder string, inOrder bool, page paging.Request) (result paging.Page[collection.OnTapeEntry], err error) {
	i := slices.IndexFunc(a.home.tapes, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		return result, fault.New(fault.NotFound, "There is no tape %s.", id)
	}
	t := a.home.tapes[i]
	first := a.home.original(t)
	f, err := a.folderAt(t.Collection, folder)
	if err != nil {
		return result, err
	}
	has := func(f found) bool {
		what := facts{}
		if f.leaf != nil {
			what = f.leaf.facts
		} else {
			what = f.node.facts
		}
		return slices.ContainsFunc(what.on, func(s share) bool { return s.tape == first && s.files > 0 })
	}
	var cut paging.Page[found]
	if inOrder {
		cut, err = belowInOrder(f, has, page)
	} else {
		cut, err = cutList(slices.DeleteFunc(f.list(), func(one found) bool { return !has(one) }), page)
	}
	result.Next = cut.Next
	for _, one := range cut.Items {
		entry := collection.OnTapeEntry{Entry: a.entry(one)}
		if entry.File != nil {
			for _, v := range entry.File.Versions {
				for _, l := range v.Locations {
					if l.Tape.ID == id {
						entry.Version, entry.Location = v.N, &l
					}
				}
			}
		}
		result.Items = append(result.Items, entry)
	}
	return result, err
}

// belowInOrder returns the files in a folder and below it by their number, which is their
// order on the tape too.
func belowInOrder(f found, has func(found) bool, page paging.Request) (paging.Page[found], error) {
	var after afterListed
	if err := page.After(&after); err != nil {
		return paging.Page[found]{}, err
	}
	var files []found
	var walk func(found)
	walk = func(f found) {
		for _, one := range f.list() {
			switch {
			case len(files) > page.Limit:
				return
			case one.leaf == nil:
				if one.before+one.node.all().files > int64(after.Entry) && has(one) {
					walk(one)
				}
			case one.before >= int64(after.Entry) && has(one):
				files = append(files, one)
			}
		}
	}
	walk(f)
	return paging.Cut(files, page.Limit, func(f found) any { return afterListed{int(f.before) + 1} }), nil
}

// Search finds only the files that have names of their own here, and not those that are
// made up.
func (a *App) Search(_ context.Context, search collection.Search, page paging.Request) (result paging.Page[collection.File], err error) {
	words := strings.Fields(strings.ToLower(search.Text))
	var files []collection.File
	var walk func(found)
	walk = func(f found) {
		for _, one := range f.list() {
			if one.node != nil {
				if slices.ContainsFunc(f.node.inside, func(n node) bool { return n.name == one.node.name }) {
					walk(one)
				}
				continue
			}
			lower := strings.ToLower(one.path)
			if !slices.ContainsFunc(f.node.files, func(l leaf) bool { return l.name == one.leaf.name }) ||
				one.leaf.gone > 0 && !search.Gone || !within(f.path, search.Folder) ||
				slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(lower, w) }) {
				continue
			}
			file := a.file(one)
			on := func(v collection.FileVersion) bool {
				return slices.ContainsFunc(v.Locations, func(l collection.Location) bool { return l.Tape.ID == search.Tape })
			}
			if search.Tape == "" || slices.ContainsFunc(file.Versions, on) {
				files = append(files, file)
			}
		}
	}
	for _, c := range a.home.collections {
		if len(words) > 0 && (search.Collection == "" || c.ID == search.Collection) {
			root, before, err := a.tree(c.ID)
			if err != nil {
				return result, err
			}
			walk(found{collection: c.ID, path: storageDir, before: before, node: &root})
		}
	}
	return cutList(files, page)
}

// Selected says what the tapes have of a selection.
func (a *App) Selected(ctx context.Context, selection collection.Selection) (result collection.Selected, _ error) {
	for _, one := range selection.Files {
		f, err := a.File(ctx, one.ID)
		if entry, ok := f.Select(one.Version, home); err == nil && ok {
			result.Entries = append(result.Entries, entry)
		} else {
			result.Unknown++
		}
	}
	for _, id := range selection.Items {
		if item, err := a.Item(ctx, id); err == nil {
			result.Entries = append(result.Entries, item.Select(home))
		} else {
			result.Unknown++
		}
	}
	for _, one := range selection.Folders {
		if folder, err := a.Folder(ctx, one.Collection, one.Path); err == nil {
			result.Entries = append(result.Entries, folder.Select(one.Collection, home))
		} else {
			result.Unknown++
		}
	}
	for i := range selection.Photos {
		a.selectPhotos(&selection.Photos[i], &result)
	}
	result.Sum()
	return result, nil
}

// AtPath finds a path in all collections. Those of the samples have no path twice.
func (a *App) AtPath(_ context.Context, name string) (entry collection.SelectedEntry, err error) {
	if !path.IsAbs(name) {
		name = path.Join(storageDir, name)
	}
	name = path.Clean(name)
	for _, c := range a.home.collections {
		around, err := a.folderAt(c.ID, path.Dir(name))
		if err != nil {
			continue
		}
		inside := around.list()
		i := slices.IndexFunc(inside, func(one found) bool { return one.path == name })
		switch {
		case i < 0:
			continue
		case inside[i].leaf != nil:
			f := a.file(inside[i])
			entry, _ = f.Select(0, home)
			for _, v := range f.Versions {
				if v.Restorable() {
					entry, _ = f.Select(v.N, home)
				}
			}
			return entry, nil
		}
		folder, err := a.Folder(context.Background(), c.ID, name)
		return folder.Select(c.ID, home), err
	}
	return entry, fault.New(fault.NotFound, "The catalog has no such file or folder.")
}

// RestoreFolders are those of the storage folder of the samples.
func (a *App) RestoreFolders() app.RestoreFolders {
	return app.RestoreFolders{Own: restoring.Own(storageDir, Now), Original: storageDir}
}

// snapshotAt finds the snapshot for a restore, which the samples have only for folders.
func (a *App) snapshotAt(ctx context.Context, restore app.Restore) (of collection.SnapshotOf, err error) {
	if len(restore.Folders) > 0 {
		of.Collection = restore.Folders[0].Collection
	}
	all, err := a.Snapshots(ctx, of.Collection)
	if err != nil {
		return of, fault.Invalid("as_of", "works only for a collection of the kind Snapshot.")
	}
	for _, s := range all.Taken { // the newest comes first
		if !s.TakenAt.After(*restore.AsOf) {
			// The folders are about as large as they were at the first one.
			of.TakenAt, of.Files, of.Bytes = s.TakenAt, s.Files, all.Taken[len(all.Taken)-1].SizeBytes
			return of, nil
		}
	}
	return of, fault.Invalid("as_of", "is before the first snapshot.")
}

// DryRunJob takes two minutes for each tape to find the files, and the time to read them.
func (a *App) DryRunJob(ctx context.Context, _ string, params json.RawMessage) (*restoring.Plan, error) {
	var restore app.Restore
	if err := json.Unmarshal(params, &restore); err != nil {
		return nil, err
	}
	folders, free := a.RestoreFolders(), int64(3_200_000_000_000)
	selection, whole := restore.Selection(), catalog.Amount{}
	var asOf *time.Time
	if restore.AsOf != nil {
		of, err := a.snapshotAt(ctx, restore)
		if err != nil {
			return nil, err
		}
		folders.Own, asOf = restoring.OwnOf(storageDir, of), &of.TakenAt
		// The storage folder itself means everything in the collection, as it was then.
		if len(selection.Folders) == 1 && selection.Folders[0].Path == storageDir {
			selection.Folders, whole = nil, catalog.Amount{Files: of.Files, Bytes: of.Bytes}
			for _, folder := range a.home.collection(of.Collection).Folders {
				selection.Folders = append(selection.Folders, collection.SelectedFolder{Collection: of.Collection, Path: folder.Path})
			}
		}
	}
	s, err := a.Selected(ctx, selection)
	if err != nil {
		return nil, err
	}
	if whole.Files > 0 {
		s.Amount, s.About = whole, false
		s.Tapes[0].Amount = whole // all snapshots of the samples are on one
	}
	plan := &restoring.Plan{
		To: cmp.Or(restore.To, folders.Own), Amount: s.Amount, About: s.About, Tapes: s.Tapes, Free: &free,
		Takes: time.Duration(len(s.Tapes))*2*time.Minute + reading(s.Bytes), Own: folders.Own, Original: folders.Original, AsOf: asOf,
	}
	// As from the real application, so that the demo shows where it stands.
	if !path.IsAbs(plan.To) || plan.To != storageDir && !strings.HasPrefix(plan.To, storageDir+"/") {
		return nil, fault.Invalid("to", "must be a folder in "+storageDir+".")
	}
	for _, c := range a.home.collections {
		for _, f := range c.Folders {
			if plan.To == f.Path || strings.HasPrefix(plan.To, f.Path+"/") {
				return nil, fault.Invalid("to", "is in a folder of a collection, "+f.Path+". Choose a folder that is in none, or "+storageDir+" to have the files where they were.")
			}
		}
	}
	return plan, nil
}

func (a *App) QueueJob(context.Context, job.Spec) (*job.Job, error) { return nil, Refused() }
