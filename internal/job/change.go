package job

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	// maxLogLines is how many lines the log of a job keeps. History stays for
	// years in a catalog that is copied to every tape.
	maxLogLines = 500
	// maxLogText is the length of a line in bytes.
	maxLogText = 500
)

// change is one write transaction. Every change of a job goes through one.
type change struct {
	ctx  context.Context
	q    *gen.Queries
	now  time.Time
	jobs []*gen.Job // all unfinished jobs, in their order at the beginning
	// kinds is nil where no job can end.
	kinds map[string]Kind
	// committed is called after the transaction.
	committed []func()

	updated []int64        // the jobs for which JobUpdated is published
	events  []events.Event // about problems
	// leaving is the progress of a run that ends with this change.
	leaving *events.Progress
}

// change commits what f does and then publishes the events. f may be called more
// than once by a caller that repeats a change, so it must not keep anything from
// an earlier call.
func (e *Engine) change(ctx context.Context, f func(*change) error) error {
	var c *change
	reordered := false
	err := e.store.WriteTx(ctx, func(q *gen.Queries) error {
		jobs, err := unfinishedJobs(ctx, q)
		if err != nil {
			return err
		}
		c = &change{ctx: ctx, q: q, now: time.Now(), jobs: jobs, kinds: e.kinds}
		before := arrangement(jobs)
		if err := f(c); err != nil {
			return err
		}
		if jobs, err = unfinishedJobs(ctx, q); err != nil {
			return err
		}
		reordered = !slices.Equal(before, arrangement(jobs))
		return nil
	})
	if err != nil {
		return err
	}

	for _, f := range c.committed {
		f()
	}
	for _, event := range c.events {
		e.bus.Publish(event)
	}
	for _, id := range c.updated {
		// Done keeps a progress event from coming after this one.
		if c.leaving != nil {
			c.leaving.Done(events.JobUpdated{Job: id})
			c.leaving = nil
			continue
		}
		e.bus.Publish(events.JobUpdated{Job: id})
	}
	if reordered {
		e.bus.Publish(events.QueueChanged{})
	}
	return nil
}

// arrangement returns what QueueChanged is about: the order of the jobs and their
// positions.
func arrangement(jobs []*gen.Job) [][2]int64 {
	position := positions(jobs)
	var all [][2]int64
	for _, j := range jobs {
		all = append(all, [2]int64{j.ID, int64(position[j.ID])})
	}
	return all
}

// find returns a job, also a finished one. Change it only through c.
func (c *change) find(id int64) (*gen.Job, error) {
	for _, j := range c.jobs {
		if j.ID == id {
			return j, nil
		}
	}
	return findJob(c.ctx, c.q, id)
}

// to changes the state of a job and stores the whole row. It is the only place
// where a state changes.
func (c *change) to(j *gen.Job, state State) error {
	if !State(j.State).canBecome(state) {
		return fmt.Errorf("job %d cannot go from %s to %s", j.ID, j.State, state)
	}
	from := State(j.State)
	j.State = string(state)
	if state != Waiting {
		// Nobody has to do it any more, so nothing may ask for it.
		if w := waitOf(j); from == Waiting || w != nil && w.Reason == ReasonDecision {
			if err := c.dropQuestion(j.ID); err != nil {
				return err
			}
		}
		j.Wait = nil
	}
	if state == Queued || state == Paused || state.Finished() {
		j.Problem = nil
	}
	if err := c.closeProblems(j); err != nil {
		return err
	}
	if state == Stopped || state.Finished() {
		j.HoldsDrive = 0
	}
	if state.Finished() {
		now := c.now.Unix()
		j.FinishedAt = &now
		j.Interrupted, j.Cancelling = 0, 0
		// A job that never started has nothing to clean up.
		if j.StartedAt != nil {
			j.Cleanup = 1
		}
		if err := c.ended(j, from); err != nil {
			return err
		}
	}
	return c.save(j)
}

// closeProblems ends every problem of a job for which it does not wait any more. So a late
// answer never reaches a job that does something else by now.
func (c *change) closeProblems(j *gen.Job) error {
	keep := int64(0)
	if j.Problem != nil {
		keep = *j.Problem
	}
	closed, err := problem.CloseOfJob(c.ctx, c.q, j.ID, keep, c.now)
	for _, id := range closed {
		c.events = append(c.events, events.ProblemResolved{Problem: id})
	}
	return err
}

// solved closes the problem of a job that runs and has tried again by itself.
func (c *change) solved(j *gen.Job) error {
	j.Problem = nil
	if err := c.closeProblems(j); err != nil {
		return err
	}
	return c.save(j)
}

// ended gives up what is kept for a job, also by its kind. from is the state that it had.
func (c *change) ended(j *gen.Job, from State) error {
	if err := c.q.DeleteJobItems(c.ctx, j.ID); err != nil {
		return fmt.Errorf("delete the items of job %d: %w", j.ID, err)
	}
	ender, ok := c.kinds[j.Kind].(Ender)
	if !ok {
		return nil
	}
	ended := recordOf(j)
	if !ended.State.Finished() {
		ended.State = Cancelled // it leaves the queue
	}
	if from == Scheduled {
		ended.Scheduled = timeOf(j.ScheduledAt)
	}
	committed, err := ender.Ended(c.ctx, c.q, ended)
	if err != nil {
		return fmt.Errorf("end job %d: %w", j.ID, err)
	}
	c.after(committed)
	return nil
}

