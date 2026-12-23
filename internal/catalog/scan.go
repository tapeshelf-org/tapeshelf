package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Found is a file that a scan found on the NAS.
type Found struct {
	Path    string
	Size    int64
	ModTime time.Time
	// SHA256 is nil if the scan did not read the file.
	SHA256 *SHA256
	// Type is the MIME type of the content, or "". It needs the SHA256.
	Type string
	Seen
	// Item is the path of the item that the file belongs to: the file itself or a
	// folder above it. With "", the file gets one from Batch.Belongs if it needs one.
	Item string
	// MovedFrom is the File that was at another path until now, or 0. Both must
	// have the same known hash. It can be in another collection.
	MovedFrom int64
}

// Batch is a part of what a scan found. Send a few thousand files at a time, so
// that other writers do not wait long. The order of batches does not matter, and
// a batch may come twice.
type Batch struct {
	Scan       int64
	Collection int64
	Found      []Found
	// Gone are files that are not on the NAS any more. One that was moved belongs
	// into MovedFrom.
	Gone []int64
	// Details are for files of which only something in Seen has changed. They do not count
	// as a change.
	Details []Detail
	// Belongs is called in the transaction. It returns a function that says whether the
	// files directly in a folder belong to the collection now, and to which items;
	// collection.Owns makes one. A scan takes long, and the user can change the folders
	// and the settings meanwhile. So with it, RecordScan leaves out what does not belong
	// there any more, and what has changed in the catalog since the scan looked. Without
	// it, everything is recorded. later says whether a new item is kept for later.
	Belongs func(Tx) (of Belongs, later bool, err error)
}

// Belongs returns nil for a file that does not belong to the collection, because of its
// folder or of its name, and otherwise a function that returns the path of its item. That
// is asked only if the file needs one: if it is new or comes back, and no item that a tape
// has contains it already.
type Belongs func(folder, name string) (itemOf func() (item string, err error), err error)

// Changes count what a batch changed.
type Changes struct {
	New       int `json:"new"`
	Changed   int `json:"changed"`  // has another content, and so a new version if a tape has the old one
	Returned  int `json:"returned"` // was gone or Left and is back with the content it had
	Moved     int `json:"moved"`    // counts the new path, also in New, Changed or Returned
	Gone      int `json:"gone"`
	Unchanged int `json:"-"`
}

// StartScan records that a scan has begun and returns its number.
func (c *Catalog) StartScan(ctx context.Context, at time.Time) (id int64, err error) {
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		id, err = q.AddScan(ctx, at.Unix())
		return err
	})
	return id, err
}

// FinishScan records the end of a scan. complete are the sources that it went
// through to the end, so without those that it could not reach.
func (c *Catalog) FinishScan(ctx context.Context, scan int64, at time.Time, complete []int64) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, source := range complete {
			if err := q.SetFolderScan(ctx, gen.SetFolderScanParams{ScanID: &scan, ID: source}); err != nil {
				return err
			}
		}
		finished := at.Unix()
		return q.FinishScan(ctx, gen.FinishScanParams{FinishedAt: &finished, ID: scan})
	})
}

