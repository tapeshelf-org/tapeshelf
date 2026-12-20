package catalog

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// This file is for a job that compares a tape with the catalog and reads back what was
// written. Files are not listed with everything that is known about them, because a tape
// can have a million.

// Recorded is a file on a tape as RecordWritten has it.
type Recorded struct {
	ID        int64
	Partition string // as in tape.Position, "" for an empty file
	Block     int64
	Size      int64 // on the tape
	Pack      int64 // 0 for a file of its own
	Verified  bool  // it was read back
}

func toRecorded(t gen.TapeFile) Recorded {
	return Recorded{ID: t.ID, Partition: t.Partition, Block: t.StartBlock, Size: t.Size, Pack: value(t.PackID), Verified: t.VerifiedAt != nil}
}

const recordedPage = 1000

// Recorded calls each for every file that a tape has, in the order of the tape.
func (c *Catalog) Recorded(ctx context.Context, tape int64, each func(Recorded) error) error {
	var last gen.TapeFile
	for {
		page, err := c.store.Read().ListTapeFiles(ctx, gen.ListTapeFilesParams{
			Tape: tape, Partition: last.Partition, StartBlock: last.StartBlock, ID: last.ID, Count: recordedPage,
		})
		if err != nil {
			return err
		}
		for _, t := range page {
			if err := each(toRecorded(t)); err != nil {
				return err
			}
		}
		if len(page) < recordedPage {
			return nil
		}
		last = page[len(page)-1]
	}
}

// Unverified is a file on a tape that nobody has read back yet, with what must be there.
type Unverified struct {
	Recorded
	Item int64
	// The other fields are zero for a pack; see PackMembers.
	File       int64
	Path       string // under which the content was written
	SHA256     SHA256 // of the whole file
	WholeSize  int64
	PartOffset int64
	PartSHA256 *SHA256 // of the part that is on this tape; nil if it is the whole file
}

// Part says whether the tape has only a part of the file.
func (u *Unverified) Part() bool { return u.Pack == 0 && u.Size < u.WholeSize }

// Unverified returns the next files of a tape that were not read back, in the order of the
// tape: those behind after, or the first ones for the zero value.
func (c *Catalog) Unverified(ctx context.Context, tape int64, after Recorded, limit int) (files []Unverified, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListUnverified(ctx, gen.ListUnverifiedParams{
			Tape: tape, Partition: after.Partition, StartBlock: after.Block, ID: after.ID, Count: int64(limit),
		})
		if err != nil {
			return err
		}
		written := make([]gen.TapeFile, len(rows))
		for i, r := range rows {
			written[i] = r.TapeFile
		}
		paths, err := writtenAs(ctx, q, written)
		if err != nil {
			return err
		}
		files = make([]Unverified, len(rows))
		for i, r := range rows {
			files[i] = toUnverified(r.TapeFile, r.Sha256, r.ContentSize, paths)
			files[i].Item = value(r.FileItem) + value(r.PackItem)
		}
		return nil
	})
	return files, err
}

// writtenAs returns the paths of the files that are not in packs, by their numbers.
func writtenAs(ctx context.Context, q *gen.Queries, files []gen.TapeFile) (map[int64]string, error) {
	var ids []int64
	for _, t := range files {
		if t.FileID != nil {
			ids = append(ids, *t.FileID)
		}
	}
	return filePaths(ctx, q, ids)
}

func toUnverified(t gen.TapeFile, hash []byte, size *int64, paths map[int64]string) Unverified {
	u := Unverified{Recorded: toRecorded(t), File: value(t.FileID), PartOffset: t.PartOffset}
	if u.Pack == 0 {
		u.Path, u.WholeSize, u.PartSHA256 = paths[u.File], value(size), hashOf(t.PartSha256)
		copy(u.SHA256[:], hash)
	}
	return u
}

// PackedFile is a file in a pack, as it must be there.
type PackedFile struct {
	File   int64
	Path   string // under which it was written
	Offset int64
	Size   int64
	SHA256 SHA256
}

// PackMembers returns the files in a pack by their offset.
func (c *Catalog) PackMembers(ctx context.Context, pack int64) (files []PackedFile, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListPackMembers(ctx, pack)
		if err != nil {
			return err
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.FileID
		}
		paths, err := filePaths(ctx, q, ids)
		if err != nil {
			return err
		}
		files = make([]PackedFile, len(rows))
		for i, r := range rows {
			files[i] = PackedFile{File: r.FileID, Path: paths[r.FileID], Offset: r.Offset, Size: r.Size}
			copy(files[i].SHA256[:], r.Sha256)
		}
		return nil
	})
	return files, err
}

// HeldBy says whether a tape has a version, or will have it when it was read back. Parts of
// a file count when they are the whole together with those that other tapes have for certain.
func (v Version) HeldBy(tape int64) bool {
	here := false
	var counting []Location
	for _, l := range v.Locations {
		l.Readable = l.Readable || l.Tape == tape && l.VerifiedAt == nil
		here = here || l.Readable && l.Tape == tape
		counting = append(counting, l)
	}
	return here && Copies(v.Size, counting) > 0
}
