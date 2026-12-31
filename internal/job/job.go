// Package job runs everything that takes longer than a moment: it keeps the
// queue, gives every drive one job at a time, and carries on after a restart.
//
// The database is the truth. Every change of a job is committed before anything
// acts on it, and events are published after that. A worker that calls a kind
// holds no transaction, so the user can act on the job at any time; whichever
// transaction commits first wins, and the other one sees the result. The
// possible states are in the table transitions, and the function after decides
// what follows a step.
//
// "Jobs" in AGENTS.md explains how to write a kind of job.
package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Job is a job as the API shows it.
type Job struct {
	ID         int64
	Kind       string
	Title      string
	Collection string // slug, or ""
	// Tapes are in the order in which the job uses them, those that it is done with first.
	Tapes []string
	// TapeIndex says at which of its Tapes the job is, from 1 on, and TapeCount how many it
	// takes as far as anybody knows now. Both are 0 for a job that does not count them.
	TapeIndex, TapeCount int
	// Present are those of its Tapes that a job which does not count them uses in its present step, one
	// that it only reads first. It is empty if the job has not said it. The API does not have it.
	Present []string
	Drive   string // serial number of the drive that runs it or ran it last
	// SecondDrive is the drive that only reads for the job, next to Drive, or "". See Pair.
	SecondDrive string
	State       State
	Wait        *Wait // only in the state Waiting
	// Position is the place among the jobs that wait for their turn, from 1: the
	// queue, then the scheduled ones. It is 0 for all others.
	Position    int
	AddedBy     string // "" when tapeshelf added it by itself
	Automatic   bool
	Steps       []Step
	Progress    *Progress // nil when there is nothing to count
	Problem     *int64
	CreatedAt   time.Time
	ScheduledAt *time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time

	// Drives are the serial numbers of the drives that may run the job next, for one that has
	// not ended. It is empty if none may, so the job waits until somebody changes a role.
	Drives []string
	// Blocked says in a sentence why no drive can run the job now, and what would help. It is "" if one
	// can, also when that one has other work.
	Blocked string

	// Buffer is where files wait for the tape while the job writes, or nil if they go to it directly.
	Buffer *Buffer
	// Quiet is since when nothing has arrived from the NAS although the job reads there, or zero if
	// that is not so. A read that takes less than pipeline.QuietAfter is no news.
	Quiet time.Time

	// These six are not in the API.

	// Spool is what waits for the tape on the disk of the drive, or nil. It is only there while the
	// job writes on a drive that has such a spool. Progress does not count what waits.
	Spool *tape.SpoolState

	// Pair is set as long as the job can use two drives at once.
	Pair *Pair

	// OnlyDrive is the serial number of the only drive that may run the job, or "".
	OnlyDrive string
	// HoldsDrive means that no other job can use the drive. A job that waits or is
	// paused without it was skipped.
	HoldsDrive bool
	// ItemsFixed means that the job has made the list of what it writes. A choice does not
	// change that any more.
	ItemsFixed bool
	// Cancelling means that the user has cancelled the job and its step has not
	// returned yet.
	Cancelling bool
}

