package restoring

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// This file decides which tape is read next.

// read reads all tapes that are left, as far as they are in the drive.
func (w *work) read(ctx context.Context) (job.Outcome, error) {
	w.run.Progress(w.c.Done, w.c.Total)
	if err := w.settle(ctx); err != nil {
		return job.Outcome{}, err
	}
	if out, done, err := w.tape(ctx, nil, nil); !done {
		return out, err
	}
	for {
		needs, err := w.needs(ctx)
		if err != nil {
			return job.Outcome{}, err
		}
		if len(needs) == 0 {
			// An older version that has come in for another one can be empty.
			if out, done, err := w.tape(ctx, nil, nil); !done {
				return out, err
			}
			return job.End(), w.name(nil)
		}
		if !w.reads(needs[0]) {
			return w.wait(ctx, needs[0], "", nil), w.name(&needs[0]) // the engine gives the job to another drive
		}
		in, err := tape.Inside(ctx, w.drive)
		if err != nil {
			return job.Outcome{}, err
		}
		at := -1
		if in != nil {
			at = slices.IndexFunc(needs, func(n need) bool { return n.is(in) })
		}
		if err := w.name(&needs[max(at, 0)]); err != nil {
			return job.Outcome{}, err
		}
		if in == nil {
			return w.wait(ctx, needs[0], "", nil), nil
		}
		if at < 0 {
			out := w.wait(ctx, needs[0], fmt.Sprintf("The tape in the drive was “%s”.", in.KnownAs()), in)
			return out, out.Eject(w.drive)
		}
		n := &needs[at] // in the checkpoint
		if n.Locked && !in.WriteProtected {
			return w.wait(ctx, *n, locked(n.ID), nil), w.drive.Eject()
		}
		if in.KnownUUID() != "" { // otherwise LTFS says which tape it is
			drives.Uses(w.drive)
		}
		v, learned, err := w.Library.MountToRead(ctx, w.drive, *in, n.NoEnd)
		if learned {
			continue // it does not count any more
		}
		notRecorded, failed := errors.AsType[library.NotRecorded](err)
		switch {
		case failed:
			return job.Outcome{}, storeError{notRecorded}
		case err == nil && v.Info().UUID != n.UUID:
			// The drive could not say which volume it was.
			if err := v.Unmount(); err != nil {
				return job.Outcome{}, err
			}
			out := w.wait(ctx, *n, "The tape in the drive has another volume.", in)
			return out, out.Eject(w.drive)
		case err == nil:
			drives.Uses(w.drive)
			if err := w.tellNoEnd(*n); err != nil {
				return job.Outcome{}, errors.Join(err, v.Unmount())
			}
		case errors.Is(err, tape.ErrNeedsRepair) && !n.Locked:
			n.Locked = true
			if err := w.save(nil); err != nil {
				return job.Outcome{}, err
			}
			if err := w.log("%s was in the drive when the power or tapeshelf went, so it needs a repair, which writes to it. A restore only reads, so it asks for the tape with its write-protect tab closed.", n.ID); err != nil {
				return job.Outcome{}, err
			}
			return w.wait(ctx, *n, locked(n.ID), nil), w.drive.Eject()
		case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrDriveGone), errors.Is(err, tape.ErrBusy), ctx.Err() != nil:
			return job.Outcome{}, err
		case !n.Damaged && !errors.Is(err, tape.ErrMedia) && !errors.Is(err, tape.ErrNoVolume) && !errors.Is(err, tape.ErrGeneration):
			// The tape may be fine, so it must not count as unreadable.
			w.Log.WarnContext(ctx, "cannot mount a tape to restore from it", "job", w.run.ID, "tape", n.ID, "err", err)
			return job.Outcome{}, stopError{"LTFS could not mount " + n.ID + ", and the log of tapeshelf says why. What has come back stays. Resume the job to try again."}
		default:
			// Nothing on it can be read in this drive. LTFS can say anything about a damaged tape, and
			// would say it again after each attempt.
			w.Log.WarnContext(ctx, "cannot mount a tape to restore from it", "job", w.run.ID, "tape", n.ID, "err", err)
			if err := w.cannotRead(ctx, *n); err != nil {
				return job.Outcome{}, err
			}
			continue
		}
		out, done, err := w.mounted(ctx, v, *n)
		if _, ok := errors.AsType[listError](err); ok && n.Damaged && ctx.Err() == nil && !tape.IsFinal(err) {
			w.Log.WarnContext(ctx, "cannot list a damaged tape to restore from it", "job", w.run.ID, "tape", n.ID, "err", err)
			if err := w.cannotRead(ctx, *n); err != nil {
				return job.Outcome{}, err
			}
			continue
		}
		if !done {
			return out, err
		}
		w.c.Read = append(w.c.Read, n.ID)
		if n.Damaged && !slices.Contains(w.c.Result.Damaged, n.ID) {
			w.c.Result.Damaged = append(w.c.Result.Damaged, n.ID)
		}
		if err := w.save(nil); err != nil {
			return job.Outcome{}, err
		}
		// Without this, the next call would say that somebody has inserted a wrong one.
		if len(needs) > 1 {
			if err := w.drive.Eject(); err != nil {
				return job.Outcome{}, err
			}
		}
	}
}

