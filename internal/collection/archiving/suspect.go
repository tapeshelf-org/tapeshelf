package archiving

import (
	"context"
	"errors"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about tapes that do not keep what is written to them: what is written again,
// when a tape is suspect, and what the job asks the user then.

// wrong says what follows after files on the tape were not what was written. They never
// counted. They are written once more on the same tape, if it has room for them. If that does
// not help, or if nothing at all was right on a new tape that has no room for a second try,
// nobody can rely on the tape.
func (w *work) wrong(r *reading) (job.Outcome, error) {
	usage, err := r.v.Usage()
	if err != nil {
		return job.Outcome{}, err
	}
	nothing := w.c.New && w.c.Read == (job.Amount{}) && w.c.Partly == 0
	switch {
	case w.c.End != "":
		// The tape takes nothing more. The files go to the next one.
	case w.c.Without:
		// Nobody can read them again now, so they go on waiting.
	case w.c.Rewrite == rewriting:
		w.c.End = untrue
		return job.End(), w.save(nil)
	case len(r.gaps) == 0 && r.wrongBytes < usage.Free-w.c.Keeps:
		// A piece of a file that is larger than a tape needs a new plan instead.
		w.c.Rewrite = toRewrite
		return job.End(job.StepWrite, job.StepVerify, job.StepFinalize), w.save(nil)
	case nothing:
		w.c.End = untrue
		return job.End(), w.save(nil)
	case w.p.snapshot:
		// Without these files it would not be whole, so it goes on another tape.
		w.c.End = noSpace
		return job.End(), w.save(nil)
	}
	return job.End(), nil
}

// relist takes off the tape what was not right, and makes the list of the job from the items
// with these files.
func (w *work) relist(ctx context.Context, v *mounted) error {
	var ids, items []int64
	var names []string
	files, listed := 0, map[int64]bool{}
	at, err := worktape.PlacesOf(ctx, v)
	if err != nil {
		return err
	}
	err = w.unverified(ctx, func(u catalog.Unverified, members []catalog.PackedFile) error {
		ids, files = append(ids, u.ID), files+filesIn(members)
		if !listed[u.Item] {
			listed[u.Item], items = true, append(items, u.Item)
		}
		if f, ok := at.Find(u.Recorded, u.Path); ok {
			names = append(names, f.Path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(names) > 0 {
		if err := w.takeOff(v, names); err != nil {
			return err
		}
	}
	if len(ids) > 0 {
		if err := w.log("%s of %s will be written to it once more.", words.Count(files, "file"), w.c.Tape); err != nil {
			return err
		}
	}
	w.c.Rewrite, w.c.Again, w.c.Part = rewriting, w.c.Again+files, nil
	w.c.Items, w.c.Next, w.c.Done, w.c.Total = len(items), 0, job.Amount{}, job.Amount{}
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := catalog.In(ctx, q).Forget(ids); err != nil {
			return nil, err
		}
		if w.p.snapshot {
			need, err := w.stillNeeded(ctx, q)
			if err != nil {
				return nil, err
			}
			items, w.c.Items = need, len(need)
		} else if err := w.addWaiting(ctx, q, items); err != nil {
			return nil, err
		}
		return nil, w.run.SetItems(ctx, q, items, true)
	})
}

// dealt says whether the user has answered the problem with which the last call has stopped
// the job, or has resumed it all the same. After an interruption nobody has. A job whose snapshot is on the
// tape has nothing more to write, so it has not asked, and the answer was to something else.
func (w *work) dealt() bool {
	return w.c.Described && !w.c.Snapshot.Done && w.c.End.suspect() && w.run.Wait != nil && w.run.Wait.Reason == job.ReasonDecision && w.run.Wait.Problem != 0
}

// suspect ends the work on a tape that is closed because of an error. The job does not use up
// the next blank tape by itself: the drive may be what is wrong.
func (w *work) suspect(ctx context.Context) (job.Outcome, error) {
	p := w.failed()
	left, err := w.waitsStill(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if !left {
		w.run.Detail(p.Message)
		if err := w.log("%s", p.Message); err != nil {
			return job.Outcome{}, err
		}
		return job.End(), w.run.SetTapeCount(len(w.c.Before), len(w.c.Before))
	}
	rest := " The rest goes on the next blank tape."
	if w.p.snapshot {
		rest = " The snapshot goes as a whole on the next blank tape."
	}
	p.Message += rest
	return job.Stop(p.Message, 0).Opening(p), nil
}

// failed describes what has happened to the tape.
func (w *work) failed() problem.New {
	facts := problem.WrittenFacts{Volume: w.c.Volume, Files: w.c.Read.Files, Bytes: w.c.Read.Bytes + w.c.Partly}
	var safe string
	switch {
	case w.c.Snapshot.Done:
		safe = "The snapshot is on it, and what the job has written for it was read back."
	case w.c.Read != (job.Amount{}) || w.c.Partly > 0:
		safe = "What was read back is fine: " + words.Size(facts.Bytes) + " of this job."
	case w.c.New:
		safe = "Nothing on it counts as archived."
	default:
		safe = "Nothing of this job on it counts as archived. What it had before still counts."
	}
	p := problem.New{Kind: problem.WriteError, Tape: w.c.Tape, Drive: w.drive.Info().Serial, Facts: facts}
	what := fmt.Sprintf("The drive could not write on %s any more.", w.c.Tape)
	if w.c.End == untrue {
		p.Kind = problem.VerifyFailed
		what = fmt.Sprintf("%s did not have what was written to it, also when it was written again.", w.c.Tape)
		if w.c.Rewrite == "" {
			what = fmt.Sprintf("Nothing that was written to %s could be read back.", w.c.Tape)
		}
	}
	p.Message = fmt.Sprintf("%s %s %s is closed and marked as suspect, so it has to be checked before restores rely on it.", what, safe, w.c.Tape)
	return p
}

// unformatted is for an error on a blank tape that the job was going to use. Its number is used
// up, so the next one gets another.
func (w *work) unformatted(ctx context.Context, cause error) (job.Outcome, error) {
	w.Log.WarnContext(ctx, "a tape cannot be written", "job", w.run.ID, "tape", w.c.Tape, "err", cause)
	if w.c.UUID != "" {
		// It is in the registry already, so it needs an end like every other one.
		if err := w.log("The drive could not write on %s any more. Nothing more is written to it.", w.c.Tape); err != nil {
			return job.Outcome{}, err
		}
		w.c.End = damaged
		return job.End(), w.save(nil)
	}
	p := problem.New{
		Kind: problem.WriteError, Drive: w.drive.Info().Serial, Facts: problem.WrittenFacts{Volume: w.c.Volume},
		Message: fmt.Sprintf("The drive could not format the blank tape with the cartridge number %s. Nothing is lost. Do not use that tape any more. What waits goes on the next blank tape.", w.c.Cartridge),
	}
	w.c.Cartridge, w.c.Barcode = "", ""
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	if err := w.drive.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		w.Log.WarnContext(ctx, "cannot eject a tape that cannot be written", "job", w.run.ID, "err", err)
	}
	return job.Stop(p.Message, 0).Opening(p), nil
}

// finishWithout ends the writing on a tape because the user does not want to wait for the files
// that could not be reached.
func (w *work) finishWithout() (job.Outcome, error) {
	if w.p.snapshot {
		return job.End(), w.log("%s", w.noSnapshot())
	}
	if w.c.Rewrite == toRewrite {
		return job.End(), nil // the files that were wrong stay off the tape
	}
	if left := w.c.Items - w.c.Next; left > 0 {
		them := "They go"
		if left == 1 {
			them = "It goes"
		}
		if err := w.log("Finished without %s of %d that could not be reached. %s on waiting.", words.Count(left, "item"), w.c.Items, them); err != nil {
			return job.Outcome{}, err
		}
	}
	return job.End(), nil
}