// Step is one step of a job.
type Step struct {
	Name  string
	State StepState
	// Detail is a short text about the progress, such as "item 2 of 5". For a step
	// that has failed or met a problem, it is the message for the user.
	Detail string
	// Warning means that the step is done, but not as it should be, and the job went on.
	// Detail says what was wrong.
	Warning bool
	// Rate is how fast the step has moved its data, in bytes per second, and 0 if
	// it has not measured that. It is an average over the transfer of the data
	// alone: without formatting, mounting, positioning and Volume.Sync. Unlike
	// Progress.Rate it stays in the history.
	Rate       int64
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// Amount is an amount of data.
type Amount struct{ Bytes, Files int64 }

// Progress is how far a job is, usually in its current step.
type Progress struct {
	Done, Total Amount
	// Rate is in bytes per second, and 0 when the job is not running.
	Rate int64
	// Remaining is an estimate, and 0 when nothing can be said.
	Remaining time.Duration
}

// Buffer is the spool of a drive on another computer or the folder /staging: files are collected there
// before the tape starts, so the drive stands still on purpose meanwhile. Progress has only what is on
// the tape.
type Buffer struct {
	// Arrived is how much of Progress.Total has come: what is on the tape, and what Waits for it.
	Arrived, Waiting int64
	Room             int64 // how much can wait
	// Starts is how much waits when the tape starts, by the rules by which it does. It is 0 while the
	// tape runs, and while nobody can say.
	Starts int64
	Runs   bool  // the tape gets files
	Stops  int   // how often the tape has waited for files since it has begun
	Rate   int64 // how fast files arrive, in bytes per second, or 0
}

// StartsIn is how long it takes until the tape starts, if files arrive as fast as now. ok is false while
// the tape runs, or nobody can say.
func (b *Buffer) StartsIn() (in time.Duration, ok bool) {
	if b == nil || b.Runs || b.Starts == 0 {
		return 0, false
	}
	missing := b.Starts - b.Waiting
	if missing <= 0 {
		return 0, true
	}
	return atRate(missing, b.Rate)
}

// ArrivedIn is how long it takes until all of total has arrived.
func (b *Buffer) ArrivedIn(total int64) (in time.Duration, ok bool) {
	if b == nil {
		return 0, false
	}
	return atRate(total-b.Arrived, b.Rate)
}

func atRate(bytes, rate int64) (time.Duration, bool) {
	if bytes <= 0 {
		return 0, true
	}
	if rate <= 0 {
		return 0, false
	}
	return time.Duration(float64(bytes) / float64(rate) * float64(time.Second)), true
}

// LogLine is one line of the log that the user sees.
type LogLine struct {
	At   time.Time
	Text string
}

// Get returns one job.
func (e *Engine) Get(ctx context.Context, id int64) (*Job, error) {
	var job *Job
	all := e.allDrives()
	err := e.store.ReadTx(ctx, func(q *gen.Queries) error {
		row, err := findJob(ctx, q, id)
		if err != nil {
			return err
		}
		unfinished, err := unfinishedJobs(ctx, q)
		if err != nil {
			return err
		}
		jobs, err := e.toJobs(ctx, q, all, []*gen.Job{row}, positions(unfinished))
		if err == nil {
			job = &jobs[0]
		}
		return err
	})
	return job, err
}

// Last returns the newest job of a kind for a collection, finished or not, or nil if there is none.
func (e *Engine) Last(ctx context.Context, kind, collection string) (*Job, error) {
	var job *Job
	all := e.allDrives()
	err := e.store.ReadTx(ctx, func(q *gen.Queries) error {
		row, err := q.LastJobOf(ctx, gen.LastJobOfParams{Collection: collection, Kind: kind})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("find the last job of %s: %w", collection, err)
		}
		unfinished, err := unfinishedJobs(ctx, q)
		if err != nil {
			return err
		}
		jobs, err := e.toJobs(ctx, q, all, []*gen.Job{&row}, positions(unfinished))
		if err == nil {
			job = &jobs[0]
		}
		return err
	})
	return job, err
}

