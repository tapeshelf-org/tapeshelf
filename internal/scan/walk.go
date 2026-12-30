package scan

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

const (
	pageSize = 1000 // rows that are read at once
	// batchSize is how many files are written in one transaction. Other writers wait
	// about a tenth of a second for it.
	batchSize = 2000
	// givesUp is after how many folders in a row that cannot be read a mount counts as
	// gone. Asking a dead server for each of 100,000 folders could take days.
	givesUp = 3
)

// eachDisk runs work for each disk with its places, all disks at the same time. The
// first error ends all.
func eachDisk(ctx context.Context, places []*place, work func(context.Context, []*place) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	disks := map[string][]*place{}
	for _, p := range places {
		if !p.skip {
			disks[p.Disk] = append(disks[p.Disk], p)
		}
	}
	var all sync.WaitGroup
	for _, on := range disks {
		all.Go(func() {
			if err := work(ctx, on); err != nil {
				cancel(err)
			}
		})
	}
	all.Wait()
	return context.Cause(ctx)
}

// walkAll lists every folder of some places and records what is new or changed.
func (r *run) walkAll(ctx context.Context, places []*place) error {
	err := eachDisk(ctx, places, func(ctx context.Context, places []*place) error {
		defer r.leave(places[0].Disk)
		w := walker{run: r, writer: newWriter(r.Scanner, r.id)}
		for _, p := range places {
			if !r.wanted(p, p.Path) || r.skips(p, p.Path) {
				continue
			}
			w.place, w.failed = p, 0
			if err := w.folder(ctx, p.Path, 0, 0); err != nil {
				return err
			}
		}
		return w.writer.flush(ctx)
	})
	if err != nil {
		return err
	}
	// At the next scan, the same has to be mounted there.
	for _, p := range places {
		if p.remember && p.read && !p.dead {
			if err := r.Catalog.SetScannedMount(ctx, p.Path, p.Identity); err != nil {
				return err
			}
		}
	}
	return nil
}

// wanted says whether to look into a folder: it belongs to a collection or leads to
// one, or it costs little.
func (r *run) wanted(p *place, folder string) bool {
	if p.Kind != storage.Cloud || r.options.IncludeCloud || r.leads[folder] {
		return true
	}
	_, ok := r.layout.Owner(folder)
	return ok
}

// walker goes through the places of one disk.
type walker struct {
	*run
	writer *writer
	place  *place
	failed int // folders in a row
}

// folder compares a folder and everything below it with the catalog. known is the
// folder in the tree of a collection, if the caller has it.
func (w *walker) folder(ctx context.Context, path string, known, collection int64) error {
	source, owned := w.layout.Owner(path)
	w.enter(w.place.Disk, path)
	entries, err := w.Files.ReadFolder(ctx, w.place.Place, path)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if why := storage.Why(err); why != storage.NoTrouble {
		w.trouble(path, why, owned || w.leads[path])
		return nil
	}
	w.failed = 0
	w.news(w.place.Disk)
	if path == w.place.Path {
		w.place.read = true
	}
	if owned && source.Path == path {
		w.mu.Lock()
		w.visited[path] = true
		w.mu.Unlock()
	}
	found := w.place.stats.add(path, entries)
	w.place.found.Add(found)
	w.update(func(s *Status) { s.Found.Add(found) })
	entries = w.withoutLeftOut(path, entries, found)

	var inside []catalog.KnownFolder
	if owned {
		region := w.regionOf(source, w.place)
		region.files += countFiles(entries)
		if collection != source.Collection {
			folder, err := w.Catalog.FindFolder(ctx, source.Collection, path)
			if err != nil {
				return err
			}
			known, collection = folder.ID, source.Collection
		}
		attributes, err := w.attributes(ctx, path, entries)
		if err != nil {
			return err
		}
		if err := w.files(ctx, path, region, known, entries, attributes); err != nil {
			return err
		}
		w.news(w.place.Disk)
		if known != 0 {
			if inside, err = w.Catalog.KnownFolders(ctx, known); err != nil {
				return err
			}
		}
	} else {
		known, collection = 0, 0
	}

	var folders []string // without the files, which can be many
	for _, e := range entries {
		if e.Type == storage.Folder {
			folders = append(folders, e.Name)
		} else if below := join(path, e.Name); w.leads[path] && (w.leads[below] || w.isSource(below)) {
			w.mu.Lock()
			w.replaced[below] = true
			w.mu.Unlock()
		}
	}
	entries = nil
	for _, name := range folders {
		below := join(path, name)
		var id int64 // 0 for a new folder
		if at, ok := slices.BinarySearchFunc(inside, name, compareFolder); ok {
			id = inside[at].ID
			if inside[at].Files > 0 && w.layout.LeftOutBy(below) != "" {
				w.leaveFolder(collection, below) // a new pattern matches it
			}
		}
		// What the catalog has of a folder leaves its collection also if nobody looks into it.
		if w.isPlace(below) || !w.wanted(w.place, below) || w.skips(w.place, below) {
			continue
		}
		if err := w.folder(ctx, below, id, collection); err != nil {
			return err
		}
		if w.place.dead {
			return nil
		}
	}
	for _, folder := range inside {
		if _, there := slices.BinarySearch(folders, folder.Name); !there && folder.Files > 0 {
			if err := w.missingBelow(ctx, w.place, join(path, folder.Name), folder.ID, collection); err != nil {
				return err
			}
		}
	}
	return nil
}

