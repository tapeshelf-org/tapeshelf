// Package checking is the job kind check: it reads a whole tape and compares it with the
// catalog.
//
// # What is compared
//
// Everything on the tape that was read back once, in the order of the tape and in one pass: each
// file and each part of a file with its hash, each file in a pack with its own, and the files
// in /_tapeshelf/ with the hashes in tape.json. What was never read back is left out, because
// nobody relies on it. Files that the catalog does not know do no harm if a job that was interrupted
// has left them, so the log only counts them. But if the catalog can lack files of the tape
// (library.Tape.Unlisted), the check reads those first and adds them; see learning.go.
//
// Every file gets the answer of the last reading, so "Check again" can take back what an
// earlier check has said, for example one with a dirty drive. What cannot be read is stored in
// two ways:
//
//	tape_files.readable = 0   the file does not count any more. This is the only thing that all
//	                          others look at: what waits for a tape, what is safe, and from
//	                          where a restore reads.
//	unreadable_files          which files these are, also in a pack, for the list of them.
//
// What can be read gets nothing, also no time: Tape.CheckedAt holds for everything on the tape,
// and a million files would mean a million changed rows in every check. Instead, the table
// tape_readings has one row for each tape: up to where it was read, and when. So everything in
// front of that which is not in unreadable_files is known to be there, which is how the plan
// for a new tape knows what a damaged one still has; see catalog.Reading.
//
// # What is true when the job ends at any moment
//
// The checkpoint says how far the tape was read, and is stored at least every minute, together
// with what was found until then. So the job goes on from there after a pause or a power cut.
// As soon as something cannot be read, the tape is closed and suspect, also if the job is
// cancelled after that. Only a check that has read everything makes a tape normal again, or
// opens the problem that the tape has failed.
//
// A tape is only mounted read-only. If LTFS has to repair the volume first, which writes to the
// tape, the job asks for the tape with its write-protect tab closed, as a restore does.
package checking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "check"

// Request is the parameters of the job.
type Request struct {
	Tape string `json:"tape"` // its number, such as "T001"
}

// Config is what the jobs work with.
type Config struct {
	Log      *slog.Logger
	Store    *store.Store
	Bus      *events.Bus
	Catalog  *catalog.Catalog
	Library  *library.Library
	Drives   interface{ List() []drives.Drive }
	Settings func(context.Context) (config.Settings, error)
	Previews Previews // nil if there are none
}

// Previews keeps the previews of photos here that no tape has for certain. The only real one is
// *preview.Service. It knows a tape by its volume.
type Previews interface {
	// OnTape records that a zip file with these previews was right.
	OnTape(ctx context.Context, collection, volume string, zip int64, previews []catalog.SHA256) error
	// Damaged records that a zip file was not, or none of them for 0.
	Damaged(ctx context.Context, volume string, zip int64) error
}

// Kind implements job.Kind.
type Kind struct {
	Config
	tune func(*pipeline.Options) // for tests

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
}

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(c Config) *Kind { return &Kind{Config: c, pipelines: map[string]*pipeline.Pipeline{}} }

func (k *Kind) pipeline(serial string) *pipeline.Pipeline {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pipelines[serial] == nil {
		k.pipelines[serial] = pipeline.New()
	}
	return k.pipelines[serial]
}

func read(raw json.RawMessage) (r Request, err error) {
	if err := job.ReadParams(raw, &r); err != nil {
		return r, fault.New(fault.BadRequest, "A check has the parameter tape, the number of a tape.")
	}
	if r.Tape == "" {
		return r, fault.Invalid("tape", "must be the number of a tape.")
	}
	return r, nil
}

// changeTape is about how long a tape takes besides reading: to load, to mount and to wind it.
const changeTape = 2 * time.Minute

// Takes returns about how long a check of a tape takes, from the moment when the tape is in
// the drive. speed is that of the drive in bytes per second.
func Takes(t library.Tape, speed int64) time.Duration {
	if speed == 0 {
		return changeTape
	}
	return changeTape + time.Duration(float64(t.Usage.Used())/float64(speed)*float64(time.Second))
}