// after calls f when the transaction is committed, unless f is nil.
func (c *change) after(f func()) {
	if f != nil {
		c.committed = append(c.committed, f)
	}
}

// save stores the changed fields of a job, except for its state, which to
// changes.
func (c *change) save(j *gen.Job) error {
	if j.HoldsDrive == 0 {
		j.SecondDrive = "" // a job has both drives or none
	}
	err := c.q.UpdateJob(c.ctx, gen.UpdateJobParams{
		State: j.State, Wait: j.Wait, Rank: j.Rank, Drive: j.Drive, HoldsDrive: j.HoldsDrive, DriveRole: j.DriveRole,
		Interrupted: j.Interrupted, Cancelling: j.Cancelling, Cleanup: j.Cleanup, Problem: j.Problem,
		StartedAt: j.StartedAt, FinishedAt: j.FinishedAt, Pair: j.Pair, SecondDrive: j.SecondDrive, OnlyDrive: j.OnlyDrive, ID: j.ID,
	})
	if err != nil {
		return fmt.Errorf("store job %d: %w", j.ID, err)
	}
	if !slices.Contains(c.updated, j.ID) {
		c.updated = append(c.updated, j.ID)
	}
	return nil
}

// front and end return the rank of a new first or last job.
func (c *change) front() int64 {
	var rank int64
	for _, j := range c.jobs {
		rank = min(rank, j.Rank)
	}
	return rank - 1
}

// goesOn puts a job with which the user goes on before the queue. Only a cleaning stays before
// it: whoever cleans the drive first and then answers the problem of the job wants that order.
func (c *change) goesOn(j *gen.Job) error {
	j.Rank = c.front()
	for _, other := range slices.Backward(c.jobs) {
		if State(other.State) != Queued || other.ID == j.ID {
			continue
		}
		step, _, err := c.currentStep(other.ID)
		if err != nil {
			return err
		}
		if step.Name == StepClean {
			other.Rank = c.front()
			if err := c.save(other); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *change) end() int64 {
	var rank int64
	for _, j := range c.jobs {
		rank = max(rank, j.Rank)
	}
	return rank + 1
}

// currentStep returns the first step that is not done, and whether it is the
// last one.
func (c *change) currentStep(job int64) (step *gen.JobStep, last bool, err error) {
	steps, err := c.q.ListJobSteps(c.ctx, []int64{job})
	if err != nil {
		return nil, false, fmt.Errorf("list the steps of job %d: %w", job, err)
	}
	for i := range steps {
		if StepState(steps[i].State) != StepDone {
			return &steps[i], i == len(steps)-1, nil
		}
	}
	return nil, false, fmt.Errorf("job %d has no step left", job)
}

func (c *change) setStep(s *gen.JobStep, state StepState) error {
	now := c.now.Unix()
	s.State = string(state)
	switch state {
	case StepRunning:
		if s.StartedAt == nil {
			s.StartedAt = &now
		}
	case StepDone, StepCancelled, StepFailed:
		s.FinishedAt = &now
	}
	err := c.q.UpdateJobStep(c.ctx, gen.UpdateJobStepParams{
		State: s.State, Detail: s.Detail, Warning: s.Warning, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt, Job: s.Job, N: s.N,
	})
	if err != nil {
		return fmt.Errorf("store a step of job %d: %w", s.Job, err)
	}
	return nil
}

func (c *change) addSteps(job, after int64, names []string) error {
	if err := c.q.DeleteJobStepsAfter(c.ctx, gen.DeleteJobStepsAfterParams{Job: job, N: after}); err != nil {
		return fmt.Errorf("replace the steps of job %d: %w", job, err)
	}
	for i, name := range names {
		err := c.q.AddJobStep(c.ctx, gen.AddJobStepParams{Job: job, N: after + int64(i) + 1, Name: name, State: string(StepPending)})
		if err != nil {
			return fmt.Errorf("add a step to job %d: %w", job, err)
		}
	}
	return nil
}

// log adds a line to the log of a job.
func (c *change) log(job int64, format string, args ...any) error {
	err := c.q.AddJobLogLine(c.ctx, gen.AddJobLogLineParams{Job: job, At: c.now.Unix(), Text: cut(fmt.Sprintf(format, args...))})
	if err == nil {
		err = c.q.TrimJobLog(c.ctx, gen.TrimJobLogParams{Job: job, Keep: maxLogLines})
	}
	if err != nil {
		return fmt.Errorf("write the log of job %d: %w", job, err)
	}
	return nil
}

// cut shortens a text to maxLogText bytes without cutting a character in half.
func cut(text string) string {
	if len(text) <= maxLogText {
		return text
	}
	end := maxLogText - len("…")
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}
