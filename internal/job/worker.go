package job

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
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
	next, seen, err := w.look(ctx, drive, all)
	w.report(ctx, err)
	if next.take == nil {
		return false
	}
	id := next.take.ID
	// The registry wants to know the job before it gives away the drive, and the
	// queue can change until then. So claim chooses once more, in the transaction.
	changed := false
	state := State("")
	var second *held
	if next.second != "" {
		second, err = w.hold(ctx, next.second, id)
		defer second.giveBack()
	}
	use := func(d tape.Drive) error {
		run, resuming, err := w.claim(ctx, d, second, next, seen)
		if err != nil {
			return err
		}
		if changed = run == nil; !changed {
			w.looksAnew(id)
			state = w.run(ctx, run, resuming)
		}
		return nil
	}
	if err == nil {
		err = w.drives.Use(ctx, w.serial, id, use)
	}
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
	second.giveBack() // before others look for their next job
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

// sights are the answers of the kinds about waiting jobs, and about those of two drives.
type sights struct {
	at time.Time
	// look and alone are by the number of the job, and both also by the drive that reads.
	look  map[int64]Sight
	both  map[seenBoth]Sight
	alone map[int64]bool
}

type seenBoth struct {
	job   int64
	reads string
}

// eyes decides with the answers that are there. What nobody has asked counts as not yet.
func (s *sights) eyes() eyes {
	return eyes{
		now:   s.at,
		look:  func(j *gen.Job) Sight { return s.look[j.ID] },
		both:  func(j *gen.Job, reads string) Sight { return s.both[seenBoth{j.ID, reads}] },
		alone: func(j *gen.Job) bool { return s.alone[j.ID] },
	}
}

// look asks the kinds about the waiting jobs that matter, and returns the job that
// the drive should run, or none if there is none or the drive cannot be used now. No
// transaction is open meanwhile, so claim decides again with the sights. A job
// whose kind returns an error goes on waiting; then look returns the error, too.
func (w *worker) look(ctx context.Context, drive drives.Drive, all []drives.Drive) (decision, *sights, error) {
	jobs, err := unfinishedJobs(ctx, w.store.Read())
	if err != nil {
		return decision{}, nil, err
	}
	w.rest = restFor(jobs)
	w.lookForEmpty(jobs)
	fleet, err := w.fleet(ctx, w.store.Read(), all)
	if err != nil {
		return decision{}, nil, err
	}
	now := time.Now()
	// A drive that is switched off is no trouble if no job could use it.
	any := fleet.decide(jobs, w.serial, eyes{
		now:   now,
		look:  func(*gen.Job) Sight { return Right },
		both:  func(*gen.Job, string) Sight { return Right },
		alone: func(*gen.Job) bool { return true },
	})
	if any.take == nil {
		return decision{}, nil, nil
	}
	status, err := w.drives.Status(w.serial)
	if errors.Is(err, tape.ErrBusy) {
		return decision{}, nil, nil // an event follows when it is free
	}
	if err != nil {
		return decision{}, nil, err
	}
	seen := &sights{at: now, look: map[int64]Sight{}, both: map[seenBoth]Sight{}, alone: map[int64]bool{}}
	var failed error
	failure := func(j *gen.Job, err error) {
		failed = errors.Join(failed, fmt.Errorf("job %d cannot look whether it can go on: %w", j.ID, err))
	}
	next := fleet.decide(jobs, w.serial, eyes{
		now: now,
		look: func(j *gen.Job) Sight {
			sight, err := w.lookAt(ctx, j, drive.DriveInfo, status)
			if err != nil {
				failure(j, err)
				sight = NotYet
			}
			seen.look[j.ID] = sight
			return sight
		},
		both: func(j *gen.Job, reads string) Sight {
			sight, err := w.lookAtBoth(ctx, j, InDrive{drive.DriveInfo, status}, fleet.find(reads).DriveInfo)
			if err != nil {
				failure(j, err)
				sight = NotYet
			}
			seen.both[seenBoth{j.ID, reads}] = sight
			return sight
		},
		alone: func(j *gen.Job) bool {
			alone, err := w.mayGoAlone(ctx, j)
			if err != nil {
				failure(j, err)
			}
			seen.alone[j.ID] = alone
			return alone
		},
	})
	return next, seen, failed
}