// Check refuses a tape that cannot be checked, or not now. all are the drives, also those that get
// no jobs.
func Check(t library.Tape, all []drives.Drive) error {
	switch {
	case t.UUID == "" || t.WrittenAt == nil:
		return fault.New(fault.Conflict, "Nothing was written to %s yet, so there is nothing to check.", t.ID)
	case t.Condition == library.Lost:
		return fault.New(fault.Conflict, "%s is lost. If you have it again, mark it as found first.", t.ID)
	case t.Condition == library.Standby:
		return fault.New(fault.Conflict, "%s has not taken the place of the old tapes yet, and the job that writes it reads all of it back, so it needs no other check.", t.ID)
	case t.Condition != library.OK && t.Condition != library.Damaged:
		return fault.New(fault.Conflict, "%s is %s, so nobody relies on it, and it needs no check.", t.ID, t.Condition)
	case drives.NoneReads(all, t.Generation):
		return fault.New(fault.Conflict, "%s is an %s tape, and no drive here can read it.", t.ID, t.Generation.Printed())
	}
	return nil
}

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	r, err := read(raw)
	if err != nil {
		return job.Description{}, err
	}
	t, err := k.Library.Tape(ctx, r.Tape)
	if err != nil {
		return job.Description{}, err
	}
	if err := Check(t, k.Drives.List()); err != nil {
		return job.Description{}, err
	}
	sum, err := k.Catalog.SumToCheck(ctx, t.Row)
	if err != nil {
		return job.Description{}, err
	}
	return job.Description{
		Title: "Check " + t.Name, Collection: t.Collection, Tapes: []string{t.ID}, Access: job.ReadTape,
		Steps: []string{job.StepVerify}, Total: job.Amount{Bytes: sum.Bytes, Files: sum.Files},
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				if j.Kind == Name && slices.Contains(j.Tapes, t.ID) {
					return fault.New(fault.Conflict, "%s is being checked already, or is going to be: that is job %d.", t.ID, j.ID)
				}
			}
			return nil
		},
	}, nil
}

// Look implements job.Kind.
func (k *Kind) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return job.NotYet, nil
	}
	var c State
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	// Nobody has to insert it if it was lost meanwhile, or if the drive is another one now that
	// cannot read it.
	if t, err := k.Library.Tape(ctx, c.Tape); err != nil || Check(t, nil) != nil || !drive.Generation.Reads(t.Generation) {
		return job.Right, err // Step says why it ends
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	return c.Look(status.Tape), nil
}

// Look says whether a tape in a drive is the one that the job waits for.
func (c *State) Look(t *tape.Tape) job.Sight {
	if c.is(t) && (!c.Locked || t.WriteProtected) {
		return job.Right
	}
	return job.Wrong // the step ejects it and says why
}

// Resume implements job.Kind. The checkpoint is always right.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind. There is nothing outside the catalog.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// State says how far the reading of a tape is. It is the checkpoint of the job, or a part of that of
// another kind of job; see Take.
type State struct {
	// These say which tape it is.
	Tape            string
	Row             int64
	UUID, Cartridge string
	Collection      string // its slug
	Began           time.Time
	// Locked means that the tape must come with its write-protect tab closed.
	Locked bool `json:",omitempty"`
	// NoEnd means that the tape has no end of data. What was asked for before that was known is not needed
	// any more.
	NoEnd bool `json:",omitempty"`

	// After is the last file that was compared, and Read means that all were, also the
	// description.
	After catalog.Recorded
	Read  bool `json:",omitempty"`

	Total, Done job.Amount
	// Unreadable is how many files are not what was written, and Description means that the
	// description of the tape is not.
	Unreadable  int64 `json:",omitempty"`
	Description bool  `json:",omitempty"`
	// LeftOut were never read back. Unknown are on the tape, but not in the catalog.
	LeftOut, Unknown int64 `json:",omitempty"`
	// Looked means that nothing more has to be done about files that the catalog does not know; see
	// learning.go. Unlisted means that it still does not know all of them after that.
	Looked, Unlisted bool `json:",omitempty"`
	// Closed means that the check has closed the tape, because it has files of an interrupted session; see
	// learning.go.
	Closed bool `json:",omitempty"`
	// Ended means that the result is stored. What the job has said at the end is in Result.
	Ended  bool   `json:",omitempty"`
	Result string `json:",omitempty"`
}

// failed says whether something is wrong with the tape.
func (c *State) failed() bool { return c.Unreadable > 0 || c.Description || c.Unlisted }

// is says whether a tape in a drive is the one of the job. Reading does no harm, and every file
// is compared, but a wrong tape would make all files unreadable. So the volume must be the right
// one, or the cartridge if the drive cannot say which volume is on it.
func (c *State) is(t *tape.Tape) bool {
	if uuid := t.KnownUUID(); uuid != "" {
		return uuid == c.UUID
	}
	return c.Cartridge != "" && t.Cartridge == c.Cartridge && (t.Content == tape.ContentVolume || t.Content == tape.ContentUnknown)
}

// StateOf returns the State of a tape of which nothing was read yet.
func (k *Kind) StateOf(ctx context.Context, t library.Tape) (State, error) {
	sum, err := k.Catalog.SumToCheck(ctx, t.Row)
	if err != nil {
		return State{}, storeError{err}
	}
	return State{Tape: t.ID, Row: t.Row, UUID: t.UUID, Cartridge: t.Cartridge, Collection: t.Collection, Began: time.Now(), Total: job.Amount{Bytes: sum.Bytes, Files: sum.Files}}, nil
}

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive(), c: &State{}}
	var raw json.RawMessage
	if err := errors.Join(run.Load(w.c), run.Params(&raw)); err != nil {
		return job.Outcome{}, err
	}
	r, err := read(raw)
	if err != nil {
		return job.Outcome{}, err
	}
	out, done, err := w.check(ctx, r.Tape)
	if done {
		run.Detail(w.c.Result)
		out = job.End()
		if w.c.failed() || w.c.NoEnd {
			out = job.EndWithWarning(w.c.Result) // the job has done its work, and the tape is bad
		}
	}
	return w.explain(ctx, out, err)
}

