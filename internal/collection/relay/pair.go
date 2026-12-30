package relay

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// This file is for the kinds of jobs that implement job.Pairer: one drive reads an old tape while the
// other one writes the new one. Straight moves the files.

// Least returns the oldest generation whose new tapes have room for that much, or 0 if none has.
func (b *Base) Least(used int64) tape.Generation {
	for _, g := range tape.Generations {
		if b.RoomOn(g) >= used {
			return g
		}
	}
	return 0
}

// Couple looks for two drives that can bring the files of a tape to another one together; from, onto
// and least are as for drives.Couple. The result is the drive that would write if all are free, or nil.
// With connected, a drive that is gone does not count.
func (b *Base) Couple(from, onto, least tape.Generation, connected bool) *drives.Drive {
	if onto == 0 && least == 0 {
		return nil
	}
	all := drives.ChosenOf(b.Drives.List())
	if connected {
		all = slices.DeleteFunc(all, func(d drives.Drive) bool { return d.State == drives.StateGone })
	}
	var able []drives.Drive
	for _, w := range all {
		if slices.ContainsFunc(all, func(r drives.Drive) bool { return drives.Couple(w, r, from, onto, least) }) {
			able = append(able, w)
		}
	}
	if len(able) == 0 {
		return nil
	}
	return new(slices.MaxFunc(able, func(a, b drives.Drive) int {
		finishes := func(d drives.Drive) int {
			if d.Role == drives.RoleFinishVolumes {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(finishes(a), finishes(b)), cmp.Compare(a.Generation, b.Generation))
	}))
}

// BothIn is the part of job.Pairer.LookAtBoth that is about the tapes: from is the number of the old one
// and read how far the job is with it, and s is about the new one.
func (b *Base) BothIn(ctx context.Context, from string, s *State, read *checking.State, wait *job.Wait, writes, reads job.InDrive) (sight job.Sight, err error) {
	old, made := job.NotYet, job.NotYet
	if in := reads.Status.Tape; in != nil {
		old = read.Look(in)
	}
	switch in := writes.Status.Tape; {
	case in == nil:
	case s.UUID != "":
		if made = job.Wrong; s.Foreign(in) == "" && !in.WriteProtected {
			made = job.Right
		}
	case s.LeftFormatted(in):
		made = job.Right
	default:
		if made, err = b.Blank.Look(ctx, job.Wait{Reason: job.ReasonBlankTape}, writes.Info, writes.Status); err != nil {
			return job.NotYet, err
		}
	}
	switch {
	case old == job.Wrong || made == job.Wrong:
		return job.Wrong, nil
	case old == job.Right && made == job.Right:
		return job.Right, nil
	case old == job.Right && !asksFor(wait, from, false) || made == job.Right && !asksFor(wait, from, true):
		// One of them has left its drive since the job has asked for the other one only. Step asks
		// for it.
		return job.Wrong, nil
	}
	return job.NotYet, nil
}

// asksFor reports whether the job has asked for the original, or for the other tape.
func asksFor(w *job.Wait, from string, original bool) bool {
	return w == nil || (w.Tape == from) == original || w.Also != nil && (w.Also.Tape == from) == original
}

// BothThere looks whether both tapes are in their drives before anything is written. If not, the
// outcome asks for all that is missing at once, and a wrong tape is ejected. read is how far the job
// is with the old tape, and a part of the checkpoint.
func (w *Work) BothThere(ctx context.Context, read *checking.State) (out job.Outcome, ok bool, err error) {
	if read.Tape == "" { // LookAtBoth needs it
		from, err := w.Library.Tape(ctx, w.From)
		if err != nil {
			return out, false, err
		}
		if *read, err = w.Checking.StateOf(ctx, from); err != nil {
			return out, false, err
		}
		if err := w.Save(nil); err != nil {
			return out, false, err
		}
	}
	second := w.Run.Second()
	if second == nil { // the last tape was given up after the job had given back the other drive
		wait, what := job.Wait{Reason: job.ReasonBlankTape, Generation: w.Drive.Info().Generation}, "a blank tape"
		if w.State.UUID != "" {
			wait, what = job.Wait{Reason: job.ReasonTape, Tape: w.State.Tape}, w.State.Tape
		}
		w.Run.Detail(fmt.Sprintf("Insert %s in one drive and %s in the other one. The job goes on when both are there.", w.From, what))
		return job.WaitFor(wait).InBoth(w.Drive.Info().Serial, nil), false, nil
	}
	old, why, err := w.original(ctx, second, read)
	if err != nil {
		return out, false, err
	}

	// The other tape.
	if w.State.UUID != "" {
		known, wait, err := w.OnTape().Inside(ctx)
		if err != nil {
			return out, false, err
		}
		ok, out = known != nil, wait
	} else {
		in, err := tape.Inside(ctx, w.Drive)
		if err != nil {
			return out, false, err
		}
		if ok = w.State.LeftFormatted(in); !ok {
			if in, out, err = w.Blank.Find(ctx, w.Run, w.State.Tape); err != nil {
				return out, false, err
			}
			ok = in != nil
		}
	}
	if ok && old == nil {
		return out, true, nil
	}
	if ok {
		w.Run.Detail(strings.TrimSpace(why + " " + insert(old.Tape, second)))
		return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: old.Tape}).InBoth(old.Drive, nil), false, nil
	}
	if !out.WaitsForTape() {
		return out, false, nil // it is a question about the tape
	}
	said := strings.TrimSpace(why+" "+w.Run.Said()) + " Use the drive " + NameOf(w.Drive) + " for it."
	if old != nil {
		said += " " + insert(old.Tape, second)
	}
	w.Run.Detail(said)
	return out.InBoth(w.Drive.Info().Serial, old), false, nil
}

// original looks at the drive that reads. The result is nil if the original is there, and otherwise
// what is missing. why says what was wrong with the tape in its place.
func (w *Work) original(ctx context.Context, second tape.Drive, read *checking.State) (missing *job.Wanted, why string, err error) {
	missing = &job.Wanted{Reason: job.ReasonTape, Tape: w.From, Drive: second.Info().Serial}
	in, err := tape.Inside(ctx, second)
	if err != nil {
		return nil, "", secondError(err)
	}
	if in == nil {
		return missing, "", nil
	}
	if read.Look(in) == job.Right {
		return nil, "", nil
	}
	why = job.Another(second, &job.Wait{}, in, "", fmt.Sprintf("The tape “%s” in the drive %s was not %s.", in.KnownAs(), NameOf(second), w.From))
	if read.Locked {
		why = w.From + " needs its write-protect tab closed, because it was not ejected properly the last time."
	}
	if err := second.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		return nil, "", secondError(err)
	}
	return missing, why, nil
}

// secondError marks an error of the drive that reads.
func secondError(err error) error {
	if errors.Is(err, tape.ErrDriveGone) || errors.Is(err, tape.ErrInUse) {
		return job.SecondGone{Err: err}
	}
	return err
}

func insert(number string, drive tape.Drive) string {
	return fmt.Sprintf("Insert %s in the drive %s.", number, NameOf(drive))
}