// lookAtBoth asks the kind of a job that waits for tapes in this drive and in one that reads.
func (w *worker) lookAtBoth(ctx context.Context, j *gen.Job, writes InDrive, reads tape.DriveInfo) (Sight, error) {
	if w.rests(j) {
		return NotYet, nil
	}
	status, err := w.drives.Status(reads.Serial)
	if errors.Is(err, tape.ErrBusy) || errors.Is(err, tape.ErrDriveGone) {
		return NotYet, nil
	}
	pairer, ok := w.kinds[j.Kind].(Pairer)
	if err != nil || !ok {
		return NotYet, err
	}
	if w.ignores(j, writes.Info.Serial, writes.Status) || w.ignores(j, reads.Serial, status) {
		return NotYet, nil // the tape that the job has left in one of the drives, see Another
	}
	return guard(func() (Sight, error) {
		return pairer.LookAtBoth(ctx, recordOf(j), writes, InDrive{reads, status})
	})
}

func (w *worker) mayGoAlone(ctx context.Context, j *gen.Job) (bool, error) {
	pairer, ok := w.kinds[j.Kind].(Pairer)
	if !ok {
		return false, nil
	}
	return guard(func() (bool, error) { return pairer.Alone(ctx, recordOf(j)) })
}

// rests reports whether a job has only just begun to wait here.
func (w *worker) rests(j *gen.Job) bool {
	return j.ID == w.waiting && time.Now().Before(w.waitingUntil)
}

