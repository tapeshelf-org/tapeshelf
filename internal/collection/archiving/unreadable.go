package archiving

import (
	"context"
	"errors"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about a tape that LTFS cannot read when the job needs it. The tape can be damaged,
// and as well the drive can be dirty or have a bad cable. So the job asks, and says nothing about
// the tape before it goes on without it. Then the tape is suspect and gets nothing more until a
// check has read all of it. It is not closed: if it was the drive, the tape loses nothing.

// unopened is an error of the mount, before the job has done anything with the tape.
type unopened struct{ error }

func (e unopened) Unwrap() error { return e.error }

// unreadable stops the job with the question what to do.
func (w *work) unreadable() (job.Outcome, error) {
	w.c.Doubt = true
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	rest := "what waits goes on another tape"
	if w.c.Described {
		rest = "the job goes on. Everything that it has written there was read back"
	}
	p := problem.New{
		Kind: problem.TapeUnreadable, Tape: w.c.Tape, Drive: w.drive.Info().Serial,
		Facts: problem.WrittenFacts{Volume: w.c.Volume, Files: w.c.Read.Files, Bytes: w.c.Read.Bytes + w.c.Partly},
		Message: fmt.Sprintf("LTFS could not read %s. Either the tape is damaged, or the drive is dirty or has a fault. What was read back on the tape before still counts. "+
			"Clean the drive and try again. Without %s, %s. The tape is suspect then, and gets nothing more until a check has read all of it.", w.c.Tape, w.c.Tape, rest),
	}
	return job.Stop(p.Message, 0).Opening(p), nil
}

// goesWithout says whether the user has answered that the job shall not need the tape any more.
func (w *work) goesWithout() bool {
	return w.c.Doubt && w.run.Wait != nil && w.run.Wait.Answer == problem.UseBlankTape
}

// goOnWithout marks the tape as suspect. If the job is not done with it, it has to plan again: what
// was read back there counts, and the rest is written again.
func (w *work) goOnWithout(ctx context.Context) (again bool, err error) {
	left := w.c
	if again = !w.c.Described; again {
		w.c = w.c.again()
	} else {
		w.c.Doubt, w.c.Unchecked = false, true
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error { return distrust(ctx, q, tx, &left) })
	})
	if err != nil {
		return false, err
	}
	if again {
		w.putAside(ctx, left.Cartridge)
		return true, w.log("The job goes on without %s, which is suspect now. What was not read back there is written again.", left.Tape)
	}
	return false, w.log("%s is suspect now, because its description could not be read back.", left.Tape)
}

// putAside ejects a tape of this job that it goes on without. Otherwise the next step would say that
// somebody has inserted a wrong one. If it stays in, that is all that happens.
func (w *work) putAside(ctx context.Context, cartridge string) {
	in, err := tape.Inside(ctx, w.drive)
	if err == nil && in != nil && cartridge != "" && in.Cartridge == cartridge {
		err = w.drive.Eject()
	}
	if err != nil && !errors.Is(err, tape.ErrNoTape) {
		w.Log.WarnContext(ctx, "cannot eject a tape that the job goes on without", "job", w.run.ID, "err", err)
	}
}

// distrust marks the tape of a job as suspect. No job is going to read back what a job has left
// there, so that is forgotten and waits again.
func distrust(ctx context.Context, q *gen.Queries, tx *library.Tx, c *checkpoint) error {
	known, err := tx.Tape(c.Tape)
	if err != nil || known.UUID != c.UUID || known.Condition != library.OK {
		return err // somebody has said already what is wrong with it
	}
	if err := catalog.In(ctx, q).ForgetUnread(c.Row); err != nil {
		return err
	}
	return tx.Suspect(c.Tape)
}
