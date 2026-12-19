package job

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// maxSnooze is the longest time for which a reminder can be delayed.
const maxSnooze = 7 * 24 * time.Hour

// Spec describes a new job.
type Spec struct {
	Kind string
	// Params are the parameters of the kind as a JSON object. nil means {}.
	Params json.RawMessage
	// AddedBy is the user or token, or "" for tapeshelf itself.
	AddedBy string
	// Automatic marks a job that nobody asked for.
	Automatic bool
	// ScheduledAt is when the job joins the queue. nil and a time in the past mean
	// now.
	ScheduledAt *time.Time
}

// action is something that the user does with an existing job.
type action struct {
	// done completes the sentence "so it cannot be …".
	done string
	from []State
}

var (
	pausing    = action{"paused", []State{Running, Waiting}}
	resuming   = action{"resumed", []State{Paused, Stopped, Pausing}}
	cancelling = action{"cancelled", []State{Scheduled, Queued, Running, Pausing, Waiting, Paused, Stopped}}
	removing   = action{"removed", []State{Scheduled, Queued}}
	moving     = action{"moved", []State{Queued}}
	runningNow = action{"started early", []State{Scheduled}}
	// Queued is for a job that was resumed and whose drive does not answer.
	skipping = action{"skipped", []State{Waiting, Paused, Queued}}
	snoozing = action{"snoozed", []State{Waiting}}
)

// stateWords complete the sentence "Job 57 is …".
var stateWords = map[State]string{
	Scheduled: "scheduled for later", Queued: "in the queue", Running: "running", Pausing: "about to pause",
	Waiting: "waiting", Paused: "paused", Stopped: "stopped", Done: "done", Cancelled: "cancelled", Failed: "failed",
}

// check returns a fault if the action is not possible now.
func (a action) check(j *gen.Job) error {
	if j.Cancelling == 1 {
		return fault.New(fault.Conflict, "Job %d is being cancelled already.", j.ID)
	}
	if !slices.Contains(a.from, State(j.State)) {
		return fault.New(fault.Conflict, "Job %d is %s, so it cannot be %s.", j.ID, stateWords[State(j.State)], a.done)
	}
	return nil
}

// act carries out an action of the user in one transaction and returns the job.
func (e *Engine) act(ctx context.Context, id int64, a action, f func(*change, *gen.Job) error) (*Job, error) {
	err := e.change(ctx, func(c *change) error {
		j, err := c.find(id)
		if err != nil {
			return err
		}
		if err := a.check(j); err != nil {
			return err
		}
		return f(c, j)
	})
	if err != nil {
		return nil, err
	}
	e.Wake()
	poke(e.wakeClean)
	return e.Get(ctx, id)
}

// Queue adds a job to the end of the queue, or schedules it.
func (e *Engine) Queue(ctx context.Context, spec Spec) (*Job, error) {
	kind := e.kinds[spec.Kind]
	if kind == nil {
		known := "There are none yet."
		if len(e.kinds) > 0 {
			known = "Possible are " + strings.Join(slices.Sorted(maps.Keys(e.kinds)), ", ") + "."
		}
		return nil, fault.Invalid("kind", "must be a kind of job that this version knows. "+known)
	}
	if spec.Params == nil {
		spec.Params = json.RawMessage("{}")
	}
	d, err := kind.Describe(ctx, spec.Params)
	if err != nil {
		return nil, err
	}
	if len(d.Steps) == 0 {
		return nil, fmt.Errorf("the kind %s describes a job without steps", spec.Kind)
	}
	if err := checkSteps(d.Steps); err != nil {
		return nil, fmt.Errorf("the kind %s: %w", spec.Kind, err)
	}
	if !slices.Contains([]Access{ReadTape, WriteNewTape, AppendToTape}, d.Access) {
		return nil, fmt.Errorf("the kind %s does not say what a job does with its tapes: %q", spec.Kind, d.Access)
	}

	var id int64
	err = e.change(ctx, func(c *change) error {
		if d.Refuse != nil {
			unfinished, err := e.toJobs(ctx, c.q, c.jobs, positions(c.jobs))
			if err != nil {
				return err
			}
			if err := d.Refuse(unfinished); err != nil {
				return err
			}
		}
		params := gen.AddJobParams{
			Kind: spec.Kind, Title: d.Title, Collection: d.Collection, Tapes: encode(append([]string{}, d.Tapes...)),
			Params: string(spec.Params), AddedBy: spec.AddedBy, State: string(Queued), Rank: c.end(), Access: string(d.Access), OnlyDrive: d.Drive,
			TotalBytes: d.Total.Bytes, TotalFiles: d.Total.Files, CreatedAt: c.now.Unix(),
		}
		if spec.Automatic {
			params.Automatic = 1
		}
		if spec.ScheduledAt != nil {
			at := spec.ScheduledAt.Unix()
			params.ScheduledAt = &at
			if at > c.now.Unix() {
				params.State = string(Scheduled)
			}
		}
		if id, err = c.q.AddJob(ctx, params); err != nil {
			return fmt.Errorf("add a job: %w", err)
		}
		c.updated = append(c.updated, id)
		return c.addSteps(id, 0, d.Steps)
	})
	if err != nil {
		return nil, err
	}
	e.Wake()
	return e.Get(ctx, id)
}

