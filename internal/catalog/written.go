package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Written is one file on a tape: a file, a part of one, a pack, or the copy of
// one of these from another tape. Exactly one of Content, Pack and CopyOf is set, and Repacked only
// with the last one.
type Written struct {
	Partition string // as in tape.Position
	Block     int64
	Size      int64 // on this tape, so that of the part or of the tar file
	// Name is what NameOnTape returns, or nil if nobody has noted it.
	Name *string

	Content *WrittenContent
	// PartOffset is where this part of Content begins, if it is split.
	PartOffset int64
	// PartSHA256 is the hash of the part itself, so that the tape can be checked without the
	// others. HashState is that of a SHA-256 over the file up to the end of the part; see
	// Part. Both are nil for a whole file.
	PartSHA256 *SHA256
	HashState  []byte

	Pack *WrittenPack

	// CopyOf is the TapeFile on another tape that has the same.
	CopyOf int64
	// Repacked means that it is a new pack with files of that one.
	Repacked *Repacked
}

// NameOnTape makes Written.Name of the name of a file on a tape and the path of what is in it. For a pack
// the path is "". The name is nearly always the path, so the catalog stores only one that is not.
func NameOnTape(name, path string) *string {
	if name == path {
		name = ""
	}
	return &name
}

// Repacked is a pack that was made of another one, for example because some of its files cannot be
// read any more.
type Repacked struct {
	Files []Repositioned `json:"files"`
}

// Repositioned is a file that goes from one pack into another one.
type Repositioned struct {
	From int64 `json:"from"` // where it begins in the old pack
	To   int64 `json:"to"`   // and in the new one
}

// WrittenContent is the content of a file as it was read from the NAS.
type WrittenContent struct {
	File    int64
	Size    int64 // of the whole file
	ModTime time.Time
	SHA256  SHA256 // of the whole file
	Type    string // the MIME type, or "" if nobody has looked
	content int64  // is set if the catalog has it as a version of the file already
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
// catalog did not know. It goes into the history, before the current one. But if
// the size and the time are those that the catalog has, the tape has what the file
// is now, and the hash in the catalog is out of date: no scan would ever see that.
func (c *Catalog) RecordWritten(ctx context.Context, tape, job int64, at time.Time, written []Written) (ids []int64, err error) {
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		ids, err = In(ctx, q).RecordWritten(tape, job, at, written)
		return err
	})
	return ids, err
}

// RecordWritten is the method of Catalog in this transaction.
func (t Tx) RecordWritten(tape, job int64, at time.Time, written []Written) ([]int64, error) {
	ids := make([]int64, len(written))
	for i, w := range written {
		var err error
		if ids[i], err = recordWritten(t.ctx, t.q, tape, job, at, w); err != nil {
			return nil, fmt.Errorf("record what is in block %d of the tape: %w", w.Block, err)
		}
	}
	return ids, nil
}

func recordWritten(ctx context.Context, q *gen.Queries, tape, job int64, at time.Time, w Written) (int64, error) {
	row := gen.AddTapeFileParams{
		TapeID: tape, Partition: w.Partition, StartBlock: w.Block, Size: w.Size, PartOffset: w.PartOffset,
		JobID: pointer(job), WrittenAt: at.Unix(), Name: w.Name,
	}
	switch {
	case w.Content != nil:
		content, err := recordContent(ctx, q, *w.Content, w.Size == w.Content.Size)
		if err != nil {
			return 0, err
		}
		if w.PartOffset < 0 || w.Size < 0 || w.PartOffset+w.Size > w.Content.Size {
			return 0, fmt.Errorf("%d bytes from %d on are not a part of %d bytes", w.Size, w.PartOffset, w.Content.Size)
		}
		row.ContentID, row.FileID = &content, &w.Content.File
		if w.Size < w.Content.Size {
			row.PartSha256, row.HashState = hashOrNil(w.PartSHA256), w.HashState
		}
	case w.Pack != nil:
		pack, err := q.AddPack(ctx, w.Pack.Item)
		if err != nil {
			return 0, err
		}
		for _, m := range w.Pack.Members {
			content, err := recordContent(ctx, q, m.WrittenContent, true)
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
		if w.Repacked != nil && original.PackID != nil {
			if original.PackID, err = repack(ctx, q, *original.PackID, w.Repacked.Files); err != nil {
				return 0, err
			}
			original.Size = w.Size
		}
		row.Size, row.PartOffset = original.Size, original.PartOffset
		row.PartSha256, row.HashState = original.PartSha256, original.HashState
		row.PackID, row.ContentID, row.FileID = original.PackID, original.ContentID, original.FileID
	}
	return q.AddTapeFile(ctx, row)
}

// repack adds a pack with files of another one, and returns its number.
func repack(ctx context.Context, q *gen.Queries, old int64, files []Repositioned) (*int64, error) {
	from, err := q.GetPack(ctx, old)
	if err != nil {
		return nil, err
	}
	pack, err := q.AddPack(ctx, from.ItemID)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		// Nothing happens for a file that is gone from the catalog since.
		if err := q.AddMovedPackMember(ctx, gen.AddMovedPackMemberParams{Pack: pack, Offset: f.To, Old: old, OldOffset: f.From}); err != nil {
			return nil, err
		}
	}
	return &pack, nil
}

