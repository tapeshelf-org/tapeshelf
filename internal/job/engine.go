package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

const (
	// pollInterval is how often a worker looks at its drive while a job waits. Events
	// only make it look sooner.
	pollInterval = 5 * time.Second
	// idleInterval is how often the clock looks, and a worker while no job waits for
	// anything that a drive could bring. Whatever gives them a job calls Wake, so this is
	// only for what nobody thought of, such as a computer whose time was set.
	idleInterval = time.Minute
	// storeProgressEvery is how old the progress in the database can be. It is for
	// display only, so a crash may lose it.
	storeProgressEvery = 30 * time.Second
	// retryCleanupEvery is how long a failed Kind.Cleanup rests.
	retryCleanupEvery = 15 * time.Minute
	// shutdownGrace is how long steps get to return after the server was told to
	// stop, or after the last tape was unmounted. It is shorter than the 10 seconds
	// that Docker waits by default before it kills a container.
	shutdownGrace = 5 * time.Second
	// tapeGrace takes the place of shutdownGrace while a tape is in use. An unmount writes
	// the index to both partitions, which takes minutes on a real drive. If the process
	// ended first, LTFS would end with the container, and the next mount would have to check
	// the whole tape. It is shorter than the stop_grace_period of compose.yml, so that the
	// rest of the server can still end by itself.
	tapeGrace = 9 * time.Minute
)

// Drives is what the engine needs from the registry of the drives, *drives.Registry.
// A job uses a drive only inside Use. While it waits or is paused, the registry
// can ask the drive, and a person can eject the tape.
type Drives interface {
	// List returns all drives, also those that are gone.
	List() []drives.Drive
	// Status returns the last answer of a drive without asking it.
	Status(serial string) (tape.Status, error)
	// Use calls f with the drive, unless somebody else uses it or it is gone.
	Use(ctx context.Context, serial string, job int64, f func(tape.Drive) error) error
	// TapesInUse returns the drives with a tape that must not be left alone now: LTFS has it
	// mounted, or formats or erases it.
	TapesInUse() []string
}

// Config is what an Engine works with.
type Config struct {
	Log    *slog.Logger
	Store  *store.Store
	Bus    *events.Bus
	Drives Drives
	// Explain returns what the user may know about an error. It is app.Explain.
	Explain func(error) *fault.Error
}

// Engine keeps the queue and runs the jobs, with one worker for each drive. Its
// methods are safe for concurrent use.
type Engine struct {
	log     *slog.Logger
	store   *store.Store
	bus     *events.Bus
	drives  Drives
	explain func(error) *fault.Error
	kinds   map[string]Kind // complete before Start

	stop    context.CancelFunc
	stopped chan struct{} // closed when Stop may return
	tasks   sync.WaitGroup
	// cleaning has room for one goroutine that cleans up. It is a channel and not
	// a mutex, because cleaning up can take long.
	cleaning  chan struct{}
	wakeClock chan struct{}
	wakeClean chan struct{}

	following sync.Mutex // held while Follow works

	// missing is since when a drive is gone of a job that does not run and keeps two. It is for
	// watchClock alone.
	missing map[int64]time.Time

	mu      sync.Mutex
	workers map[string]chan struct{} // wakes the worker of each drive, by serial
	runs    map[int64]*Run           // the jobs that workers run now
	// emptied has the drives that were empty since a job has left a wrong tape in one, see lookForEmpty.
	emptied map[seat]bool
}

// New returns an engine that does not run jobs yet. Its other methods work
// already.
func New(cfg Config) *Engine {
	return &Engine{
		log: cfg.Log, store: cfg.Store, bus: cfg.Bus, drives: cfg.Drives, explain: cfg.Explain,
		kinds:     map[string]Kind{},
		stopped:   make(chan struct{}),
		cleaning:  make(chan struct{}, 1),
		wakeClock: make(chan struct{}, 1),
		wakeClean: make(chan struct{}, 1),
		workers:   map[string]chan struct{}{},
		runs:      map[int64]*Run{},
		emptied:   map[seat]bool{},
		missing:   map[int64]time.Time{},
	}
}