// work is one call of Step or of Take.
type work struct {
	*Kind
	run   *job.Run
	drive tape.Drive
	c     *State
	found []finding // not stored yet
	// unmounted is tape.Tape.Unmounted of the tape, from before it was mounted.
	unmounted bool
	taker     Taker // nil for a check
	// beside is taker if another drive writes at the same time what this one reads.
	beside Beside
}

// finding is what came of one file on the tape that can be read no more, or again.
type finding struct {
	tapeFile   int64
	unreadable []int64 // as for catalog.Tx.Checked
}

// storeError is an error of the catalog.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// stopError means that the user has to do something, and then resume the job.
type stopError struct{ message string }

func (e stopError) Error() string { return e.message }

// store stores the checkpoint, and what also does in the same transaction.
func (w *work) store(also func(context.Context, *gen.Queries) error) error {
	if w.taker != nil {
		return w.taker.Save(also)
	}
	return w.run.Save(w.c, also)
}

// save stores the checkpoint with what was found since the last time.
func (w *work) save() error {
	found := w.found
	w.found = nil
	var tx *library.Tx
	err := w.store(func(ctx context.Context, q *gen.Queries) (err error) {
		// A damaged tape can need this, also if the job does not come to its end.
		if w.c.After.ID != 0 {
			if err := catalog.In(ctx, q).ReadUpTo(w.c.Row, w.c.After, w.c.Began); err != nil {
				return err
			}
		}
		if len(found) == 0 {
			return nil
		}
		if tx, err = w.Library.In(ctx, q); err != nil {
			return err
		}
		t, err := tx.Tape(w.c.Tape)
		if err != nil {
			return err
		}
		failed := false
		for _, f := range found {
			if err := catalog.In(ctx, q).Checked(f.tapeFile, f.unreadable, t.Condition == library.OK); err != nil {
				return err
			}
			failed = failed || len(f.unreadable) > 0
		}
		if failed {
			return tx.CheckFailed(t.ID)
		}
		return nil
	})
	if err != nil {
		return storeError{err}
	}
	if tx != nil {
		w.Library.Publish(tx)
		w.changed()
	}
	return nil
}

// changed says that other files of the tape count now.
func (w *work) changed() {
	w.Bus.Publish(events.TapeUpdated{Tape: w.c.Tape})
	if slug := w.c.Collection; slug != "" {
		w.Bus.Publish(events.CollectionUpdated{Collection: slug})
	}
}

func (w *work) log(format string, args ...any) error {
	if err := w.run.Log(format, args...); err != nil {
		return storeError{err}
	}
	return nil
}

// maxTold is how many files that cannot be read get a line in the log, because that has not
// room for all. The list has them.
const maxTold = 20

// explain turns an error into what the user needs to know.
func (w *work) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return job.Outcome{}, ctx.Err()
	}
	if stop, ok := errors.AsType[stopError](err); ok {
		return job.Stop(stop.message, 0), nil
	}
	if _, storing := errors.AsType[storeError](err); storing {
		w.Log.ErrorContext(ctx, "a check cannot store how far it is", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store how far the job is. Look whether the data folder is full. Then resume the job.", 0), nil
	}
	switch {
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back.")
	case errors.Is(err, tape.ErrNoTape), errors.Is(err, tape.ErrWrongTape):
		return w.wait(ctx, "The tape left the drive.", nil), nil
	}
	return job.Outcome{}, err
}

// wait asks for the tape. other is the one that was in the drive instead, or nil.
func (w *work) wait(ctx context.Context, why string, other *tape.Tape) job.Outcome {
	wait := job.Wait{Reason: job.ReasonTape, Tape: w.c.Tape}
	if other != nil {
		number := ""
		if uuid := other.KnownUUID(); uuid != "" {
			// It is only for a text, so an error does not matter.
			numbers, err := w.Library.Numbers(ctx, []string{uuid})
			if err != nil {
				w.Log.ErrorContext(ctx, "cannot find out the number of a tape", "err", err)
			}
			number = numbers[uuid]
		}
		why = job.Another(w.drive, &wait, other, number, why)
	}
	insert := "Insert the tape " + w.c.Tape + "."
	if w.c.Locked {
		insert = "Then insert " + w.c.Tape + " again."
	}
	w.run.Detail(strings.TrimSpace(why + " " + insert))
	return job.WaitFor(wait)
}

func count(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// shown is a path for the user. It can have bytes that are no text.
func shown(file string) string { return strings.ToValidUTF8(file, "�") }
