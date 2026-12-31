// Package scan keeps the picture that the catalog has of the NAS current.
//
// # What a scan does
//
//  1. It goes through the storage folder and compares the names, sizes and times of
//     the files with the catalog, folder by folder. New files get into the catalog at
//     once, without a hash. A file with the known size and time is not opened, and
//     nothing is written for it.
//  2. It reads the files that cannot be judged without their content: one with the
//     known size and another time, and a new one that is as large as a missing one,
//     because it can be the same file at another path.
//  3. It does both once more for each share or disk that did not answer, if it answers now;
//     see again.go.
//  4. Now it knows which of the missing files were moved, and which are gone.
//
// Between two scans, the Scanner reads the other files that nobody has read yet. So
// their hash is known when they are moved or turn out to be duplicates. A file that
// goes to a tape before that gets its hash from there and is not read twice.
//
// # When a file counts as gone
//
// Only if its folder was read to the end, or is missing in a folder that was, and if
// the file is still not there when everything else is done. And never
//
//   - on a share that does not answer, or that was mounted or unmounted during the
//     scan, or that answers only since the second try;
//   - where something else is mounted than when the files were last seen, unless it
//     has at least half of them. A share that is not mounted leaves an ordinary
//     folder behind, which can be empty or have files of its own;
//   - if no file at all is left of what a folder of a collection has on a mount, and a
//     tape lacks one of them. That is what a share looks like whose server has lost its
//     disk.
//
// In these cases the scan reports a Problem, and the files stay as they are. If nothing
// is left and tapes have all of it, the user has emptied the folder after archiving it.
// That is no problem, and if it was the disk after all, it does no harm: the files come
// back as they were, and nothing is written twice. The same goes for a folder that does
// not exist any more, if the one above it was read. If tapes lack something, the user
// can still say that the files were deleted, see Scanner.ConfirmDeleted.
//
// What was moved is found first. So only files that are nowhere else are asked about.
//
// After the catalog came back from the tapes, nobody knows whether the NAS is there too. So
// until a scan has found at least half of the files in a folder of a collection, nothing in
// it counts as gone without a question, also if tapes have all of it (catalog.Source.Unseen).
//
// # Owners, types and extended attributes
//
// The user can keep more about files; see the package filemeta. None of it is a change of
// the file. The owner and the permissions come with the list of a folder and cost nothing.
// The type comes from the first bytes when a file is read for its hash, and no file is read
// for its type alone. So a file that was read before keeps none. The extended attributes
// need a question for each file, which a share answers about as fast as the one for its
// size. Those of cloud mounts are not asked for.
//
// # What uses the disk
//
// One goroutine works on each disk, server or cloud mount, so one folder is listed or
// one file is read at a time there. A spinning disk and a network become slower with
// two, and a slow mount does not hold up the others. A file of a cloud mount is read
// only if point 2 needs it, because every byte takes long and can cost money, and the
// folders of one that is in no collection are listed only if the user asks for it. A
// folder with the snapshots of a NAS that is left out is not listed at all; see leftout.go.
//
// While a job uses files of the user, or the speed of a mount is measured, nothing is
// read. A file that is being read then is read again from the beginning later. Listing
// folders goes on, because a job can last for days. Only a scan that begins during a
// measurement waits for its end, which takes some seconds for each mount.
//
// # Memory
//
// Nothing is kept for a file that has not changed. A scan holds the entries of one
// folder for each disk, about 100 bytes and the name for each, and 8 to 24 bytes for
// each file that is missing or that was only touched.
package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// Files is the storage folder. *storage.Folders is the only real one.
type Files interface {
	Places(ctx context.Context) ([]storage.Place, error)
	ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error)
	Missing(ctx context.Context, at storage.Place, folder string, names []string) ([]bool, error)
	Attributes(ctx context.Context, at storage.Place, folder string, names []string) ([]*filemeta.Attributes, error)
	OpenFile(ctx context.Context, at storage.Place, file string) (*storage.OpenedFile, error)
	Measuring() bool
}

