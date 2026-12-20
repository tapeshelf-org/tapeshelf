// Package copying is the job kind copy: it makes one more copy of a full tape on a blank one,
// with one drive. It also decides which copies are made without anybody asking for them.
//
// # The way of the files
//
//	read      original → staging folder   every file is compared with the catalog
//	format    the user changes the tapes
//	write     staging folder → copy       every file is compared with what was read
//	verify    the copy is read back       and counts from then on
//	finalize  the copy describes itself, and the library learns that it is complete
//
// The copy has every file of the original that counts, with the same name, the same content and
// the same time, in the same order. So packs and parts of files are the same ones too. What it
// does not have is what nobody has ever read back, and what the catalog does not know. The folder
// /_tapeshelf/ is its own, because it says which copy this is.
//
// # What can go wrong
//
// The step read is a check of the original, made by the package checking: it is only mounted
// read-only, and whatever is wrong with it has the same consequences as in a check. If a single
// file cannot be read, there is no copy: one that lacks files must not count as one, and a
// damaged tape is a matter for a rebuild, which can get the files from elsewhere. The job reads
// to the end all the same, so that the user knows everything that is missing, and no blank tape
// is used up.
//
// Nothing is written to a tape but to a blank one, or to the one that the job or an earlier one
// for the same copy has begun; see package worktape. If that tape turns out to be bad or too
// small, it is given up: it does not count any more, and the job asks for the next blank tape.
// The files are still in the staging folder.
//
// # What is true when the job ends at any moment
//
// The catalog says which files are on the copy and which were read back. The staging folder says
// which files were read from the original, see staging.go. So each step looks there first and goes
// on. Files on the copy that the catalog does not know are there when the job has ended between a
// sync and its transaction. They have the names of the original, so they are recorded if their
// size is right, and read back like the others.
//
// If the staging folder has lost something, as after a power cut, the job reads the original
// again.
package copying

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "copy"

// Request is the parameters of the job.
type Request struct {
	Tape string `json:"tape"` // the number of the one that is copied, such as "T001"
	Copy int    `json:"copy"` // the number of the copy that the job makes: 2 or 3
	// Place is the id of the place where the copy belongs, or "" for the one in the settings of
	// the collection.
	Place string `json:"place,omitempty"`
}

// Spec describes a job for a request.
func (r Request) Spec() job.Spec {
	content, err := json.Marshal(r)
	if err != nil {
		panic(err) // strings and numbers are always valid
	}
	return job.Spec{Kind: Name, Params: content}
}

// Previews learns which previews are on a tape.
type Previews interface {
	OnTape(ctx context.Context, collection, uuid string, zip int64, hashes []catalog.SHA256) error
}

// Config is what the jobs work with.
type Config struct {
	Log     *slog.Logger
	Store   *store.Store
	Catalog *catalog.Catalog
	Library *library.Library
	Drives  interface{ List() []drives.Drive }
	// Checking reads and compares the original.
	Checking *checking.Kind
	// Blank finds the tapes that the jobs format.
	Blank *blanktape.Finder
	// Writer describes the tapes. Its backups are also asked for one after each tape.
	Writer *ontape.Writer
	// Previews may be nil.
	Previews Previews
	Settings func(context.Context) (config.Settings, error)
	// StagingDir is that of the process, and Free returns how much can still be written to the
	// disk of a folder.
	StagingDir string
	Free       func(dir string) (int64, error)
	// Boot is that of archiving.Config.
	Boot string
}

// Kind implements job.Kind and job.Ender.
type Kind struct {
	Config
	// These are for tests. capacity is that of every new tape if it is not 0, and
	// thisOne that of the one in the drive.
	tune     func(*pipeline.Options)
	capacity int64
	thisOne  int64

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
	swept     bool                          // what earlier processes have left is deleted
}

var (
	_ job.Kind  = (*Kind)(nil)
	_ job.Ender = (*Kind)(nil)
)

