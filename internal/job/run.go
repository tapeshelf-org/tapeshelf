package job

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Record is what is stored about a job for its kind.
type Record struct {
	ID int64
	// Wait is what the job waits for, or nil. In the first call of Step or Resume
	// after that, it is what the job has waited for.
	Wait *Wait
	// State tells Cleanup and Ended how the job has ended.
	State State
	// Scheduled is for Ended: the time for which a job was scheduled that has left the queue
	// before that. It is nil for all others.
	Scheduled *time.Time

	kind       string
	params     string
	checkpoint *string
}

func recordOf(j *gen.Job) Record {
	return Record{ID: j.ID, State: State(j.State), Wait: waitOf(j), kind: j.Kind, params: j.Params, checkpoint: j.Checkpoint}
}

// Record returns what is stored about a job, for whoever knows what its kind keeps there. An unknown
// job is a fault.NotFound.
func (e *Engine) Record(ctx context.Context, id int64) (r Record, err error) {
	j, err := findJob(ctx, e.store.Read(), id)
	if err != nil {
		return r, err
	}
	return recordOf(j), nil
}

// Kind is the name of the kind, for one that is registered under several.
func (r *Record) Kind() string { return r.kind }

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
// goroutines, except Save, Load, SetNext, SetPair, SetPresent, SetTapesAt
// and CountTapes.
type Run struct {
	Record
	engine *Engine
	// ctx does not end with the job, so that a step can store where it stopped.
	ctx      context.Context
	drive    tape.Drive
	second   *held // nil without a second drive
	pair     *Pair // what is stored
	role     drives.Role
	next     gen.SetJobNextParams // what SetNext has stored
	counted  counted              // what CountTapes has stored
	present  string               // what SetPresent has stored
	wake     chan struct{}
	progress *events.Progress
	// listed is true after SetItems has fixed the list, until Save has stored that.
	listed bool

	mu          sync.Mutex
	step        gen.JobStep
	detail      string
	rate        int64
	done, total Amount
	samples     samples
	spool       *tape.SpoolState
	buffer      *Buffer
	arrivals    samples
	quiet       time.Time
	// pausing follows the state in the database. asked remembers for one call that
	// the kind has seen it.
	pausing, asked bool
	// cancelled means that the kind knows that the user has cancelled the job, and last that it
	// has said something since.
	cancelled, last bool
	outage          outage
	// retrying means that the job tries again by itself, and that its problem is still open.
	// skipped means that it did not have a drive meanwhile.
	retrying, skipped bool
}

// sample is the progress at one moment.
type sample struct {
	at    time.Time
	bytes int64
}

// The rate is the average of the last rateSamples seconds.
const rateSamples = 30

// samples are taken once a second.
type samples []sample

func (s *samples) add(now time.Time, bytes int64) {
	if n := len(*s); n == 0 || now.Sub((*s)[n-1].at) >= time.Second {
		*s = append(*s, sample{now, bytes})
		if len(*s) > rateSamples {
			*s = (*s)[1:]
		}
	}
}

// rate is in bytes per second, and 0 if nothing has moved.
func (s samples) rate(bytes int64) float64 {
	if len(s) == 0 {
		return 0
	}
	seconds := time.Since(s[0].at).Seconds()
	if moved := bytes - s[0].bytes; seconds >= 1 && moved > 0 {
		return float64(moved) / seconds
	}
	return 0
}