// Config has what a Scanner needs.
type Config struct {
	Log     *slog.Logger
	Bus     *events.Bus
	Catalog *catalog.Catalog
	// Layout returns the folders of all collections. *collection.Collections has it.
	Layout func(context.Context) (collection.Layout, error)
	Files  Files
	Root   string // the storage folder, as the user knows it
	// Arrange puts the files into their items after a marker has come or gone.
	// *collection.Collections has it.
	Arrange func(context.Context) error
	// Keep returns what the user wants to know about files. nil means nothing.
	Keep func(context.Context) (filemeta.Keep, error)
	// Nightly returns when to scan every day, or nil for never.
	Nightly func(context.Context) (*schedule.Daily, error)
	// Busy returns the number of a job that uses files of the user now, or 0.
	Busy func(context.Context) (int64, error)
	// LeaveOut takes out of a collection what the patterns of names leave out now and the
	// catalog still has, and says whether it could. *collection.Collections has it; nil
	// leaves everything as it is.
	LeaveOut func(ctx context.Context, collection int64, folders []string, files []int64) (bool, error)
}

// Scanner runs one scan at a time. It is safe for concurrent use.
type Scanner struct {
	Config
	record func(context.Context, catalog.Batch) (catalog.Changes, error)
	wake   chan struct{}

	mu       sync.Mutex
	status   Status
	options  Options
	last     time.Time // when the last scan began, for the schedule
	again    bool      // a restart has interrupted the last scan, so it is repeated
	lastID   int64
	next     *Options // a scan that follows the one that runs
	stopped  error    // why the scan that runs has to end
	stop     context.CancelCauseFunc
	changed  map[int64]bool // the collections in which the scan that runs has found something new
	quiet    bool           // every file that can be read has been read since the last scan
	counted  *Counted       // see Status.Counted
	progress *events.Progress
	spots    map[string]spot // where the scan that runs is, by the disk; see looking.go
}

// Options are what the user can choose for a scan.
type Options struct {
	// IncludeCloud also lists the cloud mounts that are in no collection.
	IncludeCloud bool

	confirmed []string // the versions of a Deletion, see ConfirmDeleted
}

// State says what the scanner does.
type State string

const (
	Idle    State = "idle"
	Walking State = "walking" // compares names, sizes and times
	Reading State = "reading" // reads the files for which that is not enough
)

// Result says how a scan ended.
type Result string

const (
	Complete Result = "complete"
	// Incomplete means that a folder of a collection could not be judged; Problems
	// say why. What is in no collection leaves a scan Complete; see NotRead.
	Incomplete Result = "incomplete"
	Cancelled  Result = "cancelled"
	// Interrupted means that the server stopped, or that another scan has taken the
	// place of one that waited for a job.
	Interrupted Result = "interrupted"
	Failed      Result = "failed" // the log says why
)

// Status is the scan that runs, or else the last one.
type Status struct {
	State State
	// StartedAt is nil before the first scan. FinishedAt is nil while one runs, and
	// for one that a restart has interrupted.
	StartedAt, FinishedAt *time.Time
	// WaitsForJob is the number of the job that has to end before the scan goes on
	// with reading, or 0.
	WaitsForJob int64
	NextAt      *time.Time // the next scan by itself; nil if it is switched off
	// Folder is the one that the scan looks into now, or in which it reads a file, and "" if it
	// does neither. There is one for each disk, and this is where nothing new has come for the
	// longest time.
	Folder string // absolute
	// QuietSince is when something came from that disk at last, or when the scan began to ask it.
	// It is nil if that is less than QuietAfter ago.
	QuietSince *time.Time
	// Again says that the scan asks the places once more that did not answer, or looks into those
	// that answer now; see again.go. So Found can have become smaller.
	Again bool
	Report
	// Unread are the files in collections that nobody has read yet, so that their hash
	// is not known. They are read between the scans, except those of cloud mounts.
	Unread catalog.Amount
	// Counted is what the patterns of names left out at the last scan that has counted it,
	// or nil before that one.
	Counted *Counted
}

// Report is what is stored about a scan.
type Report struct {
	Result Result `json:"result"` // "" while it runs
	// Found is everything in the storage folder that was listed.
	Found catalog.Amount `json:"found"`
	// Expected is how many files the scan before found, or 0 if nobody knows.
	Expected int64 `json:"expected"`
	// ToRead has to be read to judge it, and Read is how much of that is done. ToRead
	// is 0 until everything is listed.
	ToRead  catalog.Amount  `json:"to_read"`
	Read    catalog.Amount  `json:"read"`
	Changes catalog.Changes `json:"changes"`
	// Emptied are the folders of which no file is left, and nothing is wrong with that.
	// Their files are in Changes.Gone, in so far as this scan has found it out.
	Emptied []Emptied `json:"emptied"`
	// Problems are the first hundred.
	Problems     []Problem `json:"problems"`
	MoreProblems int       `json:"more_problems"`
	// NotRead are the folders in no collection that could not be read, the first hundred of
	// those about which nobody has decided and of those that are left out. They are no
	// problems: nobody wants a file of them on tape, so nobody has to do anything.
	// MoreNotRead counts the others about which nobody has decided.
	NotRead     []NotRead `json:"not_read"`
	MoreNotRead int       `json:"more_not_read"`
	// LeftOut is what each pattern of names has left out. It is nil in a report from
	// before the patterns.
	LeftOut []LeftOut `json:"left_out"`
}

