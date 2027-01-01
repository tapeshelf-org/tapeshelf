// Package archiving is the job kind write: it puts what waits in a collection on one tape
// after the other, reads each back, and only then counts what is on it as archived.
//
// # Steps
//
//	plan      chooses the volume: the first one that starts in the plan of the collection.
//	          A new one gets its tape number, unless that was reserved with the job.
//	format    only for a new volume: puts it on a blank tape, with a first description.
//	write     waits for the previews of photos, an hour at most; makes the list of items,
//	          writes them, and syncs the tape now and then. What a sync has put on the tape
//	          is recorded in the catalog, as not read back.
//	verify    mounts the tape again and compares everything on it that nobody has read
//	          back yet. What is right counts as archived from then on.
//	finalize  takes the files off the tape that were not right, describes the tape in
//	          /_tapeshelf/, reads that back, and closes the volume if it gets no more.
//
// If verify finds something that is not what was written, write and verify come once more for
// these files, on the same tape.
//
// If something is left for another volume, the steps begin again with plan. So the tape
// before is always complete, checked and described, and the job has at most one number that
// is promised for a blank tape.
//
// # Volumes
//
// The package plan decides what a volume gets, and whether it closes; volumes.go asks it again
// for each volume. These are always true:
//
//   - A job never writes the same volume twice, and nobody writes to a closed one. A volume
//     closes in the transaction of finalize, when everything on it was read back. One that
//     the plan has passed over closes when the next volume has its tape.
//   - No item is on two tapes, except a file that is larger than one. If the tape ends early,
//     the item in hand is taken off it and goes as a whole to the next volume. A tape that is
//     too full even for that keeps files that nobody counts. Only what an
//     item gets after its tape was closed goes to another one, and so does a file of it that
//     could not be read or was not right: to write all of it again could take a whole tape.
//   - What the tapes have of a file that is larger than one is its beginning without a gap,
//     of one and the same content. It is in pieces, each of which is checked and counts by
//     itself; the file counts with the last one. That one is only written if all of them
//     together have the hash that the catalog has. parts.go and hash.go are about this.
//   - An item with a file that could not be read is left out for the rest of the job, and the
//     job ends after a new volume on which nothing was right. So neither a bad file nor a bad
//     drive costs one tape after the other.
//
// # What goes wrong
//
// Files that cannot be reached are the problem source_unreachable. The job tries again by
// itself; see source.go. Without them, it ends with what is on the tape.
//
// A tape that takes nothing more because of an error, or that has something else than what was
// written also the second time, is closed at the last good point: what was read back counts,
// and the rest waits. It is suspect then, so it must be checked as a whole before a restore
// relies on it; see library.Tape. If something is left to write, the job stops with the
// problem write_error or verify_failed, and goes on with the next blank tape after the answer.
// suspect.go is about these.
//
// If LTFS cannot read the tape at the start of a step, the drive can as well be what is wrong. So
// the job asks, as tape_unreadable, and marks the tape as suspect only when it goes on or ends
// without it. The tape is not closed then, but the plan leaves out suspect ones; see unreadable.go.
// And if nothing that waits fits on an empty tape, the job asks before it takes the next blank one,
// as tape_too_small; see small.go.
//
// A tape can have no end of data after a power cut. The job never mounts it again, notes that in the library
// and goes on with a blank tape, without a question; see noend.go.
//
// A tape that the job adds to can have files that exist nowhere else. Then it asks as only_copy before the first mount
// for writing, unless the owner has agreed for that tape before; see only.go.
//
// # What it may change on a tape
//
// This package never erases anything. Format gets only a tape that blanktape.Finder.Find
// returns, twice: before the number is taken and again right before the format. That one
// erases a tape only if the user types ERASE for it. A volume gets files only if its
// UUID and the serial number of its cartridge are those of the registry, the registry
// counts on it, and everything is on it that the catalog has there. In every doubt the job
// writes nothing and says why. A file is only removed from a tape before it counted as
// archived, and only if this job wrote it or if the NAS has the same file, which waits.
//
// # What is true when the job ends at any moment
//
// The tape can have more than the catalog knows, and never less of what counts. So the
// order is always: the sync, then the transaction; the read-back, then the transaction.
// Before the sync, another transaction stores what the files are; see syncing.go.
//
//	it ends …                         on the tape              in the catalog
//	before the format                 blank                    the number is taken or free
//	during the format                 neither blank nor        the number is used up, the
//	                                  a volume                 next tape gets another one
//	after it, before that is stored   an empty volume          the same; format knows it again
//	between two syncs                 what the last sync had,  that too, as not read back
//	                                  perhaps more
//	between a sync and its transaction  files that the         what was recorded before,
//	                                  catalog does not know    and in announced_files what
//	                                                           the sync was about to save
//	during verify                     everything               the items read back until a
//	                                                           minute ago are archived
//	during finalize                   the old or the new       everything is archived, and
//	                                  description              the volume is open or closed
//	between two volumes               nothing new              the number of the next tape is
//	                                                           taken or free
//
// A drive with a spool (see tape.Spooled) has several syncs on their way at once. The first files
// of them can be on the tape, and the others wait on the disk of the drive, where the next mount
// of the same job finds them. All of them are in announced_files.
//
// A power cut can also take the end of the data from the tape, in every line in which the tape is mounted for
// writing. Then nothing on the tape counts any more, and the next call makes this true in the catalog: what was
// recorded and not read back is forgotten, with announced_files, and waits again. So does what was archived
// there, as far as the NAS has it. A snapshot is not on that tape any more, also if the job was done with it.
//
// Every step looks at the tape and the catalog first and goes on from there. Files that the
// catalog has on the tape are not written again, also if another job wrote them and was
// cancelled before it could read them back. Resume only finds out whether to ask the user
// after a power cut.
//
// Files that are only on the tape are recorded if announced_files has them, and then they are
// read back like all others. If it has not, such as when LTFS has gone on alone after the end
// of tapeshelf, they leave the tape if the same files wait on the NAS, and are written again.
// All others stay as the manifest has them, as unknown. interrupted.go is about this.
package archiving

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = collection.WriteJob