// List returns the jobs with one of the states, or all jobs if there are none.
// The unfinished ones come first: those that hold a drive, those that were
// skipped, the queue, the scheduled ones, and those that the user has put aside.
// The history follows, the newest first.
func (e *Engine) List(ctx context.Context, states []State, page paging.Request) (paging.Page[Job], error) {
	if len(states) == 0 {
		states = States()
	}
	wanted := map[State]bool{}
	var finished []string
	for _, s := range states {
		if _, ok := transitions[s]; !ok {
			return paging.Page[Job]{}, fault.Invalid("state", "must be the name of a state, such as queued.")
		}
		if s.Finished() && !wanted[s] {
			finished = append(finished, string(s))
		}
		wanted[s] = true
	}
	// Before the first entry of each group.
	start := place{Group: -1}
	if err := page.After(&start); err != nil {
		return paging.Page[Job]{}, err
	}

	var result paging.Page[Job]
	all := e.allDrives()
	err := e.store.ReadTx(ctx, func(q *gen.Queries) error {
		unfinished, err := unfinishedJobs(ctx, q)
		if err != nil {
			return err
		}
		var rows []*gen.Job
		for _, j := range unfinished {
			if wanted[State(j.State)] && placeOf(j).compare(start) > 0 {
				rows = append(rows, j)
			}
		}
		if missing := page.Limit + 1 - len(rows); missing > 0 && len(finished) > 0 {
			before, id := int64(math.MaxInt64), int64(math.MaxInt64)
			if start.Group == groupFinished {
				before, id = -start.Key, -start.ID
			}
			history, err := q.ListFinishedJobs(ctx, gen.ListFinishedJobsParams{
				FinishedAt: &before, FinishedAt_2: &before, ID: id, States: finished, Limit: int64(missing),
			})
			if err != nil {
				return fmt.Errorf("list finished jobs: %w", err)
			}
			rows = append(rows, pointers(history)...)
		}
		cut := paging.Cut(rows, page.Limit, func(j *gen.Job) any { return placeOf(j) })
		result.Next = cut.Next
		result.Items, err = e.toJobs(ctx, q, all, cut.Items, positions(unfinished))
		return err
	})
	return result, err
}

// allDrives returns the drives for toJobs. An engine that is never started may have none.
func (e *Engine) allDrives() []drives.Drive {
	if e.drives == nil {
		return nil
	}
	return e.drives.List()
}

// Order returns the ids of the unfinished jobs in the order of List. QueueChanged
// announces every change of it.
func (e *Engine) Order(ctx context.Context) ([]int64, error) {
	jobs, err := unfinishedJobs(ctx, e.store.Read())
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	return ids, nil
}

// UnderWay returns how many jobs have begun and not ended: those that run, wait for
// something, are paused, or have stopped with a problem. Only JobUpdated announces
// that the number may have changed.
func (e *Engine) UnderWay(ctx context.Context) (int64, error) {
	n, err := e.store.Read().CountJobsUnderWay(ctx)
	if err != nil {
		return 0, fmt.Errorf("count the jobs under way: %w", err)
	}
	return n, nil
}

// Log returns the log of a job, the oldest line first. It has the newest
// maxLogLines lines.
func (e *Engine) Log(ctx context.Context, id int64) ([]LogLine, error) {
	var lines []LogLine
	err := e.store.ReadTx(ctx, func(q *gen.Queries) error {
		if _, err := findJob(ctx, q, id); err != nil {
			return err
		}
		rows, err := q.ListJobLog(ctx, id)
		for _, r := range rows {
			lines = append(lines, LogLine{At: time.Unix(r.At, 0), Text: r.Text})
		}
		return err
	})
	return lines, err
}

// findJob returns a fault if there is no such job.
func findJob(ctx context.Context, q *gen.Queries, id int64) (*gen.Job, error) {
	row, err := q.GetJob(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.New(fault.NotFound, "There is no job %d.", id)
	}
	if err != nil {
		return nil, fmt.Errorf("read job %d: %w", id, err)
	}
	return &row, nil
}

// unfinishedJobs returns all unfinished jobs in their order.
func unfinishedJobs(ctx context.Context, q *gen.Queries) ([]*gen.Job, error) {
	rows, err := q.ListUnfinishedJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list unfinished jobs: %w", err)
	}
	jobs := pointers(rows)
	sortJobs(jobs)
	return jobs, nil
}

// LastDetail is the reason of a failure, or what the last step with something to say has done.
func (j Job) LastDetail() string {
	for _, s := range slices.Backward(j.Steps) {
		if s.Detail != "" {
			return s.Detail
		}
	}
	return ""
}

// Holds reports whether a drive is kept for the job, also while the job waits or is paused.
func (j Job) Holds(serial string) bool {
	return j.HoldsDrive && serial != "" && (j.Drive == serial || j.SecondDrive == serial)
}