func (w *worker) lookAt(ctx context.Context, j *gen.Job, info tape.DriveInfo, status tape.Status) (Sight, error) {
	if w.rests(j) {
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
	if w.ignores(j, info.Serial, status) {
		return NotYet, nil // the tape that the job has left in the drive, see Another
	}
	kind := w.kinds[j.Kind]
	if kind == nil {
		return Right, nil // the run fails with a message
	}
	return guard(func() (Sight, error) { return kind.Look(ctx, recordOf(j), info, status) })
}

// claim stores that a job runs on the drive, before its kind is called. The
// result is nil if next is not what the drive has to do any more. resuming means that the
// last call of the kind did not return. second is the drive that reads for the job, or nil.
func (w *worker) claim(ctx context.Context, drive tape.Drive, second *held, next decision, seen *sights) (run *Run, resuming bool, err error) {
	err = w.change(ctx, func(c *change) error {
		run = nil
		// The role may have changed, too.
		all := w.drives.List()
		current, ok := w.drive(all)
		if !ok {
			return nil
		}
		fleet, err := w.fleet(ctx, c.q, all)
		if err != nil {
			return err
		}
		now := fleet.decide(c.jobs, w.serial, seen.eyes())
		j := now.take
		if j == nil || j.ID != next.take.ID || now.second != next.second {
			return nil
		}
		for _, giveBack := range now.giveBack {
			if err := c.log(giveBack.ID, "Job %d goes first, because its tape was inserted.", j.ID); err != nil {
				return err
			}
			giveBack.HoldsDrive = 0
			if err := c.to(giveBack, Queued); err != nil {
				return err
			}
		}

		where := ""
		if j.StartedAt == nil {
			now := c.now.Unix()
			j.StartedAt = &now
			where = "Started on drive " + w.serial
		} else if j.Drive != w.serial || now.second != "" && j.SecondDrive != now.second {
			where = "Goes on in drive " + w.serial
		}
		if where != "" && now.second != "" {
			where += ", and " + now.second + " reads for it"
		}
		if where != "" {
			if err := c.log(j.ID, "%s.", where); err != nil {
				return err
			}
		}
		if p := pairOf(j); p != nil && now.second == "" {
			if j.Pair = nil; p.AloneIn == w.serial {
				j.OnlyDrive = p.AloneIn
			}
		}
		if j.HoldsDrive == 0 || j.Drive != w.serial || !fleet.begun(j) {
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
		j.Drive, j.HoldsDrive, j.SecondDrive, j.Interrupted = w.serial, 1, now.second, 1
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
		if err := w.present(c, j); err != nil {
			return err
		}
		run = w.newRun(ctx, j, step, drive)
		run.second, run.pair = second, pairOf(j)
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
	stepCtx, cancel := context.WithCancelCause(context.WithValue(ctx, serverKey{}, ctx))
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

const inUse = "Another program uses the drive, for example tapeshelf lab or a second tapeshelf. The job goes on by itself when the drive is free."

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
	if errors.Is(err, tape.ErrInUse) {
		// It will be done with the drive at some time. The drive has already waited for a while, so
		// this is no busy loop, and it does not count as an outage.
		wait := Wait{Reason: ReasonDrive}
		if _, second := errors.AsType[SecondGone](err); second && run.second != nil {
			wait.Drive = run.second.drive.Info().Serial
		}
		w.log.WarnContext(ctx, "another program uses the drive that a job needs; the job waits for it", "job", run.ID, "drive", cmp.Or(wait.Drive, w.serial), "err", err)
		run.Detail(inUse)
		out = WaitFor(wait)
		out.interrupted = true
		return out, nil
	}
	if errors.Is(err, tape.ErrDriveGone) {
		serial, wait := w.serial, Wait{Reason: ReasonDrive}
		if _, second := errors.AsType[SecondGone](err); second && run.second != nil {
			serial = run.second.drive.Info().Serial
			wait.Drive = serial
		}
		// Somebody will switch it on again. A night of writing must not be lost.
		ended, what := errors.Is(err, tape.ErrProgramEnded), "the drive was gone during a job, which waits for it"
		if ended {
			what = "LTFS ended during a job, which looks at the tape again"
		}
		w.log.WarnContext(ctx, what, "job", run.ID, "drive", serial, "err", err)
		outage := run.gone(ended)
		wait.Outage = &outage
		out, err = WaitFor(wait), nil
		if outage.Times >= maxOutages {
			out = Stop(outage.message(), 0).
				Opening(problem.New{Kind: problem.DriveGone, Drive: serial, Facts: problem.GoneFacts{Times: outage.Times, Ended: outage.Ended}})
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
		var present *string
		left, second := false, ""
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
			second, present = j.SecondDrive, j.PresentTapes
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
			if second == "" {
				run.second.giveBack()
				run.second = nil
			}
			if present != nil {
				run.present = *present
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
		after := step.N
		if out.instead {
			after--
		}
		if err := c.addSteps(j.ID, after, out.steps); err != nil {
			return "", nil, err
		}
		if out.instead {
			if step, _, err2 = c.currentStep(j.ID); err2 != nil {
				return "", nil, err2
			}
		}
		last = false
	}
	released := j.SecondDrive != "" && j.Pair == nil
	if released {
		j.SecondDrive = ""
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
	if out.instead && stepState == StepDone {
		stepState = StepRunning // it is another one, and only begins
	}
	nobody := false
	if how == ended && state == Running || state == Waiting && out.wait.Reason.forTape() && out.opens == nil {
		fleet, err := w.fleet(c.ctx, c.q, w.drives.List())
		if err != nil {
			return "", nil, err
		}
		leaves := false
		if own := fleet.find(w.serial); own != nil && !own.Role.Allows(drives.Copies) && j.SecondDrive == "" {
			if leaves, _, err = c.chooseAgain(fleet, j); err != nil {
				return "", nil, err
			}
		}
		if leaves || fleet.mustLeave(j) {
			state = Queued // at its old place, and the step asks for the tape in the other drive
			nobody = fleet.nobody(j)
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
		if out.wait.Also != nil {
			line = "Waiting: for the tapes in both drives."
		}
		if out.retry != nil {
			step.Detail = cut(out.message)
		}
		if same {
			line = "" // the log has it already
		}
	case Queued:
		line = fmt.Sprintf("Drive %s cannot do what comes next, so another one goes on.", w.serial)
		if nobody {
			line = fmt.Sprintf("Drive %s may not do what comes next, and no other one can. The job waits until the roles change.", w.serial)
		}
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
	if how != failed {
		if err := w.present(c, j); err != nil {
			return "", nil, err
		}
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
			if released {
				return state, step, c.save(j)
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

// present stores which tapes a job uses from now on, if its kind is a Presenter.
func (w *worker) present(c *change, j *gen.Job) error {
	kind, ok := w.kinds[j.Kind].(Presenter)
	if !ok {
		return nil
	}
	tapes, err := guard(func() ([]string, error) { return kind.Present(recordOf(j), tapesOf(j), j.Pair != nil) })
	if err != nil {
		// It is only for the pages. If the checkpoint is broken, the step says so.
		w.log.ErrorContext(c.ctx, "cannot say which tapes a job uses", "job", j.ID, "err", err)
		return nil
	}
	now := encode(append([]string{}, tapes...))
	if j.PresentTapes != nil && *j.PresentTapes == now {
		return nil
	}
	if err := c.q.SetJobPresentTapes(c.ctx, gen.SetJobPresentTapesParams{PresentTapes: &now, ID: j.ID}); err != nil {
		return fmt.Errorf("store the present tapes of job %d: %w", j.ID, err)
	}
	j.PresentTapes = &now
	if !slices.Contains(c.updated, j.ID) {
		c.updated = append(c.updated, j.ID)
	}
	return nil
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