// Drives is what the kind needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
}

// Flows is what the kind needs from *buffer.Records.
type Flows interface {
	Keep(ctx context.Context, job int64, t buffer.Tape, flows map[string]pipeline.Flow)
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
	// Summaries asks the exporters. nil is for tests without one.
	Summaries Summaries
	// Writer describes the tapes. Its backups are also asked for one after each tape.
	Writer *ontape.Writer
	// Previews may be nil.
	Previews Previews
	// Scanner looks at the folders before a snapshot. nil is for tests without one.
	Scanner  Scanner
	Settings func(context.Context) (config.Settings, error)
	// Flows is told how steadily the files have come. nil is for tests without it.
	Flows Flows
	// StorageDir and StagingDir are those of the process.
	StorageDir, StagingDir string
	// Boot stands for the time since the computer was switched on. After a power cut it is
	// another one, and not after a restart of the process or of its container. Without it, a
	// job that finds its tape not unmounted asks as after a power cut.
	Boot string
	// Source and Tune are for tests with slow folders and small tapes. Source returns the content
	// of a file on the NAS, and Tune changes the options of the pipeline. nil leaves both as they are.
	Source func(pipeline.Disk) pipeline.Source
	Tune   func(*pipeline.Options)
}

// Kind implements job.Kind, job.Ender and job.Follower. Snapshots and SnapshotCopies are the same
// for the other names.
type Kind struct {
	Config
	// source returns the content of a file on the NAS, or of a part of one.
	source func(pipeline.Disk) pipeline.Source
	// These are for tests. tune changes the options of the pipeline, beforeSave can let a
	// transaction fail, and capacity is that of a new tape if it is not 0.
	tune       func(*pipeline.Options)
	beforeSave func() error
	// mostAnnounced is there instead of the constant, if it is not 0.
	mostAnnounced int
	capacity      int64
	// commandLimit is how long the command before a snapshot may take.
	commandLimit time.Duration

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
}