// Unfinished is what a rule of another domain needs to know about a job that has
// not ended.
type Unfinished struct {
	ID      int64
	Kind    string
	Started bool // false while it waits for its first run
	// ItemsFixed is true from the moment when it has begun with its items. See Run.SetItems.
	ItemsFixed bool
	Tapes      []string
	// Scheduled is when it joins the queue, or nil for one that is not scheduled for later.
	Scheduled *time.Time
}

// OfCollection returns the unfinished jobs of a collection in the transaction of
// the caller. So none can be added or begin before the caller has stored what it
// decides.
func OfCollection(ctx context.Context, q *gen.Queries, collection string) ([]Unfinished, error) {
	rows, err := q.ListUnfinishedJobs(ctx)
	if err != nil {
		return nil, err
	}
	var jobs []Unfinished
	for _, j := range rows {
		if j.Collection == collection {
			one := Unfinished{ID: j.ID, Kind: j.Kind, Started: j.StartedAt != nil, ItemsFixed: j.ItemsFixed == 1}
			mustDecode(j.Tapes, &one.Tapes)
			if State(j.State) == Scheduled {
				one.Scheduled = timeOf(j.ScheduledAt)
			}
			jobs = append(jobs, one)
		}
	}
	return jobs, nil
}

// IsScheduled says in the transaction of the caller whether a job is there that is scheduled
// for later. It is for Description.Added: such a job can wait for months.
func IsScheduled(ctx context.Context, q *gen.Queries, id int64) (bool, error) {
	j, err := findJob(ctx, q, id)
	return err == nil && State(j.State) == Scheduled, err
}

// Ended says in the transaction of the caller of which kind a job is and how it has ended. The state is
// "" for a job that has not. An unknown job is a fault.NotFound.
func Ended(ctx context.Context, q *gen.Queries, id int64) (kind string, is State, err error) {
	j, err := findJob(ctx, q, id)
	if err != nil {
		return "", "", err
	}
	if j.FinishedAt == nil {
		return j.Kind, "", nil
	}
	return j.Kind, State(j.State), nil
}

// Writer is an unfinished job that has an item on its list.
type Writer struct {
	ID         int64
	Collection string
	Tapes      []string
	// Begun is true if the job has begun with its items. Otherwise it is in the queue or
	// waits for a tape, and the item is what it would take now.
	Begun bool
}

// PresentTapes returns the tapes that the job works with now, or begins with. One that counts
// its tapes takes one after the other, so that is one. For any other one, these are all: a copy has the
// tape that it reads and the one that it writes, which is the last. See TapesInUse for such a job. A
// job that waits says in Wait which tape somebody has to insert.
func (j *Job) PresentTapes() []string {
	left := j.TapesLeft()
	if j.TapeIndex > 0 && len(left) > 0 {
		return left[:1]
	}
	return left
}

// TapesInUse is PresentTapes without the tapes that a job which does not count them uses only later, or
// not any more. A copy with one drive has one, and a copy that uses two drives has two.
func (j *Job) TapesInUse() []string {
	if j.TapeIndex == 0 && len(j.Present) > 0 {
		return j.Present
	}
	return j.PresentTapes()
}

// TapesLeft returns the tapes that the job is not done with, the present one first. If it does
// not count them, that is all of them.
func (j *Job) TapesLeft() []string { return tapesLeft(j.Tapes, j.TapeIndex) }

func tapesLeft(tapes []string, index int) []string {
	if index < 1 || index > len(tapes) {
		return tapes
	}
	return tapes[index-1:]
}

// WritersOf returns which unfinished job has each of some items on its list, if any.
func WritersOf(ctx context.Context, q *gen.Queries, items []int64) (map[int64]Writer, error) {
	found := map[int64]Writer{}
	for part := range slices.Chunk(items, 1000) {
		rows, err := q.ListJobsWithItems(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			w := Writer{ID: r.ID, Collection: r.Collection, Begun: r.ItemsFixed == 1}
			mustDecode(r.Tapes, &w.Tapes)
			found[r.Item] = w
		}
	}
	return found, nil
}

