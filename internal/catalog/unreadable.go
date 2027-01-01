package catalog

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is for the check of a whole tape. What it could not read is in the table
// unreadable_files, and has readable = 0 in tape_files, like everything else that does not
// count. So no other question about a file has to know of the table.

// ToCheck is a file on a tape with what must be there.
type ToCheck struct {
	Unverified // Item is 0
	// Failed means that the last check could not read it, or a file in it.
	Failed bool
}

// ToCheck returns the next files of a tape in its order, as Unverified does, but all of them.
func (c *Catalog) ToCheck(ctx context.Context, tape int64, after Recorded, limit int) (files []ToCheck, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListToCheck(ctx, gen.ListToCheckParams{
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
		files = make([]ToCheck, len(rows))
		for i, r := range rows {
			files[i] = ToCheck{Unverified: toUnverified(r.TapeFile, r.Sha256, r.ContentSize, paths), Failed: r.Failed != 0}
		}
		return nil
	})
	return files, err
}

// WasReadBack says whether anything on a tape was ever read back after it was written, and so has counted.
func (t Tx) WasReadBack(tape int64) (bool, error) { return t.q.WasReadBack(t.ctx, tape) }

// LearnedSince says whether files on a tape count since some time that no job here has written: a check has found them
// there, or a recovery of the catalog.
func (c *Catalog) LearnedSince(ctx context.Context, tape int64, since time.Time) (bool, error) {
	learned, err := c.store.Read().LearnedSince(ctx, gen.LearnedSinceParams{TapeID: tape, VerifiedAt: new(since.Unix())})
	if err != nil {
		return false, fmt.Errorf("look for files that were learned from a tape: %w", err)
	}
	return learned, nil
}

// SumToCheck returns how much a check of a tape compares: what was read back once. A pack
// counts with the number of its files, and with all of its bytes.
func (c *Catalog) SumToCheck(ctx context.Context, tape int64) (Amount, error) {
	return In(ctx, c.store.Read()).SumToCheck(tape)
}

// SumToCheck is that of Catalog.
func (t Tx) SumToCheck(tape int64) (Amount, error) {
	sum, err := t.q.SumToCheck(t.ctx, tape)
	return Amount{Files: sum.Files, Bytes: sum.Bytes}, err
}

// Checked stores what a check has found out about one file on a tape, in place of what was
// known before. unreadable has the offsets of the files in a pack that are not what was
// written, or 0 for a file of its own. If it is empty, everything can be read, and the file
// counts again if counts says so, which is for a tape that counts.
//
// One unreadable file in a pack is enough for the whole pack not to count, because a pack is
// one file on the tape.
func (t Tx) Checked(tapeFile int64, unreadable []int64, counts bool) error {
	before, err := t.q.DeleteUnreadableFiles(t.ctx, tapeFile)
	if err != nil {
		return err
	}
	for _, offset := range unreadable {
		if err := t.q.AddUnreadableFile(t.ctx, gen.AddUnreadableFileParams{Offset: offset, TapeFile: tapeFile}); err != nil {
			return err
		}
	}
	switch {
	case len(unreadable) > 0:
		return t.q.SetTapeFileReadable(t.ctx, gen.SetTapeFileReadableParams{Readable: 0, ID: tapeFile})
	case before > 0 && counts:
		return t.q.SetTapeFileReadable(t.ctx, gen.SetTapeFileReadableParams{Readable: 1, ID: tapeFile})
	}
	return nil
}

// Unreadable is a file that the last check of a tape could not read there.
type Unreadable struct {
	Path   string // below the storage folder, as it was when the file was written
	SHA256 SHA256 // of the whole file
	Size   int64  // of the whole file
	// PartOffset and PartSize say which part of it the tape has.
	PartOffset, PartSize int64
	// OnNAS is as for Elsewhere: the last scan found the same content, at whatever path.
	OnNAS bool
	// Others are the places on tapes that count and have the same bytes. There are none if
	// they do not have all of them together.
	Others []Location
}

// Lost says whether the file is nowhere else.
func (u *Unreadable) Lost() bool { return !u.OnNAS && len(u.Others) == 0 }

// unreadableAt is the position in the list: a file on the tape and an offset in it.
type unreadableAt struct{ File, Offset int64 }

// scanAtMost is how many files one request looks at, if it wants only the lost ones.
const scanAtMost = 20000

