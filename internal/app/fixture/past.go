package fixture

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// This file says which files each snapshot of Projects & docs had. The newest one has those that
// the NAS has today. Going back from there, snapshotsOfDocs says how many files were new, changed
// and deleted, and here is which ones.

// past is a file of the snapshots. Their numbers are those of snapshotsOfDocs.
type past struct {
	found
	first, last int64
	changed     []int64 // the snapshots that had another content than the ones before
	shrunk      int64   // how much larger it was before the newest content
}

// writtenBy returns the snapshot that has written the content that the file had in another one.
func (p past) writtenBy(snapshot int64) int64 {
	last := p.first
	for _, s := range p.changed {
		if s <= snapshot {
			last = max(last, s)
		}
	}
	return last
}

func (p past) in(snapshot int64) bool { return p.first <= snapshot && snapshot <= p.last }

// belongs says whether a file is in a part of a snapshot.
func (p past) belongs(snapshot int64, only catalog.Only) bool {
	if !p.in(snapshot) {
		return false
	}
	switch only {
	case catalog.OnlyNew:
		return p.first == snapshot
	case catalog.OnlyChanged:
		return slices.Contains(p.changed, snapshot)
	case catalog.OnlyDeleted:
		return p.last == snapshot
	case catalog.OnlyReplaced:
		return slices.Contains(p.changed, snapshot+1)
	case catalog.OnlyLeftOut:
		return false
	}
	return true
}

// firstDeleted is the number of the first file, within its collection, that only snapshots have.
const firstDeleted = 500_000

// pastOfDocs are all files that any snapshot of everyday has, by folder and name.
var pastOfDocs = sync.OnceValue(func() []past {
	a := Open(Everyday)
	taken := a.home.collection(docs).snapshots
	newest, second := taken[0], taken[1]
	all, before := a.pastToday()

	// mark sets something for a number of files in a folder that were not changed yet.
	mark := func(folder string, count int64, set func(*past)) {
		for i := range all {
			if p := &all[i]; count > 0 && strings.HasPrefix(p.path, folder+"/") && p.first == 1 && p.last == newest.ID && p.changed == nil {
				set(p)
				count--
			}
		}
		if count > 0 {
			panic(fmt.Sprintf("%s has %d files too few", folder, count))
		}
	}
	const homelab, mesa = storageDir + "/projects/homelab", storageDir + "/projects/mesa-ps4"
	mark(storageDir+"/docs/2026", newest.New, func(p *past) { p.first = newest.ID })
	mark(storageDir+"/docs/2025", second.New, func(p *past) { p.first = second.ID })
	for _, s := range taken[:2] {
		change := func(p *past) { p.changed = []int64{s.ID} }
		mark(homelab, 600, change)
		mark(mesa, s.Changed-600, change)
	}

	// The files that were deleted are in no folder of today.
	number := before + firstDeleted
	deleted := func(folder, name string, size int64, last int64, movedTo string) {
		all = append(all, deletedFile(number, "T009", folder+"/"+name, size, last, movedTo))
		number++
	}
	for _, one := range []struct {
		name string
		size int64
	}{
		{"aneks-najem-2023.pdf", 340 * kb}, {"polisa-dom-2024.pdf", 1100 * kb}, {"umowa-internet-2022.pdf", 620 * kb},
		{"umowa-najmu-2021.pdf", 2400 * kb}, {"umowa-najmu-2023.pdf", 2100 * kb}, {"umowa-prad-2022.pdf", 780 * kb},
	} {
		deleted(storageDir+"/docs/umowy", one.name, one.size, second.ID, "")
	}
	for i := range int64(34) {
		name, movedTo := fmt.Sprintf("note-%04d.md", i+1), ""
		if i == 1 {
			movedTo = homelab + "/" + name
		}
		deleted(homelab+"/old-compose", name, 8*kb, second.ID, movedTo)
	}
	for i := range newest.Deleted - 6 - 34 {
		deleted(mesa+"/patches", fmt.Sprintf("draft-%04d.odt", i+1), 20*kb, second.ID, "")
	}
	for i := range second.Deleted - a.home.collection(docs).gone {
		deleted(homelab+"/tmp", fmt.Sprintf("note-%04d.md", i+1), 12*kb, 1, "")
	}
	for i := range all {
		all[i].shrunk = shrunk
	}
	return byFolder(all)
})

// pastToday returns the files that the folders of today have, as if nothing had ever changed, and
// the number before the first one. Those that the NAS does not have any more were only in the first snapshot.
func (a *App) pastToday() (all []past, before int64) {
	newest := a.home.collection(docs).snapshots[0].ID
	root, before, err := a.tree(docs)
	if err != nil {
		panic(err)
	}
	var walk func(found)
	walk = func(f found) {
		for _, one := range f.list() {
			if one.node != nil {
				walk(one)
				continue
			}
			p := past{found: one, first: 1, last: newest}
			if one.leaf.gone > 0 {
				p.last = 1
			}
			all = append(all, p)
		}
	}
	walk(found{collection: docs, path: storageDir, before: before, node: &root})
	return all, before
}