// RecordScan brings the catalog up to date with a part of a scan. For a file that
// has the known size and time it writes nothing, so a scan need not send those.
//
// A file with another size or time and the same hash is the same version. With
// another hash, or one that is not known, it is changed: a version that a tape
// has goes into the history, and one that no tape has is forgotten.
func (c *Catalog) RecordScan(ctx context.Context, batch Batch) (Changes, error) {
	var changes Changes
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		changes = Changes{}
		s := scanWriter{ctx: ctx, q: q, batch: batch, dirs: map[string]int64{}, items: map[string]int64{}, owners: map[filemeta.Owner]int64{}, changes: &changes}
		s.newItems = newItems{madeBy: s.batch.Scan, from: map[int64]bool{}}
		belongs := func(string, string) (func() (string, error), error) {
			return func() (string, error) { return "", nil }, nil
		}
		if batch.Belongs != nil {
			var err error
			if belongs, s.newItems.later, err = batch.Belongs(In(ctx, q)); err != nil {
				return err
			}
		}
		// The markers first, because they decide about the items of the others.
		for _, markers := range []bool{true, false} {
			for _, f := range batch.Found {
				folder, name := split(f.Path)
				if (name == Marker) != markers {
					continue
				}
				itemOf, err := belongs(folder, name)
				if err == nil && itemOf != nil {
					err = s.found(f, itemOf)
				}
				if err != nil {
					return fmt.Errorf("record %q: %w", f.Path, err)
				}
			}
		}
		for _, id := range batch.Gone {
			if err := s.gone(id); err != nil {
				return fmt.Errorf("record that file %d is gone: %w", id, err)
			}
		}
		for _, d := range batch.Details {
			if err := s.setSeen(d.File, d.Seen); err != nil {
				return fmt.Errorf("record the details of file %d: %w", d.File, err)
			}
		}
		// Twice as many as there are new ones, so that it also makes up for others.
		if _, err := indexFiles(ctx, q, 2*changes.New/blockSize+1); err != nil {
			return fmt.Errorf("make the index for the search: %w", err)
		}
		return s.newItems.inherit(ctx, q)
	})
	return changes, err
}

type scanWriter struct {
	ctx     context.Context
	q       *gen.Queries
	batch   Batch
	dirs    map[string]int64 // by path
	items   map[string]int64
	owners  map[filemeta.Owner]int64
	changes *Changes
	newItems
}

func (s *scanWriter) found(f Found, itemOf func() (string, error)) error {
	if err := checkPath(f.Path); err != nil {
		return err
	}
	folder, name := split(f.Path)
	dir, err := s.dir(folder)
	if err != nil {
		return err
	}
	seen := version{size: f.Size, mtime: nanoseconds(f.ModTime)}
	if f.SHA256 != nil {
		if seen.content, err = contentID(s.ctx, s.q, s.batch.Collection, *f.SHA256, f.Size); err != nil {
			return err
		}
		if err := setType(s.ctx, s.q, seen.content, f.Type); err != nil {
			return err
		}
	}

	var id int64
	current, err := s.q.FindFile(s.ctx, gen.FindFileParams{DirID: dir, Name: name})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	was := value(current.ItemID)
	needs := f.Item == "" && (err != nil || current.ItemID == nil)
	if f.Item == "" && !needs && current.Nas != 0 {
		// It comes back, and the settings can have changed meanwhile.
		item, err := s.q.GetItem(s.ctx, *current.ItemID)
		if err != nil {
			return err
		}
		needs = item.Written == 0
	}
	if needs {
		var err error
		if f.Item, err = itemOf(); err != nil {
			return err
		}
	}
	item, itemErr := s.item(f)
	if itemErr != nil {
		return itemErr
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		s.changes.New++
		owner, attributes, seenErr := s.numbers(f.Seen)
		if seenErr != nil {
			return seenErr
		}
		id, err = s.q.AddFile(s.ctx, gen.AddFileParams{
			DirID: dir, Name: name, ItemID: pointer(item), Size: seen.size, Mtime: seen.mtime, ContentID: pointer(seen.content), ScanID: s.batch.Scan,
			OwnerID: owner, AttributesID: attributes,
		})
	default:
		id = current.ID
		if was != 0 && item != 0 && was != item {
			// Before update, which deletes the item if nothing is left of it.
			if err := s.comesFrom(s.ctx, s.q, item, was); err != nil {
				return err
			}
		}
		if seen.content, err = s.update(current, seen, item); err == nil {
			// Not before, so that the version before keeps its own.
			err = s.setSeen(id, f.Seen)
		}
	}
	if err != nil || f.MovedFrom == 0 {
		return err
	}
	if item == 0 {
		item = was
	}
	return s.moved(f.MovedFrom, id, seen.content, item)
}