// Problem is something that the scan could not judge. The files that the catalog has
// there stay as they are.
type Problem struct {
	Path    string `json:"path"` // absolute
	Reason  Reason `json:"reason"`
	Message string `json:"message"`
	// At is when the scan has found it, which can be hours before it ended. It is nil in the
	// report of an older version.
	At *time.Time `json:"at"`
	// Deletion is there if the user can say that the files were deleted on purpose. See
	// ConfirmDeleted.
	Deletion *Deletion `json:"deletion"`
}

// NotRead is a folder in no collection that a scan could not read. So nobody knows how much is
// in it.
type NotRead struct {
	Path   string    `json:"path"`   // absolute
	Reason Reason    `json:"reason"` // Unreachable or Forbidden
	At     time.Time `json:"at"`     // when the scan tried it
	// Pattern is the pattern of names that leaves it out, or "".
	Pattern string `json:"pattern"`
}

// Reason says what is wrong.
type Reason string

const (
	Unreachable Reason = "unreachable" // it does not answer or cannot be read
	Forbidden   Reason = "forbidden"
	Missing     Reason = "missing"     // there is no folder of a collection
	NotMounted  Reason = "not_mounted" // a share is not there
	OtherMount  Reason = "other_mount"
	Empty       Reason = "empty"       // it has lost all files, and not all are on tape
	MostlyGone  Reason = "mostly_gone" // most or all files that a recovered catalog has are not there
	Changed     Reason = "changed"     // it changed during the scan
)

const maxProblems = 100

// New returns a Scanner. Run does the work.
func New(c Config) *Scanner {
	if c.Keep == nil {
		c.Keep = func(context.Context) (filemeta.Keep, error) { return filemeta.Keep{}, nil }
	}
	return &Scanner{
		Config: c, record: c.Catalog.RecordScan, wake: make(chan struct{}, 1),
		status: Status{State: Idle, Report: Report{Problems: []Problem{}}},
	}
}

var (
	errCancelled  = errors.New("the user has cancelled the scan")
	errSuperseded = errors.New("another scan takes the place of the one that waited")
)

// Start begins a scan and returns at once. While one runs it starts nothing, unless
// the one that runs would not do: one that waits for a job ends for the new one, and
// after one without the cloud mounts another follows if they are asked for.
func (s *Scanner) Start(ctx context.Context, o Options) (Status, error) {
	s.mu.Lock()
	switch {
	case s.status.State == Idle:
		s.begin(o)
		s.notify()
	case s.status.WaitsForJob != 0:
		s.next = &Options{IncludeCloud: o.IncludeCloud || s.options.IncludeCloud, confirmed: s.options.confirmed}
		s.end(errSuperseded)
	case o.IncludeCloud && !s.options.IncludeCloud:
		s.next = &o
	}
	s.mu.Unlock()
	return s.Status(ctx)
}

// Quiet says whether the scanner needs no disk: no scan runs, and the files that nobody
// has read yet are read, as far as possible. Who makes the previews waits for it.
func (s *Scanner) Quiet() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quiet
}

// Cancel ends the scan that runs, which can take a moment. What it has recorded
// stays. It does nothing if none runs.
func (s *Scanner) Cancel(ctx context.Context) (Status, error) {
	s.mu.Lock()
	if s.status.State != Idle {
		s.next = nil
		s.end(errCancelled)
	}
	s.mu.Unlock()
	return s.Status(ctx)
}

// Status returns the scan that runs, or else the last one.
func (s *Scanner) Status(ctx context.Context) (Status, error) {
	s.mu.Lock()
	status, last := s.status, s.last
	status.Problems, status.NotRead = slices.Clone(status.Problems), slices.Clone(status.NotRead)
	status.Counted = s.counted
	s.where(&status)
	s.mu.Unlock()
	nightly, err := s.Nightly(ctx)
	if err != nil {
		return Status{}, err
	}
	if nightly != nil {
		now := time.Now()
		at := nightly.Due(last, now)
		if at.Before(now) {
			at = now // it is late and begins soon
		}
		status.NextAt = &at
	}
	return status, nil
}

