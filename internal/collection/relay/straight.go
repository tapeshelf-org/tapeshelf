package relay

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about the way without the staging folder, for a job that has two drives:
//
//	old tape → check in one drive → straight → pipeline of the other drive → new tape
//
// Both ends are the ones that exist for one drive: the check reads the old tape and compares every
// file, and the pipeline writes as it does from a folder. Between them is no more than a pipe. The
// pipeline has the memory that keeps the tape running, and its buffer on a disk if the old tape
// comes too slowly for that.
//
// # What counts
//
// A file is only complete on the new tape after the check has said that it is the right one. Until
// then the pipeline waits with its end, and drops the file if it is not. The catalog has it after
// the next sync, like every other file.
//
// The reading is ahead of the writing. So the checkpoint does not say how far the old tape was read,
// but up to where everything is on the new one and in the catalog. After an interruption, the check
// goes on from there. What it meets a second time, because the last transaction was missing, is on
// the new tape already and is not written again.

// Straight writes everything on the new tape that is not there yet, while reads, another drive than
// that of the job, reads it from the old one. read is how far the job is with that, and missing how
// many files of the old tape could not be taken; both belong into the checkpoint. As soon as one is
// missing, nothing more is written, but the old tape is read to its end.
//
// done means that the old tape was read to its end and that everything that came from it is on the
// new one and in the catalog. Otherwise the job has to do what the outcome says. A job.SecondGone
// is about the drive that reads. The caller makes sure that the tapes are in the drives, so that it
// can ask for both at once.
func (w *Work) Straight(ctx context.Context, reads tape.Drive, read *checking.State, missing *int) (out job.Outcome, done bool, err error) {
	s := &straight{
		writing: &writing{Work: w}, reads: reads, read: *read, safe: read, missing: missing, idle: w.Joins == nil && (*missing > 0 || read.Unreadable > 0),
		items: make(chan *arrival), opened: make(chan []tape.File, 1), begin: make(chan struct{}), over: make(chan struct{}), ended: make(chan struct{}),
		passed: map[string]bool{}, device: maphash.String(deviceSeed, reads.Info().Serial) | 1,
	}
	if s.idle { // an earlier call has found something that cannot be read
		close(s.begin)
		s.check(ctx)
		return s.result(ctx)
	}
	if !w.State.Direct {
		w.State.Direct = true
		if err := w.Save(nil); err != nil {
			return out, false, err
		}
	}
	settings, err := w.Settings(ctx)
	if err != nil {
		return out, false, StoreError{err}
	}
	v, out, err := w.mount(ctx, tape.ReadWrite, worktape.SpoolOptions(settings.Writing, read.Total.Bytes-read.Done.Bytes))
	if v == nil {
		return w.BelongsIn(out, w.Drive), false, err
	}
	s.v = v

	reading, cancel := context.WithCancel(ctx)
	defer func() {
		// The drive that reads is free again only when nobody uses it any more.
		s.stop()
		cancel()
		<-s.ended
	}()
	go s.readOn(reading)
	err = s.fill(ctx, cancel)
	paused := errors.Is(err, pipeline.ErrStopped)
	if paused {
		err = nil
	}
	if err = v.End(ctx, err); err != nil || paused {
		return job.Pause(), false, err
	}
	// The old tape can have more to say than its files. If one of them was missing, there are also
	// others to compare.
	<-s.ended
	if s.panicked != "" {
		panic(s.panicked)
	}
	if err := s.keep(); err != nil {
		return out, false, err
	}
	return s.result(ctx)
}

// result says what came of the reading.
func (s *straight) result(ctx context.Context) (job.Outcome, bool, error) {
	switch {
	case s.err == nil:
		return s.BelongsIn(s.out, s.reads), s.done, nil
	case ctx.Err() != nil:
		return job.Outcome{}, false, ctx.Err()
	case errors.Is(s.err, tape.ErrDriveGone), errors.Is(s.err, tape.ErrInUse):
		return job.Outcome{}, false, job.SecondGone{Err: s.err}
	}
	return job.Outcome{}, false, oldTapeError{s.err}
}