// update records what was found at a known path and returns the content that the
// file has now.
func (s *scanWriter) update(f gen.File, seen version, item int64) (content int64, err error) {
	next, change, err := advance(s.ctx, s.q, f, seen)
	if err != nil {
		return 0, err
	}
	after := f
	after.Nas, after.MovedTo = 0, nil
	after.N, after.Size, after.Mtime, after.ContentID = next.n, next.size, next.mtime, pointer(next.content)
	if item != 0 {
		after.ItemID = &item
	}
	switch {
	case change == changed:
		s.changes.Changed++
		after.ScanID = s.batch.Scan
	case f.Nas != 0:
		s.changes.Returned++
		after.ScanID = s.batch.Scan
	default:
		s.changes.Unchanged++
		if sameVersion(f, after) && value(f.ItemID) == value(after.ItemID) {
			return next.content, nil
		}
	}
	if err := setFile(s.ctx, s.q, after); err != nil {
		return 0, err
	}
	if f.ItemID != nil && *f.ItemID != *after.ItemID {
		if err := s.q.DeleteItemsWithoutFiles(s.ctx, []int64{*f.ItemID}); err != nil {
			return 0, err
		}
	}
	return next.content, dropUnused(s.ctx, s.q, f, after)
}

func sameVersion(a, b gen.File) bool {
	return a.N == b.N && a.Size == b.Size && a.Mtime == b.Mtime && value(a.ContentID) == value(b.ContentID)
}

// moved records that the content of one file is now in another one, which is in item.
func (s *scanWriter) moved(from, to, content, item int64) error {
	old, err := s.q.GetFile(s.ctx, from)
	if s.batch.Belongs != nil && (errors.Is(err, sql.ErrNoRows) || err == nil && old.File.Nas != 0) {
		return nil // the collection was changed meanwhile, or a job was faster
	}
	if err != nil {
		return unlessMissing(err, errNoSuchFile.Message)
	}
	same, err := s.sameBytes(value(old.File.ContentID), content)
	if err != nil {
		return err
	}
	if !same && s.batch.Belongs != nil {
		return nil // as above
	}
	if from == to || !same {
		return fmt.Errorf("it was not moved from file %d: the hashes differ or are not known", from)
	}
	if old.File.Nas == 2 && value(old.File.MovedTo) == to {
		return nil // the batch came twice
	}
	old.File.Nas, old.File.MovedTo, old.File.ScanID = 2, &to, s.batch.Scan
	s.changes.Moved++
	if old.File.ItemID != nil && old.CollectionID == s.batch.Collection {
		if err := s.comesFrom(s.ctx, s.q, item, *old.File.ItemID); err != nil {
			return err
		}
	}
	return setFile(s.ctx, s.q, old.File)
}

// sameBytes compares two contents, which are never the same one in two collections.
func (s *scanWriter) sameBytes(a, b int64) (bool, error) {
	if a == b || a == 0 || b == 0 {
		return a == b && a != 0, nil
	}
	rows, err := s.q.ListContents(s.ctx, []int64{a, b})
	return err == nil && len(rows) == 2 && bytes.Equal(rows[0].Content.Sha256, rows[1].Content.Sha256), err
}

func (s *scanWriter) gone(id int64) error {
	old, err := s.q.GetFile(s.ctx, id)
	if s.batch.Belongs != nil && errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return unlessMissing(err, errNoSuchFile.Message)
	}
	if old.File.Nas != 0 {
		return nil
	}
	old.File.Nas, old.File.ScanID = 1, s.batch.Scan
	s.changes.Gone++
	return setFile(s.ctx, s.q, old.File)
}

// dir returns the directory with a path and creates what is missing of it.
func (s *scanWriter) dir(path string) (int64, error) {
	if id, ok := s.dirs[path]; ok {
		return id, nil
	}
	var id int64
	if path == "" {
		root, err := s.q.GetRootDir(s.ctx, s.batch.Collection)
		if err != nil {
			return 0, unlessMissing(err, "There is no such collection.")
		}
		id = root.ID
	} else {
		above, name := split(path)
		parent, err := s.dir(above)
		if err != nil {
			return 0, err
		}
		found, err := s.q.FindDir(s.ctx, gen.FindDirParams{ParentID: &parent, Name: name})
		id = found.ID
		if errors.Is(err, sql.ErrNoRows) {
			id, err = s.q.AddDir(s.ctx, gen.AddDirParams{ParentID: &parent, CollectionID: s.batch.Collection, Name: name})
		}
		if err != nil {
			return 0, err
		}
	}
	s.dirs[path] = id
	return id, nil
}