// begin needs s.mu. The status says at once that a scan runs.
func (s *Scanner) begin(o Options) {
	now := time.Now()
	expected := s.status.Found.Files
	if s.status.Result != Complete && s.status.Result != Incomplete {
		expected = s.status.Expected
	}
	s.status = Status{
		State: Walking, StartedAt: &now, Unread: s.status.Unread,
		Report: Report{Expected: expected, Problems: []Problem{}},
	}
	s.options, s.last, s.again, s.stopped, s.quiet, s.changed = o, now, false, nil, false, map[int64]bool{}
	s.spots = map[string]spot{}
	s.Bus.Publish(events.ScanProgress{})
	s.progress = events.NewProgress(s.Bus, events.ScanProgress{})
}

// end needs s.mu.
func (s *Scanner) end(why error) {
	s.stopped = why
	if s.stop != nil {
		s.stop(why)
	}
}

func (s *Scanner) notify() {
	select {
	case s.wake <- struct{}{}:
	default: // Run will look anyway
	}
}

// update changes the status of the scan that runs and tells the subscribers.
func (s *Scanner) update(change func(*Status)) {
	s.mu.Lock()
	change(&s.status)
	progress := s.progress
	s.mu.Unlock()
	if progress != nil {
		progress.Report()
	}
}

// Run scans every day and when Start asks for it, and reads files in between. It
// returns soon after ctx has ended.
func (s *Scanner) Run(ctx context.Context) {
	if err := s.restore(ctx); err != nil {
		if ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "cannot read what came of the last scan", "err", err)
		}
	}
	for {
		between, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := s.readRest(between); err != nil && between.Err() == nil {
				s.Log.ErrorContext(ctx, "cannot read the files that are new", "err", err)
			}
			s.mu.Lock()
			s.quiet = between.Err() == nil && s.status.State == Idle
			s.mu.Unlock()
		}()
		more := schedule.Wait(ctx, s.wake, func(now time.Time) time.Time { return s.due(ctx, now) })
		stop()
		<-done
		if !more {
			return
		}
		s.mu.Lock()
		if s.status.State == Idle {
			s.begin(Options{})
		}
		s.mu.Unlock()
		for s.scan(ctx) {
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// due returns when the next scan begins by itself.
func (s *Scanner) due(ctx context.Context, now time.Time) time.Time {
	s.mu.Lock()
	again := s.again
	s.mu.Unlock()
	if again {
		return now
	}
	nightly, err := s.Nightly(ctx)
	if err != nil || nightly == nil {
		if err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "cannot find out when to scan", "err", err)
		}
		return now.AddDate(1, 0, 0)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nightly.Due(s.last, now)
}

