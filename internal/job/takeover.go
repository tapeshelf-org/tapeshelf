package job

import (
	"context"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// TakeOver moves every job from one drive to another one, because the user has chosen it. The
// caller gives the new roles to the drives in also, which is called in the same transaction
// after that. The drives of c are as they were before. committed is called after the
// transaction, and may be nil.
//
//   - A job in the queue stays where it is. It never had a drive.
//   - One that holds the old drive holds the new one now. If it waited for something there, its
//     step is called again: the tape is in another drive, and the new one can need another one.
//   - A question about a tape in the old drive is over, like after Skip.
//   - One that has stopped because the old drive was gone too often goes on.
//   - One for the old drive only, such as its test, is cancelled.
//   - One that uses two drives gives back both if one of them is the old one.
//   - Everything else stays: what is paused, a problem that has nothing to do with the drive,
//     and a source that is tried again.
//
// It is refused while a job runs on one of the old drives.
func (e *Engine) TakeOver(ctx context.Context, c drives.Change, also func(context.Context, *gen.Queries) (committed func(), err error)) error {
	err := e.change(ctx, func(t *change) error {
		if err := mayTakeOver(t.jobs, c); err != nil {
			return err
		}
		held := false
		for _, j := range t.jobs {
			if err := t.takeOver(j, c, &held); err != nil {
				return err
			}
		}
		committed, err := also(ctx, t.q)
		t.after(committed)
		return err
	})
	if err != nil {
		return err
	}
	e.Wake()
	poke(e.wakeClean)
	return nil
}

// ChangeRoles is for a change after which each drive still gets jobs, or one more does. also stores the
// new roles, and is called first, in the same transaction; committed is as in TakeOver.
//
// A job that waits for a tape and has not begun to write leaves its drive if that may not do it any
// more. It goes back to its place in the queue, and asks for its tape in the drive that gets it. Also
// one that waits without a drive does that. Everything else stays: a job that has begun ends as it was
// planned.
func (e *Engine) ChangeRoles(ctx context.Context, also func(context.Context, *gen.Queries) (committed func(), err error)) error {
	err := e.change(ctx, func(c *change) error {
		committed, err := also(ctx, c.q)
		if err != nil {
			return err
		}
		c.after(committed)
		fleet, err := fleetOf(ctx, c.q, e.drives.List())
		if err != nil {
			return err
		}
		for _, j := range c.jobs {
			w := waitOf(j)
			if State(j.State) != Waiting || !w.Reason.forTape() && !w.Otherwise.forTape() && w.Reason != ReasonDrive || fleet.stays(j) {
				continue
			}
			if err := c.log(j.ID, "The drives have other roles now, so the job looks for one that does what it needs."); err != nil {
				return err
			}
			j.HoldsDrive = 0
			if err := c.to(j, Queued); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		e.Wake()
	}
	return err
}

// MayTakeOver returns the error that TakeOver would return now.
func (e *Engine) MayTakeOver(ctx context.Context, c drives.Change) error {
	jobs, err := unfinishedJobs(ctx, e.store.Read())
	if err != nil {
		return err
	}
	return mayTakeOver(jobs, c)
}

func mayTakeOver(jobs []*gen.Job, c drives.Change) error {
	for _, j := range jobs {
		if s := State(j.State); (s == Running || s == Pausing) && (isFrom(c, j.Drive) || isFrom(c, j.SecondDrive)) {
			drive := j.Drive
			if !isFrom(c, drive) {
				drive = j.SecondDrive
			}
			f := fault.New(fault.DriveBusy, "Job %d is working on the drive %s. Pause or cancel it first, or wait until it notices that the drive is gone.", j.ID, drive)
			f.Details = map[string]any{"job": j.ID}
			return f
		}
	}
	return nil
}

func isFrom(c drives.Change, serial string) bool {
	return slices.ContainsFunc(c.From, func(d drives.Drive) bool { return d.Serial == serial })
}

func (c *change) takeOver(j *gen.Job, to drives.Change, held *bool) error {
	if isFrom(to, j.OnlyDrive) {
		if err := c.log(j.ID, "Cancelled, because the drive %s gets no jobs any more.", j.OnlyDrive); err != nil {
			return err
		}
		return c.cancel(j)
	}
	if p := pairOf(j); p != nil {
		return c.takeOverPair(j, p, to)
	}
	if !isFrom(to, j.Drive) {
		return nil
	}
	switch {
	case State(j.State) == Stopped:
		return c.freed(j)
	case j.HoldsDrive == 0:
		return c.skipped(j, to)
	}
	if err := c.log(j.ID, "Goes on with the drive %s, which was chosen in place of %s.", to.To.Serial, j.Drive); err != nil {
		return err
	}
	j.Drive = to.To.Serial
	if *held { // two drives were in use, and this is the second job
		j.HoldsDrive = 0
	}
	*held = true
	if State(j.State) != Waiting {
		return c.save(j)
	}
	if err := c.withdraw(j); err != nil {
		return err
	}
	if waitOf(j).RetryAt != nil {
		return c.save(j)
	}
	return c.callAgain(j)
}

// takeOverPair is for a job that can use two drives. It gives back both, and gets two again or one
// as if it had never had them. The engine asks what is in the new drive.
func (c *change) takeOverPair(j *gen.Job, p *Pair, to drives.Change) error {
	if isFrom(to, p.AloneIn) {
		p.AloneIn = ""
		j.Pair = new(encode(p))
	}
	if !isFrom(to, j.Drive) && !isFrom(to, j.SecondDrive) {
		return c.save(j)
	}
	if State(j.State) == Stopped {
		if err := c.freed(j); err != nil {
			return err
		}
		return c.save(j)
	}
	if j.HoldsDrive == 1 {
		if err := c.log(j.ID, "Gives back its drives, because %s was chosen in place of one of them.", to.To.Serial); err != nil {
			return err
		}
	}
	j.HoldsDrive = 0
	if State(j.State) != Waiting {
		return c.save(j)
	}
	if err := c.withdraw(j); err != nil {
		return err
	}
	return c.callAgain(j)
}

// callAgain lets the step of a job that waits be called as soon as it has a drive.
func (c *change) callAgain(j *gen.Job) error {
	setWait(j, &Wait{Reason: ReasonDrive, Since: c.now})
	return c.save(j)
}

// skipped is for a job that waits without keeping the drive. It looks by itself what is in the
// new one. Only the generation of the blank tape that it asks for can be another one.
func (c *change) skipped(j *gen.Job, to drives.Change) error {
	w := waitOf(j)
	if State(j.State) != Waiting {
		return nil
	}
	j.Drive = to.To.Serial // where somebody is told to insert the tape
	if w.Reason != ReasonBlankTape {
		return c.save(j)
	}
	w.Generation, w.WrongTape, w.WrongNumber, w.OutTape, w.OutNumber = to.To.Generation, "", "", "", ""
	setWait(j, w)
	step, _, err := c.currentStep(j.ID)
	if err != nil {
		return err
	}
	step.Detail = fmt.Sprintf("Insert a blank %s tape.", to.To.Generation.Printed())
	if err := c.setStep(step, StepState(step.State)); err != nil {
		return err
	}
	return c.save(j)
}

// freed answers the problem of a job that has stopped because the old drive was gone too
// often: another drive is the answer.
func (c *change) freed(j *gen.Job) error {
	if j.Problem == nil {
		return nil
	}
	p, err := problem.Get(c.ctx, c.q, *j.Problem)
	if err != nil || p.Kind != problem.DriveGone {
		return err
	}
	if err := c.log(j.ID, "Goes on, because another drive was chosen."); err != nil {
		return err
	}
	if err := c.dropQuestion(j.ID); err != nil {
		return err
	}
	if err := c.goesOn(j); err != nil {
		return err
	}
	if err := c.to(j, Queued); err != nil {
		return err
	}
	setWait(j, &Wait{Reason: ReasonDecision, Problem: p.ID, Answer: problem.Continue, Since: c.now})
	return c.save(j)
}
