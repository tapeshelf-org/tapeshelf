package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Described is what a tape says about a file on it, in a line of its manifest. It is for the
// recovery of a catalog that does not have the tape yet, or not all of it.
type Described struct {
	WrittenContent // File is 0: the catalog finds the file by its path, or adds it
	Path           string
	Item           string // the path of the item, or "". One that is Unseen gets the nearest above it then
	Seen
	// Outdated says that the tape has something of a newer version too.
	Outdated bool
	// Duplicate says that the content is on the tape under another path, which has a line of
	// its own. Then everything below is zero.
	Duplicate bool
	// Unseen says that no scan has found the file, although one may have looked. So if the catalog
	// does not have it yet, it gets the status Left, and nobody relies on the NAS for it. The next scan
	// that finds it says that it is there.
	Unseen bool

	Partition string
	Block     int64
	// Pack is set for a file in a pack. The others in the same one follow each other.
	Pack bool
	// Offset is where the file begins in the pack, and PackSize how large the pack is. All
	// files of a pack have the same size of it.
	Offset, PackSize int64
	// Length is what the tape has of the file, from PartOffset on.
	Length, PartOffset    int64
	PartSHA256            *SHA256 // nil for a whole file
	WrittenAt, VerifiedAt time.Time
}

// RecordDescribed adds what a tape says about itself to the catalog. What the catalog knows
// already stays as it is: a version of a file, a place on the tape. So it does not matter
// whether lines come twice. The files of a pack have to come in one call.
//
// A file that the catalog does not have counts as being on the NAS, like all others of a
// catalog that was recovered, unless it is Unseen. The next scan finds out.
func (c *Catalog) RecordDescribed(ctx context.Context, tape, collection int64, lines []Described) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error { return In(ctx, q).RecordDescribed(tape, collection, lines) })
}

// RecordDescribed is that of Catalog.
func (t Tx) RecordDescribed(tape, collection int64, lines []Described) error {
	scan, err := someScan(t.ctx, t.q)
	if err != nil {
		return err
	}
	s := scanWriter{
		ctx: t.ctx, q: t.q, batch: Batch{Scan: scan, Collection: collection}, dirs: map[string]int64{}, items: map[string]int64{},
		owners: map[filemeta.Owner]int64{}, changes: &Changes{}, newItems: newItems{from: map[int64]bool{}},
	}
	noItem := false
	for len(lines) > 0 {
		n := 1
		for lines[0].Pack && n < len(lines) && lines[n].samePack(&lines[0]) {
			n++
		}
		if err := s.described(tape, lines[:n]); err != nil {
			return fmt.Errorf("record %q: %w", lines[0].Path, err)
		}
		noItem = noItem || lines[0].Unseen && lines[0].Item == ""
		lines = lines[n:]
	}
	if noItem { // the rules of the collection say to which item such a file belongs
		if err := t.q.SetItemsBehind(t.ctx, collection); err != nil {
			return err
		}
	}
	_, err = indexFiles(t.ctx, t.q, 2*s.changes.New/blockSize+1)
	return err
}

// samePack also says yes for the duplicate of a file in the pack, which comes right after it.
func (d *Described) samePack(first *Described) bool {
	return d.Duplicate || d.Pack && d.Partition == first.Partition && d.Block == first.Block
}

// someScan returns a scan for the files that no scan of this catalog has found.
func someScan(ctx context.Context, q *gen.Queries) (int64, error) {
	last, err := In(ctx, q).LastScan()
	if err != nil {
		return 0, err
	}
	if last != nil {
		return last.ID, nil
	}
	now := time.Now().Unix()
	id, err := q.AddScan(ctx, now)
	if err != nil {
		return 0, err
	}
	return id, q.FinishScan(ctx, gen.FinishScanParams{FinishedAt: &now, ID: id})
}

// described records a file, or all files of a pack with their duplicates.
func (s *scanWriter) described(tape int64, lines []Described) error {
	for i := range lines {
		if err := s.describedVersion(&lines[i]); err != nil {
			return err
		}
	}
	first := &lines[0]
	if first.Duplicate {
		return nil
	}
	_, err := s.q.FindRecorded(s.ctx, gen.FindRecordedParams{Tape: tape, Partition: first.Partition, StartBlock: first.Block, File: &first.File})
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	w := Written{Partition: first.Partition, Block: first.Block}
	if first.Pack {
		f, err := s.q.GetFile(s.ctx, first.File)
		if err != nil {
			return err
		}
		if f.File.ItemID == nil {
			return errors.New("it is in a pack, but belongs to no item")
		}
		w.Size, w.Pack = first.PackSize, &WrittenPack{Item: *f.File.ItemID}
		for _, l := range lines {
			if !l.Duplicate {
				w.Pack.Members = append(w.Pack.Members, PackMember{l.WrittenContent, l.Offset})
			}
		}
	} else {
		w.Size, w.PartOffset, w.PartSHA256, w.Content = first.Length, first.PartOffset, first.PartSHA256, &first.WrittenContent
	}
	id, err := recordWritten(s.ctx, s.q, tape, 0, first.WrittenAt, w)
	if err != nil || first.VerifiedAt.IsZero() {
		return err
	}
	return In(s.ctx, s.q).Verified([]int64{id}, first.VerifiedAt)
}

// itemAbove returns the item that a folder is, or the nearest folder above it that is one, or "".
func (s *scanWriter) itemAbove(folder string) (string, error) {
	for ; folder != ""; folder, _ = split(folder) {
		dir, err := s.dir(folder)
		if err != nil {
			return "", err
		}
		if _, err = s.q.FindItem(s.ctx, gen.FindItemParams{DirID: dir}); !errors.Is(err, sql.ErrNoRows) {
			return folder, err
		}
	}
	return "", nil
}

// describedVersion makes sure that the catalog has the file with this version of it, and sets
// File.
func (s *scanWriter) describedVersion(l *Described) error {
	if err := checkPath(l.Path); err != nil {
		return err
	}
	folder, name := split(l.Path)
	dir, err := s.dir(folder)
	if err != nil {
		return err
	}
	if l.Unseen && l.Item == "" {
		if l.Item, err = s.itemAbove(folder); err != nil {
			return err
		}
	}
	noItem := func() (string, error) { return "", nil }
	found := Found{Path: l.Path, Size: l.Size, ModTime: l.ModTime, SHA256: &l.SHA256, Type: l.Type, Seen: l.Seen, Item: l.Item}
	f, err := s.q.FindFile(s.ctx, gen.FindFileParams{DirID: dir, Name: name})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := s.found(found, noItem); err != nil {
			return err
		}
		f, err = s.q.FindFile(s.ctx, gen.FindFileParams{DirID: dir, Name: name})
		if l.File = f.ID; err == nil && l.Unseen {
			err = s.q.SetFileUnseen(s.ctx, f.ID)
		}
		return err
	case err != nil:
		return err
	}
	l.File = f.ID
	// What the NAS has stays the current version if nobody has looked there for this one.
	if !l.Outdated && !(l.Unseen && f.Nas == 0) && nanoseconds(l.ModTime) > f.Mtime {
		content, err := s.q.FindContent(s.ctx, gen.FindContentParams{Sha256: l.SHA256[:], CollectionID: s.batch.Collection})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || value(f.ContentID) != content.ID {
			// The tape was written after the catalog that was read.
			if err := s.found(found, noItem); err != nil || !l.Unseen {
				return err
			}
			return s.q.SetFileUnseen(s.ctx, f.ID)
		}
	}
	_, err = recordContent(s.ctx, s.q, l.WrittenContent, true)
	return err
}
