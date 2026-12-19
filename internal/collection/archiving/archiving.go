// Package archiving is the job kind write: it puts what waits in a collection on one tape,
// reads it back, and only then counts it as archived.
//
// # Steps
//
//	plan      chooses the volume: the first one that starts in the plan of the collection.
//	          A new one gets its tape number, unless that was reserved with the job.
//	format    only for a new volume: puts it on a blank tape, with a first description.
//	write     makes the list of items, writes them, and syncs the tape now and then.
//	          What a sync has put on the tape is recorded in the catalog, as not read back.
//	verify    mounts the tape again and compares everything on it that nobody has read
//	          back yet. What is right counts as archived from then on.
//	finalize  takes the files off the tape that were not right, describes the tape in
//	          /_tapeshelf/, and reads that back.
//
// # What it may change on a tape
//
// This package never erases anything. Format gets only a tape that blanktape.Finder.Find
// returns, twice: before the number is taken and again right before the format. That one
// erases a tape only if the user types ERASE for it. A volume gets files only if its
// UUID and the serial number of its cartridge are those of the registry, the registry
// counts on it, and everything is on it that the catalog has there. In every doubt the job
// writes nothing and says why. A file is only removed from a tape by the job that wrote it,
// and before it counted as archived.
//
// # What is true when the job ends at any moment
//
// The tape can have more than the catalog knows, and never less of what counts. So the
// order is always: the sync, then the transaction; the read-back, then the transaction.
//
//	it ends …                         on the tape              in the catalog
//	before the format                 blank                    the number is taken or free
//	during the format                 neither blank nor        the number is used up, the
//	                                  a volume                 next tape gets another one
//	after it, before that is stored   an empty volume          the same; format knows it again
//	between two syncs                 what the last sync had,  that too, as not read back
//	                                  perhaps more
//	between a sync and its transaction  files that the         what was recorded before
//	                                  catalog does not know
//	during verify                     everything               the items read back until a
//	                                                           minute ago are archived
//	during finalize                   the old or the new       everything is archived
//	                                  description
//
// Every step looks at the tape and the catalog first and goes on from there, so Resume has
// nothing to do. Files that the catalog has on the tape are not written again, also if
// another job wrote them and was cancelled before it could read them back. Files that are
// only on the tape stay there as the manifest has them, as unknown, and are written again
// under another name.
package archiving

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = collection.WriteJob

// Drives is what the kind needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
}

// Config is what the jobs work with.
type Config struct {
	Log         *slog.Logger
	Collections *collection.Collections
	Catalog     *catalog.Catalog
	Library     *library.Library
	Drives      Drives
	// Blank finds the tapes that the jobs format.
	Blank   *blanktape.Finder
	Folders Folders
	// Writer describes the tapes. Its backups are also asked for one after each tape.
	Writer   *ontape.Writer
	Settings func(context.Context) (config.Settings, error)
	// StorageDir and StagingDir are those of the process.
	StorageDir, StagingDir string
}

// Kind implements job.Kind, job.Ender and job.Follower.
type Kind struct {
	Config
	// source returns the content of a file, by its path below the storage folder.
	source func(file string) pipeline.Source
	// These are for tests. tune changes the options of the pipeline, and beforeSave can let
	// a transaction fail.
	tune       func(*pipeline.Options)
	beforeSave func() error

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
}

var (
	_ job.Kind     = (*Kind)(nil)
	_ job.Ender    = (*Kind)(nil)
	_ job.Follower = (*Kind)(nil)
)

// New returns the kind. Register it as Name.
func New(c Config) *Kind {
	return &Kind{
		Config: c, pipelines: map[string]*pipeline.Pipeline{},
		source: func(file string) pipeline.Source { return pipeline.Disk{Path: filepath.Join(c.StorageDir, file)} },
	}
}

// pipeline returns the pipeline of a drive, which lives as long as the process; see there.
func (k *Kind) pipeline(serial string) *pipeline.Pipeline {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pipelines[serial] == nil {
		k.pipelines[serial] = pipeline.New()
	}
	return k.pipelines[serial]
}