// New returns the kind. Register it as Name.
func New(c Config) *Kind {
	if c.Boot == "" {
		c.Boot = "process " + rand.Text() // the next process has another one
	}
	return &Kind{Config: c, pipelines: map[string]*pipeline.Pipeline{}}
}

func (k *Kind) pipeline(serial string) *pipeline.Pipeline {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pipelines[serial] == nil {
		k.pipelines[serial] = pipeline.New()
	}
	return k.pipelines[serial]
}

func read(raw json.RawMessage) (r Request, err error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return r, fault.New(fault.BadRequest, "A copy has the parameters tape, the number of a tape, copy, which is 2 or 3, and place, the id of a place. The last one can be missing.")
	}
	if r.Tape == "" {
		return r, fault.Invalid("tape", "must be the number of a tape.")
	}
	if r.Copy == 0 {
		return r, fault.Invalid("copy", "must be 2 or 3.") // Plan looks at any other number
	}
	return r, nil
}

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	r, err := read(raw)
	if err != nil {
		return job.Description{}, err
	}
	p, err := k.Plan(ctx, r)
	if err != nil {
		return job.Description{}, err
	}
	if err := p.Refused(); err != nil {
		return job.Description{}, err
	}
	sum, err := k.Catalog.SumToCheck(ctx, p.From.Row)
	if err != nil {
		return job.Description{}, err
	}
	d := job.Description{
		Title: fmt.Sprintf("Copy %d of %s", r.Copy, p.From.Name), Collection: p.From.Collection, Drive: p.Drive,
		Tapes: []string{p.From.ID, p.To}, Access: job.WriteNewTape,
		Steps:   []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize},
		Total:   job.Amount{Bytes: sum.Bytes, Files: sum.Files},
		Details: p,
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				switch {
				case j.Kind != Name || j.ID == p.Job:
				case slices.Contains(j.Tapes[1:], p.To) && p.GoesOn:
					return beingMade(p, j.ID)
				case j.StartedAt != nil:
					// It has files in the staging folder, and they are gone before this job begins.
					p.HasRoom = true
				}
			}
			return p.noRoom()
		},
	}
	if p.GoesOn {
		d.Access, d.Steps = job.AppendToTape, slices.Delete(d.Steps, 1, 2)
	}
	of := p.of()
	d.Added = func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
		committed, err = k.in(ctx, q, func(tx *library.Tx) error {
			to := p.To
			if p.Leaves != "" {
				if err := tx.Retire(p.Leaves); err != nil {
					return err
				}
			}
			if !p.GoesOn {
				made, err := tx.Reserve(id, library.Target{Collection: of.Collection, Volume: of.Volume, Copy: of.Copy, Place: r.Place})
				if err != nil {
					return err
				}
				to = made.ID
			}
			tapes = []string{p.From.ID, to}
			return tx.HoldCopy(of, nil)
		})
		return tapes, committed, err
	}
	return d, nil
}

func beingMade(p *Plan, id int64) error {
	f := fault.New(fault.Conflict, "Job %d makes copy %d of %s already.", id, p.Copy, p.From.Name)
	f.Details = map[string]any{"job": id}
	return f
}

// in changes the registry inside a transaction. committed publishes it afterwards.
func (k *Kind) in(ctx context.Context, q *gen.Queries, f func(*library.Tx) error) (committed func(), err error) {
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	return func() { k.Library.Publish(tx) }, f(tx)
}

// Ended implements job.Ender: the number of a tape that was never begun is free again, and no
// other job for the same copy is added by itself if this one has not made it.
func (k *Kind) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var r Request
	var c checkpoint
	if err := errors.Join(ended.Params(&r), ended.Load(&c)); err != nil {
		return nil, err
	}
	return k.in(ctx, q, func(tx *library.Tx) error {
		if err := tx.Release(ended.ID); err != nil || c.Closed || ended.State == job.Done {
			return err
		}
		from, err := tx.Tape(r.Tape)
		if err != nil {
			return nil // its collection is gone
		}
		of := library.CopyOf{Collection: from.Collection, Volume: from.Volume, Copy: r.Copy}
		return tx.HoldCopy(of, &library.CopyHold{Job: ended.ID, Failed: ended.State == job.Failed})
	})
}

