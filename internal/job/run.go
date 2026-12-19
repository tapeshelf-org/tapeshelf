package job

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Record is what is stored about a job for its kind.
type Record struct {
	ID int64
	// Wait is what the job waits for, or nil. In the first call of Step or Resume
	// after that, it is what the job has waited for.
	Wait *Wait
	// State tells Cleanup how the job has ended.
	State State

	kind       string
	params     string
	checkpoint *string
}

func recordOf(j *gen.Job) Record {
	return Record{ID: j.ID, State: State(j.State), Wait: waitOf(j), kind: j.Kind, params: j.Params, checkpoint: j.Checkpoint}
}

// Params decodes the parameters into v. Describe has accepted them.
func (r *Record) Params(v any) error {
	if err := json.Unmarshal([]byte(r.params), v); err != nil {
		return fmt.Errorf("decode the parameters of job %d: %w", r.ID, err)
	}
	return nil
}

// Load decodes the last checkpoint into v. It leaves v alone if there is none.
func (r *Record) Load(v any) error {
	if r.checkpoint == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(*r.checkpoint), v); err != nil {
		return fmt.Errorf("decode the checkpoint of job %d: %w", r.ID, err)
	}
	return nil
}

// Run is a job while a worker runs it. A kind uses it for everything that the
// job tells the user and must remember. All methods may be called from several
// goroutines, except Save and Load.
type Run struct {
	Record
	engine *Engine
	// ctx does not end with the job, so that a step can store where it stopped.
	ctx      context.Context
	drive    tape.Drive
	wake     chan struct{}
	progress *events.Progress

	mu          sync.Mutex
	step        gen.JobStep
	detail      string
	rate        int64
	done, total Amount
	samples     []sample
	// pausing follows the state in the database. asked remembers for one call that
	// the kind has seen it.
	pausing, asked bool
}

// sample is the progress at one moment.
type sample struct {
	at    time.Time
	bytes int64
}

// The rate is the average of the last rateSamples seconds.
const rateSamples = 30

func (e *Engine) newRun(ctx context.Context, j *gen.Job, step *gen.JobStep, drive tape.Drive) *Run {
	return &Run{
		Record: recordOf(j), engine: e, ctx: context.WithoutCancel(ctx), drive: drive, step: *step, detail: step.Detail, rate: step.Rate,
		done: Amount{j.DoneBytes, j.DoneFiles}, total: Amount{j.TotalBytes, j.TotalFiles},
		wake: make(chan struct{}, 1), progress: events.NewProgress(e.bus, events.JobProgress{Job: j.ID}),
	}
}

// Step is the name of the current step.
func (r *Run) Step() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.step.Name
}

// Drive is the drive that the job holds. Nobody else uses it until the job waits,
// is paused or ends, and it does not work any more then. The user may have
// inserted another tape since.
func (r *Run) Drive() tape.Drive { return r.drive }

// PauseRequested reports whether the user wants a pause. Ask after each file or
// at another place where the step can go on later, and return Pause.
func (r *Run) PauseRequested() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = r.asked || r.pausing
	return r.pausing
}

// Save stores a checkpoint: what the kind needs to go on from here, as JSON. It
// replaces the last one. Keep it small; lists belong into tables.
//
// also may be nil. It writes to the catalog in the same transaction, for example
// the files that a checkpoint counts as archived. So either both are stored or
// none. Use the context that it gets.
func (r *Run) Save(checkpoint any, also func(context.Context, *gen.Queries) error) error {
	content, err := json.Marshal(checkpoint)
	if err != nil {
		return fmt.Errorf("encode the checkpoint of job %d: %w", r.ID, err)
	}
	text := string(content)
	err = r.engine.store.WriteTx(r.ctx, func(q *gen.Queries) error {
		if also != nil {
			if err := also(r.ctx, q); err != nil {
				return err
			}
		}
		if err := q.SetJobCheckpoint(r.ctx, gen.SetJobCheckpointParams{Checkpoint: &text, ID: r.ID}); err != nil {
			return fmt.Errorf("store the checkpoint of job %d: %w", r.ID, err)
		}
		return r.storeProgress(r.ctx, q)
	})
	if err == nil {
		r.checkpoint = &text
	}
	return err
}

// SetTapes changes the tapes of the job, when it is known which ones it needs.
func (r *Run) SetTapes(numbers ...string) error {
	err := r.engine.store.WriteTx(r.ctx, func(q *gen.Queries) error {
		return q.SetJobTapes(r.ctx, gen.SetJobTapesParams{Tapes: encode(append([]string{}, numbers...)), ID: r.ID})
	})
	if err != nil {
		return fmt.Errorf("store the tapes of job %d: %w", r.ID, err)
	}
	r.engine.bus.Publish(events.JobUpdated{Job: r.ID})
	return nil
}

