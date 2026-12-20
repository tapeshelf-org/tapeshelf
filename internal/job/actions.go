package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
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
	// Still is optional. The engine calls it in the transaction that adds the job, and an
	// error means that there is no job. It is for whoever adds a job because of something
	// that may have changed in the meantime.
	Still func(ctx context.Context, q *gen.Queries) error
	// First puts the job before the whole queue.
	First bool
	// Answers is optional: the problem without a job to which this one is the answer. It is
	// closed in the transaction that adds the job. If somebody has answered it already, the
	// error is problem.Over, and there is no job.
	Answers *Answered
}

// Answered is a problem and the action that the user has chosen.
type Answered struct {
	Problem int64
	Action  string
}

// action is something that the user does with an existing job.
type action struct {
	// done completes the sentence "so it cannot be …".
	done string
	from []State
}

var (
	pausing      = action{"paused", []State{Running, Waiting}}
	resuming     = action{"resumed", []State{Paused, Stopped, Pausing}}
	cancelling   = action{"cancelled", []State{Scheduled, Queued, Running, Pausing, Waiting, Paused, Stopped}}
	removing     = action{"removed", []State{Scheduled, Queued}}
	moving       = action{"moved", []State{Queued}}
	runningNow   = action{"started early", []State{Scheduled}}
	rescheduling = action{"scheduled for another time", []State{Scheduled}}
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
	if spec.Params == nil {
		spec.Params = json.RawMessage("{}")
	}
	d, err := e.describe(ctx, spec)
	if err != nil {
		return nil, err
	}

	var id int64
	err = e.change(ctx, func(c *change) error {
		if err := e.mayAdd(ctx, c.q, c.jobs, d); err != nil {
			return err
		}
		if spec.Still != nil {
			if err := spec.Still(ctx, c.q); err != nil {
				return err
			}
		}
		if a := spec.Answers; a != nil {
			if err := problem.Resolve(ctx, c.q, a.Problem, a.Action, c.now); err != nil {
				return err
			}
			c.events = append(c.events, events.ProblemResolved{Problem: a.Problem})
		}
		params := gen.AddJobParams{
			Kind: spec.Kind, Title: d.Title, Collection: d.Collection, Tapes: encode(append([]string{}, d.Tapes...)),
			Params: string(spec.Params), AddedBy: spec.AddedBy, State: string(Queued), Rank: c.end(), Access: string(d.Access), OnlyDrive: d.Drive,
			TotalBytes: d.Total.Bytes, TotalFiles: d.Total.Files, TapeIndex: int64(d.TapeIndex), TapeCount: int64(d.TapeCount),
			CreatedAt: c.now.Unix(),
		}
		if d.Next != nil {
			params.NextTapes = new(encode(d.Next))
		}
		if d.Pair != nil {
			params.Pair = new(encode(d.Pair))
		}
		if spec.First {
			params.Rank = c.front()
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
		return c.described(id, d)
	})
	if err != nil {
		return nil, err
	}
	e.Wake()
	return e.Get(ctx, id)
}

// DryRun returns the description of the job that Queue would add now, or the error that
// Queue would return, and adds nothing. Tapes does not have what Added finds out.
func (e *Engine) DryRun(ctx context.Context, spec Spec) (Description, error) {
	d, err := e.describe(ctx, spec)
	if err != nil {
		return Description{}, err
	}
	return d, e.store.ReadTx(ctx, func(q *gen.Queries) error {
		jobs, err := unfinishedJobs(ctx, q)
		if err != nil {
			return err
		}
		return e.mayAdd(ctx, q, jobs, d)
	})
}

// describe asks the kind what a new job would be.
func (e *Engine) describe(ctx context.Context, spec Spec) (Description, error) {
	kind := e.kinds[spec.Kind]
	if kind == nil {
		known := "There are none yet."
		if len(e.kinds) > 0 {
			known = "Possible are " + strings.Join(slices.Sorted(maps.Keys(e.kinds)), ", ") + "."
		}
		return Description{}, fault.Invalid("kind", "must be a kind of job that this version knows. "+known)
	}
	if spec.Params == nil {
		spec.Params = json.RawMessage("{}")
	}
	d, err := kind.Describe(ctx, spec.Params)
	if err != nil {
		return Description{}, err
	}
	if _, ok := kind.(Pairer); d.Pair != nil && !ok {
		return Description{}, fmt.Errorf("the kind %s describes a job for two drives, but cannot look at them", spec.Kind)
	}
	return d, d.check(spec.Kind)
}

// mayAdd asks Refuse whether a job may be added next to the unfinished ones.
func (e *Engine) mayAdd(ctx context.Context, q *gen.Queries, jobs []*gen.Job, d Description) error {
	if d.Refuse == nil {
		return nil
	}
	unfinished, err := e.toJobs(ctx, q, nil, jobs, positions(jobs)) // nobody asks here which drives may run them
	if err != nil {
		return err
	}
	return d.Refuse(unfinished)
}

func (d Description) check(kind string) error {
	if len(d.Steps) == 0 {
		return fmt.Errorf("the kind %s describes a job without steps", kind)
	}
	if err := checkSteps(d.Steps); err != nil {
		return fmt.Errorf("the kind %s: %w", kind, err)
	}
	if !slices.Contains([]Access{ReadTape, WriteNewTape, AppendToTape, WriteCopy}, d.Access) {
		return fmt.Errorf("the kind %s does not say what a job does with its tapes: %q", kind, d.Access)
	}
	return nil
}

// described stores what belongs to the description of a job that has never started, besides
// its own row.
func (c *change) described(id int64, d Description) error {
	tapes := d.Tapes
	if d.Added != nil {
		found, committed, err := d.Added(c.ctx, c.q, id)
		if err != nil {
			return err
		}
		c.after(committed)
		tapes = found
	}
	if err := c.q.SetJobTapes(c.ctx, gen.SetJobTapesParams{Tapes: encode(append([]string{}, tapes...)), ID: id}); err != nil {
		return fmt.Errorf("store the tapes of job %d: %w", id, err)
	}
	if err := setItems(c.ctx, c.q, id, d.Items, false); err != nil {
		return fmt.Errorf("store the items of job %d: %w", id, err)
	}
	return c.addSteps(id, 0, d.Steps)
}

// Follow brings a job up to date after a change of what waits: its title, its size and what
// else its description says. left is false if it has nothing left to do, and then it has
// left the queue. One that has begun with its items, or is at work, stays as it is.
func (e *Engine) Follow(ctx context.Context, id int64) (left bool, err error) {
	return e.follow(ctx, id, false)
}

// LookAgain is Follow after somebody has decided something about the tapes or the drives. A job that
// waits for a tape and has written nothing looks anew at which one it needs, if that is another one
// now. One that has left its drive does that as soon as it gets one.
func (e *Engine) LookAgain(ctx context.Context, id int64) error {
	_, err := e.follow(ctx, id, true)
	return err
}

func (e *Engine) follow(ctx context.Context, id int64, looks bool) (left bool, err error) {
	// Two at the same time could store the older description last.
	e.following.Lock()
	defer e.following.Unlock()
	j, err := findJob(ctx, e.store.Read(), id)
	if err != nil {
		return false, err
	}
	follower, ok := e.kinds[j.Kind].(Follower)
	if !ok || !follows(j) {
		return !State(j.State).Finished(), nil
	}
	d, err := follower.Follow(ctx, recordOf(j))
	nothing := errors.Is(err, ErrNothingLeft)
	if err != nil && !nothing {
		return false, err
	}
	if !nothing {
		if err := d.check(j.Kind); err != nil {
			return false, err
		}
	}
	err = e.change(ctx, func(c *change) error {
		j, err := c.find(id)
		if err != nil {
			return err
		}
		left = !State(j.State).Finished()
		switch {
		case !follows(j):
			return nil // in the meantime
		case nothing && j.StartedAt == nil:
			left = false
			return c.remove(j)
		case nothing:
			left = false
			c.updated = append(c.updated, id)
			if err := c.log(id, "Nothing is left to write: somebody has changed what goes on tape, or the files are gone."); err != nil {
				return err
			}
			return c.cancel(j)
		}
		c.updated = append(c.updated, id)
		looks = looks && needsOther(j, d)
		if j.StartedAt != nil {
			d.Access, d.Drive = Access(j.Access), j.OnlyDrive // it has its drive, its tape and its steps
		}
		err = c.q.DescribeJob(ctx, gen.DescribeJobParams{
			Title: d.Title, TotalBytes: d.Total.Bytes, TotalFiles: d.Total.Files, Access: string(d.Access), OnlyDrive: d.Drive,
			TapeIndex: int64(d.TapeIndex), TapeCount: int64(d.TapeCount), ID: id,
		})
		if err != nil {
			return fmt.Errorf("describe job %d: %w", id, err)
		}
		if j.StartedAt == nil {
			return c.described(id, d)
		}
		if err := setItems(ctx, c.q, id, d.Items, false); err != nil || !looks {
			return err
		}
		if err := c.withdraw(j); err != nil {
			return err
		}
		if j.HoldsDrive == 1 {
			return c.callAgain(j)
		}
		return c.to(j, Queued)
	})
	if err != nil {
		return false, err
	}
	e.Wake()
	return left, nil
}

// needsOther reports whether a job that waits for its first tape would choose another one now: a blank
// one in place of one with files, or the other way round.
func needsOther(j *gen.Job, d Description) bool {
	if State(j.State) != Waiting || j.TapeIndex > 1 || !waitOf(j).Reason.forTape() {
		return false
	}
	now := nextTapes(j)
	return Access(j.Access) != d.Access || d.Access == AppendToTape && !slices.Equal(now[max(0, len(now)-1):], d.Tapes[max(0, len(d.Tapes)-1):])
}

// follows says whether a job can still follow a change.
func follows(j *gen.Job) bool {
	s := State(j.State)
	return j.ItemsFixed == 0 && !s.Finished() && s != Running && s != Pausing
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
// front of the queue. After a problem, the kind finds its number in Run.Wait, without an
// answer.
func (e *Engine) Resume(ctx context.Context, id int64) (*Job, error) {
	return e.act(ctx, id, resuming, func(c *change, j *gen.Job) error {
		if State(j.State) == Pausing {
			return c.to(j, Running)
		}
		if j.HoldsDrive == 0 {
			if err := c.goesOn(j); err != nil {
				return err
			}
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
		}
		if err := c.log(id, "Resumed by the user."); err != nil {
			return err
		}
		dealt := j.Problem
		if err := c.to(j, Queued); err != nil || dealt == nil {
			return err
		}
		// The kind learns that somebody has seen the problem, but there is no answer.
		setWait(j, &Wait{Reason: ReasonDecision, Problem: *dealt, Since: c.now})
		return c.save(j)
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

// cancel ends a job whose kind is not at work. So what its step says is about something that
// will not happen any more, such as the tape that it asks for.
func (c *change) cancel(j *gen.Job) error {
	step, _, err := c.currentStep(j.ID)
	if err != nil {
		return err
	}
	if StepState(step.State) == StepRunning {
		step.Detail = ""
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
		return c.remove(j)
	})
}

// remove deletes a job that has never started.
func (c *change) remove(j *gen.Job) error {
	if err := c.ended(j, State(j.State)); err != nil {
		return err
	}
	if err := c.q.DeleteJob(c.ctx, j.ID); err != nil {
		return fmt.Errorf("delete job %d: %w", j.ID, err)
	}
	return nil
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

// Reschedule gives a scheduled job another time, or takes it out of the queue if at is nil. It
// is for whoever has scheduled it, when the reason for that has changed. still is as in Spec,
// and can be nil. A job that has joined the queue in the meantime stays as it is, with an error.
func (e *Engine) Reschedule(ctx context.Context, id int64, at *time.Time, still func(context.Context, *gen.Queries) error) error {
	err := e.change(ctx, func(c *change) error {
		j, err := c.find(id)
		if err != nil {
			return err
		}
		if err := rescheduling.check(j); err != nil {
			return err
		}
		if still != nil {
			if err := still(ctx, c.q); err != nil {
				return err
			}
		}
		if at == nil {
			return c.remove(j)
		}
		c.updated = append(c.updated, id)
		if err := c.q.SetJobTime(ctx, gen.SetJobTimeParams{ScheduledAt: new(at.Unix()), ID: id}); err != nil {
			return fmt.Errorf("reschedule job %d: %w", id, err)
		}
		return nil
	})
	if err == nil {
		e.Wake()
	}
	return err
}

// Skip takes the drive away from a job that waits or is paused, so that the next
// job can start. A waiting job goes on when what it needs is there and a drive is
// free, before the whole queue. A paused job stays paused.
func (e *Engine) Skip(ctx context.Context, id int64) (*Job, error) {
	return e.SkipSeen(ctx, id, nil)
}

// SkipSeen is Skip for somebody who has seen what the job waits for. seen is Wait.Since of
// that. If the job has gone on and waits for something else by now, the error is a
// fault.Conflict. nil means whatever it waits for.
func (e *Engine) SkipSeen(ctx context.Context, id int64, seen *time.Time) (*Job, error) {
	return e.act(ctx, id, skipping, func(c *change, j *gen.Job) error {
		if err := sameWait(j, seen); err != nil {
			return err
		}
		if j.HoldsDrive == 0 {
			return fault.New(fault.Conflict, "Job %d does not keep other jobs from running.", id)
		}
		j.HoldsDrive = 0
		if err := c.log(id, "Skipped by the user, so that the next job can run."); err != nil {
			return err
		}
		if err := c.withdraw(j); err != nil {
			return err
		}
		return c.save(j)
	})
}

// sameWait returns an error if a job does not wait any more for what somebody has seen.
func sameWait(j *gen.Job, seen *time.Time) error {
	if seen == nil {
		return nil
	}
	if State(j.State) == Waiting && waitOf(j).Since.Equal(*seen) {
		return nil
	}
	return fault.New(fault.Conflict, "Job %d does not wait for the same thing any more, so nothing was changed. Look at what it does now.", j.ID)
}

// withdraw takes back a question about the tape in the drive, also one that was answered a
// moment ago. The next job decides what happens with that tape.
func (c *change) withdraw(j *gen.Job) error {
	w := waitOf(j)
	if w == nil || w.Reason != ReasonDecision || w.Otherwise == "" {
		return nil
	}
	setWait(j, &Wait{Reason: w.Otherwise, Tape: w.Tape, Generation: w.Generation, Since: w.Since, SnoozedUntil: w.SnoozedUntil})
	j.Problem = nil
	if err := c.closeProblems(j); err != nil {
		return err
	}
	return c.dropQuestion(j.ID)
}

// dropQuestion takes the question out of the step, which says what a job waits for.
func (c *change) dropQuestion(job int64) error {
	steps, err := c.q.ListJobSteps(c.ctx, []int64{job})
	if err != nil {
		return fmt.Errorf("list the steps of job %d: %w", job, err)
	}
	for i := range steps {
		if step := &steps[i]; StepState(step.State) == StepRunning {
			step.Detail = ""
			return c.setStep(step, StepRunning)
		}
	}
	return nil
}

// Answer gives a job the answer to the problem because of which it waits or has stopped. The
// job goes on, at once or before the whole queue, and its kind finds the action in Run.Wait.
// problem.Later only closes the problem. Whoever calls this has asked Problem.Check.
//
// check is optional. It gets the serial number of the drive that the job holds, or "". It
// decides in the same transaction whether the answer is possible now, so it must be quick and
// must not call the engine. Its error means that nothing has changed.
//
// Only the first answer counts, and only as long as the job waits for it: after a pause, a
// cancel, a change of the tape or if the job goes on by itself, the error is problem.Over. A
// job that tries again at this moment takes no answer, because nobody knows whether there
// still is a question.
func (e *Engine) Answer(ctx context.Context, id int64, action string, check func(q *gen.Queries, p *problem.Problem, drive string) error) (*Job, error) {
	p, err := problem.Get(ctx, e.store.Read(), id)
	if err != nil {
		return nil, err
	}
	err = e.change(ctx, func(c *change) error {
		if p.Job == 0 {
			return problem.Over(id)
		}
		j, err := c.find(p.Job)
		if err != nil {
			return err
		}
		if err := answerable(j, id); err != nil {
			return err
		}
		drive := j.Drive
		if j.HoldsDrive == 0 {
			drive = ""
		}
		if check != nil {
			if err := check(c.q, p, drive); err != nil {
				return err
			}
		}
		if err := problem.Resolve(ctx, c.q, id, action, c.now); err != nil {
			return err
		}
		c.events = append(c.events, events.ProblemResolved{Problem: id})
		j.Problem = nil
		if action == problem.Later {
			return c.save(j)
		}
		if err := c.dropQuestion(j.ID); err != nil {
			return err
		}
		w := waitOf(j)
		if State(j.State) == Stopped {
			if err := c.log(j.ID, "Resumed by the user."); err != nil {
				return err
			}
			if err := c.goesOn(j); err != nil {
				return err
			}
			if err := c.to(j, Queued); err != nil {
				return err
			}
			w = &Wait{Reason: ReasonDecision, Problem: id, Since: c.now}
		}
		w.Answer, w.SnoozedUntil = action, nil
		setWait(j, w)
		return c.save(j)
	})
	if err != nil {
		return nil, err
	}
	e.Wake()
	return e.Get(ctx, p.Job)
}

// answerable returns an error if a job does not wait for the answer to a problem.
func answerable(j *gen.Job, id int64) error {
	if j.Problem == nil || *j.Problem != id {
		return problem.Over(id)
	}
	w := waitOf(j)
	switch State(j.State) {
	case Stopped:
		return nil
	case Running, Pausing:
		return fault.New(fault.Conflict, "Job %d tries again at this moment. Wait until it knows whether that helps.", j.ID)
	case Waiting:
		switch {
		case w.Reason == ReasonDrive:
			return fault.New(fault.Conflict, "Job %d waits for its drive, which is gone. Nobody knows yet whether the problem is over.", j.ID)
		case w.Problem == id && w.Answer == "" && (w.RetryAt != nil || w.Reason == ReasonDecision && j.HoldsDrive == 1):
			return nil
		}
	}
	return problem.Over(id)
}

// Snooze delays the reminder for what a job waits for. The job goes on waiting,
// keeps its drive, and continues as soon as it can.
func (e *Engine) Snooze(ctx context.Context, id int64, delay time.Duration) (*Job, error) {
	return e.SnoozeSeen(ctx, id, delay, nil)
}

// SnoozeSeen is Snooze for somebody who has seen what the job waits for. See SkipSeen.
func (e *Engine) SnoozeSeen(ctx context.Context, id int64, delay time.Duration, seen *time.Time) (*Job, error) {
	if delay < time.Second || delay > maxSnooze {
		return nil, fault.Invalid("seconds", fmt.Sprintf("must be between 1 and %d.", int(maxSnooze.Seconds())))
	}
	return e.act(ctx, id, snoozing, func(c *change, j *gen.Job) error {
		if err := sameWait(j, seen); err != nil {
			return err
		}
		w := waitOf(j)
		until := c.now.Add(delay)
		w.SnoozedUntil = &until
		setWait(j, w)
		return c.save(j)
	})
}