var (
	_ job.Kind     = (*Kind)(nil)
	_ job.Ender    = (*Kind)(nil)
	_ job.Finisher = (*Kind)(nil)
	_ job.Follower = (*Kind)(nil)
)

// New returns the kind. Register it as Name, the result of Snapshots as SnapshotName, and that of
// SnapshotCopies as SnapshotCopyName.
func New(c Config) *Kind {
	if c.Boot == "" {
		c.Boot = "process " + rand.Text() // the next process has another one
	}
	if c.Source == nil {
		c.Source = func(d pipeline.Disk) pipeline.Source { return d }
	}
	return &Kind{Config: c, pipelines: map[string]*pipeline.Pipeline{}, commandLimit: commandLimit, source: c.Source, tune: c.Tune}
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

// tapes says what all drives together can write.
func (k *Kind) tapes() collection.Tapes {
	t := collection.TapesFor(k.Drives.List())
	t.Capacity = k.capacity
	return t
}

// file is where a file is that the catalog has under a path.
func (k *Kind) file(path string) pipeline.Disk {
	return pipeline.Disk{Path: filepath.Join(k.StorageDir, path)}
}

type params struct {
	Collection string `json:"collection"` // slug
	// Force begins every volume that the job needs, however little waits: "Start now anyway".
	Force bool `json:"force,omitempty"`
	// Copy is 2 or 3 for a job that writes a snapshot to another chain; see chains.go.
	Copy int `json:"copy,omitempty"`

	snapshot bool // the name of the kind says so
}

func paramsOf(r *job.Record) (p params, err error) {
	err = r.Params(&p)
	p.snapshot = r.Kind() == SnapshotName || r.Kind() == SnapshotCopyName
	return p, err
}

// Spec describes a job for a collection.
func Spec(slug string, force bool) job.Spec {
	content, err := json.Marshal(params{Collection: slug, Force: force})
	if err != nil {
		panic(err) // a string is always valid
	}
	return job.Spec{Kind: Name, Params: content}
}

// Describe implements job.Kind. What it says comes from the plan of this moment; the step
// plan looks again.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var p struct {
		Collection string `json:"collection"`
		Force      bool   `json:"force"`
	}
	if err := job.ReadParams(raw, &p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A write job has the parameters collection, the id of a collection, and force, which is true or false.")
	}
	if p.Collection == "" {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection.")
	}
	return k.describeNow(ctx, params{Collection: p.Collection, Force: p.Force})
}

func (k *Kind) describeNow(ctx context.Context, p params) (job.Description, error) {
	var c checkpoint
	tapes := k.tapes()
	if p.snapshot {
		tapes.Snapshot = &collection.SnapshotWork{}
	}
	if p.Copy > 1 {
		var err error
		if tapes.Snapshot, err = k.workOnCopy(ctx, p); err != nil {
			return job.Description{}, err
		}
	}
	planned, err := k.Collections.Plan(ctx, p.Collection, tapes, p.Force)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection that exists.")
	}
	if err != nil {
		return job.Description{}, err
	}
	v := c.starts(&planned.Plan)
	if v == nil || (planned.Snapshot != nil) != p.snapshot {
		return job.Description{}, whyNot(planned, p)
	}
	d := k.describe(planned, v, c, p)
	d.Details = &Details{planned, v}
	return d, nil
}

// Details is job.Description.Details: the plan of the collection at this moment, and the
// volume in it that the job writes.
type Details struct {
	*collection.Planned
	Volume *plan.Volume
}