// item returns the item that a file belongs to and creates it if needed.
func (s *scanWriter) item(f Found) (int64, error) {
	if f.Item == "" {
		return 0, nil
	}
	if id, ok := s.items[f.Item]; ok {
		return id, nil
	}
	folder, name := f.Item, ""
	if f.Item == f.Path {
		folder, name = split(f.Path)
	} else if len(f.Item) >= len(f.Path) || f.Path[:len(f.Item)+1] != f.Item+"/" {
		return 0, fmt.Errorf("the item %q does not contain it", f.Item)
	}
	dir, err := s.dir(folder)
	if err != nil {
		return 0, err
	}
	id, err := s.itemIn(s.ctx, s.q, s.batch.Collection, dir, name)
	if err != nil {
		return 0, err
	}
	s.items[f.Item] = id
	return id, nil
}

// contentID returns the content with a hash and creates it if it is new.
func contentID(ctx context.Context, q *gen.Queries, collection int64, hash SHA256, size int64) (int64, error) {
	found, err := q.FindContent(ctx, gen.FindContentParams{Sha256: hash[:], CollectionID: collection})
	if errors.Is(err, sql.ErrNoRows) {
		return q.AddContent(ctx, gen.AddContentParams{CollectionID: collection, Sha256: hash[:], Size: size})
	}
	if err == nil && found.Size != size {
		return 0, fmt.Errorf("the size is %d, but the content with the hash %v has %d bytes", size, hash, found.Size)
	}
	return found.ID, err
}

func setFile(ctx context.Context, q *gen.Queries, f gen.File) error {
	return q.SetFile(ctx, gen.SetFileParams{
		ID: f.ID, ItemID: f.ItemID, Nas: f.Nas, N: f.N, Size: f.Size, Mtime: f.Mtime, ContentID: f.ContentID, MovedTo: f.MovedTo, ScanID: f.ScanID,
	})
}

// dropUnused deletes the content that a file had before, if nothing needs it.
func dropUnused(ctx context.Context, q *gen.Queries, before, after gen.File) error {
	if before.ContentID == nil || value(before.ContentID) == value(after.ContentID) {
		return nil
	}
	return q.DeleteUnusedContents(ctx, []int64{*before.ContentID})
}

// advance decides which version a file has after something was seen at its path,
// and brings its history up to date. The caller stores the version.
func advance(ctx context.Context, q *gen.Queries, f gen.File, seen version) (version, change, error) {
	current := version{n: f.N, size: f.Size, mtime: f.Mtime, content: value(f.ContentID)}
	var facts history
	if current.needsHistory(seen) {
		if current.content != 0 {
			recorded, err := q.ContentIsRecorded(ctx, &current.content)
			if err != nil {
				return version{}, 0, err
			}
			facts.onTape = recorded != 0
		}
		if f.N > 1 {
			v, err := q.GetNewestPastVersion(ctx, f.ID)
			// There is none if the catalog has only this one from a tape; see described_version.go.
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return version{}, 0, fmt.Errorf("read the version before %d: %w", f.N, err)
			}
			facts.before = version{n: v.N, size: v.Size, mtime: v.Mtime, content: v.ContentID}
		}
	}
	next, kind := current.next(seen, facts)
	switch {
	case next.n > current.n:
		err := q.AddPastVersion(ctx, gen.AddPastVersionParams{FileID: f.ID, N: current.n, Size: current.size, Mtime: current.mtime, ContentID: current.content})
		return next, kind, err
	case next.n < current.n:
		err := q.DeletePastVersion(ctx, gen.DeletePastVersionParams{FileID: f.ID, N: next.n})
		return next, kind, err
	}
	return next, kind, nil
}
