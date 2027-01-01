package copying

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape that the job cannot go on with, although nothing has happened on it:
// somebody has marked it as lost or damaged, for example because it is stuck in a broken drive, or
// another drive has the jobs now. It is asked before each step, and while the job waits for the
// tape, so that nobody has to bring one that is of no use.

// uncopyable says why the job cannot go on with the original, or is "". As soon as all of it is in the staging folder, nobody
// needs that tape any more.
func (k *Kind) uncopyable(ctx context.Context, original string, c *checkpoint, drive tape.DriveInfo) (string, error) {
	if c.taken() {
		return "", nil
	}
	known, err := k.Library.Tape(ctx, original)
	if err != nil {
		return "", err
	}
	if known.NoEndAt != nil && known.Condition == library.Damaged {
		return known.ID + " has no end of data", nil
	}
	return relay.Unreadable(known, drive), nil
}

// unusable says why the job cannot go on with its new tape, or is "".
func (k *Kind) unusable(ctx context.Context, c *checkpoint, drive tape.DriveInfo) (string, error) {
	if c.taken() || c.Both {
		return k.Unusable(ctx, &c.State, drive)
	}
	return k.UnusableLater(ctx, &c.State, drive)
}

// leaveUnusable looks at both tapes before a step. It is an error if the original is of no use.
func (w *work) leaveUnusable(ctx context.Context) error {
	info := w.Drive.Info()
	reads := info
	if second := w.Run.Second(); second != nil {
		reads = second.Info()
	}
	why, err := w.k.uncopyable(ctx, w.r.Tape, &w.c, reads)
	if err != nil {
		return relay.OfStore(err)
	}
	if why != "" {
		return relay.Failure(nil, "%s, so it cannot be copied.", why)
	}
	if w.c.Tape == "" { // this call is the first one
		if err := w.begin(); err != nil {
			return err
		}
	}
	if w.c.Closed { // finalize looks whether it can still be read
		why, err = w.WithoutEnd(ctx, &w.c.State)
	} else {
		why, err = w.k.unusable(ctx, &w.c, info)
	}
	if err != nil {
		return relay.OfStore(err)
	}
	if why != "" {
		return w.Leave(why)
	}
	return nil
}