// describe says what a job is that writes a volume, after what it has done.
func (k *Kind) describe(planned *collection.Planned, v *plan.Volume, c checkpoint, p params) job.Description {
	slug := planned.Collection.ID
	var snapshot int64 // for another chain
	if planned.Snapshot != nil {
		snapshot = planned.Snapshot.ID
	}
	d := job.Description{
		Title: title(planned, v, p), Collection: slug, Access: job.AppendToTape,
		Steps:  append([]string{job.StepPlan}, steps(v.New)...),
		Total:  job.Amount{Bytes: v.Bytes},
		Items:  itemsOf(planned, v),
		Refuse: func(unfinished []job.Job) error { return refuse(&planned.Collection, p, unfinished) },
	}
	if planned.Snapshot != nil && p.Copy < 2 {
		d.Steps = append([]string{job.StepPrepare}, d.Steps...)
	}
	if planned.Collection.Settings.Exporter != nil && k.Summaries != nil && !p.snapshot {
		d.Steps = append([]string{job.StepSummary}, d.Steps...)
	}
	c.Volume = v.Number
	d.TapeIndex, d.TapeCount = c.tapes(&planned.Plan, p.Force)
	if v.New {
		d.Access = job.WriteNewTape
	} else {
		d.Tapes = append(c.written(), tapeOf(planned, v.Number, p.chain()))
	}
	d.Added = func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
		// The collection may have gone since the plan was made.
		var started func()
		if p.Copy < 2 {
			started, err = k.Collections.Started(ctx, q, slug)
		} else if err = k.Collections.Writable(ctx, q, slug); err == nil {
			err = catalog.In(ctx, q).HoldSnapshotCopy(catalog.SnapshotCopy{Snapshot: snapshot, Copy: p.Copy}, nil)
		}
		if err != nil {
			return nil, nil, err
		}
		if !v.New {
			// A job that follows a choice may have been meant for a new volume before.
			committed, err := k.in(ctx, q, func(tx *library.Tx) error { return tx.Release(id) })
			return d.Tapes, both(started, committed), err
		}
		if planned.Snapshot != nil {
			// The number and the blank tape are for the jobs before it. It gets its own when its
			// time has come.
			if later, err := job.IsScheduled(ctx, q, id); later || err != nil {
				return c.written(), started, err
			}
		}
		number, committed, err := k.reserve(ctx, q, id, target(slug, v, p))
		return append(c.written(), number.ID), both(started, committed), err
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
func (k *Kind) Follow(ctx context.Context, r job.Record) (job.Description, error) {
	var c checkpoint
	p, err := paramsOf(&r)
	if err := errors.Join(err, r.Load(&c)); err != nil {
		return job.Description{}, err
	}
	planned, v, err := k.next(ctx, p, &c, k.tapes())
	switch {
	case err != nil:
		return job.Description{}, err
	case v == nil && planned.Plan.Reason == plan.NoDrive:
		return job.Description{}, whyNot(planned, p) // something is left, and nobody knows how much of it fits
	case v == nil && p.snapshot:
		// The folders will have something again, and then it is their time that counts.
		return job.Description{}, whyNot(planned, p)
	case v == nil:
		return job.Description{}, job.ErrNothingLeft
	}
	return k.describe(planned, v, c, p), nil
}

// whyNot says why there is nothing to write.
func whyNot(p *collection.Planned, of params) error {
	c, d := &p.Collection, p.Plan.Decision
	switch {
	case c.Kind == collection.Snapshot && !of.snapshot:
		return fault.New(fault.Conflict, "%s is a collection of snapshots. A job of the kind snapshot takes one.", c.Name)
	case c.Kind != collection.Snapshot && of.snapshot:
		return fault.New(fault.Conflict, "%s is not a collection of snapshots. A job of the kind write archives what waits in it.", c.Name)
	case c.State == collection.Stopped:
		return fault.New(fault.Conflict, "%s is stopped, so nothing more of it is written.", c.Name)
	case c.State == collection.Later && d.Reason == plan.Nothing:
		return fault.New(fault.Conflict, "%s waits until the other collections are done. Send force to begin with it now.", c.Name)
	case len(p.Plan.TooLarge) > 0 && of.snapshot:
		return fault.New(fault.Conflict, "%s has %s, which no tape has room for. %s", c.Name, words.Size(p.Snapshot.Bytes), onOneTape(p.Snapshot.May))
	case len(p.Plan.TooLarge) > 0 && d.Reason == plan.Nothing:
		return fault.New(fault.Conflict, "What waits in %s is larger than a tape, so it cannot be written.", c.Name)
	case d.Reason == plan.TooLittle:
		return fault.New(fault.Conflict, "Only %s wait in %s. A tape is written when %s more have piled up. Send force to write now anyway.", words.Size(d.Waiting), c.Name, words.Size(d.Missing))
	case d.Reason == plan.NoDrive:
		return fault.New(fault.Conflict, "No drive can write a tape for %s.", c.Name)
	}
	return fault.New(fault.Conflict, "Nothing waits in %s.", c.Name)
}

// refuse allows one job for a collection: two would put the same items on two tapes. One for the
// other chains of a collection of snapshots can be there besides. It must not keep the next
// snapshot away while it waits for its tape.
func refuse(c *collection.Collection, p params, unfinished []job.Job) error {
	for _, j := range unfinished {
		if j.Collection != c.ID {
			continue
		}
		if p.Copy > 1 && j.Kind == SnapshotCopyName {
			f := fault.New(fault.Conflict, "Job %d writes a snapshot of %s to another copy already and is not done yet.", j.ID, c.Name)
			f.Details = map[string]any{"job": j.ID}
			return f
		}
		if p.Copy < 2 && (j.Kind == Name || j.Kind == SnapshotName) {
			f := fault.New(fault.Conflict, "Job %d writes %s already and is not done yet.", j.ID, c.Name)
			f.Details = map[string]any{"job": j.ID}
			return f
		}
	}
	return nil
}

// tapeOf returns the number of a copy of a volume.
func tapeOf(p *collection.Planned, volume, copy int) string {
	for _, v := range p.Volumes {
		for _, one := range v.Copies {
			if v.Number == volume && one.Number == copy {
				return one.Tape
			}
		}
	}
	return ""
}

// target says what a new volume is for. Every chain of snapshots counts its volumes by itself, and
// all others simply get the next number.
func target(slug string, v *plan.Volume, p params) library.Target {
	t := library.Target{Collection: slug, Copy: p.chain()}
	if p.snapshot {
		t.Volume = v.Number
	}
	return t
}

// in changes the registry inside a transaction. committed publishes it afterwards.
func (k *Kind) in(ctx context.Context, q *gen.Queries, f func(*library.Tx) error) (committed func(), err error) {
	tx, err := k.Library.In(ctx, q)
	if err != nil {
		return nil, err
	}
	return func() { k.Library.Publish(tx) }, f(tx)
}

// reserve gives a job the number for a new volume. If it has one already, that is the one.
func (k *Kind) reserve(ctx context.Context, q *gen.Queries, id int64, of library.Target) (t library.Tape, committed func(), err error) {
	committed, err = k.in(ctx, q, func(tx *library.Tx) (err error) {
		t, err = tx.Reserve(id, of)
		return err
	})
	return t, committed, err
}

// Ended implements job.Ender: the number of a tape that was never begun is free again, and
// the collection knows what came of the job.
func (k *Kind) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var c checkpoint
	p, err := paramsOf(&ended)
	if err := errors.Join(err, ended.Load(&c), q.DeleteAnnouncedFilesOfJob(ctx, ended.ID)); err != nil {
		return nil, err
	}
	release := func(tx *library.Tx) error {
		if c.Doubt { // nobody has found out whether the tape is good
			if err := distrust(ctx, q, tx, &c); err != nil {
				return err
			}
		}
		return tx.Release(ended.ID)
	}
	if p.Copy > 1 {
		if err := catalog.In(ctx, q).ForgetSnapshotCopyOf(ended.ID); err != nil {
			return nil, err
		}
		if err := k.Collections.SnapshotCopyEnded(ctx, q, p.Collection, p.Copy, ended.ID, ended.State, c.Snapshot.Done); err != nil {
			return nil, err
		}
		return k.in(ctx, q, release)
	}
	if p.snapshot {
		if err := catalog.In(ctx, q).ForgetSnapshotOf(ended.ID); err != nil {
			return nil, err
		}
		if err := k.Collections.SnapshotEnded(ctx, q, p.Collection, ended.Scheduled); err != nil {
			return nil, err
		}
		return k.in(ctx, q, release)
	}
	// If the last volume got nothing, another job would only use up the next blank tape.
	n := len(c.Before)
	var left catalog.HoldReason
	switch {
	case c.Without:
		left = catalog.HoldUnreachable
	case n == 0 || c.Before[n-1].Empty:
		left = catalog.HoldNothingWritten
	}
	if err := k.Collections.Ended(ctx, q, p.Collection, ended.ID, ended.State, left); err != nil {
		return nil, err
	}
	return k.in(ctx, q, release)
}