// tellNoEnd says once that a tape is read in another way, if it has no end of data.
func (w *work) tellNoEnd(n need) error {
	if !n.NoEnd || slices.Contains(w.c.NoEnd, n.ID) {
		return nil
	}
	w.c.NoEnd = append(w.c.NoEnd, n.ID)
	if err := w.save(nil); err != nil {
		return err
	}
	return w.log("%s has no end of data, so it is read without LTFS, as it was at its last proper unmount. Nothing is written to it.", n.ID)
}

// cannotRead gives up a tape that the drive cannot read at all, and ejects it.
func (w *work) cannotRead(ctx context.Context, n need) error {
	text := "The drive cannot read %s."
	if n.Damaged {
		text = "The drive cannot read %s, which is marked as damaged."
	}
	if err := w.log(text, n.ID); err != nil {
		return err
	}
	if err := w.withoutTape(ctx, n.Row, n.ID+" cannot be read"); err != nil {
		return err
	}
	return w.drive.Eject()
}

// listError means that LTFS has mounted a tape, but cannot say what is on it.
type listError struct{ error }

func (e listError) Unwrap() error { return e.error }

func locked(id string) string {
	return id + " was not ejected properly the last time. Nothing must change on it now: close its write-protect tab, so that the word or the lock shows."
}

// mounted reads everything from a tape, and unmounts it.
func (w *work) mounted(ctx context.Context, v tape.Volume, n need) (out job.Outcome, done bool, err error) {
	defer func() {
		if closed := v.Unmount(); closed != nil {
			done, err = false, errors.Join(err, closed)
		}
	}()
	all, err := v.List(ctx)
	if err != nil {
		return out, false, listError{err}
	}
	// Only the place of a file is certain. Its name can be that of a later version.
	names := make(map[tape.Position]string, len(all))
	for _, f := range all {
		if !ontape.Own(f.Path) && f.Size > 0 {
			names[f.Position] = f.Path
		}
	}
	return w.tape(ctx, &volume{v, names}, &n)
}

// volume is a tape while files are read from it.
type volume struct {
	tape.Volume
	names map[tape.Position]string
}

// wait asks for a tape. other is the one that was in the drive instead, or nil.
func (w *work) wait(ctx context.Context, n need, why string, other *tape.Tape) job.Outcome {
	wait := job.Wait{Reason: job.ReasonTape, Tape: n.ID}
	if other != nil {
		number := ""
		if uuid := other.KnownUUID(); uuid != "" {
			// It is only for a text, so an error does not matter.
			numbers, err := w.Library.Numbers(ctx, []string{uuid})
			if err != nil {
				w.Log.ErrorContext(ctx, "cannot find out the number of a tape", "err", err)
			}
			number = numbers[uuid]
		}
		why = job.Another(w.drive, &wait, other, number, why)
	}
	insert := "Insert the tape " + n.ID + "."
	if n.Locked {
		insert = "Then insert " + n.ID + " again."
	}
	w.run.Detail(strings.TrimSpace(why + " " + insert))
	return job.WaitFor(wait)
}