func pointers(rows []gen.Job) []*gen.Job {
	var jobs []*gen.Job
	for i := range rows {
		jobs = append(jobs, &rows[i])
	}
	return jobs
}

// toJobs adds the steps and the progress of running jobs to the rows. all are the drives.
func (e *Engine) toJobs(ctx context.Context, q *gen.Queries, all []drives.Drive, rows []*gen.Job, positions map[int64]int) ([]Job, error) {
	var ids []int64
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	stepRows, err := q.ListJobSteps(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("list the steps of jobs: %w", err)
	}
	steps := map[int64][]Step{}
	for _, s := range stepRows {
		steps[s.Job] = append(steps[s.Job], Step{
			Name: s.Name, State: StepState(s.State), Detail: s.Detail, Warning: s.Warning != 0, Rate: s.Rate,
			StartedAt: timeOf(s.StartedAt), FinishedAt: timeOf(s.FinishedAt),
		})
	}

	fleet, err := e.fleet(ctx, q, all)
	if err != nil {
		return nil, err
	}
	var jobs []Job
	for _, r := range rows {
		j := Job{
			ID: r.ID, Kind: r.Kind, Title: r.Title, Collection: r.Collection, Drive: r.Drive, TapeIndex: int(r.TapeIndex), TapeCount: int(r.TapeCount), SecondDrive: r.SecondDrive, Pair: pairOf(r),
			State: State(r.State), Wait: waitOfWaiting(r), Position: positions[r.ID],
			AddedBy: r.AddedBy, Automatic: r.Automatic == 1, Steps: steps[r.ID], Problem: r.Problem,
			CreatedAt: time.Unix(r.CreatedAt, 0), ScheduledAt: timeOf(r.ScheduledAt),
			StartedAt: timeOf(r.StartedAt), FinishedAt: timeOf(r.FinishedAt),
			OnlyDrive: r.OnlyDrive, HoldsDrive: r.HoldsDrive == 1, Cancelling: r.Cancelling == 1, ItemsFixed: r.ItemsFixed == 1,
		}
		mustDecode(r.Tapes, &j.Tapes)
		if r.PresentTapes != nil {
			mustDecode(*r.PresentTapes, &j.Present)
		}
		if !j.State.Finished() {
			j.Drives, j.Blocked = fleet.candidates(r), fleet.blocked(r)
		}
		done, total := Amount{r.DoneBytes, r.DoneFiles}, Amount{r.TotalBytes, r.TotalFiles}
		if done != (Amount{}) || total != (Amount{}) {
			j.Progress = &Progress{Done: done, Total: total}
		}
		// The database gets the progress only from time to time.
		if run := e.liveRun(r.ID); run != nil && (j.State == Running || j.State == Pausing) {
			run.describe(&j)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func timeOf(seconds *int64) *time.Time {
	if seconds == nil {
		return nil
	}
	t := time.Unix(*seconds, 0)
	return &t
}

func waitOf(j *gen.Job) *Wait {
	if j.Wait == nil {
		return nil
	}
	w := &Wait{}
	mustDecode(*j.Wait, w)
	return w
}

// waitOfWaiting leaves out the answer that a stopped job takes with it into the queue.
func waitOfWaiting(j *gen.Job) *Wait {
	if State(j.State) != Waiting {
		return nil
	}
	return waitOf(j)
}

func setWait(j *gen.Job, w *Wait) {
	text := encode(w)
	j.Wait = &text
}

// mustDecode reads a column that only this package writes. SQLite has checked
// nothing about it, so a mistake here is a defect or a damaged catalog.
func mustDecode(text string, v any) {
	if err := json.Unmarshal([]byte(text), v); err != nil {
		panic(fmt.Sprintf("job: invalid JSON in the catalog: %v", err))
	}
}

// encode is for values that are always valid JSON.
func encode(v any) string {
	text, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("job: %v", err))
	}
	return string(text)
}