func compareFolder(f catalog.KnownFolder, name string) int { return strings.Compare(f.Name, name) }

// trouble notes that a folder could not be read.
func (w *walker) trouble(path string, why storage.Trouble, owned bool) {
	w.breakAll(path)
	shown := w.absolute(path)
	if path == "" && why == storage.NotThere {
		w.place.problems.add(shown, Missing, "There is no folder "+shown+". Mount the files that you want to archive there.")
		return
	}
	if why == storage.NoAnswer || why == storage.Broken {
		w.failed++
		w.place.dead = why == storage.NoAnswer || w.failed == givesUp
	}
	// With the place, the scan loses what collections have elsewhere on it.
	if owned || path == "" || w.place.dead && len(w.sourcesOn(w.place, w.place.Path)) > 0 {
		reason, message := explain(shown, why)
		w.place.problems.add(shown, reason, message)
	} else if why != storage.NotThere {
		w.aside(path, why)
	}
	w.mu.Lock()
	w.notRead[path] = why
	if w.place.dead {
		w.notRead[w.place.Path] = why
	}
	w.mu.Unlock()
	if w.place.dead {
		w.breakAll(w.place.Path)
	}
}

// aside notes that a folder in no collection could not be read. That is no problem: there is
// nothing in it that somebody wants on tape, and a warning that comes back every night teaches
// people to look at none.
func (w *walker) aside(path string, why storage.Trouble) {
	reason, _ := explain("", why)
	one := NotRead{Path: w.absolute(path), Reason: reason, At: time.Now().UTC()}
	excluded := w.layout.Excluded(path)
	if !excluded {
		one.Pattern = w.layout.LeftOutBy(path)
	}
	w.place.problems.addNotRead(one, excluded || one.Pattern != "")
	if one.Pattern != "" {
		w.place.unread[one.Pattern] = true
	}
}