// recordContent makes the content that was written known as a version of its
// file, and returns its number. whole says that all of it was read just now, and
// not only a part.
func recordContent(ctx context.Context, q *gen.Queries, w WrittenContent, whole bool) (int64, error) {
	if w.content != 0 {
		return w.content, nil
	}
	r, err := q.GetFile(ctx, w.File)
	if err != nil {
		return 0, unlessMissing(err, errNoSuchFile.Message)
	}
	f := r.File
	content, err := contentID(ctx, q, r.CollectionID, w.SHA256, w.Size)
	if err == nil {
		err = setType(ctx, q, content, w.Type)
	}
	if err != nil || value(f.ContentID) == content {
		return content, err
	}
	seen := version{size: w.Size, mtime: nanoseconds(w.ModTime), content: content}
	if (whole || f.ContentID == nil) && f.Size == seen.size && f.Mtime == seen.mtime {
		next, _, err := advance(ctx, q, f, seen)
		if err != nil {
			return 0, err
		}
		before := f
		f.N, f.ContentID = next.n, &next.content
		if err := setFile(ctx, q, f); err != nil {
			return 0, err
		}
		return content, dropUnused(ctx, q, before, f)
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
	return c.store.WriteTx(ctx, func(q *gen.Queries) error { return In(ctx, q).Verified(ids, at) })
}

// Verified is the method of Catalog in this transaction.
func (t Tx) Verified(ids []int64, at time.Time) error {
	verified := at.Unix()
	for _, id := range ids {
		if err := t.q.SetTapeFileVerified(t.ctx, gen.SetTapeFileVerifiedParams{At: &verified, ID: id}); err != nil {
			return err
		}
	}
	return nil
}

// Forget removes entries of RecordWritten that are not on the tape after all, as
// a power cut can leave them. It does not change the versions of the files.
func (c *Catalog) Forget(ctx context.Context, ids []int64) error {
	return c.store.WriteTx(ctx, func(q *gen.Queries) error { return In(ctx, q).Forget(ids) })
}

// Forget is the method of Catalog in this transaction.
func (t Tx) Forget(ids []int64) error {
	for _, id := range ids {
		row, err := t.q.GetTapeFile(t.ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := t.q.SetTapeFileReadable(t.ctx, gen.SetTapeFileReadableParams{Readable: 0, ID: id}); err != nil {
			return err
		}
		if err := t.q.DeleteTapeFile(t.ctx, id); err != nil {
			return err
		}
		if row.PackID != nil {
			if err := t.q.DeletePackWithoutTape(t.ctx, *row.PackID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ForgetUnread removes everything on a tape that was not read back, because nobody is going
// to do that. It never counted.
func (t Tx) ForgetUnread(tape int64) error {
	for {
		rows, err := t.q.ListUnverified(t.ctx, gen.ListUnverifiedParams{Tape: tape, Count: forgetAtOnce})
		if err != nil || len(rows) == 0 {
			return err
		}
		ids := make([]int64, len(rows))
		for i, row := range rows {
			ids[i] = row.TapeFile.ID
		}
		if err := t.Forget(ids); err != nil {
			return err
		}
	}
}

// forgetAtOnce is how many files ForgetUnread reads at once.
const forgetAtOnce = 1000

// SetReadable says whether a tape counts. It does not while it is lost,
// destroyed or replaced. Nothing else changes, so true undoes false. What was
// never verified does not count in any case.
//
// It is for the package library, which does it together with the change of the
// tape. For a tape with a million files, it takes some seconds.
func (t Tx) SetReadable(tape int64, readable bool) error {
	return t.q.SetTapeFilesReadable(t.ctx, gen.SetTapeFilesReadableParams{Tape: tape, Readable: number(readable)})
}

func hashOrNil(h *SHA256) []byte {
	if h == nil {
		return nil
	}
	return h[:]
}

// Read records what somebody has read of a file on the NAS: the hash of the content, with the
// size and the time that it had. It is what a scan does with it. A file that is gone from the
// catalog is no error.
func (t Tx) Read(read WrittenContent) error {
	r, err := t.q.GetFile(t.ctx, read.File)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	content, err := contentID(t.ctx, t.q, r.CollectionID, read.SHA256, read.Size)
	if err != nil {
		return err
	}
	next, _, err := advance(t.ctx, t.q, r.File, version{size: read.Size, mtime: nanoseconds(read.ModTime), content: content})
	if err != nil {
		return err
	}
	return t.setVersion(r.File, next)
}

// Doubt records that the parts of a file on the tapes do not make together what the catalog
// has as its content. So somebody has changed the file without changing its size or its
// time, or it was not read right. The parts do not count any more, and the hash of the file
// is unknown until it was read again.
func (t Tx) Doubt(file int64) error {
	r, err := t.q.GetFile(t.ctx, file)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.File.ContentID == nil {
		return nil
	}
	if err != nil {
		return err
	}
	f := r.File
	if err := t.q.SetPartsUnreadable(t.ctx, f.ContentID); err != nil {
		return err
	}
	next := version{n: f.N, size: f.Size, mtime: f.Mtime}
	recorded, err := t.q.ContentIsRecorded(t.ctx, f.ContentID)
	if err != nil {
		return err
	}
	if recorded != 0 {
		next.n++
		err := t.q.AddPastVersion(t.ctx, gen.AddPastVersionParams{FileID: f.ID, N: f.N, Size: f.Size, Mtime: f.Mtime, ContentID: *f.ContentID})
		if err != nil {
			return err
		}
	}
	return t.setVersion(f, next)
}

func (t Tx) setVersion(f gen.File, v version) error {
	after := f
	after.N, after.Size, after.Mtime, after.ContentID = v.n, v.size, v.mtime, pointer(v.content)
	if err := setFile(t.ctx, t.q, after); err != nil {
		return err
	}
	return dropUnused(t.ctx, t.q, f, after)
}