// deletedFile is one that was in every snapshot up to last.
func deletedFile(number int64, tape, name string, size, last int64, movedTo string) past {
	l := leaf{name: path.Base(name), facts: onto(tape, size, 0, 1).without(1), movedTo: movedTo, modified: at(2022, time.March, 4, 18, 5).AddDate(0, 0, int(number%600))}
	return past{found: found{collection: docs, path: name, before: number, leaf: &l}, first: 1, last: last}
}

func byFolder(all []past) []past {
	slices.SortFunc(all, func(a, b past) int {
		return cmp.Or(cmp.Compare(path.Dir(a.path), path.Dir(b.path)), cmp.Compare(a.path, b.path))
	})
	return all
}

// past returns the files that the snapshots of the scenario have.
func (a *App) past() []past {
	if a.scenario == LongChain {
		return pastOfLongChain()
	}
	return pastOfDocs()
}

// pastFile is a file as a snapshot has it.
func (a *App) pastFile(p past, snapshot int64) collection.PastFile {
	f := collection.PastFile{Now: a.file(p.found)}
	f.File = f.Now
	// What waits has changed since the last snapshot.
	if p.leaf.waiting.files == 0 && p.writtenBy(snapshot) == p.writtenBy(p.last) {
		f.Versions = f.Now.Versions[len(f.Now.Versions)-1:]
		return f
	}
	then := *p.leaf
	c := a.home.collection(docs)
	then.facts, then.versions, then.current = onto(a.home.tapeOf(p, snapshot), p.bytesIn(snapshot), 0, 1), nil, 0
	then.modified = c.snapshots[0].TakenAt.AddDate(0, c.Settings.Snapshot.EveryMonths*int(snapshot-c.snapshots[0].ID-1), -int(p.before%80))
	old := p.found
	old.leaf = &then
	f.File = a.file(old)
	sum := catalog.SHA256(sha256.Sum256(fmt.Appendf(nil, "%s as of %d", p.path, snapshot)))
	f.Versions[0].SHA256, f.File.SHA256 = &sum, &sum
	f.NAS, f.MovedTo = f.Now.NAS, f.Now.MovedTo
	return f
}

// SnapshotList returns the snapshots of a collection, the newest first.
func (a *App) SnapshotList(ctx context.Context, id string) (all []catalog.Snapshot, err error) {
	taken, err := a.Snapshots(ctx, id)
	for _, s := range taken.Taken {
		all = append(all, catalog.Snapshot{
			ID: s.ID, Volume: a.home.tape(s.Tape).Volume, TakenAt: s.TakenAt, Full: s.Full, Bytes: s.SizeBytes,
			Files: s.Files, New: s.New, Changed: s.Changed, Deleted: s.Deleted, LeftOut: s.LeftOut,
		})
	}
	return all, err
}

// pastAt returns the snapshot for a time, and the place of it among all.
func (a *App) pastAt(ctx context.Context, id string, at time.Time) (of collection.SnapshotOf, err error) {
	all, err := a.SnapshotList(ctx, id)
	if err != nil {
		return of, err
	}
	i := collection.SnapshotFor(all, at)
	if i < 0 {
		return of, fault.Invalid("as_of", "is before the first snapshot.")
	}
	of = collection.SnapshotOf{Snapshot: all[i], Collection: id, Name: a.home.collection(id).Name}
	if i > 0 {
		of.Next = &all[i-1]
	}
	if i+1 < len(all) {
		of.Before = &all[i+1]
	}
	return of, nil
}

// pastIn returns the files of a part of a snapshot in a folder and below it.
func (a *App) pastIn(snapshot int64, only catalog.Only, folder string) (files []past, sum catalog.Amount, known bool) {
	for _, p := range a.past() {
		if !within(path.Dir(p.path), folder) {
			continue
		}
		known = true
		if p.belongs(snapshot, only) {
			files = append(files, p)
			sum.Add(catalog.Amount{Files: 1, Bytes: p.bytesIn(snapshot)})
		}
	}
	return files, sum, known || folder == storageDir
}

// shrunk is, for everyday, how much smaller the files became that were changed, so that the first snapshot has as
// many bytes as were written for it.
const shrunk = 4_130 * kb

func (p past) bytesIn(snapshot int64) int64 {
	size := p.leaf.all().bytes
	if p.leaf.waiting.files > 0 || p.writtenBy(snapshot) != p.writtenBy(p.last) {
		size += p.shrunk
	}
	return size
}