// Register adds a kind of job under its name in the API. Call it before Start.
func (e *Engine) Register(name string, kind Kind) {
	if e.kinds[name] != nil {
		panic("job: the kind " + name + " is registered twice")
	}
	e.kinds[name] = kind
}

// Start puts the jobs in order that the last process left behind, and begins to
// run jobs until ctx ends. Then call Stop before the store is closed.
func (e *Engine) Start(ctx context.Context) error {
	if err := e.change(ctx, recoverJobs); err != nil {
		return fmt.Errorf("recover the jobs: %w", err)
	}
	ctx, e.stop = context.WithCancel(ctx)
	e.tasks.Go(func() { e.watchClock(ctx) })
	e.tasks.Go(func() { e.watchDrives(ctx) })
	e.tasks.Go(func() { e.cleanUpAll(ctx) })
	go func() {
		defer close(e.stopped)
		<-ctx.Done()
		finished := make(chan struct{})
		go func() { e.tasks.Wait(); close(finished) }()
		e.awaitEnd(finished)
	}()
	return nil
}

// awaitEnd returns when finished is closed, or when the steps have had their time.
func (e *Engine) awaitEnd(finished <-chan struct{}) {
	look := time.NewTicker(time.Second)
	defer look.Stop()
	began := time.Now()
	var free time.Time // since when no tape was seen in use; zero while one is
	told := false
	for {
		inUse := e.drives.TapesInUse()
		if len(inUse) > 0 {
			free = time.Time{}
		} else if free.IsZero() {
			free = time.Now()
		}
		switch {
		case len(inUse) == 0 && time.Since(free) >= shutdownGrace:
			e.log.Warn("a job did not stop in time; it continues from its last checkpoint after the next start")
			return
		case len(inUse) > 0 && time.Since(began) >= tapeGrace:
			e.log.Warn("a tape is still in use, but tapeshelf does not wait any longer; the job continues from its last checkpoint after the next start, and LTFS may have to check the tape first",
				"drives", inUse, "after", tapeGrace)
			return
		case len(inUse) > 0 && !told:
			told = true
			e.log.Info("stopping: waiting until LTFS has finished with the tape, which can take minutes; do not switch off the computer or the drive", "drives", inUse, "at_most", tapeGrace)
		}
		select {
		case <-finished:
			return
		case <-look.C:
		}
	}
}

// Stop ends the steps that run and waits for them: up to shutdownGrace, and up to tapeGrace
// while a tape is in use. What does not end in time is left to Kind.Resume.
func (e *Engine) Stop() {
	e.stop()
	<-e.stopped
}