// Log adds a line to the log that the user sees, for something worth knowing
// later. It is not for every file: the log keeps only the newest lines, and each
// one is a transaction. Like the message of a fault, the text has no secrets and
// no text of unknown errors.
func (r *Run) Log(format string, args ...any) error {
	return r.engine.store.WriteTx(r.ctx, func(q *gen.Queries) error {
		c := &change{ctx: r.ctx, q: q, now: time.Now()}
		return c.log(r.ID, format, args...)
	})
}

// Progress says how much of the work is done. Call it as often as you like; it
// writes nothing. When done becomes smaller or total changes, a new piece of work
// has begun and the rate is measured again.
func (r *Run) Progress(done, total Amount) {
	r.mu.Lock()
	now := time.Now()
	if done.Bytes < r.done.Bytes || total != r.total {
		r.samples = nil
	}
	r.done, r.total = done, total
	if n := len(r.samples); n == 0 || now.Sub(r.samples[n-1].at) >= time.Second {
		r.samples = append(r.samples, sample{now, done.Bytes})
		if len(r.samples) > rateSamples {
			r.samples = r.samples[1:]
		}
	}
	r.mu.Unlock()
	r.progress.Report()
}

// Detail sets the short text next to the current step, such as "item 2 of 5".
func (r *Run) Detail(text string) {
	r.mu.Lock()
	r.detail = cut(text)
	r.mu.Unlock()
	r.progress.Report()
}

// Measured sets the rate of the current step in bytes per second, once it is
// known. See Step.Rate.
func (r *Run) Measured(rate int64) {
	r.mu.Lock()
	r.rate = rate
	r.mu.Unlock()
	r.progress.Report()
}

// describe adds to a job what the database does not know yet.
func (r *Run) describe(j *Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i := int(r.step.N) - 1; i < len(j.Steps) && j.Steps[i].State == StepRunning {
		j.Steps[i].Detail, j.Steps[i].Rate = r.detail, r.rate
	}
	if r.done == (Amount{}) && r.total == (Amount{}) {
		j.Progress = nil
		return
	}
	j.Progress = &Progress{Done: r.done, Total: r.total}
	if len(r.samples) == 0 {
		return
	}
	first := r.samples[0]
	seconds := time.Since(first.at).Seconds()
	if moved := r.done.Bytes - first.bytes; seconds >= 1 && moved > 0 {
		rate := float64(moved) / seconds
		j.Progress.Rate = int64(rate)
		left := max(0, float64(r.total.Bytes-r.done.Bytes))
		j.Progress.Remaining = time.Duration(left / rate * float64(time.Second))
	}
}

// storeProgress writes the progress to the database, where it is for the time
// after the run.
func (r *Run) storeProgress(ctx context.Context, q *gen.Queries) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := q.SetJobProgress(ctx, gen.SetJobProgressParams{
		DoneBytes: r.done.Bytes, DoneFiles: r.done.Files, TotalBytes: r.total.Bytes, TotalFiles: r.total.Files, ID: r.ID,
	})
	if err == nil {
		err = q.SetJobStepProgress(ctx, gen.SetJobStepProgressParams{Detail: r.detail, Rate: r.rate, Job: r.ID, N: r.step.N})
	}
	if err != nil {
		return fmt.Errorf("store the progress of job %d: %w", r.ID, err)
	}
	return nil
}

// watch follows what the user does with the job: it passes a pause on to the
// step and calls cancel when the job was cancelled. It reads the database, so it
// sees every action that was committed, also one from before it began. It returns
// when ctx ends.
func (r *Run) watch(ctx context.Context, cancel context.CancelCauseFunc) {
	stored := time.Now()
	for {
		j, err := r.engine.store.Read().GetJob(ctx, r.ID)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				r.engine.log.ErrorContext(ctx, "cannot read a running job", "job", r.ID, "err", err)
			}
		case j.Cancelling == 1:
			cancel(errCancelled)
			return
		default:
			r.mu.Lock()
			r.pausing = State(j.State) == Pausing
			r.mu.Unlock()
		}
		if time.Since(stored) >= storeProgressEvery {
			stored = time.Now()
			err := r.engine.store.WriteTx(ctx, func(q *gen.Queries) error {
				// The run may have ended in the meantime, and then its last progress is
				// stored already.
				if j, err := q.GetJob(ctx, r.ID); err != nil || State(j.State) != Running && State(j.State) != Pausing {
					return err
				}
				return r.storeProgress(ctx, q)
			})
			if err != nil && ctx.Err() == nil {
				r.engine.log.ErrorContext(ctx, "cannot store the progress of a job", "job", r.ID, "err", err)
			}
		}
		if !pause(ctx, pollInterval, r.wake) {
			return
		}
	}
}