// Look implements job.Kind.
func (k *Kind) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return k.Blank.Look(ctx, *r.Wait, drive, status)
	}
	var c checkpoint
	var of Request
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return job.NotYet, err
	}
	why, err := k.uncopyable(ctx, of.Tape, &c, drive)
	if why == "" && err == nil {
		why, err = k.unusable(ctx, &c, drive)
	}
	if why != "" || err != nil {
		return job.Right, err // Step goes on without the tape, or says why it ends
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	if !c.Staged {
		return c.Read.Look(status.Tape), nil
	}
	if c.Foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Cleanup implements job.Kind: it empties the staging folder.
func (k *Kind) Cleanup(_ context.Context, r job.Record) error { return os.RemoveAll(k.folder(r.ID)) }

// checkpoint is what a step needs from the ones before it. Everything else is in the catalog and
// in the staging folder.
type checkpoint struct {
	// Own is the tape of the copy. It has only a number until a blank tape is there.
	worktape.Own
	// Read is how far the job is with the original.
	Read checking.State
	// Files is how many the staging folder has of it, and Missing how many of the original could
	// not be taken. Staged means that all are there.
	Files   int
	Missing int  `json:",omitempty"`
	Staged  bool `json:",omitempty"`
	// Again is how many times the job had to read the original again, because the staging folder
	// had lost something.
	Again int `json:",omitempty"`
	// Session is the last mount of the copy for writing, or nil.
	Session *worktape.Session
	// DescribedFrom is when the job began to write the description of the copy.
	DescribedFrom time.Time `json:",omitzero"`
	// Closed means that the copy is complete and that the library knows it. Undescribed means
	// that it had no room for its description.
	Closed, Undescribed bool `json:",omitempty"`
}

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(run)
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.leaveUnusable(ctx); err != nil {
		return w.explain(ctx, job.Outcome{}, err)
	}
	name := run.Step()
	if w.c.UUID == "" && (name == job.StepWrite || name == job.StepVerify || name == job.StepFinalize) {
		return job.End(job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize), nil // the last tape was given up
	}
	step := map[string]func(context.Context) (job.Outcome, error){
		job.StepRead: w.read, job.StepFormat: w.format, job.StepWrite: w.write, job.StepVerify: w.verify, job.StepFinalize: w.finalize,
	}[name]
	out, err := step(ctx)
	if w.files != nil {
		err = errors.Join(err, w.files.close())
	}
	return w.explain(ctx, out, err)
}

// Resume implements job.Kind. Every step finds out by itself where it was. Only after a power cut
// the user has to know of it.
func (k *Kind) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(run)
	if err != nil {
		return job.Outcome{}, err
	}
	// A tape that the job leaves needs no repair, so there is nothing to ask.
	if why, err := k.unusable(ctx, &w.c, w.drive.Info()); why != "" || err != nil {
		return w.explain(ctx, job.Continue(), err)
	}
	gone, answered, err := w.onTape().PowerWasGone(ctx, w.c.Session, w.Boot)
	if answered {
		err = w.log("The end of %s is checked after the power cut.", w.c.Tape)
	}
	if err != nil || !gone {
		return w.explain(ctx, job.Continue(), err)
	}
	p := w.onTape().PowerCut(w.c.Session)
	return job.Stop(p.Message, 0).Opening(p), nil
}

// work is one call of Step or Resume.
type work struct {
	*Kind
	run   *job.Run
	drive tape.Drive
	r     Request
	c     checkpoint
	files *staging // nil until somebody needs it
}

