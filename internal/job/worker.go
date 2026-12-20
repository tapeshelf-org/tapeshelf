package job

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// worker runs the jobs of one drive, one after the other.
type worker struct {
	*Engine
	serial string
	wake   chan struct{}
	rest   time.Duration // until it looks again, as look has found
	// waiting is the job that began to wait here last. It rests until
	// waitingUntil: if its step cannot use what Look reports, it would otherwise
	// run without a break, because using the drive is an event that wakes the
	// worker.
	waiting      int64
	waitingUntil time.Time
	// trouble is the last error about the drive or about Look, so that the log
	// does not repeat it every few seconds.
	trouble string
}

func (w *worker) work(ctx context.Context) {
	for ctx.Err() == nil {
		// A job that has left the drive makes room for the next one. Otherwise there
		// is nothing to do, or a job waits.
		w.rest = pollInterval
		if !w.turn(ctx) {
			pause(ctx, w.rest, w.wake)
		}
	}
}

// turn gives the drive to a job if there is one for it, and runs the job until it
// ends, stops, waits or is paused. It reports whether to look for the next job at
// once.
func (w *worker) turn(ctx context.Context) bool {
	all := w.drives.List()
	drive, ok := w.drive(all)
	if !ok {
		return false
	}
	id, sights, err := w.look(ctx, drive, all)
	w.report(ctx, err)
	if id == 0 {
		return false
	}
	// The registry wants to know the job before it gives away the drive, and the
	// queue can change until then. So claim chooses once more, in the transaction.
	changed := false
	state := State("")
	err = w.drives.Use(ctx, w.serial, id, func(d tape.Drive) error {
		run, resuming, err := w.claim(ctx, d, id, sights)
		if err != nil {
			return err
		}
		if changed = run == nil; !changed {
			state = w.run(ctx, run, resuming)
		}
		return nil
	})
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.DriveBusy {
		return false // a person ejects the tape
	}
	if err != nil {
		w.report(ctx, err)
		return false
	}
	if state == Waiting {
		w.waiting, w.waitingUntil = id, time.Now().Add(pollInterval)
	}
	if state.Finished() {
		// Before the next job, which may need the space.
		w.cleanUp(ctx)
	}
	return changed || state.Finished() || state == Stopped || state == Queued
}

// drive returns that of the worker.
func (w *worker) drive(list []drives.Drive) (drives.Drive, bool) {
	i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == w.serial })
	if i < 0 {
		return drives.Drive{}, false
	}
	return list[i], true
}

// report logs an error unless it is the same as the last time.
func (w *worker) report(ctx context.Context, err error) {
	text := ""
	if err != nil {
		text, _, _ = strings.Cut(err.Error(), "\n") // without the stack of a panic
	}
	if err != nil && text != w.trouble && ctx.Err() == nil {
		w.log.WarnContext(ctx, "a drive cannot look for its next job", "drive", w.serial, "err", err)
	}
	w.trouble = text
}

// look asks the kinds about the waiting jobs that matter, and returns the job that
// the drive should run, or 0 if there is none or the drive cannot be used now. No
// transaction is open meanwhile, so claim decides again with the sights. A job
// whose kind returns an error goes on waiting; then look returns the error, too.
func (w *worker) look(ctx context.Context, drive drives.Drive, all []drives.Drive) (int64, map[int64]Sight, error) {
	jobs, err := unfinishedJobs(ctx, w.store.Read())
	if err != nil {
		return 0, nil, err
	}
	w.rest = restFor(jobs)
	fleet, err := fleetOf(ctx, w.store.Read(), all)
	if err != nil {
		return 0, nil, err
	}
	// A drive that is switched off is no trouble if no job could use it.
	if take, _ := fleet.next(jobs, w.serial, func(*gen.Job) Sight { return Right }); take == nil {
		return 0, nil, nil
	}
	status, err := w.drives.Status(w.serial)
	if errors.Is(err, tape.ErrBusy) {
		return 0, nil, nil // an event follows when it is free
	}
	if err != nil {
		return 0, nil, err
	}
	sights := map[int64]Sight{}
	var failed error
	take, _ := fleet.next(jobs, w.serial, func(j *gen.Job) Sight {
		sight, err := w.lookAt(ctx, j, drive.DriveInfo, status)
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("job %d cannot look whether it can go on: %w", j.ID, err))
			sight = NotYet
		}
		sights[j.ID] = sight
		return sight
	})
	if take == nil {
		return 0, nil, failed
	}
	return take.ID, sights, failed
}

