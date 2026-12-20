package archiving

import (
	"context"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about a tape that the job has begun and cannot go on with, although nothing has
// happened on it: somebody has marked it as lost or damaged, for example because it is stuck in
// a broken drive, or another drive has the jobs now that cannot write it.

// unusable says why the job cannot go on with its tape, or is "". A tape that is done only has
// to be read once more.
func (k *Kind) unusable(ctx context.Context, c *checkpoint, drive tape.DriveInfo) (string, error) {
	if c.UUID == "" {
		return "", nil
	}
	known, err := k.Library.Tape(ctx, c.Tape)
	if err != nil {
		return "", err
	}
	switch {
	case known.Condition != library.OK:
		return fmt.Sprintf("%s is marked as %s", c.Tape, known.Condition), nil
	case c.Described && !drive.Generation.Reads(known.Generation):
		return fmt.Sprintf("%s is an %s tape, which the %s drive cannot read", c.Tape, known.Generation.Printed(), drive.Generation.Printed()), nil
	case c.Described:
	case !drive.Generation.Writes(known.Generation):
		return fmt.Sprintf("%s is an %s tape, which the %s drive cannot write", c.Tape, known.Generation.Printed(), drive.Generation.Printed()), nil
	case known.Full:
		return c.Tape + " was closed", nil
	}
	return "", nil
}

// leavesOpen says whether somebody has chosen that the tape gets nothing new any more since the job
// has chosen it. The job can have waited for weeks for this tape. Nothing of it is there yet, so it
// plans again. A tape on which something was begun still gets the rest of that.
func (w *work) leavesOpen(ctx context.Context) (bool, error) {
	if w.c.Listed || w.c.UUID == "" || w.c.New {
		return false, nil
	}
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil || !known.Leaving {
		return false, err
	}
	_, v, err := w.next(ctx, w.p, &w.c, w.tapesHere(nil))
	if err != nil || v != nil && v.Number == w.c.Volume {
		return false, err
	}
	if err := w.log("%s gets nothing new any more, so the job looks for another tape.", w.c.Tape); err != nil {
		return false, err
	}
	w.c = w.c.again()
	return true, w.save(nil)
}

// takesOpen says whether an open tape can take what the job has chosen a new one for, because somebody
// has changed the role of a drive or a choice since. Then the job plans again.
func (w *work) takesOpen(ctx context.Context) (bool, error) {
	_, v, err := w.next(ctx, w.p, &w.c, w.tapesHere(nil))
	if err != nil || v == nil || v.New {
		return false, err
	}
	if err := w.log("Vol. %d can get more now, so the job does not need a blank tape.", v.Number); err != nil {
		return false, err
	}
	w.c = w.c.again()
	return true, w.save(nil)
}

// leaveTape lets the job plan again, for another tape. What was read back on this one counts
// as long as the tape does. The rest never counted and is written again.
func (w *work) leaveTape(why string) error {
	row, number := w.c.Row, w.c.Tape
	if err := w.log("%s, so the job goes on with another tape. What was not read back there is written again.", why); err != nil {
		return err
	}
	w.c = w.c.again()
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			// One that is closed gets no job any more that would read it back.
			if known, err := tx.Tape(number); err != nil || known.Condition != library.OK || !known.Full {
				return err
			}
			return catalog.In(ctx, q).ForgetUnread(row)
		})
	})
}