// needs returns the tapes that the job still has to read, and stores them for Look. It finds
// another tape for what is on one that does not count any more or that this drive cannot read. A tape that was
// marked as damaged since the list was made keeps only what no tape has that counts, if it is allowed at all.
func (w *work) needs(ctx context.Context) ([]need, error) {
	chosen := drives.ChosenOf(w.Drives.List())
	for {
		sums, err := w.Store.Read().SumRestoreReads(ctx, w.run.ID)
		if err != nil {
			return nil, storeError{err}
		}
		all, err := w.Library.Tapes(ctx)
		if err != nil {
			return nil, storeError{err}
		}
		var tapes []library.Tape
		gone, marked, why := int64(0), int64(0), ""
		for _, s := range sums {
			if s.TapeID == 0 {
				continue
			}
			i := slices.IndexFunc(all, func(t library.Tape) bool { return t.Row == s.TapeID })
			if i >= 0 && all[i].Condition == library.Damaged && w.r.AllowDamagedTapes && !w.c.usable(all[i]) {
				marked = s.TapeID
				break
			}
			if i < 0 || !w.c.usable(all[i]) {
				gone, why = s.TapeID, "its tape does not count any more"
				break
			}
			// The job can have begun with another drive, or be older than this one. One that
			// another drive reads is for later.
			if g := all[i].Generation; !w.drive.Info().Generation.Reads(g) && (len(chosen) < 2 || drives.NoneReads(chosen, g)) {
				gone, why = s.TapeID, fmt.Sprintf("%s is an %s tape, which this drive cannot read", all[i].ID, g.Printed())
				break
			}
			tapes = append(tapes, all[i])
		}
		if marked != 0 {
			if err := w.replan(ctx, marked); err != nil {
				return nil, err
			}
			continue
		}
		if gone != 0 {
			if err := w.withoutTape(ctx, gone, why); err != nil {
				return nil, err
			}
			continue
		}
		better, err := w.better(ctx)
		if err != nil {
			return nil, storeError{err}
		}
		here := func(t library.Tape) bool { return w.drive.Info().Generation.Reads(t.Generation) }
		slices.SortFunc(tapes, func(a, b library.Tape) int { return cmp.Or(compareBool(!here(a), !here(b)), better(a, b)) })
		needs := make([]need, len(tapes))
		for i, t := range tapes {
			needs[i] = need{ID: t.ID, Row: t.Row, UUID: t.UUID, Cartridge: t.Cartridge, Generation: t.Generation, Damaged: t.Condition == library.Damaged, NoEnd: t.NoEndAt != nil}
			// What was asked for before the tape was known to have no end is not needed any more.
			needs[i].Locked = slices.ContainsFunc(w.c.Tapes, func(n need) bool { return n.ID == t.ID && n.Locked && n.NoEnd == needs[i].NoEnd })
		}
		if slices.Equal(needs, w.c.Tapes) {
			return w.c.Tapes, nil
		}
		w.c.Tapes = needs
		return w.c.Tapes, w.save(nil)
	}
}

// name says on the pages and in the API which tape the job reads or asks for now. now is nil when
// it needs none any more.
func (w *work) name(now *need) error {
	var left []string
	if now != nil {
		left = []string{now.ID}
		for _, n := range w.c.Tapes {
			if n.ID != now.ID {
				left = append(left, n.ID)
			}
		}
	}
	if err := w.run.CountTapes(w.c.Read, left); err != nil {
		return storeError{err}
	}
	return nil
}

// reads says whether the drive of the job can read a tape. Each of them can with one drive, because
// needs leaves out the others then. A checkpoint from before there were two does not say it.
func (w *work) reads(n need) bool {
	return n.Generation == 0 || w.drive.Info().Generation.Reads(n.Generation)
}

// withoutTape finds other places for everything that was to be read from a tape.
func (w *work) withoutTape(ctx context.Context, row int64, why string) error {
	better, err := w.instead(ctx)
	if err != nil {
		return err
	}
	for {
		rows, err := w.Store.Read().ListRestoreReads(ctx, gen.ListRestoreReadsParams{Job: w.run.ID, Tape: row, Count: listAtOnce})
		if err != nil {
			return storeError{err}
		}
		if len(rows) == 0 {
			return nil
		}
		failures := make([]failure, len(rows))
		for i, r := range rows {
			failures[i] = failure{r.RestoreFile, r.RestoreRead.TapeFile}
		}
		if err := w.againFrom(ctx, failures, why, better); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