type params struct {
	Collection string `json:"collection"` // slug
	// Force begins a volume, however little waits: "Start now anyway".
	Force bool `json:"force,omitempty"`
}

// Spec describes a job for a collection.
func Spec(slug string, force bool) job.Spec {
	content, err := json.Marshal(params{slug, force})
	if err != nil {
		panic(err) // a string is always valid
	}
	return job.Spec{Kind: Name, Params: content}
}

// Describe implements job.Kind. What it says comes from the plan of this moment; the step
// plan looks again.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var p params
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A write job has the parameters collection, the id of a collection, and force, which is true or false.")
	}
	if p.Collection == "" {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection.")
	}
	planned, err := k.Collections.Plan(ctx, p.Collection, collection.TapesFor(k.Drives.List()), p.Force)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection that exists.")
	}
	if err != nil {
		return job.Description{}, err
	}
	v := starts(&planned.Plan)
	if v == nil {
		return job.Description{}, whyNot(planned)
	}
	d := k.describe(planned, v)
	d.Details = &Details{planned, v}
	return d, nil
}

// Details is job.Description.Details: the plan of the collection at this moment, and the
// volume in it that the job writes.
type Details struct {
	*collection.Planned
	Volume *plan.Volume
}

// describe says what a job is that writes a volume.
func (k *Kind) describe(planned *collection.Planned, v *plan.Volume) job.Description {
	slug := planned.Collection.ID
	d := job.Description{
		Title: title(&planned.Collection, v), Collection: slug, Access: job.AppendToTape,
		Steps:  append([]string{job.StepPlan}, steps(v.New)...),
		Total:  job.Amount{Bytes: v.Bytes},
		Items:  v.Items,
		Refuse: func(unfinished []job.Job) error { return refuse(&planned.Collection, unfinished) },
	}
	if v.New {
		d.Access = job.WriteNewTape
	} else {
		d.Tapes = []string{tapeOf(planned, v.Number)}
	}
	d.Added = func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
		// The collection may have gone since the plan was made.
		started, err := k.Collections.Started(ctx, q, slug)
		if err != nil {
			return nil, nil, err
		}
		if !v.New {
			// A job that follows a choice may have been meant for a new volume before.
			committed, err := k.in(ctx, q, func(tx *library.Tx) error { return tx.Release(id) })
			return d.Tapes, both(started, committed), err
		}
		number, committed, err := k.reserve(ctx, q, id, slug)
		return []string{number.ID}, both(started, committed), err
	}
	return d
}

// both calls two functions, of which the first can be nil.
func both(first, second func()) func() {
	if first == nil {
		return second
	}
	return func() { first(); second() }
}

// Follow implements job.Follower.
func (k *Kind) Follow(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var p params
	if err := json.Unmarshal(raw, &p); err != nil {
		return job.Description{}, err
	}
	planned, v, err := k.next(ctx, p, collection.TapesFor(k.Drives.List()))
	switch {
	case err != nil:
		return job.Description{}, err
	case v == nil && planned.Plan.Reason == plan.NoDrive:
		return job.Description{}, whyNot(planned) // something is left, and nobody knows how much of it fits
	case v == nil:
		return job.Description{}, job.ErrNothingLeft
	}
	return k.describe(planned, v), nil
}

// next plans again what a job in the queue writes. v is nil if nothing is left for it. What
// was enough when the job was added is enough, also if somebody has kept a part for later or
// deleted it since.
func (k *Kind) next(ctx context.Context, p params, tapes collection.Tapes) (planned *collection.Planned, v *plan.Volume, err error) {
	for _, force := range []bool{p.Force, true} {
		planned, err = k.Collections.Plan(ctx, p.Collection, tapes, force)
		if err != nil {
			return nil, nil, err
		}
		if v = starts(&planned.Plan); v != nil || planned.Plan.Reason != plan.TooLittle {
			break
		}
	}
	return planned, v, nil
}

