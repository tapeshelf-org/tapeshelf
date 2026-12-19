package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// The blank tapes are counted by hand, because nobody else sees them. There is one number
// for all generations. It has every tape on which tapeshelf has written nothing, also one
// that is in a drive already. The moment in which such a tape becomes one of the library is
// Formatted, which takes it out of the number. So nobody has to count it twice, or to
// remember to take it off. A tape of the library that the user lets tapeshelf erase comes
// back into the number; see Erase.

// maxBlank is far more than anybody has. It catches a slip of the finger.
const maxBlank = 9999

// Blank is what there is to know about blank tapes.
type Blank struct {
	// Count is how many there are, or nil if nobody has counted them yet.
	Count *int
	// Promised is how many of them jobs are going to format: the numbers that are reserved.
	// A job has one such number at a time, also if it is going to need more tapes.
	Promised int
}

// BlankTapes returns how many blank tapes there are.
func (l *Library) BlankTapes(ctx context.Context) (Blank, error) {
	var b Blank
	err := l.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		b, err = BlankTapes(ctx, q)
		return err
	})
	return b, err
}

// BlankTapes is the method of Library in a transaction of somebody else.
func BlankTapes(ctx context.Context, q *gen.Queries) (b Blank, err error) {
	switch count, err := q.GetBlankTapes(ctx); {
	case err == nil:
		b.Count = new(int(count))
	case !errors.Is(err, sql.ErrNoRows):
		return b, err
	}
	rows, err := q.ListTapes(ctx)
	for _, row := range rows {
		if row.JobID != nil && row.VolumeUuid == nil {
			b.Promised++
		}
	}
	return b, err
}

// SetBlankTapes records how many there are now, as the user has counted them.
func (l *Library) SetBlankTapes(ctx context.Context, n int) error {
	if n < 0 || n > maxBlank {
		return fault.Invalid("count", fmt.Sprintf("must be a number from 0 to %d.", maxBlank))
	}
	changed := false
	err := l.store.WriteTx(ctx, func(q *gen.Queries) error {
		before, err := q.GetBlankTapes(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		changed = err != nil || before != int64(n)
		return q.SetBlankTapes(ctx, int64(n))
	})
	if err == nil && changed {
		l.bus.Publish(events.BlankTapesChanged{})
	}
	return err
}

// takeBlank takes a tape that was formatted out of the number. It does nothing if nobody
// has counted them. If there should be none, somebody has forgotten one.
func (t *Tx) takeBlank() error {
	n, err := t.q.TakeBlankTape(t.ctx)
	t.changedBlank = t.changedBlank || n > 0
	return err
}
