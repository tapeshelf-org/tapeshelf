package copying

import (
	"context"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about a tape that the job cannot go on with, although nothing has happened on it:
// somebody has marked it as lost or damaged, for example because it is stuck in a broken drive, or
// another drive has the jobs now. It is asked before each step, and while the job waits for the
// tape, so that nobody has to bring one that is of no use.

// unusable says why the job cannot go on with the tape of the copy, or is "". A copy that is
// complete only has to be read once more.
func (k *Kind) unusable(ctx context.Context, c *checkpoint, drive tape.DriveInfo) (string, error) {
	if c.UUID == "" {
		return "", nil
	}
	known, err := k.Library.Tape(ctx, c.Tape)
	if err != nil {
		return "", err
	}
	if !c.Closed && known.Condition == library.OK && !drive.Generation.Writes(known.Generation) {
		return notBy(known, drive, "write"), nil
	}
	return readable(known, drive), nil
}

// uncopyable is unusable for the original. As soon as all of it is in the staging folder, nobody
// needs that tape any more.
func (k *Kind) uncopyable(ctx context.Context, original string, c *checkpoint, drive tape.DriveInfo) (string, error) {
	if c.Staged {
		return "", nil
	}
	known, err := k.Library.Tape(ctx, original)
	if err != nil {
		return "", err
	}
	return readable(known, drive), nil
}

func readable(t library.Tape, drive tape.DriveInfo) string {
	switch {
	case t.Condition != library.OK:
		return fmt.Sprintf("%s is marked as %s", t.ID, t.Condition)
	case !drive.Generation.Reads(t.Generation):
		return notBy(t, drive, "read")
	}
	return ""
}

func notBy(t library.Tape, drive tape.DriveInfo, what string) string {
	return fmt.Sprintf("%s is an %s tape, which the %s drive cannot %s", t.ID, t.Generation.Printed(), drive.Generation.Printed(), what)
}

// leaveUnusable looks at both tapes before a step. It is an error if the original is of no use.
func (w *work) leaveUnusable(ctx context.Context) error {
	info := w.drive.Info()
	why, err := w.uncopyable(ctx, w.r.Tape, &w.c, info)
	if err != nil {
		return storeError{err}
	}
	if why != "" {
		return failure(nil, "%s, so it cannot be copied.", why)
	}
	if w.c.Tape == "" { // this call is the first one
		if err := w.begin(); err != nil {
			return err
		}
	}
	if w.c.Closed {
		return nil // finalize looks whether it can still be read
	}
	if why, err = w.unusable(ctx, &w.c, info); err != nil {
		return storeError{err}
	}
	if why != "" {
		return w.leave(why)
	}
	return nil
}

// leave lets the job go on with the next blank tape. Nobody ever completes the tape that it leaves,
// so that one is retired, unless somebody has marked it already. The volume would have two tapes
// for one copy otherwise.
func (w *work) leave(why string) error {
	if err := w.log("%s, so the job goes on with another tape. What is on %s does not count.", why, w.c.Tape); err != nil {
		return err
	}
	left := w.c.Tape
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			known, err := tx.Tape(left)
			if err != nil {
				return err
			}
			if known.Condition == library.OK {
				if err := tx.Retire(left); err != nil {
					return err
				}
			}
			return w.reserve(tx)
		})
	})
	if err != nil {
		return err
	}
	if err := w.run.SetTapes(w.r.Tape, w.c.Tape); err != nil {
		return storeError{err}
	}
	return nil
}
