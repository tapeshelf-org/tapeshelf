package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Written is one file on a tape: a file, a part of one, a pack, or the copy of
// one of these from another tape. Exactly one of Content, Pack and CopyOf is set.
type Written struct {
	Partition string // as in tape.Position
	Block     int64
	Size      int64 // on this tape, so that of the part or of the tar file

	Content *WrittenContent
	// PartOffset is where this part of Content begins, if it is split.
	PartOffset int64

	Pack *WrittenPack

	// CopyOf is the TapeFile on another tape that has the same.
	CopyOf int64
}

// WrittenContent is the content of a file as it was read from the NAS.
type WrittenContent struct {
	File    int64
	Size    int64 // of the whole file
	ModTime time.Time
	SHA256  SHA256 // of the whole file
}

// WrittenPack is a new tar file.
type WrittenPack struct {
	Item    int64
	Members []PackMember
}

// PackMember is a file in a pack. Offset is where its first byte is in the tar
// file. The header of the tar format is in front of it.
type PackMember struct {
	WrittenContent
	Offset int64
}

// RecordWritten records what is on a tape since the last sync, and returns a
// number for each entry. Call it after the sync succeeded. The entries do not
// count as copies before Verified.
//
// If a file has changed since it was read, the tape has a version that the
// catalog did not know. It goes into the history, before the current one.
func (c *Catalog) RecordWritten(ctx context.Context, tape, job int64, at time.Time, written []Written) ([]int64, error) {
	var ids []int64
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		ids = make([]int64, len(written))
		for i, w := range written {
			var err error
			if ids[i], err = recordWritten(ctx, q, tape, job, at, w); err != nil {
				return fmt.Errorf("record what is in block %d of the tape: %w", w.Block, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func recordWritten(ctx context.Context, q *gen.Queries, tape, job int64, at time.Time, w Written) (int64, error) {
	row := gen.AddTapeFileParams{
		TapeID: tape, Partition: w.Partition, StartBlock: w.Block, Size: w.Size, PartOffset: w.PartOffset,
		JobID: pointer(job), WrittenAt: at.Unix(),
	}
	switch {
	case w.Content != nil:
		content, err := recordContent(ctx, q, *w.Content)
		if err != nil {
			return 0, err
		}
		if w.PartOffset < 0 || w.Size < 0 || w.PartOffset+w.Size > w.Content.Size {
			return 0, fmt.Errorf("%d bytes from %d on are not a part of %d bytes", w.Size, w.PartOffset, w.Content.Size)
		}
		row.ContentID, row.FileID = &content, &w.Content.File
	case w.Pack != nil:
		pack, err := q.AddPack(ctx, w.Pack.Item)
		if err != nil {
			return 0, err
		}
		for _, m := range w.Pack.Members {
			content, err := recordContent(ctx, q, m.WrittenContent)
			if err != nil {
				return 0, err
			}
			err = q.AddPackMember(ctx, gen.AddPackMemberParams{PackID: pack, Offset: m.Offset, ContentID: content, FileID: m.File})
			if err != nil {
				return 0, err
			}
		}
		row.PackID = &pack
	default:
		original, err := q.GetTapeFile(ctx, w.CopyOf)
		if err != nil {
			return 0, fmt.Errorf("read the original %d: %w", w.CopyOf, err)
		}
		row.Size, row.PartOffset = original.Size, original.PartOffset
		row.PackID, row.ContentID, row.FileID = original.PackID, original.ContentID, original.FileID
	}
	return q.AddTapeFile(ctx, row)
}

// recordContent makes the content that was written known as a version of its
// file, and returns its number.
func recordContent(ctx context.Context, q *gen.Queries, w WrittenContent) (int64, error) {
	r, err := q.GetFile(ctx, w.File)
	if err != nil {
		return 0, unlessMissing(err, errNoSuchFile.Message)
	}
	f := r.File
	content, err := contentID(ctx, q, r.CollectionID, w.SHA256, w.Size)
	if err != nil || value(f.ContentID) == content {
		return content, err
	}
	seen := version{size: w.Size, mtime: nanoseconds(w.ModTime), content: content}
	if f.ContentID == nil && f.Size == seen.size && f.Mtime == seen.mtime {
		next, _, err := advance(ctx, q, f, seen)
		if err != nil {
			return 0, err
		}
		f.N, f.ContentID = next.n, &next.content
		return content, setFile(ctx, q, f)
	}

	// The file is not what it was when it was read.
	if f.N > 1 {
		past, err := q.ListPastVersions(ctx, []int64{f.ID})
		if err != nil {
			return 0, err
		}
		for _, v := range past {
			if v.ContentID == content {
				return content, nil
			}
		}
	}
	err = q.AddPastVersion(ctx, gen.AddPastVersionParams{FileID: f.ID, N: f.N, Size: seen.size, Mtime: seen.mtime, ContentID: content})
	if err != nil {
		return 0, err
	}
	f.N++
	return content, setFile(ctx, q, f)
}

// Verified records that entries of RecordWritten were read back and compared.
// From now on they count as copies.
func (c *Catalog) Verified(ctx context.Context, ids []int64, at time.Time) error {
	verified := at.Unix()
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, id := range ids {
			if err := q.SetTapeFileVerified(ctx, gen.SetTapeFileVerifiedParams{VerifiedAt: &verified, ID: id}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Forget removes entries of RecordWritten that are not on the tape after all, as
// a power cut can leave them. It does not change the versions of the files.
func (c *Catalog) Forget(ctx context.Context, ids []int64) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error {
		for _, id := range ids {
			t, err := q.GetTapeFile(ctx, id)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := q.SetTapeFileReadable(ctx, gen.SetTapeFileReadableParams{Readable: 0, ID: id}); err != nil {
				return err
			}
			if err := q.DeleteTapeFile(ctx, id); err != nil {
				return err
			}
			if t.PackID != nil {
				if err := q.DeletePackWithoutTape(ctx, *t.PackID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// tapeFilesAtOnce limits the write transactions of SetReadable. An entry can be
// a pack with thousands of files.
const tapeFilesAtOnce = 100

// SetReadable says whether a tape counts. It does not while it is lost,
// destroyed or replaced. Nothing else changes, so true undoes false. What was
// never verified does not count in any case.
//
// It takes several transactions. If it is interrupted, call it again.
func (c *Catalog) SetReadable(ctx context.Context, tape int64, readable bool) error {
	at := gen.ListTapeFilesParams{Tape: tape, Count: tapeFilesAtOnce}
	for {
		rows, err := c.store.Read().ListTapeFiles(ctx, at)
		if err != nil || len(rows) == 0 {
			return err
		}
		err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
			for _, t := range rows {
				want := number(readable && t.VerifiedAt != nil)
				if t.Readable == want {
					continue
				}
				if err := q.SetTapeFileReadable(ctx, gen.SetTapeFileReadableParams{Readable: want, ID: t.ID}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		last := rows[len(rows)-1]
		at.Partition, at.StartBlock, at.ID = last.Partition, last.StartBlock, last.ID
	}
}