func (k *Kind) work(run *job.Run) (*work, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	return w, errors.Join(run.Load(&w.c), run.Params(&w.r))
}

func (w *work) onTape() *worktape.Job {
	return &worktape.Job{Log: w.Log, Library: w.Library, Catalog: w.Catalog, Run: w.run, Own: &w.c.Own}
}

// storeError is an error of the catalog. The tape is fine, and the job can go on later.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// save stores the checkpoint, and what also does in the same transaction. also may be nil.
func (w *work) save(also func(context.Context, *gen.Queries) (committed func(), err error)) error {
	var committed func()
	err := w.run.Save(&w.c, func(ctx context.Context, q *gen.Queries) (err error) {
		if also != nil {
			committed, err = also(ctx, q)
		}
		return err
	})
	if _, told := errors.AsType[*fault.Error](err); told {
		return err
	}
	if err != nil {
		return storeError{err}
	}
	if committed != nil {
		committed()
	}
	return nil
}

func (w *work) log(format string, args ...any) error {
	if err := w.run.Log(format, args...); err != nil {
		return storeError{err}
	}
	return nil
}

// becomes is the number that the next blank tape gets, or "" if nobody knows it.
func (w *work) becomes() string {
	if w.c.Cartridge != "" { // the number is used up
		return ""
	}
	return w.c.Tape
}

// explain turns an error into what the user needs to know.
func (w *work) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return job.Outcome{}, ctx.Err()
	}
	if _, told := errors.AsType[*fault.Error](err); told {
		return out, err
	}
	if _, storing := errors.AsType[storeError](err); storing {
		w.Log.ErrorContext(ctx, "a copy job cannot store what it has done", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store how far the copy is, so it has stopped. Look whether the data folder is full. Then resume the job.", 0), nil
	}
	if errors.Is(err, errStaged) {
		if out, err = w.again(); err == nil {
			return out, nil
		}
		return w.explain(ctx, out, err)
	}
	if _, staging := errors.AsType[stagingError](err); staging {
		w.Log.ErrorContext(ctx, "a copy job cannot use the staging folder", "job", w.run.ID, "err", err)
		return job.Stop("The staging folder "+w.StagingDir+" does not take the files of the tape. Look whether it is full and whether tapeshelf may write to it. Then resume the job.", 0), nil
	}
	step := w.run.Step()
	if step == job.StepRead {
		return out, err // the package checking has explained what it can
	}
	if errors.Is(err, tape.ErrNoVolume) && step != job.StepFormat {
		// If the tape is still there, LTFS cannot read the beginning of it, and it would be wrong
		// to ask for the tape again and again.
		if in, gone := tape.Inside(ctx, w.drive); gone == nil && in != nil && w.c.Foreign(in) == "" {
			err = fmt.Errorf("%w: %s", tape.ErrMedia, err)
		}
	}
	switch {
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back.")
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape), errors.Is(err, tape.ErrNoVolume):
		if step == job.StepFormat {
			return blanktape.Wait(w.run, "The tape left the drive.", nil, w.becomes()), nil
		}
		return w.onTape().Wait("The tape left the drive.", nil), nil
	case errors.Is(err, errWrong):
		return w.giveUp(ctx, problem.VerifyFailed, (*library.Tx).Damage, w.c.Tape+" does not have what was written to it.", err)
	case errors.Is(err, tape.ErrNoSpace):
		return w.giveUp(ctx, problem.WriteError, (*library.Tx).Retire, w.c.Tape+" has no room for everything that is on "+w.r.Tape+".", err)
	case errors.Is(err, tape.ErrMedia):
		return w.giveUp(ctx, problem.WriteError, (*library.Tx).Damage, "The drive reported an error on "+w.c.Tape+".", err)
	}
	return out, err
}

