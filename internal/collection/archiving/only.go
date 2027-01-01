package archiving

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about the answer to the question whether the job may add to a tape that has the only copy of files.
// The package worktape asks it before every mount for writing, unless the job has formatted the tape itself. "Before
// something is added to the only copy" in docs/product.md has the rules.

// mayAdd takes the answer, if this call has one. With "Add to this tape" the library keeps it, and the step goes on.
// takesBlank means that the owner wants a blank tape instead; see leaveOnlyCopy.
func (w *work) mayAdd() (takesBlank bool, err error) {
	if !worktape.HasAnswer(w.run) {
		return false, nil
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			action, err := worktape.Answered(ctx, q, tx, w.run, &w.c.Own)
			takesBlank = action == problem.UseBlankTape
			return err
		})
	})
	return takesBlank, err
}

// leaveOnlyCopy closes the tape of the job without mounting it, and lets the job plan again. What was read back on it
// counts. What a job has left there that nobody has read back is forgotten and written again, because no job comes back
// to a closed tape.
//
// A snapshot ends its chain with the tape: one that gets nothing more by the choice of somebody is the end of its
// chain, also when it is full. So the plan makes a full copy on a new tape.
func (w *work) leaveOnlyCopy(ctx context.Context) (job.Outcome, error) {
	left, c := w.c, w.c.again()
	text := left.Tape + " gets nothing more, because it has files that exist nowhere else and you have chosen a blank tape. "
	if w.p.snapshot {
		c.Snapshot.Began, c.Snapshot.Read = false, job.Amount{}
		text += "Its chain ends, and the snapshot goes as a full copy on a new tape."
	} else {
		text += "The job goes on with the next volume."
	}
	if left.Read != (job.Amount{}) {
		text += " What the job has read back on " + left.Tape + " counts. The catalog has it, and the manifest on the tape has not."
	}
	// The log first: after an interruption in between, it says this twice, and not never.
	if err := w.log("%s", text); err != nil {
		return job.Outcome{}, err
	}
	w.c = c
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := q.DeleteAnnouncedFilesOfJob(ctx, w.run.ID); err != nil {
			return nil, err
		}
		files := catalog.In(ctx, q)
		if w.p.snapshot && left.Snapshot.ID != 0 {
			if err := w.offTape(files); err != nil { // an interrupted call may have put it there
				return nil, err
			}
		}
		if err := files.ForgetUnread(left.Row); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error {
			if w.p.snapshot {
				if err := tx.Leave(left.Tape, true); err != nil {
					return err
				}
			}
			if left.Doubt { // nobody has found out whether the tape is good
				if err := distrust(ctx, q, tx, &left); err != nil {
					return err
				}
			}
			return tx.Fill(left.Tape)
		})
	})
	if err != nil {
		w.c = left
		return job.Outcome{}, err
	}
	w.putAside(ctx, left.Cartridge)
	return job.End(job.StepPlan), nil
}
