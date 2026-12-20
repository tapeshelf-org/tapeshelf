package copying

import (
	"context"
	"errors"
	"fmt"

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

// least is relay.Base.Least for what is on the original.
func (k *Kind) least(from library.Tape) tape.Generation { return k.Least(from.Usage.Used()) }

// couple looks for two drives that can make the copy together. begun is the tape that the copy goes
// on with, or nil for a blank one; see relay.Base.Couple.
func (k *Kind) couple(from library.Tape, begun *library.Tape, connected bool) *drives.Drive {
	onto := tape.Generation(0)
	if begun != nil {
		onto = begun.Generation
	}
	return k.Couple(from.Generation, onto, k.least(from), connected)
}

// pairOf says what the job needs two drives for.
func (k *Kind) pairOf(from library.Tape, c *checkpoint) *job.Pair {
	alone := &Plan{From: from}
	k.drive(alone)
	p := &job.Pair{Reads: from.ID, Least: k.least(from), AloneIn: alone.Drive}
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
	return k.BothIn(ctx, of.Tape, &c.State, &c.Read, r.Wait, writes, reads)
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

// straight is the step write with two drives.
func (w *work) straight(ctx context.Context) (job.Outcome, error) {
	if w.c.Over {
		return job.End(), nil
	}
	if out, ok, err := w.BothThere(ctx, &w.c.Read); !ok || err != nil {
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