// Look implements job.Kind.
func (k *Kind) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return k.Blank.Look(ctx, *r.Wait, drive, status)
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	if why, err := k.unusable(ctx, &c, drive); why != "" || err != nil {
		return job.Right, err // Step goes on without it
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	if c.Foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Cleanup implements job.Kind. The pipeline leaves nothing behind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// checkpoint is what a step needs from the ones before it. Everything else is in the
// catalog: what the tape has, and what of it was read back.
//
// The fields from Volume on are about one volume. They begin anew with the next one.
type checkpoint struct {
	// Before are the volumes that the job is done with, the first one first.
	Before []done
	// Leave are the items with something that the job could not write. It leaves them to the
	// next job, so that it does not begin one tape after the other for a file that cannot be
	// read. The same goes for what it has written in another version than the last scan has found.
	Leave []int64
	// Dropped is the volume for which the job has planned again because an item had no room
	// there any more, or 0.
	Dropped int
	// Without means that the user has finished the job without the files that it could not
	// reach. It reads nothing more from the NAS, and goes on with what is on the tape.
	Without bool `json:",omitempty"`
	// Reading is what the job has read of a file to find out its hash, or nil.
	Reading *hashing
	// LeftBefore is how many files the job could not write to the volume Volume, if it has
	// planned a second time for it.
	LeftBefore leftBefore
	// CutOff is the last tape that the job has left because it has no end of data, or nil; see noend.go.
	CutOff *cutOff `json:",omitempty"`
	// Snapshot is for a job that takes one.
	Snapshot snapshotWork `json:",omitzero"`

	// Volume is the number of the volume. It is 0 before the plan, and if there is nothing
	// to write.
	Volume int
	// Own is its tape.
	worktape.Own
	// Count is how many volumes the job writes, by the last plan.
	Count int
	// New means that the job has begun the volume.
	New bool
	// Closing are the tapes of older volumes that are closed when this one begins.
	Closing []string
	// Chain is the first tape of the chain of snapshots that goes on on this new one, by its number in
	// the catalog. It is 0 if the tape begins a chain, and if it is not new.
	Chain int64 `json:",omitempty"`

	// PreviewsUntil is until when the job waits for previews of photos, and Previewed means
	// that it has waited.
	PreviewsUntil time.Time `json:",omitzero"`
	Previewed     bool      `json:",omitempty"`
	// Session is the last mount of the tape for writing, or nil.
	Session *worktape.Session
	// Announced is what an older version has announced, which had no table for it.
	Announced []announced `json:",omitempty"`
	// Expects is how many bytes the plan has for the volume, until there is a list.
	Expects int64 `json:",omitempty"`

	// Items is how many items the list of the job has, once it is made. All up to Next are
	// done.
	Listed      bool
	Items, Next int
	// Part is the part of a file that is larger than a tape, or nil. It is the first item of
	// the list.
	Part *part
	// Total is what the list has, and Done is what of it is on the tape.
	Total, Done job.Amount
	// Keeps is how much of the tape has to stay free.
	Keeps int64
	// End says why nothing more is written to the tape, or is empty.
	End ending
	// Doubt means that the job has asked what to do, because LTFS could not read the tape, and
	// that it could not since. See unreadable.go.
	Doubt bool `json:",omitempty"`
	// Unsure is for a tape that the job treats as one without an end of data, although the drive cannot say
	// it; see worktape.ErrMayHaveNoEnd.
	Unsure bool `json:",omitempty"`
	// Left is how many files the job could not write.
	Left int
	// Read is what was read back and is right, and Wrong is how many files on the tape were
	// not and are off it.
	Read  job.Amount
	Wrong int
	// Rewrite is how far the job is with writing the files again that were wrong.
	Rewrite rewrite
	// Again is how many files that were.
	Again int
	// Partly is how much was read back of a file that goes on on the next tape.
	Partly int64
	// Taken is the snapshot, once everything that it needs is on the tape.
	Taken *catalog.Snapshot `json:",omitempty"`
	// The log names the files that are not in the snapshot when that is complete. Told are the ones that the job
	// has tried in vain, by their numbers in the catalog, and Tried what the log is going to say of them.
	// Changed are those that a scan has found changed before the job came to them.
	Told    []int64   `json:",omitempty"`
	Tried   []lacking `json:",omitempty"`
	Changed []lacking `json:",omitempty"`

	// DescribedFrom is when the job began to write the last description. It can have done that
	// several times since, and what it has read back begins there.
	DescribedFrom time.Time `json:",omitzero"`
	// Described means that the registry has the final state of the tape, and the tape a
	// description with everything. Then the volume is the last one of Before. Undescribed
	// means that the tape had no room for that, or could not be written any more.
	Described, Undescribed bool
	// Unchecked means that nobody could read the last description back.
	Unchecked bool `json:",omitempty"`
}

type leftBefore struct{ Volume, Files int }

// done is a volume that the job has written.
type done struct {
	Volume          int
	Tape, Cartridge string
	// Empty means that nothing of what the job has written there counts.
	Empty bool `json:",omitempty"`
}

type ending string

const (
	noSpace ending = "no_space"
	// filled means that a file goes on on the next tape.
	filled ending = "filled"
	// damaged means that the drive could not write on the tape any more.
	damaged ending = "damaged"
	// untrue means that the tape had something else than what was written, also the second
	// time, or nothing that was right.
	untrue ending = "untrue"
	// chainEnded means that an earlier tape of the chain has stopped to count while the job wrote.
	chainEnded ending = "chain_ended"
)

// suspect says whether nobody should rely on the tape before it was checked as a whole.
func (e ending) suspect() bool { return e == damaged || e == untrue }

type rewrite string

const (
	toRewrite rewrite = "wanted" // the list is still the old one
	rewriting rewrite = "begun"  // the list has the items with files that were wrong
)

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	var err error
	w.p, err = paramsOf(&run.Record)
	if err := errors.Join(err, run.Load(&w.c)); err != nil {
		return job.Outcome{}, err
	}
	if a := run.Wait; a != nil && a.Answer == problem.FinishWithout && !w.c.Without {
		w.c.Without = true
		if err := w.save(nil); err != nil {
			return w.explain(ctx, job.Outcome{}, err)
		}
	}
	takesBlank, err := w.mayAdd()
	if err != nil {
		return w.explain(ctx, job.Outcome{}, err)
	}
	if cut, err := w.hasNoEnd(ctx); cut || err != nil {
		out := job.Outcome{}
		if err == nil {
			out, err = w.leaveNoEnd(ctx, nil)
		}
		return w.explain(ctx, out, err)
	}
	if !takesBlank && w.goesWithout() {
		again, err := w.goOnWithout(ctx)
		if err != nil || again {
			return w.explain(ctx, job.End(job.StepPlan), err)
		}
	}
	if !w.c.Described {
		why, err := k.unusable(ctx, &w.c, w.drive.Info())
		if err != nil {
			return w.explain(ctx, job.Outcome{}, storeError{err})
		}
		if why != "" {
			return w.explain(ctx, job.End(job.StepPlan), w.leaveTape(why))
		}
	}
	if takesBlank && !w.c.Described {
		out, err := w.leaveOnlyCopy(ctx)
		return w.explain(ctx, out, err)
	}
	step := map[string]func(context.Context) (job.Outcome, error){
		job.StepSummary: w.ask, job.StepPrepare: w.prepare,
		job.StepPlan: w.plan, job.StepFormat: w.format, job.StepWrite: w.write, job.StepVerify: w.verify, job.StepFinalize: w.finalize,
	}[run.Step()]
	out, left, err := w.leavesFirstChain(ctx)
	if !left && err == nil {
		out, err = step(ctx)
	}
	if w.p.Copy > 1 {
		out = out.Aside()
	}
	out = w.asksInPlaceOf(out)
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
	// before are the tapes that come before that of the job in its chain of snapshots, by their numbers in
	// the catalog. It is nil until chainBefore has read them.
	before []int64
	// stays means that the tape has no room for the whole snapshot, and keeps what it has of it for the
	// next tape of its chain.
	stays bool
	// fills is set in the step that writes the files; see worktape.Job.
	fills *tape.SpoolOptions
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
	_, opening := errors.AsType[unopened](err)
	formatting := !opening && (w.run.Step() == job.StepFormat || w.run.Step() == job.StepPlan || w.run.Step() == job.StepPrepare)
	_, told := errors.AsType[*fault.Error](err)
	_, storing := errors.AsType[storeError](err)
	if errors.Is(err, tape.ErrNoVolume) && !formatting {
		// If the tape is still there, LTFS cannot read the beginning of it, and it would be wrong
		// to ask for the tape again and again.
		if in, gone := tape.Inside(ctx, w.drive); gone == nil && in != nil && w.c.Foreign(in) == "" {
			err = fmt.Errorf("%w: %s", tape.ErrMedia, err)
		}
	}
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		// The job was cancelled, or the server stops. Then the next call replaces the text.
		if w.c.UUID != "" && !w.c.Described && w.run.Step() != job.StepFinalize {
			w.run.Detail("What was written stays on " + w.c.Tape + ". Files that were not read back do not count as archived. The next job for this tape goes on with them.")
		}
		return job.Outcome{}, ctx.Err()
	case told:
	case storing:
		w.Log.ErrorContext(ctx, "a write job cannot store what it has done", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store what is on the tape, so it has stopped. Look whether the data folder is full. Then resume the job. Nothing counts as archived that is not certain.", 0), nil
	case errors.Is(err, tape.ErrNoEnd) && (w.c.UUID != "" || w.c.Cartridge != ""):
		leave := w.formatHasNoEnd
		if w.c.UUID != "" {
			cause := err
			leave = func(ctx context.Context) (job.Outcome, error) { return w.leaveNoEnd(ctx, cause) }
		}
		out, err := leave(ctx)
		if err != nil {
			return w.explain(ctx, job.Outcome{}, err)
		}
		return out, nil
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back, from the last file that is on the tape for certain.")
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape), errors.Is(err, tape.ErrNoVolume):
		if formatting {
			return blanktape.Wait(w.run, "The tape left the drive.", nil, w.becomes()), nil
		}
		return w.onTape().Wait("The tape left the drive.", nil), nil
	case w.c.Cartridge != "" && (errors.Is(err, tape.ErrMedia) && formatting || errors.Is(err, tape.ErrNoSpace) && w.run.Step() == job.StepFormat):
		// A new tape without room for its own description is of no use either.
		out, err := w.unformatted(ctx, err)
		if err != nil {
			return w.explain(ctx, job.Outcome{}, err)
		}
		return out, nil
	case errors.Is(err, tape.ErrMedia) && w.c.UUID != "":
		w.Log.WarnContext(ctx, "a tape cannot be read", "job", w.run.ID, "tape", w.c.Tape, "err", err)
		out, err := w.unreadable()
		if err != nil {
			return w.explain(ctx, job.Outcome{}, err)
		}
		return out, nil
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