// BelongsIn says in which of the two drives a tape is missing. The job gives both back meanwhile.
func (w *Work) BelongsIn(out job.Outcome, d tape.Drive) job.Outcome {
	if !out.WaitsForTape() || w.Run.Second() == nil {
		return out
	}
	w.Run.Detail(w.Run.Said() + " Use the drive " + NameOf(d) + " for it.")
	return out.InBoth(d.Info().Serial, nil)
}

// NameOf tells two drives apart that can be of the same model.
func NameOf(d tape.Drive) string {
	i := d.Info()
	return strings.TrimSpace(i.Vendor+" "+i.Model) + " with the serial number " + i.Serial
}

// straight is one call of Work.Straight. Two goroutines work with it: one writes, as for every
// other step that writes, and one reads. What the second one calls is a checking.Beside.
type straight struct {
	*writing
	reads  tape.Drive
	device uint64 // for the pipeline, which measures how fast each source is

	items  chan *arrival
	opened chan []tape.File
	begin  chan struct{} // closed when the first file may come
	over   chan struct{} // closed when nobody needs more content
	ended  chan struct{} // closed when the reading has ended

	// The result of the reading, after ended.
	out      job.Outcome
	done     bool
	err      error
	panicked string

	// These are for the goroutine that reads, and for nobody else before ended.
	read   checking.State
	last   tape.File       // the last one that came as a whole
	passed map[string]bool // the empty ones that did
	// on is what was on the new tape when it was mounted, and known how often the catalog has it.
	on    map[string]tape.File
	known map[string]int
	told  bool // that some of it was not in the catalog
	shut  bool // items is closed

	// mu guards the fields below, and the checkpoint of the job while both goroutines are there.
	mu      sync.Mutex
	now     *arrival // what comes at this moment, or nil
	missing *int
	idle    bool // nothing more is written, because something is missing
	// Every file that has come as a whole has a number, from 1 on. taken is the last one, flying
	// are those that the pipeline still has, and aside is what is on the new tape already, but not
	// in the catalog.
	taken  int
	flying []int
	aside  []numbered
	// marks say how far the reading was after so many files. safe is the last one for which all of
	// them are on the new tape and in the catalog. It is a part of the checkpoint.
	marks  []mark
	safe   *checking.State
	wrote  int64 // by this call, in complete files
	filled bool  // nothing more is going to be written
}

type numbered struct {
	n int
	*File
}

type mark struct {
	n    int
	read checking.State
}

var _ checking.Beside = (*straight)(nil)

var deviceSeed = maphash.MakeSeed()

var (
	// errCut means that a file did not come as a whole. Perhaps it comes again.
	errCut = errors.New("the file did not come as a whole")
	// errOver means that nobody needs the content any more.
	errOver = errors.New("nothing more is written")
)

// The methods below are for the goroutine that writes.