// giveUp ends the work on the tape of the copy, which is of no use. What is on it does not count,
// and the next blank tape gets a number of its own. The job does not use that up by itself: the
// drive may be what is wrong.
func (w *work) giveUp(ctx context.Context, kind problem.Kind, mark func(*library.Tx, string) error, why string, cause error) (job.Outcome, error) {
	w.Log.WarnContext(ctx, "a tape cannot become a copy", "job", w.run.ID, "tape", w.c.Tape, "err", cause)
	if w.c.Closed {
		// Everything on it was read back by then, so it counts. But somebody has to look at it.
		err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
			return w.in(ctx, q, func(tx *library.Tx) error { return tx.Suspect(w.c.Tape) })
		})
		if err != nil {
			return job.Outcome{}, err
		}
		return job.Outcome{}, failure(cause, "%s All files on it were read back, so it counts as a copy. But it should be checked as a whole.", why)
	}
	bad, cartridge := w.c.Tape, w.c.Cartridge
	facts := problem.WrittenFacts{}
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			from, err := tx.Tape(w.r.Tape)
			if err != nil {
				return err
			}
			facts.Volume = from.Volume
			if w.c.UUID == "" {
				// Formatting has failed. Another cartridge gets another number; see library.Begin.
				w.c.Cartridge, w.c.Barcode = "", ""
				return nil
			}
			if err := mark(tx, w.c.Tape); err != nil {
				return err
			}
			return w.reserve(tx)
		})
	})
	if err == nil {
		err = w.run.SetTapes(w.r.Tape, w.c.Tape)
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.drive.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		w.Log.WarnContext(ctx, "cannot eject a tape that cannot become a copy", "job", w.run.ID, "err", err)
	}
	p := problem.New{
		Kind: kind, Tape: bad, Drive: w.drive.Info().Serial, Facts: facts,
		Message: fmt.Sprintf("%s So it does not become the copy, and nothing on it counts. %s is fine, and its files are still in the staging folder. They go on the next blank tape.", why, w.r.Tape),
	}
	if bad == w.c.Tape {
		p.Tape = ""
		p.Message = fmt.Sprintf("The drive could not format the blank tape with the cartridge number %s. Do not use that tape any more. %s is fine, and its files are still in the staging folder. They go on the next blank tape.", cartridge, w.r.Tape)
	}
	return job.Stop(p.Message, 0).Opening(p), nil
}

// reserve gives the job the number of another tape, after it has lost its own.
func (w *work) reserve(tx *library.Tx) error {
	from, err := tx.Tape(w.r.Tape)
	if err != nil {
		return err
	}
	next, err := tx.Reserve(w.run.ID, library.Target{Collection: from.Collection, Volume: from.Volume, Copy: w.r.Copy, Place: w.r.Place})
	w.c.Own, w.c.Session, w.c.DescribedFrom = worktape.Own{Tape: next.ID}, nil, time.Time{}
	return err
}

// failure ends the job with a message.
func failure(cause error, message string, args ...any) error {
	f := fault.New(fault.Conflict, message, args...)
	f.Cause = cause
	return f
}

func count[N int | int64](n N, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// size is such as "96 GB".
func size(bytes int64) string {
	unit, name := int64(1), "bytes"
	for _, next := range []string{"kB", "MB", "GB", "TB"} {
		if bytes < 1000*unit {
			break
		}
		unit, name = 1000*unit, next
	}
	if unit == 1 || bytes >= 10*unit && name != "TB" {
		return fmt.Sprintf("%d %s", (bytes+unit/2)/unit, name)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", float64(bytes)/float64(unit), name), ".0 ", " ", 1)
}

// roomOn returns how much a new tape of a generation has room for.
func (k *Kind) roomOn(g tape.Generation) int64 {
	if k.capacity != 0 {
		return k.capacity
	}
	return plan.Capacity(g)
}

// capacityOf returns how much a blank tape in the drive has room for.
func (k *Kind) capacityOf(in *tape.Tape) int64 {
	if one := cmp.Or(k.thisOne, k.capacity); one != 0 {
		return one
	}
	return plan.CapacityOf(in)
}
