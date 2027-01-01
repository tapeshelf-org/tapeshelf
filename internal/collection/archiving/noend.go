package archiving

import (
	"context"
	"errors"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
)

// This file is about a tape of the job that has no end of data after a power cut. The package worktape finds
// it out, and the error is a tape.ErrNoEnd then. The job never mounts that tape again. It notes the fact in the
// library and leaves the tape without a question, also if it was done with it. "A tape without an end of data" in
// docs/product.md has the rules.
//
// What the interrupted session has left there is forgotten: the files that were announced, and those that
// were recorded and not read back. They wait again. Those that had counted wait again too, as far as the
// NAS has them, because the tape does not count any more. The plan writes them like all others, also if
// they are not enough for a tape; see owed.
//
// A snapshot ends its chain with the tape. Nothing of it is on a tape that counts then, so the plan freezes it
// again and writes a full copy.

// cutOff is a tape without an end of data that the job has left.
type cutOff struct {
	Tape, Name, Cartridge string
	Unsure                bool `json:",omitempty"` // as in checkpoint
	// Rows are all tapes that the job has left like this, by their numbers in the catalog.
	Rows []int64
	// After is how many volumes the job was done with.
	After int
}

// why says in whole sentences why the job has left the tape.
func (c *cutOff) why() string {
	if c.Unsure {
		return "The power was gone while " + c.Tape + " was mounted for writing. The drive cannot tell whether the tape still has its end of data, and tapeshelf does not risk the tape."
	}
	return c.Tape + " has no end of data after a power cut, so nothing can be written to it any more."
}

// hasNoEnd says whether the library knows that the tape of the job has no end of data.
func (w *work) hasNoEnd(ctx context.Context) (bool, error) {
	if w.c.UUID == "" {
		return false, nil
	}
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return false, storeError{err}
	}
	return known.NoEndAt != nil && known.UUID == w.c.UUID, nil
}

// noteNoEnd notes in the library that the tape of the job has no end of data, and forgets what nobody
// has read back there. cause is the error that has said so, or nil if the library has it already. only are the
// files that had counted and that only this tape has now.
func (w *work) noteNoEnd(cause error) (only []catalog.NowhereElse, err error) {
	w.c.Unsure = w.c.Unsure || errors.Is(cause, worktape.ErrMayHaveNoEnd)
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := q.DeleteAnnouncedFilesOfJob(ctx, w.run.ID); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) (err error) {
			if err := errors.Join(tx.NoEnd(w.c.Tape), catalog.In(ctx, q).ForgetUnread(w.c.Row)); err != nil {
				return err
			}
			only, err = catalog.In(ctx, q).NowhereElse(w.c.Row)
			return err
		})
	})
	return only, err
}

// leaveNoEnd lets the job plan again without its tape, which has no end of data. cause is as in noteNoEnd.
func (w *work) leaveNoEnd(ctx context.Context, cause error) (job.Outcome, error) {
	only, err := w.noteNoEnd(cause)
	if err != nil {
		return job.Outcome{}, err
	}
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return job.Outcome{}, storeError{err}
	}
	left := w.c
	c := left.again()
	if left.Described {
		c.Before = slices.Clone(c.Before[:len(c.Before)-1])
	}
	c.CutOff = &cutOff{Tape: left.Tape, Name: known.Name, Cartridge: left.Cartridge, Unsure: left.Unsure, After: len(c.Before)}
	if left.CutOff != nil {
		c.CutOff.Rows = slices.Clone(left.CutOff.Rows)
	}
	c.CutOff.Rows = append(c.CutOff.Rows, left.Row)
	again := "What the interrupted session had written there is written again."
	switch {
	case w.p.snapshot:
		again = "The snapshot goes as a full copy on a new tape."
		s := &c.Snapshot
		if s.Done {
			s.ID, s.Scan = 0, 0 // the one on the tape stays in the catalog, and this is the next one
		}
		s.Done, s.Began, s.Read = false, false, job.Amount{}
	case known.Condition == library.Damaged:
		again += " So is what had counted there, as far as the NAS still has it and no other tape does."
	}
	// The log first: after an interruption in between, it says this twice, and not never.
	if err := w.log("%s The job goes on with a blank tape. %s", c.CutOff.why(), again); err != nil {
		return job.Outcome{}, err
	}
	for i, f := range only {
		if i == maxTold {
			if err := w.log("There are more files that only %s has. Its page lists them.", left.Tape); err != nil {
				return job.Outcome{}, err
			}
			break
		}
		if err := w.log("“%s” is only on %s now. The NAS does not have it any more as it was.", shown(f.Path), left.Tape); err != nil {
			return job.Outcome{}, err
		}
	}
	w.c = c
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if !w.p.snapshot || left.Snapshot.Done || left.Snapshot.ID == 0 {
			return nil, nil
		}
		return nil, w.offTape(catalog.In(ctx, q)) // an interrupted call may have put it there
	})
	if err != nil {
		w.c = left
		return job.Outcome{}, err
	}
	w.putAside(ctx, left.Cartridge)
	return job.End(job.StepPlan), nil
}

// formatHasNoEnd is for a tape that has lost its end before the library knew its volume. Nothing was on it. Its
// number is used up, and the job asks for the next one.
func (w *work) formatHasNoEnd(ctx context.Context) (job.Outcome, error) {
	cartridge, why := w.c.Cartridge, "The blank tape with the cartridge number "+w.c.Cartridge+" has no end of data after a power cut, so it cannot be used. Nothing was on it."
	if err := w.log("%s Do not repair it with another program.", why); err != nil {
		return job.Outcome{}, err
	}
	w.c.Cartridge, w.c.Barcode = "", ""
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	w.putAside(ctx, cartridge)
	return blanktape.Wait(w.run, why+" Do not repair it with another program.", nil, "").InPlaceOfNoEnd(cartridge, ""), nil
}

// asksInPlaceOf adds to an outcome that asks for a blank tape why the job does not go on with the one that it
// has just left.
func (w *work) asksInPlaceOf(out job.Outcome) job.Outcome {
	if c := w.c.CutOff; c != nil && c.After == len(w.c.Before) && w.c.UUID == "" && out.AsksForBlank() {
		out = out.InPlaceOfNoEnd(c.Name, c.Tape)
		w.run.Detail(c.why() + " " + w.run.Said())
	}
	return out
}

// owed says whether a volume has something that had counted on a tape that the job has left. That does
// not have to be enough for a tape again.
func (k *Kind) owed(ctx context.Context, c *checkpoint, items []int64) (bool, error) {
	if c.CutOff == nil {
		return false, nil
	}
	for _, row := range c.CutOff.Rows {
		all, err := k.Catalog.WaitAgain(ctx, row)
		if err != nil {
			return false, storeError{err}
		}
		if slices.ContainsFunc(items, func(id int64) bool { return slices.Contains(all, id) }) {
			return true, nil
		}
	}
	return false, nil
}
