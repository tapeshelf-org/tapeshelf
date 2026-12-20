// Package describing asks the exporters of collections what the files are, and has the
// answers stored. docs/exporters.md is the contract, and the package summary reads what an
// exporter sends. The entries are in the package catalog, and the pictures and the view of
// the last good bundle in a folder of the data directory.
//
// An exporter is a program of somebody else. Whatever it does, the last good answer stays
// until there is another one, the catalog keeps its room on the disk, and nobody waits longer
// than the user has allowed.
//
// After an answer, pictures.go has the package preview make small pictures in the background.
// Only those are ever shown, and they stay when the ones of the exporter are deleted. view.go
// has what a browser loads to show all that.
package describing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// Config is what a Service needs.
type Config struct {
	Log         *slog.Logger
	Collections *collection.Collections
	Catalog     *catalog.Catalog
	Bus         *events.Bus
	// Folder is for what the bundles have besides the entries. Nothing else may be in it.
	Folder string
	// Dial opens the connections to exporters. nil is for real ones.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Free returns how many bytes can be written to the disk of a path.
	Free func(path string) (int64, error)
	// Size returns how large the catalog is.
	Size func(context.Context) (int64, error)
	// Pictures makes the pictures of the entries. nil means that there are none.
	Pictures *Pictures
	// Tapes returns all tapes, for the page of one and for the menu, and DefaultView the files of
	// the page that a tape gets if the exporter has brought none.
	Tapes       func(context.Context) ([]library.Tape, error)
	DefaultView map[string][]byte
}

const (
	// storeTime is how long it may take to store an answer that is complete. 200,000 entries
	// need some seconds. After it, a job goes on without them.
	storeTime = 5 * time.Minute
	// testTime is for the question who an exporter is.
	testTime = 10 * time.Second
)

// Service asks the exporters. It is safe for concurrent use.
type Service struct {
	Config
	// base ends when Run does, and with it what Update has begun.
	base context.Context
	stop context.CancelFunc
	work sync.WaitGroup

	mu     sync.Mutex
	closed bool
	runs   map[string]*run          // by the slug of the collection
	locks  map[string]chan struct{} // the same; has a value while somebody changes what is stored
	// See pictures.go.
	wake    chan struct{}
	missed  atomic.Bool        // the work on the pictures has found a lock that somebody else had
	counted map[string]counted // by the slug too
	trouble string

	// See view.go.
	secret  []byte // makes the keys of views
	placing sync.Mutex
	placed  map[shown]*placed // guarded by placing
	placedT []shown           // those of one tape in placed, the oldest first

	// See tapes.go.
	counting sync.Mutex
	onTapes  map[int64]*tapeCounts // by the number of the collection; guarded by mu
}

// run is one question to an exporter and everything that follows.
type run struct {
	c        collection.Described
	settings collection.ExporterSettings
	reason   string // summary.ForWrite or summary.ForUpdate
	job      int64
	since    time.Time
	cancel   context.CancelCauseFunc
	done     chan struct{} // closed at the end, when result is there
	result   Result
}

// Result is how a run has ended, for the job that waits for it.
type Result struct {
	// Asked is false if the collection has no exporter. Nothing else is set then.
	Asked bool
	// Who is the exporter in a sentence, such as "the exporter romm".
	Who string
	// Failure is a sentence that says why there is no new summary, or "".
	Failure string
	// Summary is the last good one, or nil if there was none yet.
	Summary *catalog.Summary
}

// New returns a service. Run must be called too.
func New(c Config) *Service {
	s := &Service{Config: c, runs: map[string]*run{}, locks: map[string]chan struct{}{}, wake: make(chan struct{}, 1), counted: map[string]counted{},
		secret: newSecret(), placed: map[shown]*placed{}, onTapes: map[int64]*tapeCounts{}}
	s.base, s.stop = context.WithCancel(context.Background())
	return s
}

// Run finishes what was interrupted when the server stopped, and then makes pictures. It
// returns after the end of the context and of everything that Update has begun.
func (s *Service) Run(ctx context.Context) {
	if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
		s.Log.Error("tidy up the summaries", "error", err)
	}
	var pictures sync.WaitGroup
	if s.Pictures != nil {
		pictures.Go(func() { s.makePictures(ctx) })
	}
	<-ctx.Done()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.stop()
	s.work.Wait()
	pictures.Wait()
}

var (
	errChanged  = errors.New("the settings of the exporter have changed")
	errStopping = errors.New("tapeshelf is stopping")
)

// tooLong is the end of the time limit.
type tooLong struct{ limit time.Duration }

func (e tooLong) Error() string { return "not done after " + minutes(e.limit) }

func minutes(d time.Duration) string {
	if d == time.Minute {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", d/time.Minute)
}

// begin registers a run, or returns the one that is going on. The caller must call finish.
func (s *Service) begin(c collection.Described, reason string, job int64, cancel context.CancelCauseFunc) (r, other *run, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, errStopping
	}
	if other := s.runs[c.ID]; other != nil {
		return nil, other, nil
	}
	r = &run{c: c, settings: *c.Exporter, reason: reason, job: job, since: time.Now(), cancel: cancel, done: make(chan struct{})}
	s.runs[c.ID] = r
	s.work.Add(1)
	return r, nil, nil
}