func (w *worker) lookAt(ctx context.Context, j *gen.Job, info tape.DriveInfo, status tape.Status) (Sight, error) {
	if j.ID == w.waiting && time.Now().Before(w.waitingUntil) {
		return NotYet, nil
	}
	switch wait := waitOf(j); {
	case wait.Reason == ReasonDrive:
		return Right, nil // it has answered
	case wait.RetryAt == nil:
	case wait.Answer != "" || !time.Now().Before(*wait.RetryAt):
		return Right, nil
	default:
		return NotYet, nil
	}
	kind := w.kinds[j.Kind]
	if kind == nil {
		return Right, nil // the run fails with a message
	}
	return guard(func() (Sight, error) { return kind.Look(ctx, recordOf(j), info, status) })
}

// claim stores that a job runs on the drive, before its kind is called. The
// result is nil if the job id is no longer the next one. resuming means that the
// last call of the kind did not return.
func (w *worker) claim(ctx context.Context, drive tape.Drive, id int64, sights map[int64]Sight) (run *Run, resuming bool, err error) {
	err = w.change(ctx, func(c *change) error {
		run = nil
		// The role may have changed, too.
		all := w.drives.List()
		current, ok := w.drive(all)
		if !ok {
			return nil
		}
		fleet, err := fleetOf(ctx, c.q, all)
		if err != nil {
			return err
		}
		j, giveBack := fleet.next(c.jobs, w.serial, func(j *gen.Job) Sight { return sights[j.ID] })
		if j == nil || j.ID != id {
			return nil
		}
		if giveBack != nil {
			if err := c.log(giveBack.ID, "Job %d goes first, because its tape was inserted.", j.ID); err != nil {
				return err
			}
			giveBack.HoldsDrive = 0
			if err := c.to(giveBack, Queued); err != nil {
				return err
			}
		}

		if j.StartedAt == nil {
			now := c.now.Unix()
			j.StartedAt = &now
			if err := c.log(j.ID, "Started on drive %s.", w.serial); err != nil {
				return err
			}
		} else if j.Drive != w.serial {
			if err := c.log(j.ID, "Goes on in drive %s.", w.serial); err != nil {
				return err
			}
		}
		if j.HoldsDrive == 0 || j.Drive != w.serial {
			j.DriveRole = string(current.Role)
		}
		resuming = j.Interrupted == 1
		waited := waitOf(j)
		// A job that tries again by itself keeps its problem until it knows more, also if the
		// drive or the server was gone in the middle of that.
		retrying := j.Problem != nil && waited != nil && waited.Answer == "" && (waited.RetryAt != nil || waited.Reason == ReasonDrive)
		skipped := retrying && j.HoldsDrive == 0
		if !retrying {
			j.Problem = nil
		}
		j.Drive, j.HoldsDrive, j.Interrupted = w.serial, 1, 1
		if err := c.to(j, Running); err != nil {
			return err
		}
		step, _, err := c.currentStep(j.ID)
		if err != nil {
			return err
		}
		if err := c.setStep(step, StepRunning); err != nil {
			return err
		}
		run = w.newRun(ctx, j, step, drive)
		run.Wait, run.retrying, run.skipped = waited, retrying, skipped
		if waited != nil && waited.Outage != nil {
			run.outage = *waited.Outage
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return run, resuming, nil
}

// run calls the kind until the job leaves the state Running, and returns the new
// state. It is empty if the server stops before the state is stored.
func (w *worker) run(ctx context.Context, run *Run, resuming bool) State {
	stepCtx, cancel := context.WithCancelCause(ctx)
	w.mu.Lock()
	w.runs[run.ID] = run
	w.mu.Unlock()
	watching := make(chan struct{})
	go func() { defer close(watching); run.watch(stepCtx, cancel) }()
	defer func() {
		cancel(nil)
		<-watching
		w.mu.Lock()
		// Another drive may have taken the job already.
		if w.runs[run.ID] == run {
			delete(w.runs, run.ID)
		}
		w.mu.Unlock()
	}()

	kind := w.kinds[run.kind]
	for {
		out, err := w.call(stepCtx, kind, run, resuming)
		state, ok := w.settle(ctx, run, resuming, out, err)
		if !ok || state != Running || ctx.Err() != nil {
			return state
		}
		// Resume has not finished if it was only asked for a pause that the user
		// has taken back.
		resuming = resuming && out.how == paused
	}
}

func (w *worker) call(ctx context.Context, kind Kind, run *Run, resuming bool) (Outcome, error) {
	if kind == nil {
		return Outcome{}, fault.New(fault.BadRequest, "This version of tapeshelf does not know jobs of the kind %s.", run.kind)
	}
	f := kind.Step
	if resuming {
		f = kind.Resume
	}
	out, err := guard(func() (Outcome, error) { return f(ctx, run) })
	if err == nil {
		run.mu.Lock()
		asked := run.asked
		run.mu.Unlock()
		err = out.check(resuming, asked)
	}
	if errors.Is(err, tape.ErrDriveGone) {
		// Somebody will switch it on again. A night of writing must not be lost.
		w.log.WarnContext(ctx, "the drive was gone during a job, which waits for it", "job", run.ID, "drive", w.serial, "err", err)
		outage := run.gone()
		out, err = WaitFor(Wait{Reason: ReasonDrive, Outage: &outage}), nil
		if outage.Times >= maxOutages {
			out = Stop(fmt.Sprintf("The drive was gone %d times at the same place of the job, and came back each time. Nothing that counts is lost. "+
				"Look at the cable and the power of the drive, and at the log of the server. Then continue with the job.", outage.Times), 0).
				Opening(problem.New{Kind: problem.DriveGone, Drive: w.serial, Facts: problem.GoneFacts{Times: outage.Times}})
		}
		out.interrupted = true
	}
	return out, err
}

// settle stores how a call has ended and what follows. ok is false when nothing
// was stored: the server stops, and the next process calls Resume.
//
// If the database fails, for example because the disk is full, nothing may go on
// before the result is stored. So it tries again until it works or the server
// stops.
func (w *worker) settle(ctx context.Context, run *Run, resuming bool, out Outcome, err error) (state State, ok bool) {
	how := out.how
	if err != nil {
		how = failed
	}
	for {
		var step *gen.JobStep
		left := false
		storeErr := w.change(run.ctx, func(c *change) error {
			j, err2 := c.find(run.ID)
			if err2 != nil {
				return err2
			}
			// The error may only say that the step was interrupted.
			if left = how == failed && ctx.Err() != nil && j.Cancelling == 0; left {
				return run.storeProgress(c.ctx, c.q)
			}
			state, step, err2 = w.settleIn(c, j, run, resuming, how, out, err)
			return err2
		})
		if storeErr == nil {
			if left {
				w.log.InfoContext(ctx, "a job was interrupted and continues after the next start", "job", run.ID, "reason", err)
				return "", false
			}
			if err != nil {
				w.logError(ctx, run, state, err)
			}
			run.begin(step)
			return state, true
		}
		w.log.ErrorContext(ctx, "cannot store how a step has ended", "job", run.ID, "err", storeErr)
		if !pause(ctx, pollInterval, nil) {
			return "", false
		}
	}
}

func (w *worker) logError(ctx context.Context, run *Run, state State, err error) {
	if state == Cancelled && errors.Is(err, context.Canceled) {
		return // the answer to the request
	}
	w.log.ErrorContext(ctx, "a step returned an error", "job", run.ID, "kind", run.kind, "step", run.Step(), "job_state", string(state), "err", err)
}

// settleIn is settle inside the transaction. It returns the step that runs next,
// or the one that has ended.
func (w *worker) settleIn(c *change, j *gen.Job, run *Run, resuming bool, how ending, out Outcome, err error) (State, *gen.JobStep, error) {
	if err := run.storeProgress(c.ctx, c.q); err != nil {
		return "", nil, err
	}
	step, last, err2 := c.currentStep(j.ID)
	if err2 != nil {
		return "", nil, err2
	}
	if how == ended && len(out.steps) > 0 {
		if err := c.addSteps(j.ID, step.N, out.steps); err != nil {
			return "", nil, err
		}
		last = false
	}
	before, err2 := c.openProblem(j)
	if err2 != nil {
		return "", nil, err2
	}
	// Whether this is the problem with which the job has tried again.
	same := before != nil && out.opens != nil && before.Kind == out.opens.Kind
	if r := out.retry; how == waits && r != nil {
		out.message = r.Waiting
		if same && c.now.Sub(before.OpenedAt) >= r.For {
			how, out.message = stopped, r.GivenUp
		}
	}
	state, stepState := after(State(j.State), j.Cancelling == 1, how, last)
	if how == ended && state == Running || state == Waiting && out.wait.Reason.forTape() && out.opens == nil {
		fleet, err := fleetOf(c.ctx, c.q, w.drives.List())
		if err != nil {
			return "", nil, err
		}
		if fleet.mustLeave(j) {
			state = Queued // at its old place, and the step asks for the tape in the other drive
		}
	}

	if out.warning {
		step.Detail, step.Warning = cut(out.message), 1
		if err := c.log(j.ID, "Warning: %s", step.Detail); err != nil {
			return "", nil, err
		}
	}
	line := ""
	switch state {
	case Failed:
		step.Detail = w.explainFailure(j.ID, err)
		line = "Failed: " + step.Detail
	case Stopped:
		step.Detail = cut(out.message)
		line = "Stopped: " + step.Detail
	case Waiting:
		line = "Waiting: " + waitLines[out.wait.Reason]
		if out.retry != nil {
			step.Detail = cut(out.message)
		}
		if same {
			line = "" // the log has it already
		}
	case Queued:
		line = fmt.Sprintf("Drive %s cannot do what comes next, so another one goes on.", w.serial)
		if how == waits {
			step.Detail = ""
		}
	case Paused:
		line = "Paused."
		if how == waits {
			step.Detail = "" // nobody has to do it now
		}
	case Done:
		line = "Done."
	case Cancelled:
		line = "The job has ended."
		if stepState == StepCancelled && (how != failed || !run.explained()) {
			step.Detail = "" // it says what the job did, or what it asks for
		}
	}
	if err := c.setStep(step, stepState); err != nil {
		return "", nil, err
	}
	if line != "" {
		if err := c.log(j.ID, "%s", line); err != nil {
			return "", nil, err
		}
	}

	if state == Running {
		// The job stays interrupted, because the next call follows at once.
		if how == ended {
			if step, _, err2 = c.currentStep(j.ID); err2 != nil {
				return "", nil, err2
			}
			if err := c.setStep(step, StepRunning); err != nil {
				return "", nil, err
			}
			if j.Problem != nil {
				return state, step, c.solved(j)
			}
			c.updated = append(c.updated, j.ID)
		}
		return state, step, nil
	}

	c.leaving = run.progress
	// Until Resume has brought the checkpoint up to date, it is called again. After
	// a step that has returned, the checkpoint is right.
	if !out.interrupted && (!resuming || how == ended || how == goesOn) {
		j.Interrupted = 0
	}
	if state == Queued {
		j.HoldsDrive = 0
		setWait(j, &Wait{Reason: ReasonDrive, Since: c.now}) // for this moment only
		if err := c.to(j, Waiting); err != nil {
			return "", nil, err
		}
	}
	if state == Waiting {
		wait := out.wait
		wait.Since, wait.SnoozedUntil = c.now, nil
		if wait.Aside {
			j.HoldsDrive = 0
		}
		if out.retry != nil {
			wait.RetryAt = new(c.now.Add(out.retry.Every))
			if run.skipped {
				j.HoldsDrive = 0 // the others did not have to wait for it before
			}
		}
		if same && run.Wait != nil {
			wait.Since, wait.SnoozedUntil = before.OpenedAt, run.Wait.SnoozedUntil
		}
		setWait(j, &wait)
	}
	if state == Waiting || state == Stopped {
		if err := c.setProblem(j, out, step.Detail, same); err != nil {
			return "", nil, err
		}
	}
	return state, step, c.to(j, state)
}

// openProblem returns the open problem of a job that runs, or nil. It has one only if it
// tries again by itself.
func (c *change) openProblem(j *gen.Job) (*problem.Problem, error) {
	if j.Problem == nil {
		return nil, nil
	}
	return problem.Get(c.ctx, c.q, *j.Problem)
}

// setProblem gives a job that waits or stops its problem, or takes the last one away. says is
// what the step says, and same means that the one that is open goes on.
func (c *change) setProblem(j *gen.Job, out Outcome, says string, same bool) error {
	switch {
	case out.opens != nil:
		p := *out.opens
		p.Message = cmp.Or(p.Message, says)
		if same {
			if err := problem.Update(c.ctx, c.q, *j.Problem, p); err != nil {
				return err
			}
			break
		}
		id, err := problem.Open(c.ctx, c.q, j.ID, p, c.now)
		if err != nil {
			return err
		}
		j.Problem = &id
		c.events = append(c.events, events.ProblemOpened{Problem: id})
	case out.problem != 0:
		j.Problem = &out.problem
	case out.wait.Reason != ReasonDrive: // the drive was gone before anybody knew more
		j.Problem = nil
	}
	if w := waitOf(j); w != nil && out.opens != nil {
		w.Problem = *j.Problem
		setWait(j, w)
	}
	return nil
}

// waitLines are for the log of the job.
var waitLines = map[Reason]string{
	ReasonTape: "for a tape.", ReasonBlankTape: "for a blank tape.", ReasonDrive: "for the drive.",
	ReasonSource: "for the source.", ReasonCleaning: "for a cleaning cartridge.", ReasonDecision: "for a decision.",
}

// begin prepares the run for the next call.
func (r *Run) begin(step *gen.JobStep) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if step.N != r.step.N {
		r.detail, r.rate = step.Detail, step.Rate
	}
	r.step = *step
	r.pausing, r.asked = false, false
	r.Wait = nil
}
