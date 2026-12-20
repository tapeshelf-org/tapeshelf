package copying

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// This file is about a copy with two drives: one reads the original while the other one writes the
// copy. "A copy with two drives" in docs/product.md has the rules, and job.Pair has how the job gets
// the drives. relay.Work.Straight moves the files.
//
// If the engine lets the job go on with one drive, what is missing goes through the staging folder,
// and the job never comes back to the way with two. What is on the copy by then stays there.

// least returns the oldest generation whose new tapes have room for that much, or 0 if none has.
func (k *Kind) least(used int64) tape.Generation {
	for _, g := range tape.Generations {
		if k.RoomOn(g) >= used {
			return g
		}
	}
	return 0
}

// couple looks for two drives that can make the copy together. begun is the tape that the copy goes
// on with, or nil for a blank one. The result is the drive that would write if all are free, or nil.
// With connected, a drive that is gone does not count.
func (k *Kind) couple(from library.Tape, begun *library.Tape, connected bool) *drives.Drive {
	least, onto := k.least(from.Usage.Used()), tape.Generation(0)
	if begun != nil {
		onto = begun.Generation
	} else if least == 0 {
		return nil
	}
	all := drives.ChosenOf(k.Drives.List())
	if connected {
		all = slices.DeleteFunc(all, func(d drives.Drive) bool { return d.State == drives.StateGone })
	}
	var able []drives.Drive
	for _, w := range all {
		if slices.ContainsFunc(all, func(r drives.Drive) bool { return drives.Couple(w, r, from.Generation, onto, least) }) {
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

// pairOf says what the job needs two drives for.
func (k *Kind) pairOf(from library.Tape, c *checkpoint) *job.Pair {
	alone := &Plan{From: from}
	k.drive(alone)
	p := &job.Pair{Reads: from.ID, Least: k.least(from.Usage.Used()), AloneIn: alone.Drive}
	if c.UUID != "" {
		p.Writes = c.Tape
	}
	return p
}

// pair finds out whether two drives can do it. It comes after everything else about the drives,
// because it changes what is true for one drive. begun is the tape that a job has left, or nil.
func (k *Kind) pair(p *Plan, begun *library.Tape) {
	connected := !p.HasRoom || p.NoDrive || p.TooSmall // there is no other way
	if !p.GoesOn {
		begun = nil
	}
	best := k.couple(p.From, begun, connected)
	if best == nil {
		return
	}
	c := checkpoint{}
	if begun != nil {
		c.Own.Tape, c.Own.UUID = begun.ID, begun.UUID
	}
	p.Pair = k.pairOf(p.From, &c)
	p.Drive, p.NoDrive, p.TooSmall, p.HasRoom = "", false, false, true
	p.writes, p.Room = best.Generation, k.RoomOn(best.Generation)
}

// LookAtBoth implements job.Pairer.
func (k *Kind) LookAtBoth(ctx context.Context, r job.Record, writes, reads job.InDrive) (job.Sight, error) {
	var c checkpoint
	var of Request
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return job.NotYet, err
	}
	why, err := k.uncopyable(ctx, of.Tape, &c, reads.Info)
	if why == "" && err == nil {
		why, err = k.unusable(ctx, &c, writes.Info)
	}
	if why != "" || err != nil {
		return job.Right, err // Step goes on without the tape, or says why it ends
	}
	old, made := job.NotYet, job.NotYet
	if in := reads.Status.Tape; in != nil {
		old = c.Read.Look(in)
	}
	switch in := writes.Status.Tape; {
	case in == nil:
	case c.UUID != "":
		if made = job.Wrong; c.Foreign(in) == "" && !in.WriteProtected {
			made = job.Right
		}
	case c.LeftFormatted(in):
		made = job.Right
	default:
		if made, err = k.Blank.Look(ctx, job.Wait{Reason: job.ReasonBlankTape}, writes.Info, writes.Status); err != nil {
			return job.NotYet, err
		}
	}
	switch {
	case old == job.Wrong || made == job.Wrong:
		return job.Wrong, nil
	case old == job.Right && made == job.Right:
		return job.Right, nil
	case old == job.Right && !asksFor(r.Wait, of.Tape, false) || made == job.Right && !asksFor(r.Wait, of.Tape, true):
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

// Alone implements job.Pairer: the staging folder must have room for what is not on the copy yet.
func (k *Kind) Alone(ctx context.Context, r job.Record) (bool, error) {
	var c checkpoint
	var of Request
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return false, err
	}
	from, err := k.Library.Tape(ctx, of.Tape)
	if err != nil {
		return false, err
	}
	free, err := k.FreeRoom()
	if err != nil {
		return false, nil // nothing can be written there
	}
	return free >= relay.Needs(max(from.Usage.Used()-c.Read.Done.Bytes, 0)), nil
}

// alone lets the job go on through the staging folder, with the drive that it has.
func (w *work) alone(ctx context.Context) (job.Outcome, error) {
	if !w.c.Both && !w.first { // it goes that way already, and has lost its new tape
		return job.Instead(w.c.steps()...), nil
	}
	w.c.Both = false
	if err := w.Save(nil); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	what := "everything on " + w.r.Tape
	if w.c.Read.Done.Bytes > 0 {
		what = "what is left on " + w.r.Tape
	}
	if err := w.Tell("The other drive is not free, so %s goes through the staging folder, and the job asks for the tapes one after the other.", what); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	return job.Instead(w.c.steps()...), nil
}

// bothThere looks whether both tapes are in their drives before anything is written. If not, the
// outcome asks for all that is missing at once, and a wrong tape is ejected.
func (w *work) bothThere(ctx context.Context) (out job.Outcome, ok bool, err error) {
	if w.c.Read.Tape == "" { // LookAtBoth needs it
		from, err := w.Library.Tape(ctx, w.r.Tape)
		if err != nil {
			return out, false, err
		}
		if w.c.Read, err = w.Checking.StateOf(ctx, from); err != nil {
			return out, false, err
		}
		if err := w.Save(nil); err != nil {
			return out, false, err
		}
	}
	second := w.Run.Second()
	if second == nil { // the last tape was given up after the job had given back the other drive
		wait, what := job.Wait{Reason: job.ReasonBlankTape, Generation: w.Drive.Info().Generation}, "a blank tape"
		if w.c.UUID != "" {
			wait, what = job.Wait{Reason: job.ReasonTape, Tape: w.c.Tape}, w.c.Tape
		}
		w.Run.Detail(fmt.Sprintf("Insert %s in one drive and %s in the other one. The job goes on when both are there.", w.r.Tape, what))
		return job.WaitFor(wait).InBoth(w.Drive.Info().Serial, nil), false, nil
	}
	old, why, err := w.original(ctx, second)
	if err != nil {
		return out, false, err
	}

	// The other tape.
	if w.c.UUID != "" {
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
		if ok = w.c.LeftFormatted(in); !ok {
			if in, out, err = w.Blank.Find(ctx, w.Run, w.c.Tape); err != nil {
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
	said := strings.TrimSpace(why+" "+w.Run.Said()) + " Use the drive " + relay.NameOf(w.Drive) + " for it."
	if old != nil {
		said += " " + insert(old.Tape, second)
	}
	w.Run.Detail(said)
	return out.InBoth(w.Drive.Info().Serial, old), false, nil
}

// original looks at the drive that reads. The result is nil if the original is there, and otherwise
// what is missing. why says what was wrong with the tape in its place.
func (w *work) original(ctx context.Context, second tape.Drive) (missing *job.Wanted, why string, err error) {
	missing = &job.Wanted{Reason: job.ReasonTape, Tape: w.r.Tape, Drive: second.Info().Serial}
	in, err := tape.Inside(ctx, second)
	if err != nil {
		return nil, "", secondError(err)
	}
	if in == nil {
		return missing, "", nil
	}
	if w.c.Read.Look(in) == job.Right {
		return nil, "", nil
	}
	why = fmt.Sprintf("The tape “%s” in the drive %s was not %s. It was ejected, and nothing was written to it.", in.KnownAs(), relay.NameOf(second), w.r.Tape)
	if w.c.Read.Locked {
		why = w.r.Tape + " needs its write-protect tab closed, because it was not ejected properly the last time."
	}
	if err := second.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		return nil, "", secondError(err)
	}
	return missing, why, nil
}

// secondError marks an error of the drive that reads.
func secondError(err error) error {
	if errors.Is(err, tape.ErrDriveGone) {
		return job.SecondGone{Err: err}
	}
	return err
}

func insert(number string, drive tape.Drive) string {
	return fmt.Sprintf("Insert %s in the drive %s.", number, relay.NameOf(drive))
}

// straight is the step write with two drives.
func (w *work) straight(ctx context.Context) (job.Outcome, error) {
	if w.c.Over {
		return job.End(), nil
	}
	if out, ok, err := w.bothThere(ctx); !ok || err != nil {
		return out, err
	}
	out, done, err := w.Straight(ctx, w.Run.Second(), &w.c.Read, &w.c.Missing)
	if !done || err != nil {
		return out, err
	}
	if missing := w.missing(); missing > 0 {
		return job.Outcome{}, w.lacks(missing)
	}
	w.c.Over = true
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("Everything on %s is on %s: %s, %s.", w.r.Tape, w.c.Tape, relay.Count(w.c.Read.Done.Files, "file"), relay.Size(w.c.Read.Done.Bytes))
	w.Run.Detail(text)
	return job.End(), w.Tell("%s", text)
}