func (e *Engine) newRun(ctx context.Context, j *gen.Job, step *gen.JobStep, drive tape.Drive) *Run {
	present := ""
	if j.PresentTapes != nil {
		present = *j.PresentTapes
	}
	return &Run{
		Record: recordOf(j), engine: e, ctx: context.WithoutCancel(ctx), drive: drive, role: drives.Role(j.DriveRole), next: gen.SetJobNextParams{Access: j.Access, NextTapes: j.NextTapes, ID: j.ID}, step: *step, detail: step.Detail, rate: step.Rate,
		counted: counted{j.Tapes, j.TapeIndex, j.TapeCount},
		present: present,
		done:    Amount{j.DoneBytes, j.DoneFiles}, total: Amount{j.TotalBytes, j.TotalFiles},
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

// Second is a drive that only reads for the job, next to Drive, or nil. The job has it until a step
// ends after SetPair(nil), or until it gives back Drive. See Pair.
func (r *Run) Second() tape.Drive {
	if r.second == nil {
		return nil
	}
	return r.second.drive
}

// Role is the role that the drive had when the job got it. A new one counts for the next job, and for
// one that waits and has not begun to write.
func (r *Run) Role() drives.Role { return r.role }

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
// none. Use the context that it gets. If checkpoint is a pointer, also can put something
// into it that only the transaction knows, such as the number of a new row.
func (r *Run) Save(checkpoint any, also func(context.Context, *gen.Queries) error) error {
	var text string
	err := r.engine.store.WriteTx(r.ctx, func(q *gen.Queries) error {
		if also != nil {
			if err := also(r.ctx, q); err != nil {
				return err
			}
		}
		content, err := json.Marshal(checkpoint)
		if err != nil {
			return fmt.Errorf("encode the checkpoint of job %d: %w", r.ID, err)
		}
		text = string(content)
		if err := q.SetJobCheckpoint(r.ctx, gen.SetJobCheckpointParams{Checkpoint: &text, ID: r.ID}); err != nil {
			return fmt.Errorf("store the checkpoint of job %d: %w", r.ID, err)
		}
		return r.storeProgress(r.ctx, q)
	})
	if err != nil {
		return err
	}
	r.checkpoint = &text
	if r.listed {
		r.listed = false
		r.engine.bus.Publish(events.JobUpdated{Job: r.ID}) // a choice does not change the list any more
	}
	return nil
}

// SetTapes changes the tapes of the job, when it is known which ones it needs. A job that counts
// them names those that it is done with first and then the present one, which is that of
// SetTapeCount: a person puts a tape into a drive because of what the pages say with it.
func (r *Run) SetTapes(numbers ...string) error {
	return r.set("tapes", func(q *gen.Queries) error {
		return q.SetJobTapes(r.ctx, gen.SetJobTapesParams{Tapes: encode(append([]string{}, numbers...)), ID: r.ID})
	})
}

// SetPresent says which of its tapes the job uses from now on, for a kind that does not count them: a
// copy reads one tape and writes another one. The one that it writes is the last one. The pages name
// these while the job runs, is paused or has stopped. What a step begins with is the matter of Presenter:
// before the first call of Step, somebody can look already. It costs nothing if that has not changed, and
// says nothing about what the job needs later: see SetTapes and SetNext.
func (r *Run) SetPresent(numbers ...string) error {
	now := encode(append([]string{}, numbers...))
	if now == r.present {
		return nil
	}
	err := r.set("present tapes", func(q *gen.Queries) error {
		return q.SetJobPresentTapes(r.ctx, gen.SetJobPresentTapesParams{PresentTapes: &now, ID: r.ID})
	})
	if err == nil {
		r.present = now
	}
	return err
}

// SetNext says what the job does from its next step on, and with which tapes: any of them if it
// reads, and the last one if it writes. Without tapes, they are those of SetTapes. Call it when
// that changes, before the step that needs the old ones returns, so that the job can go on in
// another drive if its own cannot do it; see docs/product.md, "Two drives at work".
func (r *Run) SetNext(access Access, numbers ...string) error {
	params := gen.SetJobNextParams{Access: string(access), ID: r.ID}
	if len(numbers) > 0 {
		params.NextTapes = new(encode(numbers))
	}
	if params.Access == r.next.Access && (params.NextTapes == nil) == (r.next.NextTapes == nil) && (params.NextTapes == nil || *params.NextTapes == *r.next.NextTapes) {
		return nil
	}
	err := r.set("next tapes", func(q *gen.Queries) error { return q.SetJobNext(r.ctx, params) })
	if err == nil {
		r.next = params
	}
	return err
}

// SetPair says what the job does with two drives from now on, and nil that it needs one only. The
// second drive is free for others when the step ends.
func (r *Run) SetPair(p *Pair) error {
	params := gen.SetJobPairParams{ID: r.ID}
	if p != nil {
		params.Pair = new(encode(p))
	}
	if reflect.DeepEqual(p, r.pair) {
		return nil
	}
	err := r.set("pair of drives", func(q *gen.Queries) error { return q.SetJobPair(r.ctx, params) })
	if err == nil {
		r.pair = p
	}
	return err
}

// Pair is what the job does with two drives, or nil if it needs one only. It can be set while Second
// is nil: the job has said that it needs two again. It gets them when it waits with Outcome.InBoth.
func (r *Run) Pair() *Pair { return r.pair }

// SetTapeCount says at which of its tapes the job is, from 1 on, and how many it takes as far
// as anybody knows now.
func (r *Run) SetTapeCount(index, count int) error {
	return r.set("number of tapes", func(q *gen.Queries) error {
		return q.SetJobTapeCount(r.ctx, gen.SetJobTapeCountParams{TapeIndex: int64(index), TapeCount: int64(count), ID: r.ID})
	})
}

// SetTapesAt is SetTapes and SetTapeCount at once, for a job that goes on with its next tape. In two
// steps, somebody could read in between that the next tape is the one before.
func (r *Run) SetTapesAt(index, count int, numbers ...string) error {
	return r.place(counted{encode(append([]string{}, numbers...)), int64(index), int64(count)})
}

// CountTapes is SetTapesAt for a job that knows from the beginning which
// tapes it takes and in which order: done are those that it is done with, and the first one of left
// is the one that it works with or asks for now. It costs nothing if that has not changed.
// Such a job calls none of the other three.
func (r *Run) CountTapes(done, left []string) error {
	tapes := slices.Concat([]string{}, done, left)
	now := counted{encode(tapes), int64(min(len(done)+1, len(tapes))), int64(len(tapes))}
	if now == r.counted {
		return nil
	}
	return r.place(now)
}

func (r *Run) place(now counted) error {
	err := r.set("tapes", func(q *gen.Queries) error {
		if err := q.SetJobTapes(r.ctx, gen.SetJobTapesParams{Tapes: now.tapes, ID: r.ID}); err != nil {
			return err
		}
		return q.SetJobTapeCount(r.ctx, gen.SetJobTapeCountParams{TapeIndex: now.index, TapeCount: now.count, ID: r.ID})
	})
	if err == nil {
		r.counted = now
	}
	return err
}

// counted is what is stored about the tapes of a job.
type counted struct {
	tapes        string
	index, count int64
}

// SetTitle changes the title of the job, when it is known better what it does.
func (r *Run) SetTitle(title string) error {
	return r.set("title", func(q *gen.Queries) error {
		return q.SetJobTitle(r.ctx, gen.SetJobTitleParams{Title: title, ID: r.ID})
	})
}

// Solved ends the problem because of which the job has tried again: it can read again. Call it
// when the step does more than to find that out. Otherwise the problem stays open until the
// step ends, and a share that is gone once more hours later would have no time left.
func (r *Run) Solved() error {
	r.mu.Lock()
	retrying := r.retrying
	r.mu.Unlock()
	if !retrying {
		return nil
	}
	err := r.engine.change(r.ctx, func(c *change) error {
		j, err := c.find(r.ID)
		if err != nil || j.Problem == nil {
			return err
		}
		return c.solved(j)
	})
	if err != nil {
		return fmt.Errorf("end the problem of job %d: %w", r.ID, err)
	}
	r.mu.Lock()
	r.retrying, r.skipped = false, false
	r.mu.Unlock()
	return nil
}

func (r *Run) set(what string, store func(*gen.Queries) error) error {
	if err := r.engine.store.WriteTx(r.ctx, store); err != nil {
		return fmt.Errorf("store the %s of job %d: %w", what, r.ID, err)
	}
	r.engine.bus.Publish(events.JobUpdated{Job: r.ID})
	return nil
}

// SetItems gives the job a list of items of the catalog, for a list that is too long for the
// checkpoint. Call it in Save. The job can change it until it is fixed. From then on no
// choice of the user holds back an item that is on it. The list goes when the job ends.
func (r *Run) SetItems(ctx context.Context, q *gen.Queries, items []int64, fixed bool) error {
	r.listed = fixed
	return setItems(ctx, q, r.ID, items, fixed)
}

func setItems(ctx context.Context, q *gen.Queries, job int64, items []int64, fixed bool) error {
	if err := q.DeleteJobItems(ctx, job); err != nil {
		return err
	}
	for i, item := range items {
		if err := q.AddJobItem(ctx, gen.AddJobItemParams{Job: job, N: int64(i) + 1, Item: item}); err != nil {
			return err
		}
	}
	params := gen.SetJobItemsFixedParams{ID: job}
	if fixed {
		params.ItemsFixed = 1
	}
	return q.SetJobItemsFixed(ctx, params)
}

// Items returns the next entries of that list after the first ones.
func (r *Run) Items(ctx context.Context, after, count int) ([]int64, error) {
	rows, err := r.engine.store.Read().ListJobItems(ctx, gen.ListJobItemsParams{Job: r.ID, N: int64(after), Limit: int64(count)})
	items := make([]int64, len(rows))
	for i, row := range rows {
		items[i] = row.Item
	}
	return items, err
}

// Announced is a row of the table announced_files, which is for a job that writes.
type Announced struct {
	Tape  int64
	Files string
}

// Announced returns what the job has stored there, in its order.
func (r *Run) Announced(ctx context.Context) ([]Announced, error) {
	rows, err := r.engine.store.Read().ListAnnouncedFiles(ctx, r.ID)
	all := make([]Announced, len(rows))
	for i, row := range rows {
		all[i] = Announced(row)
	}
	return all, err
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
	r.moved(done, total)
	r.mu.Unlock()
	r.progress.Report()
}

// moved needs mu.
func (r *Run) moved(done, total Amount) {
	if done.Bytes < r.done.Bytes || total != r.total {
		r.samples = nil
	}
	r.done, r.total = done, total
	r.samples.add(time.Now(), done.Bytes)
}

// Spool tells how full the spool of the drive is, for a step that writes on one that has a spool. nil
// means that nothing waits there for this job any more.
func (r *Run) Spool(s *tape.SpoolState) {
	r.mu.Lock()
	r.spool = s
	r.mu.Unlock()
	r.progress.Report()
}

// Buffered tells what waits for the tape, for a step that writes through a buffer. nil means that the
// files go to the tape directly, or that the step is over. Buffer.Rate is measured here.
func (r *Run) Buffered(b *Buffer) {
	r.mu.Lock()
	if b == nil || r.buffer != nil && b.Arrived < r.buffer.Arrived {
		r.arrivals = nil
	}
	if r.buffer = b; b != nil {
		r.arrivals.add(time.Now(), b.Arrived)
	}
	r.mu.Unlock()
	r.progress.Report()
}

// Quiet tells since when the NAS has not answered a read of the job, or a zero time if it does.
func (r *Run) Quiet(since time.Time) {
	r.mu.Lock()
	r.quiet = since
	r.mu.Unlock()
}

// Advance is Progress for a step that waits for the tape, with the total of before. What is done never
// becomes less with it.
func (r *Run) Advance(done Amount) {
	r.mu.Lock()
	done.Bytes, done.Files = min(done.Bytes, r.total.Bytes), min(done.Files, r.total.Files)
	if done.Bytes >= r.done.Bytes {
		r.moved(done, r.total)
	}
	r.mu.Unlock()
	r.progress.Report()
}

// Detail sets the short text next to the current step, such as "item 2 of 5". It goes when the
// job is cancelled, unless the kind sets it after its context has ended: then it says what the
// job leaves behind, and stays in the history.
func (r *Run) Detail(text string) {
	r.mu.Lock()
	r.detail, r.last = cut(text), r.cancelled
	r.mu.Unlock()
	r.progress.Report()
}

// Said returns the last text of Detail, for a step that adds something to it.
func (r *Run) Said() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.detail
}

// explained reports whether the kind has said what a cancelled job leaves behind.
func (r *Run) explained() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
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
	j.Spool, j.Quiet = r.spool, r.quiet
	if r.buffer != nil {
		b := *r.buffer
		b.Arrived = min(b.Arrived, r.total.Bytes)
		b.Rate = int64(r.arrivals.rate(r.buffer.Arrived))
		j.Buffer = &b
	}
	if r.done == (Amount{}) && r.total == (Amount{}) {
		j.Progress = nil
		return
	}
	j.Progress = &Progress{Done: r.done, Total: r.total}
	if rate := r.samples.rate(r.done.Bytes); rate > 0 {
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

// gone notes that the drive was gone, or with ended that only LTFS has ended, and returns how often
// that has happened without any progress in between.
func (r *Run) gone(ended bool) outage {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.step.N != r.outage.Step || r.done.Bytes > r.outage.Bytes {
		r.outage = outage{Step: r.step.N, Bytes: r.done.Bytes}
	}
	r.outage.Times++
	if ended {
		r.outage.Ended++
	}
	return r.outage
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
			r.mu.Lock()
			r.cancelled = true
			r.mu.Unlock()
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
