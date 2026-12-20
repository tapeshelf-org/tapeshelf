package library

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// ForDrive says what a drive can do with the tapes that count, by their numbers.
type ForDrive struct {
	Writes, ReadsOnly, Unreadable []string
	// Closes are those of ReadsOnly that are open. Nothing more can go on them with this drive.
	Closes []string
}

// Drive returns what a drive of a generation can do with the tapes.
func (t *Tx) Drive(g tape.Generation) (d ForDrive) {
	for _, row := range t.tapes {
		if row.VolumeUuid == nil || Condition(row.Condition) != OK {
			continue
		}
		switch of := tape.Generation(row.Generation); {
		case g.Writes(of):
			d.Writes = append(d.Writes, number(row))
		case g.Reads(of):
			d.ReadsOnly = append(d.ReadsOnly, number(row))
			if getsMore(row) {
				d.Closes = append(d.Closes, number(row))
			}
		default:
			d.Unreadable = append(d.Unreadable, number(row))
		}
	}
	return d
}

// getsMore says whether files can still be added to a tape. A copy that is not full is one
// that nobody has finished, and it must not look like a whole one.
func getsMore(row *gen.Tape) bool { return row.FullAt == nil && row.Copy == 1 && row.Replaces == nil }

// TakeOver prepares the tapes for a drive of a generation that writes from now on, and no other
// one does. What it can only read is closed. Files there that nobody has read back never
// counted, so they go on waiting and are written to another tape. A tape that the drive cannot
// even read stays as it is: with the old drive it can still get more.
//
// If the blank tapes that were meant for a drive of before cannot be written any more, nobody
// knows how many useful ones there are, so they have to be counted again. before is 0 if there
// was no drive.
func (t *Tx) TakeOver(g, before tape.Generation) error {
	for _, number := range t.Drive(g).Closes {
		row, err := t.tape(number)
		if err != nil {
			return err
		}
		if err := catalog.In(t.ctx, t.q).ForgetUnread(row.ID); err != nil {
			return err
		}
		if err := t.Fill(number); err != nil {
			return err
		}
	}
	return t.WritesNow(g, before)
}

// WritesNow says that new tapes are of another generation from now on. See TakeOver for the blank
// ones.
func (t *Tx) WritesNow(g, before tape.Generation) error {
	if g == 0 || before == 0 || g.Writes(before) {
		return nil
	}
	n, err := t.q.ForgetBlankTapes(t.ctx)
	t.changedBlank = t.changedBlank || n > 0
	return err
}

// TakingOver returns TakeOver for the transaction of somebody else, with what store does after
// it. What it returns is called after the transaction.
func (l *Library) TakingOver(g, before tape.Generation, store func(context.Context, *gen.Queries) error) func(context.Context, *gen.Queries) (func(), error) {
	return l.with(store, func(t *Tx) error { return t.TakeOver(g, before) })
}

// WritingNow is WritesNow with what store does after it, in one transaction.
func (l *Library) WritingNow(ctx context.Context, g, before tape.Generation, store func(context.Context, *gen.Queries) error) error {
	var committed func()
	err := l.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		committed, err = l.with(store, func(t *Tx) error { return t.WritesNow(g, before) })(ctx, q)
		return err
	})
	if err == nil {
		committed()
	}
	return err
}

func (l *Library) with(store func(context.Context, *gen.Queries) error, f func(*Tx) error) func(context.Context, *gen.Queries) (func(), error) {
	return func(ctx context.Context, q *gen.Queries) (func(), error) {
		t, err := l.In(ctx, q)
		if err != nil {
			return nil, err
		}
		if err := f(t); err != nil {
			return nil, err
		}
		return func() { l.Publish(t) }, store(ctx, q)
	}
}

// Drive returns what a drive of a generation can do with the tapes.
func (l *Library) Drive(ctx context.Context, g tape.Generation) (ForDrive, error) {
	return query(ctx, l, func(t *Tx) (ForDrive, error) { return t.Drive(g), nil })
}