// PastFiles returns what a snapshot had in a folder, or what it or the next one changed there.
func (a *App) PastFiles(ctx context.Context, id string, filter collection.PastFilter, page paging.Request) (result collection.PastPage, err error) {
	of, err := a.pastAt(ctx, id, filter.AsOf)
	if err != nil {
		return result, err
	}
	if filter.Only != catalog.AllOfSnapshot && !slices.Contains(catalog.Onlys, filter.Only) {
		return result, fault.Invalid("only", "must be a part of a snapshot.")
	}
	if filter.Only.ByNext() && of.Next == nil {
		return result, fault.Invalid("only", "cannot be "+string(filter.Only)+", because "+of.Name+" has no snapshot after this one.")
	}
	folder := path.Clean(cmp.Or(filter.Folder, storageDir))
	files, sum, known := a.pastIn(of.ID, filter.Only, folder)
	if !known {
		return result, fault.New(fault.NotFound, "There is no such folder in the catalog.")
	}
	result.Snapshot, result.Here = of, collection.PastFolder{Path: folder, Amount: sum}
	words := strings.Fields(strings.ToLower(filter.Text))
	result.Flat = len(words) > 0 || filter.Only != catalog.AllOfSnapshot && len(files) <= filter.AtOnce
	var list []collection.PastEntry
	var here []past
	for _, p := range files {
		name, _, deeper := strings.Cut(strings.TrimPrefix(p.path, folder+"/"), "/")
		switch lower := strings.ToLower(p.path); {
		case slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(lower, w) }):
		case result.Flat || !deeper:
			here = append(here, p)
		default:
			below := folder + "/" + name
			if n := len(list); n == 0 || list[n-1].Folder.Path != below {
				if slices.ContainsFunc(list, func(e collection.PastEntry) bool { return e.Folder.Path == below }) {
					continue
				}
				_, sum, _ := a.pastIn(of.ID, filter.Only, below)
				list = append(list, collection.PastEntry{Folder: &collection.PastFolder{Path: below, Amount: sum}})
			}
		}
	}
	for _, p := range here {
		list = append(list, collection.PastEntry{File: new(collection.PastFile)})
		list[len(list)-1].File.ID = p.before // the rest is made when the page has it
	}
	if result.Flat && len(words) == 0 {
		page.Limit = max(page.Limit, filter.AtOnce)
	}
	cut, err := cutList(list, page)
	for i, e := range cut.Items {
		if e.File != nil {
			p := here[slices.IndexFunc(here, func(p past) bool { return p.before == e.File.ID })]
			cut.Items[i].File = new(a.pastFile(p, of.ID))
		}
	}
	result.Page = cut
	return result, err
}

// SelectedPast says what a snapshot has of a selection.
func (a *App) SelectedPast(_ context.Context, selection collection.Selection) (result collection.Selected, _ error) {
	add := func(e collection.SelectedEntry, files []past) {
		e.Collection = docs
		on := map[string]catalog.Amount{}
		for _, p := range files {
			one, tape := catalog.Amount{Files: 1, Bytes: p.bytesIn(selection.Snapshot)}, a.home.tapeOf(p, selection.Snapshot)
			sum := on[tape]
			sum.Add(one)
			on[tape] = sum
			e.Amount.Add(one)
		}
		for _, t := range a.home.tapes {
			if sum := on[t.ID]; sum.Files > 0 {
				e.Tapes = append(e.Tapes, collection.OnTapes{Tape: t, Amount: sum})
			}
		}
		result.Entries = append(result.Entries, e)
	}
	for _, one := range selection.Files {
		i := slices.IndexFunc(a.past(), func(p past) bool { return p.before == one.ID-1 })
		if i < 0 {
			result.Unknown++
			continue
		}
		p := a.past()[i]
		file, there := a.file(p.found), []past(nil)
		if p.in(selection.Snapshot) {
			file, there = a.pastFile(p, selection.Snapshot).File, []past{p}
		}
		e := collection.SelectedEntry{File: &file, Version: file.N, Path: p.path}
		for _, folder := range selection.Folders {
			if folder.Only != catalog.AllOfSnapshot && p.belongs(selection.Snapshot, folder.Only) {
				e.Parts = append(e.Parts, folder.Only)
			}
		}
		add(e, there)
	}
	result.Unknown += len(selection.Items) // a collection of snapshots has none
	for _, one := range selection.Folders {
		folder := path.Clean(cmp.Or(one.Path, storageDir))
		if files, _, known := a.pastIn(selection.Snapshot, one.Only, folder); known && one.Collection == docs {
			add(collection.SelectedEntry{Path: folder, Only: one.Only}, files)
		} else {
			result.Unknown++
		}
	}
	result.Sum()
	return result, nil
}