func (s *Service) finish(r *run, result Result) {
	s.mu.Lock()
	r.result = result
	delete(s.runs, r.c.ID)
	s.mu.Unlock()
	close(r.done)
	s.updated(r.c.ID)
	s.wakePictures()
	s.work.Done()
}

func (s *Service) updated(id string) { s.Bus.Publish(events.SummaryUpdated{Collection: id}) }

// lockOf returns the lock of a collection, which has room for one value.
func (s *Service) lockOf(id string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[id] == nil {
		s.locks[id] = make(chan struct{}, 1)
	}
	return s.locks[id]
}

// lock waits until nobody else changes what is stored of a collection.
func (s *Service) lock(ctx context.Context, id string) (unlock func(), err error) {
	l := s.lockOf(id)
	select {
	case l <- struct{}{}:
		return func() {
			<-l
			if s.missed.Swap(false) {
				s.wakePictures()
			}
		}, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// tryLock is lock for the work on the pictures, which does not wait. If somebody has the
// lock, the end of that wakes the work again.
func (s *Service) tryLock(id string) (unlock func(), ok bool) {
	l := s.lockOf(id)
	for range 2 { // the second time, the other one knows that he has to wake somebody
		select {
		case l <- struct{}{}:
			return func() { <-l }, true
		default:
			s.missed.Store(true)
		}
	}
	return nil, false
}

// ForWrite asks the exporter of a collection for a job that is going to write, and returns
// when the answer is in the catalog, or when it is clear that there is none. An answer that
// was asked for by Update serves as well. The error is only that of ctx, or one of the
// database before anybody was asked: everything else is in the Result. asking is called once
// with the name of the exporter in a sentence and the time limit, unless there is no exporter.
func (s *Service) ForWrite(ctx context.Context, id string, job int64, asking func(who string, limit time.Duration)) (Result, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil || c.Exporter == nil {
		return Result{}, err
	}
	before, err := s.Catalog.Summary(ctx, c.Row)
	if err != nil {
		return Result{}, err
	}
	who := whoIs(c, before)
	asking(who, c.Exporter.Time())
	running, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r, other, err := s.begin(c, summary.ForWrite, job, cancel)
	if err != nil {
		// The server stops the jobs at the same time, and asks again after the next start.
		<-ctx.Done()
		return Result{}, context.Cause(ctx)
	}
	if r != nil {
		s.updated(id)
		result := s.ask(running, r)
		s.finish(r, result)
		return result, context.Cause(ctx)
	}
	// The limit is that of the settings, however long the other one is at it already.
	wait, cancelWait := context.WithTimeout(ctx, c.Exporter.Time()+storeTime)
	defer cancelWait()
	select {
	case <-other.done:
		return other.result, nil
	case <-wait.Done():
		if ctx.Err() != nil {
			return Result{}, context.Cause(ctx)
		}
		return Result{true, who, s.explain(c, who, tooLong{c.Exporter.Time()}), good(before)}, nil
	}
}

// Update asks the exporter of a collection because the user wants it, and returns at once.
func (s *Service) Update(ctx context.Context, id string) (*Summary, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.Exporter == nil {
		return nil, fault.New(fault.Conflict, "%s has no exporter.", c.Name)
	}
	asking, cancel := context.WithCancelCause(s.base)
	r, other, err := s.begin(c, summary.ForUpdate, 0, cancel)
	if err == nil && other != nil {
		err = fault.New(fault.Conflict, "The exporter of %s is being asked already.", c.Name)
	}
	if err != nil {
		cancel(nil)
		return nil, err
	}
	go func() {
		defer cancel(nil)
		s.finish(r, s.ask(asking, r))
	}()
	s.updated(id)
	return s.Summary(ctx, id)
}

// Summary is the state of the summary of a collection.
type Summary struct {
	Collection string
	// Exporter is nil if the collection has none.
	Exporter *collection.ExporterSettings
	// Last is what the catalog has, or nil if the exporter was never asked. Last.Run is 0 if
	// it has never given a good answer.
	Last *catalog.Summary
	// Running is the run that is going on, or nil.
	Running *Running
	// Pictures is how far the pictures of Last are. It is nil for a moment after an answer and
	// after a start, and if this instance makes none.
	Pictures *PictureState
}

// Running is a run that is going on.
type Running struct {
	Since  time.Time
	Reason string        // summary.ForWrite or summary.ForUpdate
	Job    int64         // that asks, or 0
	Limit  time.Duration // for the answer, from Since on
}

// Summary returns the state of the summary of a collection. Every collection has one.
func (s *Service) Summary(ctx context.Context, id string) (*Summary, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil {
		return nil, err
	}
	result := &Summary{Collection: id, Exporter: c.Exporter}
	s.mu.Lock()
	if r := s.runs[id]; r != nil {
		result.Running = &Running{r.since, r.reason, r.job, r.settings.Time()}
	}
	s.mu.Unlock()
	if result.Last, err = s.Catalog.Summary(ctx, c.Row); err != nil {
		return nil, err
	}
	result.Pictures, err = s.pictureState(ctx, c, result.Last)
	return result, err
}

func (s *Service) at(address string) (*summary.Exporter, error) {
	e, err := summary.At(address)
	if err == nil && s.Dial != nil {
		e.DialWith(s.Dial)
	}
	return e, err
}

// Tested is the answer of an exporter to the question who it is.
type Tested struct {
	OK     bool
	Detail string // a sentence for the user
	summary.About
}

// Test asks an exporter who it is. address is one that the user is about to set, or nil for
// the one of the collection.
func (s *Service) Test(ctx context.Context, id string, address *string) (*Tested, error) {
	c, err := s.Collections.Described(ctx, id)
	if err != nil {
		return nil, err
	}
	if address == nil {
		if c.Exporter == nil {
			return nil, fault.New(fault.Conflict, "%s has no exporter.", c.Name)
		}
		address = &c.Exporter.Address
	}
	at, err := s.at(strings.TrimSpace(*address))
	if err != nil {
		return nil, fault.Invalid("address", "must be an address without a password, such as http://films:8080.")
	}
	ctx, cancel := context.WithTimeoutCause(ctx, testTime, fmt.Errorf("it has not answered within %d seconds", testTime/time.Second))
	defer cancel()
	about, err := at.About(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err // the user has gone
		}
		return &Tested{Detail: sentence(err.Error()), About: about}, nil
	}
	detail := about.Exporter
	if about.Version != "" {
		detail += ", version " + about.Version + ","
	}
	return &Tested{true, detail + " has answered.", about}, nil
}

// Settle follows a change of the settings of a collection, and its deletion. Without an
// exporter, only the entries stay whose content is on a tape. A run with settings that count
// no more is stopped. It is quick if nothing of that is needed, and may be called always.
//
// The settings are stored already, so there is nobody who could do something about an error.
// It is in the log, and the next start of the server tries again.
func (s *Service) Settle(ctx context.Context, id string) {
	// Half of it helps nobody, also if the browser has gone.
	if err := s.settle(context.WithoutCancel(ctx), id); err != nil {
		s.Log.Error("follow the settings of an exporter", "collection", id, "error", err)
	}
}

func (s *Service) settle(ctx context.Context, id string) error {
	c, err := s.Collections.Described(ctx, id)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		c, err = collection.Described{ID: id}, nil
		defer s.wakePictures()
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	r := s.runs[id]
	s.mu.Unlock()
	if r != nil && (c.Exporter == nil || *c.Exporter != r.settings || c.Row != r.c.Row) {
		r.cancel(errChanged)
		<-r.done
	}
	if c.Exporter != nil {
		return nil // what another exporter said stays until this one has answered
	}
	unlock, err := s.lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	return s.end(ctx, c)
}

// end is for a collection without an exporter. The caller has its lock.
func (s *Service) end(ctx context.Context, c collection.Described) error {
	last, err := s.Catalog.Summary(ctx, c.Row)
	if err != nil {
		return err
	}
	if last != nil && (last.Entries > 0 || last.Failure != nil || last.Kept == 0) {
		if err := s.Catalog.EndSummary(ctx, c.Row); err != nil {
			return err
		}
		if last, err = s.Catalog.Summary(ctx, c.Row); err != nil {
			return err
		}
		defer s.wakePictures()
		s.updated(c.ID)
	}
	if last == nil {
		return s.folder(c.ID).removeAll()
	}
	return s.keepPictures(ctx, c, strconv.FormatInt(last.Run, 10))
}

// sweep deletes what runs have left that did not come to their end, and finishes what Settle
// has begun.
func (s *Service) sweep(ctx context.Context) error {
	all, err := s.Collections.AllDescribed(ctx)
	if err != nil {
		return err
	}
	folders, err := s.folders()
	if err != nil {
		return err
	}
	for _, c := range all {
		delete(folders, c.ID)
		if err := s.sweepOne(ctx, c); err != nil {
			return err
		}
	}
	for id := range folders {
		// It looks whether there is such a collection by now.
		if err := s.settle(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) sweepOne(ctx context.Context, c collection.Described) error {
	s.mu.Lock()
	busy := s.runs[c.ID] != nil
	s.mu.Unlock()
	if busy {
		return nil // a run does the same when it begins
	}
	unlock, err := s.lock(ctx, c.ID)
	if err != nil {
		return err
	}
	defer unlock()
	if c.Exporter == nil {
		return s.end(ctx, c)
	}
	_, err = s.tidy(ctx, c)
	return err
}

// tidy deletes everything that does not belong to the last good run, and returns that. The
// caller has the lock.
func (s *Service) tidy(ctx context.Context, c collection.Described) (*catalog.Summary, error) {
	if err := s.Catalog.DropSummaryRuns(ctx, c.Row); err != nil {
		return nil, err
	}
	last, err := s.Catalog.Summary(ctx, c.Row)
	if err != nil {
		return nil, err
	}
	keep := ""
	if last != nil {
		keep = strconv.FormatInt(last.Run, 10)
	}
	return last, s.folder(c.ID).removeOthers(keep)
}