func steps(format bool) []string {
	all := []string{job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	if !format {
		return all[1:]
	}
	return all
}

// starts returns the volume that a job writes, or nil. The part of a file that is larger
// than a tape is left out; see tapeshelf-89u.7.
func starts(p *plan.Plan) *plan.Volume {
	for i, v := range p.Volumes {
		if v.Starts && len(v.Items) > 0 {
			return &p.Volumes[i]
		}
	}
	return nil
}

// whyNot says why there is nothing to write.
func whyNot(p *collection.Planned) error {
	c, d := &p.Collection, p.Plan.Decision
	switch {
	case c.Kind == collection.Snapshot:
		return fault.New(fault.Conflict, "%s is a collection of snapshots, which a write job cannot make.", c.Name)
	case c.State == collection.Stopped:
		return fault.New(fault.Conflict, "%s is stopped, so nothing more of it is written.", c.Name)
	case c.State == collection.Later && d.Reason == plan.Nothing:
		return fault.New(fault.Conflict, "%s waits until the other collections are done. Send force to begin with it now.", c.Name)
	case len(p.Plan.TooLarge) > 0 && d.Reason == plan.Nothing:
		return fault.New(fault.Conflict, "What waits in %s is larger than a tape, so it cannot be written.", c.Name)
	case d.Reason == plan.TooLittle:
		return fault.New(fault.Conflict, "Only %s wait in %s. A tape is written when %s more have piled up. Send force to write now anyway.", size(d.Waiting), c.Name, size(d.Missing))
	case d.Reason == plan.NoDrive:
		return fault.New(fault.Conflict, "No drive can write a tape for %s.", c.Name)
	case d.Reason == plan.Continues || d.Starts:
		return fault.New(fault.Conflict, "What waits in %s is a file that is larger than a tape. This version cannot divide it yet.", c.Name)
	}
	return fault.New(fault.Conflict, "Nothing waits in %s.", c.Name)
}

// title is such as "PS5: 2 new items → Vol. 3".
func title(c *collection.Collection, v *plan.Volume) string {
	return fmt.Sprintf("%s: %s → Vol. %d", c.Name, count(len(v.Items), "new item"), v.Number)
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

// refuse allows one job for a collection: two would put the same items on two tapes.
func refuse(c *collection.Collection, unfinished []job.Job) error {
	for _, j := range unfinished {
		if j.Kind == Name && j.Collection == c.ID {
			f := fault.New(fault.Conflict, "Job %d writes %s already and is not done yet.", j.ID, c.Name)
			f.Details = map[string]any{"job": j.ID}
			return f
		}
	}
	return nil
}

// tapeOf returns the number of the first copy of a volume.
func tapeOf(p *collection.Planned, volume int) string {
	for _, v := range p.Volumes {
		if v.Number == volume {
			return v.Copies[0].Tape
		}
	}
	return ""
}

// in changes the registry inside a transaction. committed publishes it afterwards.
func (k *Kind) in(ctx context.Context, q *gen.Queries, f func(*library.Tx) error) (committed func(), err error) {
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	return func() { k.Library.Publish(tx) }, f(tx)
}

// reserve gives a job the number for the first copy of the next volume. If it has one
// already, that is the one.
func (k *Kind) reserve(ctx context.Context, q *gen.Queries, id int64, slug string) (t library.Tape, committed func(), err error) {
	committed, err = k.in(ctx, q, func(tx *library.Tx) (err error) {
		t, err = tx.Reserve(id, library.Target{Collection: slug, Copy: 1})
		return err
	})
	return t, committed, err
}

// Ended implements job.Ender: the number of a tape that was never begun is free again, and
// the collection knows what came of the job.
func (k *Kind) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var p params
	var c checkpoint
	if err := errors.Join(ended.Params(&p), ended.Load(&c)); err != nil {
		return nil, err
	}
	if err := k.Collections.Ended(ctx, q, p.Collection, ended.ID, ended.State, c.Read.Files > 0); err != nil {
		return nil, err
	}
	return k.in(ctx, q, func(tx *library.Tx) error { return tx.Release(ended.ID) })
}

// Look implements job.Kind.
func (k *Kind) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return k.Blank.Look(ctx, *r.Wait, drive, status)
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if c.foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Resume implements job.Kind. Every step finds out by itself what has happened.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind. The pipeline leaves nothing behind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// checkpoint is what a step needs from the ones before it. Everything else is in the
// catalog: what the tape has, and what of it was read back.
type checkpoint struct {
	// Volume is the number of the volume. It is 0 before the plan, and if there is nothing
	// to write.
	Volume int
	// Tape is the number of its tape, such as "T008".
	Tape string
	// Cartridge and Barcode are those of the tape. For a new one, they are stored before
	// the format.
	Cartridge, Barcode string
	// UUID is that of the volume. For a new one, it is empty until it is in the registry.
	UUID string
	// Row is the tape in the catalog, together with UUID.
	Row int64

	// Items is how many items the list of the job has, once it is made. All up to Next are
	// done.
	Listed      bool
	Items, Next int
	// Total is what the list has, and Done is what of it is on the tape.
	Total, Done job.Amount
	// Keeps is how much of the tape has to stay free.
	Keeps int64
	// End says why nothing more fits on the tape, if a write has met its end.
	End ending
	// Left is how many files the job could not write.
	Left int
	// Read is what was read back and is right, and Wrong is how many files on the tape were
	// not and are off it.
	Read  job.Amount
	Wrong int

	// Described means that the registry has the final state of the tape, and the tape a
	// description with everything. Undescribed means that it had no room for that.
	Described, Undescribed bool
}

type ending string

const (
	noSpace ending = "no_space"
	damaged ending = "damaged"
)

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	if err := errors.Join(run.Load(&w.c), run.Params(&w.p)); err != nil {
		return job.Outcome{}, err
	}
	step := map[string]func(context.Context) (job.Outcome, error){
		job.StepPlan: w.plan, job.StepFormat: w.format, job.StepWrite: w.write, job.StepVerify: w.verify, job.StepFinalize: w.finalize,
	}[run.Step()]
	out, err := step(ctx)
	if err == nil && run.Step() != job.StepFinalize {
		// After a cancel at the last moment, the user learns what stays on the tape.
		err = ctx.Err()
	}
	return w.explain(ctx, out, err)
}