// Pause lets a running job go on to the next place where it can pause, such as
// the end of a file. A waiting job pauses at once. A paused job keeps its drive,
// so nothing else starts; Skip frees it.
func (e *Engine) Pause(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, pausing, func(c *change, j *gen.Job) error {
		if State(j.State) == Running {
			return c.to(j, Pausing)
		}
		if err := c.log(id, "Paused by the user while it was waiting."); err != nil {
			return err
		}
		return c.to(j, Paused)
	})
}

// Resume continues a job that was paused, or that has stopped with a problem. If
// it still holds its drive, it goes on there at once. Otherwise it goes to the
// front of the queue.
func (e *Engine) Resume(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, resuming, func(c *change, j *gen.Job) error {
		if State(j.State) == Pausing {
			return c.to(j, Running)
		}
		if j.HoldsDrive == 0 {
			j.Rank = c.front()
		}
		if State(j.State) == Stopped {
			step, _, err := c.currentStep(id)
			if err != nil {
				return err
			}
			step.Detail = "" // what went wrong
			if err := c.setStep(step, StepState(step.State)); err != nil {
				return err
			}
			j.Problem = nil
		}
		if err := c.log(id, "Resumed by the user."); err != nil {
			return err
		}
		return c.to(j, Queued)
	})
}

// Cancel ends a job. A running one ends when its step has returned, and
// Job.Cancelling is true until then. If that was the last step and it has
// finished its work in the meantime, the job is done and not cancelled.
func (e *Engine) Cancel(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, cancelling, func(c *change, j *gen.Job) error {
		if err := c.log(id, "Cancelled by the user."); err != nil {
			return err
		}
		if s := State(j.State); s == Running || s == Pausing {
			j.Cancelling = 1
			return c.save(j)
		}
		return c.cancel(j)
	})
}

// cancel ends a job whose kind is not at work.
func (c *change) cancel(j *gen.Job) error {
	step, _, err := c.currentStep(j.ID)
	if err != nil {
		return err
	}
	if StepState(step.State) == StepRunning {
		if err := c.setStep(step, StepCancelled); err != nil {
			return err
		}
	}
	return c.to(j, Cancelled)
}

// Remove deletes a job that has never started.
func (e *Engine) Remove(ctx context.Context, id int64) error {
	return e.change(ctx, func(c *change) error {
		j, err := c.find(id)
		if err != nil {
			return err
		}
		if err := removing.check(j); err != nil {
			return err
		}
		if j.StartedAt != nil {
			return fault.New(fault.Conflict, "Job %d has started already. Cancel it instead.", id)
		}
		if err := c.q.DeleteJob(ctx, id); err != nil {
			return fmt.Errorf("delete job %d: %w", id, err)
		}
		return nil
	})
}

// Direction says where Move puts a job.
type Direction string

const (
	ToFront Direction = "front"
	Up      Direction = "up"
	Down    Direction = "down"
)

// Move changes the place of a job in the queue. The first job cannot go up and
// the last one not down; then nothing happens. Scheduled jobs are in the order of
// their time and cannot be moved.
func (e *Engine) Move(ctx context.Context, id int64, to Direction) (*Job, error) {
	if !slices.Contains([]Direction{ToFront, Up, Down}, to) {
		return nil, fault.Invalid("to", "must be front, up or down.")
	}
	return e.act(ctx, id, moving, func(c *change, j *gen.Job) error {
		var queue []*gen.Job
		for _, other := range c.jobs {
			if placeOf(other).Group == groupQueue {
				queue = append(queue, other)
			}
		}
		i := slices.Index(queue, j)
		other := i
		switch to {
		case ToFront:
			if i > 0 {
				j.Rank = c.front()
				return c.save(j)
			}
		case Up:
			other = i - 1
		case Down:
			other = i + 1
		}
		// i is -1 for a job that was resumed: it goes on before the whole queue.
		if i < 0 || other == i || other < 0 || other == len(queue) {
			return nil
		}
		j.Rank, queue[other].Rank = queue[other].Rank, j.Rank
		if err := c.save(queue[other]); err != nil {
			return err
		}
		return c.save(j)
	})
}

// RunNow puts a scheduled job to the front of the queue.
func (e *Engine) RunNow(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, runningNow, func(c *change, j *gen.Job) error {
		j.Rank = c.front()
		return c.to(j, Queued)
	})
}

// Skip takes the drive away from a job that waits or is paused, so that the next
// job can start. A waiting job goes on when what it needs is there and a drive is
// free, before the whole queue. A paused job stays paused.
func (e *Engine) Skip(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, skipping, func(c *change, j *gen.Job) error {
		if j.HoldsDrive == 0 {
			return fault.New(fault.Conflict, "Job %d does not keep other jobs from running.", id)
		}
		j.HoldsDrive = 0
		if err := c.log(id, "Skipped by the user, so that the next job can run."); err != nil {
			return err
		}
		return c.save(j)
	})
}

// Snooze delays the reminder for what a job waits for. The job goes on waiting,
// keeps its drive, and continues as soon as it can.
func (e *Engine) Snooze(ctx context.Context, id int64, delay time.Duration) (*Job, error) {
	if delay < time.Second || delay > maxSnooze {
		return nil, fault.Invalid("seconds", fmt.Sprintf("must be between 1 and %d.", int(maxSnooze.Seconds())))
	}
	return e.act(ctx, id, snoozing, func(c *change, j *gen.Job) error {
		w := waitOf(j)
		until := c.now.Add(delay)
		w.SnoozedUntil = &until
		setWait(j, w)
		return c.save(j)
	})
}
