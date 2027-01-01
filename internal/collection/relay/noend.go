package relay

import (
	"context"
	"errors"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
)

// This file is about a new tape that has no end of data after a power cut. The package worktape finds it out, and
// the error is a tape.ErrNoEnd then. The job never mounts that tape again. It notes the fact in the library, leaves
// the tape without a question, also one that was complete, and asks for the next blank tape. The files are still in
// the staging folder, and only what came straight from an old tape is read there again. "A tape without an end of
// data" in docs/product.md has the rules.
//
// A job that adds to a tape which counted has no other one to go on with, so it ends.

// CutOff is a tape without an end of data that the job has left.
type CutOff struct {
	// Tape is its number, and Name what the library calls it. Both are "" if it has lost its end before the library
	// knew its volume.
	Tape, Name string `json:",omitempty"`
	Cartridge  string
	Unsure     bool `json:",omitempty"` // as in State
}

// why says in whole sentences why the job does not go on with the tape.
func (c *CutOff) why() string {
	if c.Tape == "" {
		return "The blank tape with the cartridge number " + c.Cartridge + " has no end of data after a power cut, so it cannot be used. Nothing was on it. Do not repair it with another program."
	}
	return lostEnd(c.Tape, c.Unsure) + "."
}

// lostEnd is the beginning of a sentence.
func lostEnd(number string, unsure bool) string {
	if unsure {
		return "The power was gone while " + number + " was mounted for writing, and the drive cannot tell whether the tape still has its end of data"
	}
	return number + " has no end of data after a power cut"
}

// WithoutEnd says like Unusable that the library knows that the new tape has no end of data, or is "". Unlike for
// other reasons, a job leaves a tape for that also if it is complete.
func (b *Base) WithoutEnd(ctx context.Context, s *State) (string, error) {
	if s.UUID == "" {
		return "", nil
	}
	known, err := b.Library.Tape(ctx, s.Tape)
	if err != nil || known.NoEndAt == nil || known.UUID != s.UUID {
		return "", err
	}
	return lostEnd(s.Tape, s.Unsure), nil
}

// noteNoEnd notes in the library that the new tape has no end of data. cause is the error that has said so.
func (w *Work) noteNoEnd(cause error) error {
	w.State.Unsure = w.State.Unsure || errors.Is(cause, worktape.ErrMayHaveNoEnd)
	return w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error { return tx.NoEnd(w.State.Tape) })
	})
}

// goOnWithoutEnd is for Explain: the new tape has no end of data.
func (w *Work) goOnWithoutEnd(ctx context.Context, cause error) (job.Outcome, error) {
	if w.State.UUID == "" {
		return w.formatHasNoEnd(ctx)
	}
	if err := w.noteNoEnd(cause); err != nil {
		return job.Outcome{}, err
	}
	why, err := w.WithoutEnd(ctx, w.State)
	if err != nil {
		return job.Outcome{}, StoreError{err}
	}
	if w.Adds {
		return job.Outcome{}, w.CannotAdd(why)
	}
	if err := w.Leave(why); err != nil {
		return job.Outcome{}, err
	}
	return job.Instead(w.Steps()...), nil
}

// formatHasNoEnd is for a tape that has lost its end before the library knew its volume. Its number is used up.
func (w *Work) formatHasNoEnd(ctx context.Context) (job.Outcome, error) {
	left := &CutOff{Cartridge: w.State.Cartridge}
	if err := w.Tell("%s", left.why()); err != nil {
		return job.Outcome{}, err
	}
	w.State.Cartridge, w.State.Barcode, w.State.CutOff = "", "", left
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	w.putAside(ctx, left.Cartridge)
	return blanktape.Wait(w.Run, "", nil, w.next()), nil
}

// CannotAdd is the failure of a job that adds to a tape which has lost its end of data. why is from WithoutEnd.
func (w *Work) CannotAdd(why string) error {
	return Failure(nil, "%s. So nothing is written to %s any more, it does not count, and the job has ended. The files that it was going to get are still where they came from.", why, w.State.Tape)
}

// forgetUnread is for a tape without an end of data: nobody reads back what the job has left there.
func forgetUnread(ctx context.Context, q *gen.Queries, known library.Tape) error {
	if known.NoEndAt == nil {
		return nil
	}
	return catalog.In(ctx, q).ForgetUnread(known.Row)
}

// putAside ejects a tape without an end of data that the job has left. Otherwise the next step would ask whether it
// may erase that one. If it stays in, that is all that happens.
func (w *Work) putAside(ctx context.Context, cartridge string) {
	in, err := tape.Inside(ctx, w.Drive)
	if err == nil && in != nil && cartridge != "" && in.Cartridge == cartridge {
		err = w.Drive.Eject()
	}
	if err != nil && !errors.Is(err, tape.ErrNoTape) {
		w.Log.WarnContext(ctx, "cannot eject a tape without an end of data", "job", w.Run.ID, "err", err)
	}
}

// asksInPlaceOf adds to an outcome that asks for a blank tape why the job does not go on with the one that it has
// just left.
func (w *Work) asksInPlaceOf(out job.Outcome) job.Outcome {
	c := w.State.CutOff
	if c == nil || w.State.UUID != "" || !out.AsksForBlank() {
		return out
	}
	name := c.Name
	if name == "" {
		name = c.Cartridge
	}
	w.Run.Detail(fmt.Sprintf("%s %s", c.why(), w.Run.Said()))
	return out.InPlaceOfNoEnd(name, c.Tape)
}