// work is one call of Step.
type work struct {
	*Kind
	run   *job.Run
	drive tape.Drive
	p     params
	c     checkpoint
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
		if err == nil && w.beforeSave != nil {
			err = w.beforeSave()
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

// log adds a line to the log of the job.
func (w *work) log(format string, args ...any) error {
	if err := w.run.Log(format, args...); err != nil {
		return storeError{err}
	}
	return nil
}

// explain turns an error into what the user needs to know.
func (w *work) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	formatting := w.run.Step() == job.StepFormat || w.run.Step() == job.StepPlan
	_, told := errors.AsType[*fault.Error](err)
	_, storing := errors.AsType[storeError](err)
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		// The job was cancelled, or the server stops. Then the next call replaces the text.
		if w.c.UUID != "" && w.run.Step() != job.StepFinalize {
			w.run.Detail("What was written stays on " + w.c.Tape + ". Files that were not read back do not count as archived. The next job for this tape goes on with them.")
		}
		return job.Outcome{}, ctx.Err()
	case told:
	case storing:
		w.Log.ErrorContext(ctx, "a write job cannot store what it has done", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store what is on the tape, so it has stopped. Look whether the data folder is full. Then resume the job. Nothing counts as archived that is not certain.", 0), nil
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back, from the last file that is on the tape for certain.")
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape), errors.Is(err, tape.ErrNoVolume):
		if formatting {
			return blanktape.Wait(w.run, "The tape left the drive.", nil, w.becomes()), nil
		}
		return w.waitForOwn("The tape left the drive.", nil), nil
	case errors.Is(err, tape.ErrMedia):
		err = failure(err, "The drive reported an error on the tape. Try another tape. If that fails too, clean the drive or have it repaired. Nothing counts as archived that was not read back.")
	}
	return out, err
}

// failure ends the job with a message.
func failure(cause error, message string, args ...any) error {
	f := fault.New(fault.Conflict, message, args...)
	f.Cause = cause
	return f
}