// recoverJobs changes the jobs that were running when the process ended. No
// worker exists yet, so nothing else has touched them since.
func recoverJobs(c *change) error {
	for _, j := range c.jobs {
		state := State(j.State)
		if state != Running && state != Pausing {
			continue
		}
		if err := c.log(j.ID, "tapeshelf was stopped while this job ran."); err != nil {
			return err
		}
		var err error
		switch {
		case j.Cancelling == 1:
			err = c.cancel(j)
		case state == Pausing:
			err = c.to(j, Paused)
		default:
			// Its drive may be gone. As a waiting job, the user can skip it then.
			setWait(j, &Wait{Reason: ReasonDrive, Since: c.now})
			if err = c.dropQuestion(j.ID); err == nil { // it says what the job did
				err = c.to(j, Waiting)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Wake makes the engine look at once whether a job can start or go on, for
// example because a problem was answered. Without it, that takes a few seconds.
// It also takes that long for a job that has only just begun to wait.
func (e *Engine) Wake() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, worker := range e.workers {
		poke(worker)
	}
	for _, run := range e.runs {
		poke(run.wake)
	}
	poke(e.wakeClock)
}

// poke wakes the reader of a channel with room for one value.
func poke(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

// pause returns after d, when wake is poked, or with false when ctx ends.
func pause(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-wake:
	case <-ctx.Done():
	}
	return ctx.Err() == nil
}

// watchClock queues the scheduled jobs when their time has come, ends snoozes, lets jobs give up
// two drives of which one does not come back,
// and starts a worker for every new drive.
func (e *Engine) watchClock(ctx context.Context) {
	for {
		e.startWorkers(ctx)
		rest, err := e.checkTimes(ctx)
		if err != nil && ctx.Err() == nil {
			e.log.ErrorContext(ctx, "cannot check the scheduled jobs", "err", err)
		}
		if !pause(ctx, rest, e.wakeClock) {
			return
		}
	}
}

func (e *Engine) startWorkers(ctx context.Context) {
	list := e.drives.List()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range list {
		if e.workers[d.Serial] == nil {
			w := &worker{Engine: e, serial: d.Serial, wake: make(chan struct{}, 1)}
			e.workers[d.Serial] = w.wake
			// It stays for good. Without its drive it does nothing.
			e.tasks.Go(func() { w.work(ctx) })
		}
	}
}

// checkTimes writes only when there is something to do. It returns how long nothing is due.
func (e *Engine) checkTimes(ctx context.Context) (rest time.Duration, err error) {
	gone := func(serial string) bool {
		return slices.ContainsFunc(e.drives.List(), func(d drives.Drive) bool { return d.Serial == serial && d.State == drives.StateGone })
	}
	due := func(j *gen.Job) (at time.Time, ok bool) {
		if State(j.State) == Scheduled {
			return time.Unix(*j.ScheduledAt, 0), true
		}
		if at, ok := patience(j); ok {
			return at, true
		}
		if at, ok := e.misses(j, gone); ok {
			return at, true
		}
		if w := waitOf(j); w != nil && w.SnoozedUntil != nil {
			return *w.SnoozedUntil, true
		}
		return time.Time{}, false
	}
	jobs, err := unfinishedJobs(ctx, e.store.Read())
	if err != nil {
		return pollInterval, err
	}
	e.forget(jobs)
	// A new drive is an event, also while a job waits for one.
	rest = idleInterval
	for _, j := range jobs {
		if at, ok := due(j); ok {
			rest = min(rest, time.Until(at))
		}
	}
	if rest > 0 {
		return rest, nil
	}
	err = e.change(ctx, func(c *change) error {
		for _, j := range c.jobs { // the scheduled ones in the order of their time
			if at, ok := due(j); !ok || at.After(c.now) {
				continue
			}
			if State(j.State) == Scheduled {
				j.Rank = c.end()
				if err := c.to(j, Queued); err != nil {
					return err
				}
				continue
			}
			_, patient := patience(j)
			if _, misses := e.missing[j.ID]; patient || misses {
				if err := c.givesUp(j, gone); err != nil {
					return err
				}
				continue
			}
			w := waitOf(j)
			w.SnoozedUntil = nil
			setWait(j, w)
			if err := c.save(j); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return pollInterval, err
	}
	e.Wake()
	return 0, nil
}

// patience returns until when a job keeps two drives of which one is gone.
func patience(j *gen.Job) (until time.Time, ok bool) {
	if j.SecondDrive == "" || State(j.State) != Waiting {
		return time.Time{}, false
	}
	w := waitOf(j)
	return w.Since.Add(grace), w.Reason == ReasonDrive
}

// misses returns until when a job that does not run keeps two drives of which one is gone: one that
// somebody has just resumed, or that waits for an answer.
func (e *Engine) misses(j *gen.Job, gone func(serial string) bool) (until time.Time, ok bool) {
	state := State(j.State)
	if j.HoldsDrive == 0 || j.SecondDrive == "" || state != Queued && state != Waiting || !gone(j.Drive) && !gone(j.SecondDrive) {
		delete(e.missing, j.ID)
		return time.Time{}, false
	}
	if _, known := e.missing[j.ID]; !known {
		e.missing[j.ID] = time.Now()
	}
	return e.missing[j.ID].Add(grace), true
}

// forget drops what e.missing has about jobs that have ended.
func (e *Engine) forget(unfinished []*gen.Job) {
	maps.DeleteFunc(e.missing, func(id int64, _ time.Time) bool {
		return !slices.ContainsFunc(unfinished, func(j *gen.Job) bool { return j.ID == id })
	})
}

// givesUp lets others have the two drives of a job, because one of them does not come back. A job that
// is queued is the next one again. Every other one waits for the drive, and a question about the tape
// in there is taken back.
func (c *change) givesUp(j *gen.Job, gone func(serial string) bool) error {
	if err := c.log(j.ID, "The drive has not come back for %.0f minutes, so the job gives the other one to the next jobs.", grace.Minutes()); err != nil {
		return err
	}
	j.HoldsDrive = 0
	if State(j.State) == Queued {
		if err := c.goesOn(j); err != nil {
			return err
		}
		return c.save(j)
	}
	w := waitOf(j)
	if w.Reason != ReasonDrive {
		if err := c.withdraw(j); err != nil {
			return err
		}
		w = &Wait{Reason: ReasonDrive, Since: c.now.Add(-grace)}
		if !gone(j.Drive) {
			w.Drive = j.SecondDrive
		}
	}
	w.Aside = true
	setWait(j, w)
	return c.save(j)
}

// watchDrives wakes the workers when something was inserted, so that the user
// does not wait for the next poll.
func (e *Engine) watchDrives(ctx context.Context) {
	for ctx.Err() == nil {
		e.followEvents(ctx)
	}
}

func (e *Engine) followEvents(ctx context.Context) {
	sub := e.bus.Subscribe()
	defer sub.Close()
	// For what has happened before. Events are lost if this goroutine is too slow.
	e.Wake()
	for {
		select {
		case <-ctx.Done():
			return
		case m, ok := <-sub.C:
			if !ok {
				return
			}
			if _, ok := m.Event.(events.DriveUpdated); ok {
				e.Wake()
			}
		}
	}
}

// cleanUpAll calls Kind.Cleanup for the jobs that a worker does not clean up:
// those that were cancelled without running, and those of the last process.
func (e *Engine) cleanUpAll(ctx context.Context) {
	for {
		e.cleanUp(ctx)
		if !pause(ctx, retryCleanupEvery, e.wakeClean) {
			return
		}
	}
}

func (e *Engine) cleanUp(ctx context.Context) {
	select {
	case e.cleaning <- struct{}{}:
		defer func() { <-e.cleaning }()
	case <-ctx.Done():
		return
	}
	jobs, err := e.store.Read().ListJobsToCleanUp(ctx)
	if err != nil && ctx.Err() == nil {
		e.log.ErrorContext(ctx, "cannot list the jobs to clean up", "err", err)
	}
	for _, j := range jobs {
		kind := e.kinds[j.Kind]
		if kind == nil {
			continue // a later version may know it again
		}
		_, err := guard(func() (struct{}, error) { return struct{}{}, kind.Cleanup(ctx, recordOf(&j)) })
		if err == nil {
			err = e.store.WriteTx(ctx, func(q *gen.Queries) error { return q.SetJobCleanedUp(ctx, j.ID) })
		}
		if err != nil && ctx.Err() == nil {
			e.log.ErrorContext(ctx, "cannot clean up after a job; trying again later", "job", j.ID, "kind", j.Kind, "err", err)
		}
	}
}

// guard turns a panic of a kind into an error.
func guard[T any](f func() (T, error)) (result T, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return f()
}

// explainFailure returns the message for the user about the error that made a
// job fail. The log has the error itself.
func (e *Engine) explainFailure(job int64, err error) string {
	if f := e.explain(err); f.Code != fault.Internal {
		return f.Message
	}
	return fmt.Sprintf("Something went wrong. The server log says what, under job %d.", job)
}

func (e *Engine) liveRun(job int64) *Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[job]
}

var errCancelled = errors.New("the user has cancelled the job")

// EndedByUser says why the context of a step has ended: true if the user has cancelled the job, and
// false if the server stops, so that the next one goes on with the job.
func EndedByUser(ctx context.Context) bool { return errors.Is(context.Cause(ctx), errCancelled) }

// serverKey has the context of a step without the cancel of the user, which ends when the server stops.
type serverKey struct{}

// ThroughCancel returns a context for work that a cancel by the user must not cut short, because what
// the job has done counts only with it. It ends when the server stops, as ctx does then. Outside a
// step, it ends with ctx.
func ThroughCancel(ctx context.Context) (context.Context, context.CancelFunc) {
	server, ok := ctx.Value(serverKey{}).(context.Context)
	if !ok {
		return context.WithCancel(ctx)
	}
	through, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stop := context.AfterFunc(server, func() { cancel(context.Cause(server)) })
	return through, func() { stop(); cancel(nil) }
}