// restore loads the last scan after a restart. One that the restart has interrupted
// is repeated at once, also if no scan begins by itself at night. If that was already
// the repetition, the scan may be what stops the server, so the next one waits for the
// night.
func (s *Scanner) restore(ctx context.Context) error {
	// Two say how the last one has ended; the others are for the last count of the patterns,
	// which a few scans that were cancelled in a row do not lose.
	scans, err := s.Catalog.LastScans(ctx, 10)
	if err != nil || len(scans) == 0 {
		return err
	}
	newest := scans[0]
	report := Report{Problems: []Problem{}}
	if newest.Result != "" {
		if err := json.Unmarshal([]byte(newest.Result), &report); err != nil {
			return fmt.Errorf("scan %d: %w", newest.ID, err)
		}
	}
	again := false
	if newest.FinishedAt == nil {
		report.Result = Interrupted
		again = len(scans) == 1 || scans[1].FinishedAt != nil
		if len(scans) > 1 && scans[1].Result != "" {
			var before Report
			if err := json.Unmarshal([]byte(scans[1].Result), &before); err != nil {
				return fmt.Errorf("scan %d: %w", scans[1].ID, err)
			}
			report.Expected = before.Found.Files
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastID = newest.ID
	if s.status.State != Idle {
		return nil // somebody was faster
	}
	s.counted = nil
	for i, one := range scans {
		var r Report
		if i == 0 {
			r = report
		} else if one.Result == "" || json.Unmarshal([]byte(one.Result), &r) != nil {
			break
		}
		if counts(r) {
			s.counted = &Counted{At: one.StartedAt, Patterns: r.LeftOut}
			break
		}
	}
	s.status.StartedAt, s.status.FinishedAt, s.status.Report = &newest.StartedAt, newest.FinishedAt, report
	if s.again = again; !again {
		s.last = newest.StartedAt
	}
	return nil
}

// scan runs the scan that begin has prepared, and says whether another one has to
// follow at once. The other one is prepared then.
func (s *Scanner) scan(ctx context.Context) (again bool) {
	scanCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	s.mu.Lock()
	s.stop = stop
	if s.stopped != nil {
		stop(s.stopped)
	}
	options, started := s.options, *s.status.StartedAt
	s.mu.Unlock()
	go s.tellQuiet(scanCtx)

	id, err := s.Catalog.StartScan(context.WithoutCancel(ctx), started)
	var r *run
	var changed bool
	if err == nil {
		s.mu.Lock()
		s.lastID = id
		s.mu.Unlock()
		r = newRun(s, id, started, options)
		changed, err = r.do(scanCtx)
		// Also after a scan that was cancelled, because what it has recorded stays.
		if arrangeErr := s.Arrange(ctx); err == nil {
			err = arrangeErr
		}
	}
	if ctx.Err() != nil {
		return false // The server stops. The next process finds a scan without an end.
	}
	result := Complete
	cause := context.Cause(scanCtx)
	switch {
	case errors.Is(cause, errCancelled):
		result = Cancelled
	case errors.Is(cause, errSuperseded):
		result = Interrupted
	case err != nil:
		result = Failed
		s.Log.ErrorContext(ctx, "the scan has failed", "err", err)
	case r.incomplete():
		result = Incomplete
	}

	finished := time.Now()
	s.mu.Lock()
	report := s.status.Report
	s.mu.Unlock()
	report.Result = result
	if r != nil {
		problems := r.problems()
		report.Problems, report.MoreProblems = problems.list()
		report.NotRead, report.MoreNotRead = problems.notRead()
		report.Emptied = r.emptied
		report.LeftOut = r.leftOutReport()
		if err := r.finish(ctx, finished, report); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "cannot record the end of the scan", "err", err)
			report.Result = Failed
		}
	}
	files, bytes, err := s.Catalog.CountUnread(ctx)
	if err != nil && ctx.Err() == nil {
		s.Log.ErrorContext(ctx, "cannot count the files that nobody has read", "err", err)
	}
	s.mu.Lock()
	ids := maps.Clone(s.changed)
	s.mu.Unlock()
	changedIn, err := s.Catalog.SlugsOf(ctx, ids)
	if err != nil && ctx.Err() == nil {
		s.Log.ErrorContext(ctx, "cannot say which collections have changed", "err", err)
	}
	for _, p := range report.Problems {
		s.Log.WarnContext(ctx, "the scan has a problem", "path", p.Path, "reason", p.Reason)
	}
	for _, n := range report.NotRead {
		s.Log.InfoContext(ctx, "a folder in no collection cannot be read", "path", n.Path, "reason", n.Reason)
	}
	for _, e := range report.Emptied {
		s.Log.InfoContext(ctx, "no file is left in a folder, and they count as deleted", "path", e.Path, "files", e.Files)
	}
	s.Log.InfoContext(ctx, "the scan has ended", "result", report.Result, "problems", len(report.Problems)+report.MoreProblems, "files", report.Found.Files, "took", finished.Sub(started).Round(time.Millisecond),
		"new", report.Changes.New, "changed", report.Changes.Changed, "moved", report.Changes.Moved, "gone", report.Changes.Gone, "read", report.Read.Files)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = nil
	s.status.State, s.status.FinishedAt, s.status.WaitsForJob, s.status.Again, s.status.Report = Idle, &finished, 0, false, report
	s.status.Unread = catalog.Amount{Files: files, Bytes: bytes}
	if counts(report) {
		s.counted = &Counted{At: started, Patterns: report.LeftOut}
	}
	// Their numbers are others now. One event for each is enough, however many files there are.
	for _, slug := range changedIn {
		s.Bus.Publish(events.CollectionUpdated{Collection: slug})
	}
	s.progress.Done(events.ScanDone{})
	s.progress = nil
	// The folders of the collections have changed, so some were not looked at.
	if s.next == nil && changed && result != Cancelled && report.Result != Failed {
		s.next = &options
	}
	if s.next != nil {
		s.begin(*s.next)
		s.next = nil
		return true
	}
	return false
}

// absolute returns a path as the user knows it.
func (s *Scanner) absolute(p string) string { return path.Join(s.Root, p) }

func join(folder, name string) string {
	if folder == "" {
		return name
	}
	return folder + "/" + name
}
