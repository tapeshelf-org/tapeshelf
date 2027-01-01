package archiving

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file goes from one volume to the next: which one a job writes, and when it is done.

// next plans again which volume a job writes: the one that it has chosen already and not
// begun, or the one after those that it is done with. v is nil if there is none.
//
// What was enough when the volume was chosen is enough, also if somebody has kept a part for
// later or deleted it since. But what is left after a volume has to be enough by itself, unless it
// had counted on a tape that has lost its end of data.
func (k *Kind) next(ctx context.Context, p params, c *checkpoint, tapes collection.Tapes) (planned *collection.Planned, v *plan.Volume, err error) {
	tapes.Leave = c.Leave
	if p.Copy > 1 && c.Snapshot.ID == 0 {
		if tapes.Snapshot, err = k.workOnCopy(ctx, p); err != nil {
			return nil, nil, err
		}
	} else if p.snapshot {
		tapes.Snapshot = &collection.SnapshotWork{Copy: p.Copy, ID: c.Snapshot.ID, Full: c.Snapshot.Full, Job: c.Snapshot.Job, Not: c.Dropped}
	}
	for _, force := range []bool{p.Force, true} {
		enough := planned
		planned, err = k.Collections.Plan(ctx, p.Collection, tapes, force)
		if err != nil {
			return nil, nil, err
		}
		v = c.starts(&planned.Plan)
		if v != nil && c.Described && enough != nil {
			// The tape before is done, so only what had counted once may be too little.
			if owed, err := k.owed(ctx, c, itemsOf(planned, v)); !owed || err != nil {
				return enough, nil, err
			}
		}
		if v != nil || !tooLittle(&planned.Plan) {
			break
		}
		if c.Described && c.CutOff == nil {
			break
		}
	}
	return planned, v, nil
}

func tooLittle(p *plan.Plan) bool {
	return p.Reason == plan.TooLittle || slices.ContainsFunc(p.Volumes, func(v plan.Volume) bool { return v.Reason == plan.TooLittle })
}

// starts returns the volume that the job writes next, or nil. It never writes the same one
// twice: what came to wait for one that is done already is for the next job. If that is the
// next part of a file, the job ends, because no other tape gets a part before it.
func (c *checkpoint) starts(p *plan.Plan) *plan.Volume {
	for i := range p.Volumes {
		switch v := &p.Volumes[i]; {
		case !v.Starts || !v.Used():
		case !c.isDone(v.Number):
			return v
		case v.Part != nil:
			return nil
		}
	}
	return nil
}

func (c *checkpoint) isDone(volume int) bool {
	return slices.ContainsFunc(c.Before, func(d done) bool { return d.Volume == volume })
}

// tapes says which tape of how many the job is at, or begins with. The volume that it has
// chosen counts also if what waits is not enough for it any more.
func (c *checkpoint) tapes(p *plan.Plan, force bool) (index, count int) {
	for i := range p.Volumes {
		v := &p.Volumes[i]
		enough := v.Starts && (force || v.Reason != plan.Forced)
		if v.Used() && (enough || v.Number == c.Volume) && !c.isDone(v.Number) {
			count++
		}
	}
	return len(c.Before) + 1, len(c.Before) + count
}

// written returns the numbers of the tapes that the job is done with.
func (c *checkpoint) written() (tapes []string) {
	for _, d := range c.Before {
		tapes = append(tapes, d.Tape)
	}
	return tapes
}

// itemsOf returns all items of a volume. The one of which it gets a part is the first one.
func itemsOf(p *collection.Planned, v *plan.Volume) []int64 {
	if p.Snapshot != nil {
		return p.Snapshot.Items
	}
	if v.Part == nil {
		return v.Items
	}
	return append([]int64{v.Part.Item}, v.Items...)
}