// fill writes what comes, until nothing more does. pipeline.ErrStopped means that the job has to
// pause. What is on the new tape is in the catalog then, too.
func (s *straight) fill(ctx context.Context, cancel func()) error {
	select {
	case <-s.ended: // the old tape could not be opened, or has no files to read any more
		return nil
	case files := <-s.opened:
		if err := s.compare(ctx, files); err != nil {
			return err
		}
	}
	settings, err := s.Settings(ctx)
	if err != nil {
		return StoreError{err}
	}
	s.every = plan.SyncEvery(s.v.Known.Usage.Capacity, int64(settings.Writing.SyncEveryGB.Value)*1e9)
	s.meter = NewMeter(s.Run, "The files go straight from "+s.From+" to "+s.State.Tape, s.read.Total)
	s.meter.spool = s.v.Spool
	s.meter.Start(s.read.Done)

	o := pipeline.Configured(settings.Writing, s.StagingDir, s.v.Known.Generation)
	o.Buffer /= 2 // the check has the other half
	// How long a drive may take to read is known where it is used. It can try for many minutes at a
	// bad place, and nothing is wrong with the new tape meanwhile.
	o.StallAfter = 24 * time.Hour
	o.Total = s.read.Total.Bytes - s.read.Done.Bytes
	o.Stop = s.Run.PauseRequested
	var moved atomic.Int64
	o.Progress = func(p pipeline.Progress) { moved.Store(p.Bytes); s.progress(ctx, p) }
	if s.Tune != nil {
		s.Tune(&o)
	}
	if s.v.Spool != nil {
		o = s.v.Spool.Options(o)
	}
	close(s.begin)
	err = s.writing.fill(ctx, &moved, func(ctx context.Context) error {
		_, err := s.Pipeline(s.Drive.Info().Serial).Write(ctx, s.v, s.files, o, s.written)
		return err
	})
	// What was written up to now counts, whatever the old tape is going to say.
	if err == nil {
		err = s.flush(ctx)
	}
	stopped := errors.Is(err, pipeline.ErrStopped)
	switch {
	case stopped:
		s.stop()
		cancel()
		<-s.ended
		err = s.leave(ctx)
	case s.v.Spool != nil && ctx.Err() != nil:
		return errors.Join(err, s.leave(ctx))
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.filled = true
	s.mu.Unlock()
	if !stopped {
		return nil
	}
	if err := s.keep(); err != nil {
		return err
	}
	return pipeline.ErrStopped
}

// compare finds out what is on the new tape already.
func (s *straight) compare(ctx context.Context, files []tape.File) (err error) {
	if s.Joins != nil && !s.State.Named {
		if err := s.nameAll(ctx, s.v, files); err != nil {
			return err
		}
	}
	sizes := map[string]int64{}
	for _, f := range files {
		if !ontape.Own(f.Path) {
			sizes[s.named(f.Path)] = f.Size
		}
	}
	s.on, s.known, err = s.there(ctx, s.v, func(name string) (int64, bool) {
		size, ok := sizes[name]
		return size, ok
	})
	return err
}

// files gives the pipeline what comes. It ends when nothing more does.
func (s *straight) files(yield func(pipeline.File) bool) {
	for {
		asked := time.Now()
		select {
		case <-s.over:
			return
		case a, ok := <-s.items:
			if ok {
				a.waited = time.Since(asked)
			}
			if !ok || !yield(pipeline.File{Name: s.named(a.Path), Source: a}) {
				return
			}
		}
	}
}

// written is called when the pipeline is done with a file.
func (s *straight) written(r pipeline.Result) error {
	a := r.File.Source.(*arrival)
	switch {
	case errors.Is(r.Err, tape.ErrInvalidPath):
		return Failure(r.Err, "%s does not take the name “%s”, which is on %s.", s.State.Tape, ontape.Original(a.Path), s.From)
	case errors.Is(r.Err, errCut) || errors.Is(r.Err, errOver) || errors.Is(r.Err, errWrongFile):
		return nil // it is not on the new tape, and the check knows why
	case r.Err != nil:
		return r.Err
	}
	s.mu.Lock()
	s.flying = s.flying[1:] // they come in their order
	s.pending = append(s.pending, &File{IDs: []int64{a.id}, Name: s.named(a.Path), Size: a.Size})
	s.wrote += a.Size
	s.meter.At(job.Amount{Bytes: a.before.Bytes + a.Size, Files: a.before.Files}, s.wrote)
	s.mu.Unlock()
	s.bytes += a.Size
	if s.v.Spool == nil {
		if s.bytes < s.every {
			return nil
		}
		return s.sync()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bytes >= s.every {
		if err := s.mark(); err != nil {
			return err
		}
	}
	return s.collect()
}

// flush brings everything that was written to the tape, and records it.
func (s *straight) flush(ctx context.Context) error {
	if s.v.Spool == nil {
		return s.sync()
	}
	s.mu.Lock()
	err := s.mark()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.drain(ctx, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.meter.Again()
		s.meter.Show(0)
		s.alive(ctx)
		return s.collect()
	})
}

// mark ends the interval for the spool. The caller has mu.
func (s *straight) mark() error {
	upTo := s.gather()
	return s.writing.mark(s.advancing(upTo))
}

// leave ends the writing for a pause, or because the context has ended.
func (s *straight) leave(ctx context.Context) error {
	if s.v.Spool == nil {
		return s.sync()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	upTo := s.gather()
	s.writing.last = s.advancing(upTo)
	return s.writing.leave(ctx)
}

// sync is flush for a drive without a spool.
func (s *straight) sync() error {
	if len(s.pending) > 0 {
		if err := s.v.Sync(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	upTo := s.gather()
	if err := s.record(s.pending, s.advancing(upTo)); err != nil {
		return err
	}
	s.pending, s.bytes = nil, 0
	return nil
}

// gather adds to pending what was on the new tape before, and returns up to which file everything
// is there then. The caller has mu.
func (s *straight) gather() (upTo int) {
	upTo = s.landed()
	for len(s.aside) > 0 && s.aside[0].n <= upTo {
		s.pending, s.aside = append(s.pending, s.aside[0].File), s.aside[1:]
	}
	return upTo
}

// landed is the last file before the first one that the pipeline still has.
func (s *straight) landed() int {
	if len(s.flying) > 0 {
		return s.flying[0] - 1
	}
	return s.taken
}

// progress is called by the pipeline all the time.
func (s *straight) progress(ctx context.Context, p pipeline.Progress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meter.Moved(p)
	s.alive(ctx)
}

// stop ends the reading as soon as it has something to give.
func (s *straight) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.over:
		return
	default:
	}
	close(s.over)
	if s.now != nil {
		s.now.settle(errOver)
	}
}

// keep stores how far the job is. Call it when nothing is on its way any more.
func (s *straight) keep() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.unrecorded() {
		s.advance(s.landed())
	}
	return s.Work.Save(nil)
}

// advancing is advance for a transaction that can fail.
func (s *straight) advancing(upTo int) func() (undo func()) {
	return func() func() {
		safe, marks := *s.safe, s.marks
		s.advance(upTo)
		return func() { *s.safe, s.marks = safe, marks }
	}
}

// advance moves safe, after everything up to that file was recorded. The caller has mu, and stores the
// checkpoint with the last of it.
func (s *straight) advance(upTo int) {
	if len(s.aside) > 0 {
		upTo = min(upTo, s.aside[0].n-1)
	}
	for len(s.marks) > 0 && s.marks[0].n <= upTo {
		*s.safe, s.marks = s.marks[0].read, s.marks[1:]
	}
}

// The methods below are for the goroutine that reads.

// readOn reads the old tape.
func (s *straight) readOn(ctx context.Context) {
	defer close(s.ended)
	defer func() {
		if v := recover(); v != nil {
			s.panicked = fmt.Sprintf("%v\n\nwhile a tape was read:\n%s", v, debug.Stack())
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.close()
	}()
	s.check(ctx)
}

func (s *straight) check(ctx context.Context) {
	s.out, s.done, s.err = s.Checking.TakeBeside(ctx, s.Run, s.reads, s.From, &s.read, s)
}

// close says that nothing more comes. The caller has mu.
func (s *straight) close() {
	if s.now != nil {
		s.now.settle(errCut)
		s.now = nil
	}
	if !s.shut {
		s.shut = true
		close(s.items)
	}
}

// Opened implements checking.Beside.
func (s *straight) Opened(ctx context.Context, files []tape.File) error {
	s.opened <- files
	select {
	case <-s.begin:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// NoEnd implements checking.Ender. Only a move goes on with a tape that does not count.
func (s *straight) NoEnd(from library.Tape) error {
	if s.Joins != nil {
		return nil
	}
	return NoEnd(from)
}

// Tells implements checking.Beside.
func (s *straight) Tells() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.idle && !s.filled
}

// Volume implements checking.Taker. What comes is on its way to the new tape at once.
func (s *straight) Volume() pack.Volume { return nil }

// Save implements checking.Taker. What the check has found is true at once, but the checkpoint is
// behind; see above.
func (s *straight) Save(also func(context.Context, *gen.Queries) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.marks); n > 0 && s.marks[n-1].n == s.taken {
		s.marks = s.marks[:n-1]
	}
	s.marks = append(s.marks, mark{s.taken, s.read})
	if !s.unrecorded() {
		s.advance(s.landed())
	}
	return s.Run.Save(s.Checkpoint(), also)
}

// lacking says whether something on the old tape is missing, and lets the writing end then. The
// caller has mu.
func (s *straight) lacking() bool {
	if s.Joins == nil && (*s.missing > 0 || s.read.Unreadable > 0) {
		s.idle = true
		s.close()
	}
	return s.idle
}

// To implements checking.Taker.
func (s *straight) To(f tape.File) (io.Writer, error) {
	s.mu.Lock()
	if s.now != nil {
		s.now.settle(errCut)
		s.now = nil
	}
	if s.lacking() {
		s.mu.Unlock()
		return io.Discard, nil
	}
	a := newArrival(f, s.device)
	if _, there := s.on[s.named(f.Path)]; there || s.passed[f.Path] || f.Size > 0 && f.Path == s.last.Path {
		a.there = true // or the catalog has the same file a second time
	}
	s.now = a
	s.mu.Unlock()
	if a.there {
		return io.Discard, nil
	}
	select {
	case s.items <- a:
		return a, nil
	case <-s.over:
		return nil, errOver
	}
}

// Taken implements checking.Taker.
func (s *straight) Taken(id int64, f tape.File, wrong error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.now
	s.now = nil
	if wrong != nil {
		if a != nil {
			a.settle(fmt.Errorf("%w: %w", errWrongFile, wrong))
		}
		*s.missing++
		s.lacking()
		return nil
	}
	if s.idle {
		return nil
	}
	if a == nil || a.Path != f.Path {
		return fmt.Errorf("the content of %s has not arrived", f.Path)
	}
	s.marks = append(s.marks, mark{s.taken, s.read}) // without this file
	s.taken++
	if s.last = f; f.Size == 0 {
		s.passed[f.Path] = true
	}
	switch {
	case !a.there:
		a.id, a.before = id, s.read.Done
		s.flying = append(s.flying, s.taken)
		a.settle(nil)
	case s.known[s.named(f.Path)] > 0:
		s.known[s.named(f.Path)]--
	default:
		s.aside = append(s.aside, numbered{s.taken, &File{IDs: []int64{id}, Name: s.named(f.Path), Size: f.Size}})
		if _, there := s.on[s.named(f.Path)]; there && !s.told {
			s.told = true
			return s.Tell("%s had reached %s before the interruption without an entry in the catalog. Nothing of that is written again.", "“"+ontape.Original(f.Path)+"”", s.State.Tape)
		}
	}
	return nil
}

// errWrongFile means that a file is not the one that was written to the old tape.
var errWrongFile = errors.New("the file on the old tape is not the right one")

// arrival is a file on its way from one tape to the other. It is a pipeline.Source, and gives its
// content once.
type arrival struct {
	tape.File
	device uint64
	waited time.Duration // of the pipeline, until the file came
	there  bool          // it is on the new tape already, so it goes nowhere
	from   *io.PipeReader
	to     *io.PipeWriter
	left   int64      // that To still has to get
	right  chan error // gets nil as soon as the check has compared the file, or why it is not complete
	once   sync.Once

	// These are set before right gets nil.
	id     int64
	before job.Amount
}

func newArrival(f tape.File, device uint64) *arrival {
	a := &arrival{File: f, device: device, left: f.Size, right: make(chan error, 1)}
	a.from, a.to = io.Pipe()
	return a
}

// Write gets the content. It waits until the pipeline has taken it.
func (a *arrival) Write(p []byte) (int, error) {
	if int64(len(p)) > a.left {
		return 0, fmt.Errorf("%s: %w: it is longer than %d bytes", a.Path, errCut, a.Size)
	}
	if len(p) == 0 {
		return 0, nil // the pipe would wait for somebody who reads nothing
	}
	n, err := a.to.Write(p)
	a.left -= int64(n)
	return n, err
}

// settle ends the file. Only the first call counts.
func (a *arrival) settle(wrong error) {
	a.once.Do(func() {
		a.right <- wrong
		a.to.CloseWithError(wrong)
	})
}

// Open implements pipeline.Source.
func (a *arrival) Open() (pipeline.Content, error) { return content{a}, nil }

type content struct{ *arrival }

// Info implements pipeline.Content.
func (c content) Info() pipeline.Info {
	return pipeline.Info{Size: c.Size, Stamp: pipeline.Stamp{Size: c.Size, ModTime: c.ModTime}, Device: c.device, Waited: c.waited}
}

func (c content) Read(p []byte) (int, error) { return c.from.Read(p) }

// Check waits for what the check says about the file.
func (c content) Check() error { return <-c.right }

func (c content) Close() error { return c.from.CloseWithError(errOver) }