// attributes returns the extended attributes of the files in a folder by their names, if
// the user wants them. What is missing is not known, and the catalog keeps what it has. So
// nothing depends on them, and an error is not worth a problem: whatever is wrong with the
// folder shows up at the next question.
func (w *walker) attributes(ctx context.Context, path string, entries []storage.Entry) (map[string]*filemeta.Attributes, error) {
	if !w.keep.Attributes || w.place.Kind == storage.Cloud || w.place.plain {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if e.Type == storage.File {
			names = append(names, e.Name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	found, err := w.Files.Attributes(ctx, w.place.Place, path, names)
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		w.place.plain = errors.Is(err, storage.ErrNoAttributes)
		w.Log.InfoContext(ctx, "cannot read the extended attributes in a folder", "path", w.absolute(path), "err", err)
		return nil, nil
	}
	all := make(map[string]*filemeta.Attributes)
	for i, a := range found {
		if a != nil {
			all[names[i]] = a
		}
	}
	return all, nil
}

// files compares the files directly in a folder with the catalog. Both are in the
// order of the names.
func (w *walker) files(ctx context.Context, path string, region *region, known int64, entries []storage.Entry, attributes map[string]*filemeta.Attributes) error {
	var page []catalog.Known
	after, more := "", known != 0
	// next returns the next file of the catalog without taking it, or nil.
	next := func() (*catalog.Known, error) {
		if len(page) == 0 && more {
			var err error
			if page, err = w.Catalog.KnownFiles(ctx, known, after, pageSize); err != nil {
				return nil, err
			}
			if more = len(page) == pageSize; len(page) > 0 {
				after = page[len(page)-1].Path
			}
		}
		if len(page) == 0 {
			return nil, nil
		}
		return &page[0], nil
	}
	i := 0
	for {
		for i < len(entries) && entries[i].Type != storage.File && entries[i].Type != storage.Unreadable {
			i++
		}
		f, err := next()
		if err != nil {
			return err
		}
		if f == nil && i == len(entries) {
			return nil
		}
		if f != nil && (i == len(entries) || f.Path < entries[i].Name) {
			if f.Present && w.layout.FileLeftOut(f.Path) != "" {
				w.leaveFile(region.source.Collection, f.ID) // a new pattern matches it
			} else if f.Present {
				region.missing = append(region.missing, f.ID)
			}
			page = page[1:]
			continue
		}
		e := entries[i]
		i++
		if f != nil && f.Path == e.Name {
			page = page[1:]
			if f.Present && e.Type == storage.File && f.Size == e.Size {
				region.same++
			} else if f.Present {
				region.other++
			}
		} else {
			f = nil // a new file
		}
		seen := catalog.Seen{Attributes: attributes[e.Name]}
		if w.keep.Owner {
			seen.Owner = &e.Owner
		}
		if err := w.file(ctx, region, f, path, e, seen); err != nil {
			return err
		}
	}
}

// file judges one file that is there. known is nil if the catalog does not have it.
func (w *walker) file(ctx context.Context, region *region, known *catalog.Known, folder string, e storage.Entry, seen catalog.Seen) error {
	path := join(folder, e.Name)
	if e.Type == storage.Unreadable {
		region.broken = true
		reason, message := explain(w.absolute(path), storage.Broken)
		w.place.problems.add(w.absolute(path), reason, message)
		return nil
	}
	if known != nil && known.Size == e.Size {
		same := known.SameTime(e.ModTime)
		if same && known.Present {
			return w.writer.seen(ctx, region.source.Collection, known, seen)
		}
		if !same && known.Content != 0 {
			// Most likely only its time has changed. Without its hash, it would count as
			// another version.
			w.mu.Lock()
			w.touched = append(w.touched, known.ID)
			w.mu.Unlock()
			return w.writer.seen(ctx, region.source.Collection, known, seen)
		}
	}
	return w.writer.found(ctx, region.source.Collection, catalog.Found{Path: path, Size: e.Size, ModTime: e.ModTime, Seen: seen})
}

// missingBelow collects the files in a folder that does not exist any more, inside
// the folder of a collection.
func (r *run) missingBelow(ctx context.Context, p *place, path string, known, collection int64) error {
	if r.layout.LeftOutBy(path) != "" {
		r.leaveFolder(collection, path) // a new pattern matches it, so it is not missing
		return nil
	}
	if r.isPlace(path) || r.isSource(path) {
		return nil // judged on its own
	}
	return r.missingIn(ctx, p, path, known, collection)
}

// missingIn collects all files that the catalog has as present in a folder, as far as
// they belong to the same region.
func (r *run) missingIn(ctx context.Context, p *place, path string, known, collection int64) error {
	source, ok := r.layout.Owner(path)
	if known == 0 || !ok || source.Collection != collection {
		return nil
	}
	region := r.regionOf(source, p)
	after := ""
	for {
		files, err := r.Catalog.KnownFiles(ctx, known, after, pageSize)
		if err != nil {
			return err
		}
		for _, f := range files {
			if f.Present {
				region.missing = append(region.missing, f.ID)
			}
		}
		if len(files) < pageSize {
			break
		}
		after = files[len(files)-1].Path
	}
	inside, err := r.Catalog.KnownFolders(ctx, known)
	if err != nil {
		return err
	}
	for _, folder := range inside {
		if folder.Files > 0 {
			if err := r.missingBelow(ctx, p, join(path, folder.Name), folder.ID, collection); err != nil {
				return err
			}
		}
	}
	return nil
}

// writer collects changes and records them in batches. It is for one goroutine.
type writer struct {
	*Scanner
	scan    int64
	batches map[int64]*catalog.Batch // by collection
	count   int
	// after is called with the changes of a batch of a collection that is in the catalog.
	after func(collection int64, c catalog.Changes)
}

func newWriter(s *Scanner, scan int64) *writer {
	return &writer{Scanner: s, scan: scan, batches: map[int64]*catalog.Batch{}, after: s.addChanges}
}

func (s *Scanner) addChanges(of int64, c catalog.Changes) {
	s.update(func(status *Status) {
		if c.Unchanged = 0; c != (catalog.Changes{}) {
			s.changed[of] = true
		}
		to := &status.Changes
		to.New += c.New
		to.Changed += c.Changed
		to.Returned += c.Returned
		to.Moved += c.Moved
		to.Gone += c.Gone
	})
}

func (w *writer) batch(of int64) *catalog.Batch {
	b := w.batches[of]
	if b == nil {
		b = &catalog.Batch{Scan: w.scan, Collection: of, Belongs: collection.Owns(of)}
		w.batches[of] = b
	}
	return b
}

func (w *writer) found(ctx context.Context, collection int64, f catalog.Found) error {
	b := w.batch(collection)
	b.Found = append(b.Found, f)
	return w.added(ctx)
}

// seen records what has changed of a file besides its content, if that is something.
func (w *writer) seen(ctx context.Context, collection int64, known *catalog.Known, seen catalog.Seen) error {
	if seen = known.Differs(seen); seen == (catalog.Seen{}) {
		return nil
	}
	b := w.batch(collection)
	b.Details = append(b.Details, catalog.Detail{File: known.ID, Seen: seen})
	return w.added(ctx)
}

func (w *writer) gone(ctx context.Context, collection, id int64) error {
	b := w.batch(collection)
	b.Gone = append(b.Gone, id)
	return w.added(ctx)
}

func (w *writer) added(ctx context.Context) error {
	if w.count++; w.count < batchSize {
		return nil
	}
	return w.flush(ctx)
}

func (w *writer) flush(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err := w.withoutAttributes(ctx); err != nil {
		return err
	}
	for collection, b := range w.batches {
		changes, err := w.record(ctx, *b)
		if err != nil {
			return errors.Join(context.Cause(ctx), err)
		}
		delete(w.batches, collection)
		w.after(collection, changes)
	}
	w.count = 0
	return nil
}

// withoutAttributes takes the extended attributes out of the batches if the user has
// switched them off since they were read. They were deleted from the catalog then, and must
// not come back.
func (w *writer) withoutAttributes(ctx context.Context) error {
	if keep, err := w.Keep(ctx); err != nil || keep.Attributes {
		return err
	}
	for _, b := range w.batches {
		for i := range b.Found {
			b.Found[i].Attributes = nil
		}
		for i := range b.Details {
			b.Details[i].Attributes = nil
		}
	}
	return nil
}

func marshal(v any) (string, error) {
	content, err := json.Marshal(v)
	return string(content), err
}