func steps(format bool) []string {
	all := []string{job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	if !format {
		return all[1:]
	}
	return all
}

// title is such as "PS5: 2 new items → Vol. 3".
func title(p *collection.Planned, v *plan.Volume, of params) string {
	return fmt.Sprintf("%s: %s → %s%s", p.Collection.Name, what(p, v), volumeOf(v), of.onCopy())
}

// volumeOf is such as "Vol. 3", or "Vol. 1–3" if the tape has several volumes.
func volumeOf(v *plan.Volume) string {
	return "Vol. " + library.Tape{FirstVolume: v.First, Volume: v.Number}.Volumes()
}

func what(p *collection.Planned, v *plan.Volume) string {
	if p.Snapshot != nil {
		if v.New && p.Snapshot.Chain != 0 {
			return "snapshot, changes only"
		}
		return "snapshot"
	}
	return words.Count(len(itemsOf(p, v)), "new item")
}

// plan chooses a volume. It is the first step of the job, and after each volume it comes
// again.
func (w *work) plan(ctx context.Context) (job.Outcome, error) {
	if w.c.Volume != 0 && !w.c.Described {
		return w.chosen(ctx) // the last call has stored it
	}
	w.run.Detail("Looking at what waits.")
	other, err := w.Collections.ArrangeFor(ctx, w.p.Collection, w.run.ID)
	if err != nil {
		return job.Outcome{}, err
	}
	if other != 0 && w.p.Copy < 2 {
		return job.Stop(fmt.Sprintf("Job %d has begun with this collection as it was before its folders or its items changed, so nothing new can be written before that job has ended. "+
			"Let it go on, or cancel it. Then resume this one.", other), 0), nil
	}
	if w.c.Without {
		return w.without()
	}
	if none, err := w.missing(ctx); none.is() || err != nil {
		return w.orUnreachable(ctx, none, err)
	}
	if w.p.Copy > 1 {
		// Files that are only away must not look like files that have changed.
		if none, err := w.incomplete(ctx); none.is() || err != nil {
			return w.orUnreachable(ctx, none, err)
		}
		if on, err := w.attach(ctx); on != "" || err != nil {
			if err != nil {
				return job.Outcome{}, err
			}
			return w.ends(on + " has the newest snapshot already.")
		}
	} else if w.p.snapshot {
		if err := w.freeze(ctx); err != nil {
			return job.Outcome{}, err
		}
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	var planned *collection.Planned
	var v *plan.Volume
	for ready := false; !ready; {
		if planned, v, err = w.next(ctx, w.p, &w.c, w.tapesHere(in)); err != nil {
			return job.Outcome{}, err
		}
		if v == nil {
			return w.nothing(planned)
		}
		empty, err := w.hasNothing(ctx, planned)
		if err != nil {
			return job.Outcome{}, err
		}
		if empty {
			if w.p.Copy > 1 {
				return w.ends("No file is any more as it was in the snapshot, so there is nothing to write.")
			}
			return w.ends(planned.Collection.Name + " has no files, so there is no snapshot.")
		}
		if needless, err := w.nothingNew(ctx, planned, v); needless || err != nil {
			if err != nil {
				return job.Outcome{}, err
			}
			return w.ends("Nothing has changed since the last snapshot, and its tape has no room for another one. So there is no new one, and no new tape begins.")
		}
		var out *job.Outcome
		if ready, out, err = w.ready(ctx, v.Part); out != nil || err != nil {
			return orNone(out), err
		}
	}
	if out, err := w.passesOver(ctx, planned, v); out != nil || err != nil {
		return orNone(out), err
	}
	if err := w.run.SetTitle(title(planned, v, w.p)); err != nil {
		return job.Outcome{}, err
	}
	if err := w.logChain(planned, v); err != nil {
		return job.Outcome{}, err
	}
	if err := w.choose(ctx, planned, v); err != nil {
		return job.Outcome{}, err
	}
	w.run.Progress(job.Amount{}, job.Amount{Bytes: v.Bytes})
	w.run.Detail(what(planned, v) + ", " + words.Size(v.Bytes))
	return w.chosen(ctx)
}

func orNone(out *job.Outcome) job.Outcome {
	if out == nil {
		return job.Outcome{}
	}
	return *out
}

// choose stores the volume and its tape.
func (w *work) choose(ctx context.Context, planned *collection.Planned, v *plan.Volume) error {
	c := w.c.again()
	c.Volume = v.Number
	_, c.Count = c.tapes(&planned.Plan, w.p.Force)
	c.New, c.Expects = v.New, v.Bytes
	if !v.New {
		t, err := w.Library.Tape(ctx, tapeOf(planned, v.Number, w.p.chain()))
		if err != nil {
			return err
		}
		c.Tape, c.Cartridge, c.Barcode, c.UUID, c.Row = t.ID, t.Cartridge, t.Barcode, t.UUID, t.Row
	}
	w.c = c
	return w.save(func(ctx context.Context, q *gen.Queries) (committed func(), err error) {
		if err := w.run.SetItems(ctx, q, itemsOf(planned, v), false); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error {
			if !v.New {
				// It may have been meant for a new volume when it was queued.
				return tx.Release(w.run.ID)
			}
			t, err := tx.Reserve(w.run.ID, target(w.p.Collection, v, w.p))
			w.c.Volume, w.c.Tape = t.Volume, t.ID
			return err
		})
	})
}

// again returns what the next volume begins with.
func (c *checkpoint) again() checkpoint {
	return checkpoint{Before: c.Before, Leave: c.Leave, Dropped: c.Dropped, Without: c.Without, LeftBefore: c.LeftBefore, CutOff: c.CutOff, Snapshot: c.Snapshot}
}

// planAgain is again before the job has finished the volume. The summary still says what was
// left out so far.
func (c *checkpoint) planAgain() checkpoint {
	next := c.again()
	next.LeftBefore = leftBefore{c.Volume, c.left()}
	return next
}

// left is how many files the job could not write to its volume.
func (c *checkpoint) left() int {
	if c.LeftBefore.Volume == c.Volume {
		return c.LeftBefore.Files + c.Left
	}
	return c.Left
}

// closing returns the tapes of the open volumes that the plan gives nothing any more: a
// setting was changed, or gaps are not filled. One with something that nobody has read back
// yet stays open for the job that does, except for snapshots: the chain there is over. An empty
// one stays open too, because a closed volume gets copies. They are closed when the new volume
// exists, so not if nobody ever inserts a tape for it.
func (w *work) closing(ctx context.Context, planned *collection.Planned) (tapes []string, err error) {
	empty, err := w.emptyOnes(ctx, planned)
	if err != nil {
		return nil, err
	}
	for _, v := range planned.Plan.Volumes {
		if v.New || !v.Closes || v.Used() || empty[v.Number] {
			continue
		}
		t, err := w.Library.Tape(ctx, tapeOf(planned, v.Number, w.p.chain()))
		if err != nil {
			return nil, err
		}
		unread, err := w.Catalog.Unverified(ctx, t.Row, catalog.Recorded{}, 1)
		if err != nil {
			return nil, storeError{err}
		}
		if len(unread) == 0 || w.p.snapshot {
			tapes = append(tapes, t.ID)
		}
	}
	return tapes, nil
}

// chosen says what follows after a volume was chosen.
func (w *work) chosen(ctx context.Context) (job.Outcome, error) {
	if err := w.run.SetTapesAt(len(w.c.Before)+1, w.c.Count, append(w.c.written(), w.c.Tape)...); err != nil {
		return job.Outcome{}, err
	}
	access := job.AppendToTape
	if w.c.UUID == "" {
		access = job.WriteNewTape
	}
	if err := w.run.SetNext(access); err != nil {
		return job.Outcome{}, err
	}
	var over []string // the cartridges that the job is done with
	if n := len(w.c.Before); n > 0 {
		over = append(over, w.c.Before[n-1].Cartridge)
	}
	if w.c.CutOff != nil {
		over = append(over, w.c.CutOff.Cartridge)
	}
	if len(over) > 0 {
		// The tape before has done its work. Otherwise the next step would say that somebody
		// has inserted a wrong one.
		in, err := tape.Inside(ctx, w.drive)
		if err != nil {
			return job.Outcome{}, err
		}
		if in != nil && in.Cartridge != "" && slices.Contains(over, in.Cartridge) && w.c.Cartridge != in.Cartridge {
			if err := w.drive.Eject(); err != nil {
				return job.Outcome{}, err
			}
		}
	}
	return job.End(steps(w.c.UUID == "")...), nil // the steps depend on whether there is a tape
}

// nothing ends a job that has nothing to do any more. The number of its tape is free again
// at once when the job ends.
func (w *work) nothing(planned *collection.Planned) (job.Outcome, error) {
	if w.p.snapshot {
		return job.Outcome{}, whyNot(planned, w.p)
	}
	why := "Nothing is left to write."
	if f, ok := errors.AsType[*fault.Error](whyNot(planned, w.p)); ok {
		why += " " + f.Message
	}
	return w.ends(why)
}

// without ends a job that has no volume and shall not read any more.
func (w *work) without() (job.Outcome, error) {
	if w.p.snapshot {
		return w.ends(w.noSnapshot())
	}
	return w.ends("Finished without the files that could not be reached. They go on waiting.")
}

// ends ends a job that writes no other volume.
func (w *work) ends(why string) (job.Outcome, error) {
	w.run.Detail(why)
	if err := w.run.Log("%s", why); err != nil {
		return job.Outcome{}, err
	}
	w.c = w.c.again()
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	return job.End(job.StepFinalize), w.run.SetTapesAt(len(w.c.Before), len(w.c.Before), w.c.written()...)
}

// maxLeave is how many items with unreadable or changed files a job leaves out when it plans
// the next volume. With more of them, something else is wrong.
const maxLeave = 1000

// leave notes that the job does not try an item again.
func (c *checkpoint) leave(item int64) {
	if len(c.Leave) <= maxLeave && !slices.Contains(c.Leave, item) {
		c.Leave = append(c.Leave, item)
	}
}

// goesOn says whether another volume follows. It does not after a new one that has nothing
// that counts now: then something is wrong with the drive, the tapes or the files, and the job
// must not use up one blank tape after the other.
func (w *work) goesOn(ctx context.Context) (bool, error) {
	if w.p.snapshot {
		return w.takesAgain(ctx)
	}
	if w.c.Without {
		return false, nil
	}
	if w.c.New && w.c.Read == (job.Amount{}) && w.c.Partly == 0 || len(w.c.Leave) > maxLeave {
		return false, nil
	}
	_, v, err := w.next(ctx, w.p, &w.c, w.tapesHere(nil))
	return v != nil, err
}

// waitsStill says whether a job has something left for another volume after one that takes
// nothing more because of an error. It is enough for a tape then, however little it is:
// otherwise a part of what the job was for would wait for months.
func (w *work) waitsStill(ctx context.Context) (bool, error) {
	if w.c.Without || w.p.snapshot {
		return !w.c.Without && !w.c.Snapshot.Done, nil
	}
	c := w.c.again()
	_, v, err := w.next(ctx, w.p, &c, w.tapesHere(nil))
	return v != nil, err
}