// Unreadable returns what the last check of a tape could not read, in the order in which it
// was written. With lost, it returns only the files that are nowhere else. Then a page can have
// fewer files than its limit, also none, although another one follows.
func (c *Catalog) Unreadable(ctx context.Context, tape int64, lost bool, page paging.Request) (paging.Page[Unreadable], error) {
	var from unreadableAt
	if err := page.After(&from); err != nil {
		return paging.Page[Unreadable]{}, err
	}
	filled := paging.Fill[Unreadable](page)
	for looked := 0; ; {
		count := min(page.Limit+1, paging.MaxLimit)
		if lost {
			count = paging.MaxLimit
		}
		files, at, err := c.unreadable(ctx, tape, from, count)
		if err != nil {
			return paging.Page[Unreadable]{}, err
		}
		for i, f := range files {
			if lost && !f.Lost() {
				continue
			}
			if !filled.Add(f, at[i]) {
				return filled.Stop(nil), nil
			}
		}
		if len(files) < count {
			return filled.End(), nil
		}
		from = at[len(at)-1]
		if looked += len(files); looked >= scanAtMost {
			return filled.Stop(from), nil
		}
	}
}

func (c *Catalog) unreadable(ctx context.Context, tape int64, from unreadableAt, count int) (files []Unreadable, at []unreadableAt, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListUnreadableFiles(ctx, gen.ListUnreadableFilesParams{Tape: tape, File: from.File, Offset: from.Offset, Count: int64(count)})
		if err != nil {
			return err
		}
		entries := make([]lostEntry, len(rows))
		for i, r := range rows {
			entries[i] = lostEntry{r.TapeFile, r.Offset, r.MemberFile, r.MemberContent}
			at = append(at, unreadableAt{r.TapeFile.ID, r.Offset})
		}
		files, _, err = elsewhereOf(ctx, q, entries)
		return err
	})
	return files, at, err
}

// lostEntry is a file on a tape that somebody looks for elsewhere. member and content are set for one in a pack.
type lostEntry struct {
	gen.TapeFile
	offset          int64
	member, content *int64
}

func (e lostEntry) fileID() int64    { return value(e.FileID) + value(e.member) } // one of both
func (e lostEntry) contentOf() int64 { return value(e.ContentID) + value(e.content) }

// elsewhereOf says of some files on a tape where else they are.
func elsewhereOf(ctx context.Context, q *gen.Queries, entries []lostEntry) ([]Unreadable, map[int64]content, error) {
	ids, contentIDs := make([]int64, len(entries)), make([]int64, len(entries))
	for i, e := range entries {
		ids[i], contentIDs[i] = e.fileID(), e.contentOf()
	}
	paths, err := filePaths(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	contents, err := loadContents(ctx, q, contentIDs)
	if err != nil {
		return nil, nil, err
	}
	files := make([]Unreadable, len(entries))
	for i, e := range entries {
		content := contents[contentIDs[i]]
		files[i] = Unreadable{Path: paths[ids[i]], SHA256: *content.hash, Size: content.size, PartOffset: e.PartOffset, PartSize: content.size, OnNAS: content.onNAS}
		if e.PackID == nil {
			files[i].PartSize = e.Size
		}
		files[i].Others = covering(files[i].PartOffset, files[i].PartSize, e.ID, content.locations)
	}
	return files, contents, nil
}

// covering returns the locations that have some of size bytes from offset on, in the order of
// their parts, or nil if they do not have all of these bytes. except is the number of what
// cannot be read.
func covering(offset, size, except int64, all []Location) []Location {
	var found []Location
	for _, l := range all {
		if l.Readable && l.TapeFile != except && (size == 0 || l.PartOffset < offset+size && offset < l.PartOffset+l.Size) {
			found = append(found, l)
		}
	}
	slices.SortStableFunc(found, func(a, b Location) int { return cmp.Compare(a.PartOffset, b.PartOffset) })
	have := offset
	for _, l := range found {
		if l.PartOffset > have {
			return nil
		}
		have = max(have, l.PartOffset+l.Size)
	}
	if have < offset+size {
		return nil
	}
	return found
}

// UnreadableNow says where the files are that the last check of a tape could not read. It has
// only the numbers of files, and takes about as long as Elsewhere for that many files.
func (t Tx) UnreadableNow(tape int64) (e Elsewhere, err error) {
	rows, err := t.q.SumUnreadableElsewhere(t.ctx, tape)
	if err != nil {
		return e, err
	}
	for _, r := range rows {
		n := Amount{Files: r.Files}
		if r.Part != 0 {
			part, err := t.q.GetTapeFile(t.ctx, r.Part)
			if err != nil {
				return e, err
			}
			files, _, err := elsewhereOf(t.ctx, t.q, []lostEntry{{TapeFile: part}})
			if err != nil {
				return e, err
			}
			for i, other := range files[0].Others {
				if i == 0 {
					r.Found = other.Tape // counted below
				} else {
					e.Tapes = addOnTape(e.Tapes, other.Tape, Amount{})
				}
			}
		}
		e.Files.Add(n)
		switch r.Found {
		case onNAS:
			e.OnNAS.Add(n)
		case 0:
			e.Nowhere.Add(n)
		default:
			e.OnTapes.Add(n)
			e.Tapes = addOnTape(e.Tapes, r.Found, n)
		}
	}
	return e, nil
}
