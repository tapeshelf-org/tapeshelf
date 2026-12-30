package job

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Finisher is an optional part of a Kind, for one that puts a copy of the catalog on a tape in its last
// step. In that copy, the job is still at work. A catalog that comes from it needs to know whether anything
// of the work was missing then.
type Finisher interface {
	// Finished gets a job as the copy on a volume has it, in its last step. ok means that the job has made
	// that copy itself, that everything it had to write was on tape by then and was read back, and that it
	// knew of nothing more to do. If any of that is not certain, it is false. result is what the job has
	// done, for its last step. It goes only by what the job has stored, and must be quick.
	Finished(job Record, volume string) (result string, ok bool)
}

// Finished asks the kind of a job; see Finisher. It is false for every other kind.
func (e *Engine) Finished(r Record, volume string) (result string, ok bool) {
	if f, is := e.kinds[r.kind].(Finisher); is {
		return f.Finished(r, volume)
	}
	return "", false
}

// Finish is how EndAll ends a job that was finished.
type Finish struct {
	Detail string    // of its last step, which the history shows
	Log    string    // the line for its log
	At     time.Time // when that was, as far as anybody knows
}

// EndAll ends every unfinished job of a catalog that no engine uses, and returns their
// numbers. It is for a catalog that comes from a tape: those jobs were at work in a process
// that is gone, with a tape that may be anywhere. why goes into their logs, and they are cancelled.
//
// finished is asked about each job that was in the middle of its last step, on its last tape, and that
// nobody had cancelled. If it returns something, that job is done. It can be nil.
//
// The kinds of the jobs are not told, so whoever calls this gives up what the jobs have
// reserved. What they have left on the NAS is cleaned up when an engine starts.
func EndAll(ctx context.Context, st *store.Store, why string, finished func(Record) *Finish) (ended []int64, err error) {
	e := &Engine{store: st, bus: events.New()}
	err = e.change(ctx, func(c *change) error {
		ended = nil
		for _, j := range slices.Clone(c.jobs) {
			end, err := c.wasFinished(j, finished)
			if err != nil {
				return err
			}
			if end != nil {
				err = c.finishAt(j, end)
			} else {
				j.Cancelling = 0
				if err = c.log(j.ID, "%s", why); err == nil {
					err = c.cancel(j)
				}
			}
			if err != nil {
				return err
			}
			ended = append(ended, j.ID)
		}
		return nil
	})
	return ended, err
}

func (c *change) wasFinished(j *gen.Job, finished func(Record) *Finish) (*Finish, error) {
	works := State(j.State) == Running || State(j.State) == Pausing
	if finished == nil || !works || j.Cancelling != 0 || j.TapeIndex != j.TapeCount {
		return nil, nil
	}
	step, last, err := c.currentStep(j.ID)
	if err != nil || !last || step.Name != StepFinalize || StepState(step.State) != StepRunning {
		return nil, err
	}
	return finished(recordOf(j)), nil
}

// finishAt ends the last step of a job and the job at a time in the past.
func (c *change) finishAt(j *gen.Job, end *Finish) error {
	if err := c.log(j.ID, "%s", end.Log); err != nil {
		return err
	}
	step, _, err := c.currentStep(j.ID)
	if err != nil {
		return err
	}
	now := c.now
	defer func() { c.now = now }()
	if c.now = end.At; step.StartedAt != nil && c.now.Unix() < *step.StartedAt {
		c.now = time.Unix(*step.StartedAt, 0)
	}
	step.Detail = end.Detail
	if err := c.setStep(step, StepDone); err != nil {
		return err
	}
	return c.to(j, Done)
}
