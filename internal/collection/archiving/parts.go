package archiving

import (
	"context"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file writes what a volume gets of a file that is larger than a tape: pieces that
// follow each other, each with its own hash. hash.go has that of the whole file.
//
// What the catalog has of such a file on all tapes together is always its beginning, without
// a gap. So after a piece that fails no other one is written, and after one that cannot be
// read back no other one counts.

// part is what the volume of the job gets of a file that is larger than a tape.
type part struct {
	Item, File int64
	Path       string
	// Stamp and SHA256 are those of the whole file. If it has another state when a piece is
	// read, all pieces are worthless.
	Stamp        pipeline.Stamp
	SHA256       catalog.SHA256
	From, Length int64
}

// partOf returns what is written of a file by a plan, or nil if the file has changed since the
// job has looked at it.
func (w *work) partOf(ctx context.Context, p *plan.Part) (*part, error) {
	f, why, err := w.large(ctx, p.Item)
	if err != nil || why != nil || f == nil || !f.known() {
		return nil, err
	}
	return &part{Item: p.Item, File: f.ID, Path: f.Path, Stamp: f.now, SHA256: *f.SHA256, From: p.From, Length: p.Length}, nil
}

func (p *part) end() int64 { return p.From + p.Length }

// last says whether the file is complete afterwards.
func (p *part) last() bool { return p.end() == p.Stamp.Size }

// amount is how much of the list that is.
func (p *part) amount() job.Amount { return p.upTo(p.end()) }

// upTo is how much of the list is done when the file is written up to there.
func (p *part) upTo(at int64) job.Amount {
	a := job.Amount{Bytes: at - p.From}
	if at == p.Stamp.Size {
		a.Files = 1
	}
	return a
}

// pieces gives the walk what still has to be written of the part.
func (t *writing) pieces(ctx context.Context) error {
	p := t.c.Part
	if p == nil || t.c.Next > 0 {
		return nil
	}
	item := itemOnList{1, p.Item, p.Path}
	begun, err := t.Catalog.Begun(ctx, p.Item, t.c.Row)
	if err != nil {
		return storeError{err}
	}
	f, err := t.Catalog.ItemFiles(ctx, p.Item, paging.Request{Limit: 1})
	if err = ignoreGone(err); err != nil {
		return storeError{err}
	}
	switch {
	case len(f.Items) == 0 || f.Items[0].SHA256 == nil || *f.Items[0].SHA256 != p.SHA256:
		// A scan has found another content.
		return t.giveUp(ctx, item, pipeline.ErrChanged)
	case begun.Bytes < p.From:
		return t.giveUp(ctx, item, errBefore) // the tape with the part before was marked as lost
	}
	c := newChain(begun.Bytes, begun.HashState)
	if c.unknown {
		t.Log.WarnContext(ctx, "the hash of a file cannot go on where the last tape ends", "job", t.run.ID, "file", p.File)
	}
	t.list.upto = p.upTo(begun.Bytes)
	size := plan.Piece(t.capacity)
	for at := begun.Bytes; at < p.end() && t.list.room > 0; {
		s := t.piece(p.Path, p.Stamp, c, at, min(size, p.end()-at, t.list.room))
		at += s.length
		if at == p.Stamp.Size {
			s.want = &p.SHA256
		}
		t.list.room -= s.length
		t.list.upto = p.upTo(at)
		t.list.pieces = append(t.list.pieces, &unit{
			Source: s, piece: s, item: item, upto: t.list.upto, last: at == p.end(),
			files: []waiting{{collection.ItemFile{ID: p.File, Path: p.Path, Size: p.Stamp.Size}, &p.SHA256, details{}}},
		})
	}
	return nil
}

// pieceDone is told what came of a piece. It returns true if the piece is on the tape and
// counts. A file with a piece that could not be read waits for the next job: to try again
// now would leave a gap on the tape or other files between the pieces.
func (t *writing) pieceDone(ctx context.Context, u *unit, r pipeline.Result) (counts bool, err error) {
	if t.given {
		if r.Err == nil {
			if t.v.Spool != nil {
				if err := t.drain(ctx); err != nil {
					return false, err
				}
			}
			if err := t.v.Remove(r.File.Name); err != nil {
				return false, &pipeline.TapeError{Name: r.File.Name, Err: err}
			}
		}
		return false, nil
	}
	none, err := t.sources.look(ctx, t.c.Part.Path, r.Err)
	switch {
	case err != nil:
		return false, err
	case none.is():
		return false, goneError{none}
	case r.Err != nil:
		return false, t.giveUp(ctx, u.item, r.Err)
	}
	return true, nil
}

// giveUp leaves the file to the next job. If it has changed, what the tape has of it and was
// not read back yet is worth nothing, so it goes.
func (t *writing) giveUp(ctx context.Context, item itemOnList, why error) error {
	t.given = true
	t.left = append(t.left, item)
	reason, _ := reasonOf(why)
	if errors.Is(why, errBefore) {
		reason = "The tape with the part before does not count any more"
	}
	if err := t.log("“%s” was not written to its end and goes on waiting. %s.", shown(t.c.Part.Path), reason); err != nil {
		return err
	}
	if !errors.Is(why, pipeline.ErrChanged) {
		return nil
	}
	if _, err := t.settle(ctx, false); err != nil {
		return err
	}
	var ids []int64
	var names []string
	at, err := worktape.PlacesOf(ctx, t.v)
	if err != nil {
		return err
	}
	err = t.unverified(ctx, func(u catalog.Unverified, _ []catalog.PackedFile) error {
		if u.Part() && u.SHA256 == t.c.Part.SHA256 {
			ids = append(ids, u.ID)
			if f, ok := at.Find(u.Recorded, u.Path); ok {
				names = append(names, f.Path)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	kept := t.pending[:0:0]
	for _, f := range t.pending {
		if f.piece {
			names = append(names, f.Name)
		} else {
			kept = append(kept, f)
		}
	}
	t.pending = kept
	if len(names) > 0 {
		if err := t.announce(); err != nil { // this is a sync, too
			return err
		}
		if err := t.takeOff(t.v, names); err != nil {
			return &pipeline.TapeError{Err: err}
		}
	}
	return t.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		tx := catalog.In(ctx, q)
		if err := tx.Forget(ids); err != nil || !errors.Is(why, errOther) {
			return nil, err
		}
		return nil, tx.Doubt(t.c.Part.File)
	})
}

// hasRoom says whether the job plans again after it has given up the file, or after an item had
// no room any more, because the tape can get something else instead. If not, what it has is
// read back first.
func (t *writing) hasRoom(ctx context.Context) (bool, error) {
	unread, err := t.Catalog.Unverified(ctx, t.c.Row, catalog.Recorded{}, 1)
	if err != nil {
		return false, storeError{err}
	}
	usage, err := t.v.Usage()
	if err != nil {
		return false, err
	}
	tapes := t.tapesHere(nil)
	tapes.Usage = map[int]tape.Usage{t.c.Volume: usage}
	c := t.c.again()
	_, v, err := t.next(ctx, t.p, &c, tapes)
	return t.given && len(unread) == 0 || v != nil && v.Number == t.c.Volume, err
}

// isPart says whether an item is the file of which the volume gets only a part. What is there
// of it stays also if the tape ends early.
func (t *writing) isPart(item itemOnList) bool { return t.c.Part != nil && item.n == 1 }

// fills says whether the part takes the whole tape, because the file goes on on the next one.
func (t *writing) fills() bool { return t.c.Part != nil && !t.given && !t.c.Part.last() }
