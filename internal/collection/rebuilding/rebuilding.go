// Package rebuilding is the job kind rebuild: it makes a new tape for the volume of one that is
// lost, damaged, destroyed or suspect, out of everything that still has its files. It also gives a
// tape later what it had to be made without.
//
// # Where the files come from
//
// One drive does it all, and every change of a tape needs a person. So each source is read once,
// and in this order:
//
//	the old tape    as a check reads it, and the package checking does that
//	the NAS         for what the old tape cannot give
//	other tapes     for what is still missing then, the one with the most files first
//	a blank tape    only when everything is in the staging folder; see package relay
//
// Nothing gets into the staging folder that has not the sha256 of the catalog, or that of the part
// if the tape had only a part of the file. A file of the NAS that has changed since the last scan is
// dropped like one that a tape cannot give, and the next source is asked.
//
// If the old tape turns out to have nothing wrong, it counts again, and nothing is written.
//
// # Packs
//
// A pack that comes whole, from the old tape or from another one that has the same, goes on the new
// tape as it is. Otherwise the files in it are collected one by one, in a folder of their own, and
// go into a new pack: at once when all of them are there, and at the latest when no source is left.
// The catalog gets it as a pack of the same item.
//
// # What is true when the job ends at any moment
//
// What the old tape cannot give is in the table missing_files, with what the job has of it, and
// the checkpoint says which sources were read. So the job goes on where it was. The rest is as
// package relay says. The old tape keeps its entries until the new one was read back as a whole.
// In the transaction that closes the new tape, the old one becomes replaced, and what nobody had
// stays in missing_files, now for the new tape. A job that ends before that takes its list back
// and retires the tape that it has begun.
//
// # What was missing
//
// A file can be only on a tape that is away, at another house for example. Unless somebody wants
// to wait for it, the new tape is made without the file. missing_files still knows it, and any
// later time when a tape with such files is in the drive, Add adds a job that writes them to the
// new tape: the same kind with Adds in the request. It reads only the files that are missing, and
// nothing that was on the tape before is touched.
package rebuilding

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Name is the name of the kind in the API.
const Name = "rebuild"

// Request is the parameters of the job.
type Request struct {
	Tape string `json:"tape"` // the number of the old one, such as "T003"
	// WaitForCopy means that the job also asks for tapes that are away. Otherwise the new tape
	// is made without the files that only they have.
	WaitForCopy bool `json:"wait_for_copy,omitempty"`
	// Adds means that the tape counts, and gets the files that it lacks.
	Adds bool `json:"missing_only,omitempty"`
}

// Spec describes a job for a request.
func (r Request) Spec() job.Spec {
	content, err := json.Marshal(r)
	if err != nil {
		panic(err) // strings and booleans are always valid
	}
	return job.Spec{Kind: Name, Params: content}
}

// Config is what the jobs need besides those that copy a tape.
type Config struct {
	relay.Config
	// StorageDir is the folder of the NAS, and Folders says what is mounted there.
	StorageDir string
	Folders    interface {
		Places(context.Context) ([]storage.Place, error)
	}
	// PreviewsOn returns how many previews a tape has, which is known by its volume, and how many of
	// them are not here. It may be nil.
	PreviewsOn func(ctx context.Context, volume string) (all, missing int64, err error)
}

// Kind implements job.Kind and job.Ender.
type Kind struct {
	*relay.Base
	c     Config
	swept atomic.Bool // what earlier processes have left is deleted
}

var (
	_ job.Kind      = (*Kind)(nil)
	_ job.Ender     = (*Kind)(nil)
	_ job.Finisher  = (*Kind)(nil)
	_ job.Chooser   = (*Kind)(nil)
	_ job.Presenter = (*Kind)(nil)
)

// New returns the kind. Register it as Name.
func New(c Config) *Kind { return &Kind{Base: relay.New(c.Config, Name), c: c} }

func read(raw json.RawMessage) (r Request, err error) {
	if err := job.ReadParams(raw, &r); err != nil {
		return r, fault.New(fault.BadRequest, "A rebuild has the parameters tape, the number of a tape, wait_for_copy, which is true or false, and missing_only, which is true for a tape that counts and lacks files. The last two can be missing.")
	}
	if r.Tape == "" {
		return r, fault.Invalid("tape", "must be the number of a tape.")
	}
	return r, nil
}

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	r, err := read(raw)
	if err != nil {
		return job.Description{}, err
	}
	p, err := k.Plan(ctx, r.Tape)
	if err != nil {
		return job.Description{}, err
	}
	if err := p.Refused(); err != nil {
		return job.Description{}, err
	}
	if p.Adds != r.Adds {
		return job.Description{}, fault.New(fault.Conflict, "missing_only is for a tape that counts and lacks files, and only for one. %s has changed in the meantime.", r.Tape)
	}
	t := p.Tape
	d := job.Description{
		Title: "Rebuild " + t.Name, Collection: t.Collection, Drive: p.Drive, Tapes: []string{t.ID, p.To}, Access: job.WriteNewTape,
		Steps: []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize},
		Total: p.Total, Details: p,
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				switch {
				case j.Kind == Name && len(j.Tapes) > 0 && j.Tapes[0] == t.ID:
					return underWay(t, j.ID)
				case relay.HasFiles(j):
					// It has files in the staging folder, and they are gone before this job begins.
					p.HasRoom = true
				}
			}
			return p.NoRoom()
		},
	}
	if t.Copy > 1 {
		d.Title = fmt.Sprintf("Rebuild copy %d of %s", t.Copy, t.Name)
	}
	if p.Adds {
		d.Title, d.Access, d.Tapes = "Add what "+t.ID+" lacks", job.AppendToTape, []string{t.ID}
		d.Steps = slices.Delete(d.Steps, 1, 2)
	}
	d.Added = func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
		committed, err = k.In(ctx, q, func(tx *library.Tx) error {
			if p.Adds {
				tapes = []string{t.ID}
				return tx.HoldCopy(copyOf(t), nil)
			}
			made, err := reserve(tx, id, t.ID, "")
			tapes = []string{t.ID, made.ID}
			return err
		})
		return tapes, committed, err
	}
	return d, nil
}

func underWay(t library.Tape, id int64) error {
	f := fault.New(fault.Conflict, "Job %d rebuilds %s already.", id, t.Name)
	f.Details = map[string]any{"job": id}
	return f
}

func copyOf(t library.Tape) library.CopyOf {
	return library.CopyOf{Collection: t.Collection, Volume: t.Volume, Copy: t.Copy}
}

// reserve promises a number to a job, for the tape that takes the place of another one. instead is that of
// checkpoint.
func reserve(tx *library.Tx, job int64, old, instead string) (library.Tape, error) {
	from, err := tx.Tape(old)
	if err != nil {
		return library.Tape{}, err
	}
	made, err := tx.Reserve(job, library.Target{Collection: from.Collection, Volume: from.Volume, Copy: from.Copy, Instead: from.Condition == library.OK})
	if err == nil && made.Replaces != cmp.Or(instead, old) {
		return made, fault.New(fault.Conflict, "Another tape than %s has to be replaced for copy %d of %s.", old, from.Copy, from.Name)
	}
	return made, err
}

// Ended implements job.Ender. A job that has closed the new tape has nothing to take back. Any other
// one leaves everything as it was: the number is free again, and a tape that was begun is retired,
// because nobody ever completes it.
func (k *Kind) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var r Request
	var c checkpoint
	if err := errors.Join(ended.Params(&r), ended.Load(&c)); err != nil {
		return nil, err
	}
	return k.In(ctx, q, func(tx *library.Tx) error {
		if err := tx.Release(ended.ID); err != nil || c.Closed {
			return err
		}
		t, err := tx.Tape(r.Tape)
		if err != nil {
			return nil // its collection is gone
		}
		files := catalog.In(ctx, q)
		if r.Adds {
			// What was read back counts, and is not missing any more.
			err := errors.Join(files.ForgetUnread(t.Row), files.MissingIsThere(t.Row), files.ResetMissing(t.Row, false))
			if err != nil || ended.State == job.Done || c.NobodyHere {
				return err
			}
			return tx.HoldCopy(copyOf(t), &library.CopyHold{Job: ended.ID, Failed: ended.State == job.Failed})
		}
		if err := files.ResetMissing(t.Row, true); err != nil || c.UUID == "" {
			return err
		}
		if left, err := tx.Tape(c.Tape); err != nil || left.Condition != library.OK {
			return err
		}
		return tx.Retire(c.Tape)
	})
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
	if !c.Staged {
		ask := c.asks()
		t, err := k.Library.Tape(ctx, ask.Tape)
		if err != nil || !k.reads(t, drive) || c.Phase == readOld && c.Move == nil && t.NoEndAt != nil {
			return job.Right, err // Step goes on without it, or needs it only at the end
		}
		if status.Tape == nil {
			return job.NotYet, nil
		}
		return ask.Look(status.Tape), nil
	}
	if why, err := k.Unusable(ctx, &c.State, drive); why != "" || err != nil {
		return job.Right, err // the same
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	if c.Foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// reads says whether it makes sense to ask for a tape in order to read it. A damaged one can have
// some files.
func (k *Kind) reads(t library.Tape, drive tape.DriveInfo) bool {
	return (t.Condition == library.OK || t.Condition == library.Damaged) && drive.Generation.Reads(t.Generation)
}

// Cleanup implements job.Kind: it empties the staging folder.
func (k *Kind) Cleanup(_ context.Context, r job.Record) error { return os.RemoveAll(k.Folder(r.ID)) }

// phase is what the step read does.
type phase int

const (
	readOld   phase = iota // it checks the old tape, and takes everything that is right
	readRest               // it tries what a check leaves out there: the good files in bad packs
	readNAS                //
	readTapes              // it asks for the other tapes
	readLast               // it asks for the old tape if that one has no end of data and nothing else has some files
	fillPacks              // no source is left
)

// checkpoint is what a step needs from the ones before it. The rest is in the catalog and in the
// staging folder.
type checkpoint struct {
	relay.State // of the new tape
	Phase       phase
	// Read is how far the job is with the old tape.
	Read checking.State
	// Ask is the tape that readRest and readTapes read.
	Ask checking.State
	// At is how far readNAS is with the list, and NoNAS means that the user goes on without it.
	At    catalog.MissingAt
	NoNAS bool `json:",omitempty"`
	// Passed are the other tapes that were read, or that are of no use.
	Passed []string `json:",omitempty"`
	// Staged means that everything is in the staging folder that any source has, with so many
	// bytes, and Lacks is how many files none has.
	Staged bool  `json:",omitempty"`
	Bytes  int64 `json:",omitempty"`
	Lacks  int64 `json:",omitempty"`
	// Had is how many files were on the tape before, if the job adds to it.
	Had int64 `json:",omitempty"`
	// NobodyHere means that no tape could be read that has what the job was for. If it was added
	// because such a tape was in the drive, that one is gone, and the next time is another chance.
	NobodyHere bool `json:",omitempty"`
	// Fine means that nothing is wrong with the old tape.
	Fine bool `json:",omitempty"`
	// Again is how many times the job had to begin from the start, because the staging folder had
	// lost something.
	Again int `json:",omitempty"`
	// Instead is the number of a tape that was complete, and had taken the place of the old one, when it lost its
	// end of data. The job makes another one in its place, with the same files.
	Instead string `json:",omitempty"`
	// Move is set for a job that moves a collection; see moving.go. The rest is about the old tape of
	// the present round then.
	Move *move `json:",omitempty"`
}

// asks returns the tape that the step read waits for.
func (c *checkpoint) asks() *checking.State {
	if c.Phase == readOld {
		return &c.Read
	}
	return &c.Ask
}

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(run)
	if err != nil {
		return job.Outcome{}, err
	}
	if a := run.Wait; a != nil && a.Answer == problem.FinishWithout && !w.c.NoNAS {
		w.c.NoNAS = true
		if err := w.Save(nil); err != nil {
			return w.Explain(ctx, job.Outcome{}, err)
		}
	}
	if err := w.mayAdd(); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	if err := w.leaveUnusable(ctx); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	if err := w.name(); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	name := run.Step()
	if w.c.UUID == "" && (name == job.StepWrite || name == job.StepVerify || name == job.StepFinalize) && !w.c.Fine {
		return job.End(job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize), nil // the last tape was given up
	}
	step := map[string]func(context.Context) (job.Outcome, error){
		job.StepRead: w.read, job.StepFormat: w.format, job.StepWrite: w.Write, job.StepVerify: w.Verify, job.StepFinalize: w.finalize,
	}[name]
	out, err := step(ctx)
	return w.Close(ctx, out, err)
}

// mayAdd keeps the answer of the owner to the question whether the job may add to a tape that has the only copy of
// files. There is no other answer than that it may: who does not want it cancels the job, and the tape goes on lacking
// what it lacks.
func (w *work) mayAdd() error {
	if !w.r.Adds || !worktape.HasAnswer(w.Run) {
		return nil
	}
	return w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			_, err := worktape.Answered(ctx, q, tx, w.Run, &w.c.Own)
			return err
		})
	})
}

// name says on the pages which tapes the job works with now, if this call has changed that.
func (w *work) name() error { return w.Uses(w.c.present(w.r.Tape)...) }

// present returns the tapes that the job works with now: the one that it reads, the new one, or both if
// it has two drives for them. While it reads the NAS, that is the tape whose files it looks for.
func (c *checkpoint) present(old string) []string {
	from := cmp.Or(c.asks().Tape, old)
	reads := !c.Staged
	if m := c.Move; m != nil {
		if m.Both && !m.Over && !m.now().read() {
			return []string{from, c.State.Tape}
		}
		reads = c.moveSteps()[0] == job.StepRead
	}
	if reads {
		return []string{from}
	}
	return []string{c.State.Tape}
}

// Present implements job.Presenter.
func (k *Kind) Present(r job.Record, _ []string, _ bool) ([]string, error) {
	var c checkpoint
	var of Request
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return nil, err
	}
	return c.present(of.Tape), nil
}

// leaveUnusable looks at the new tape before a step. Nobody has to bring one that is of no use.
func (w *work) leaveUnusable(ctx context.Context) error {
	why, err := w.WithoutEnd(ctx, &w.c.State)
	if err != nil {
		return relay.OfStore(err)
	}
	if why != "" && w.r.Adds {
		return w.CannotAdd(why)
	}
	if why == "" && !w.c.Closed && w.c.Staged {
		if why, err = w.Unusable(ctx, &w.c.State, w.Drive.Info()); err != nil {
			return relay.OfStore(err)
		}
	}
	if why == "" {
		return nil
	}
	if w.r.Adds {
		return relay.Failure(nil, "%s, so it cannot get the files that it lacks.", why)
	}
	return w.Leave(why)
}

// Resume implements job.Kind. Every step finds out by itself where it was. Only after a power cut
// the user has to know of it.
func (k *Kind) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(run)
	if err != nil {
		return job.Outcome{}, err
	}
	return w.AfterPowerCut(ctx)
}

// work is one call of Step or Resume.
type work struct {
	*relay.Work
	k     *Kind
	r     Request
	c     checkpoint
	names *ontape.Names // for the files that do not come from the old tape
	// collection is set while a move is designed.
	collection string
}

func (k *Kind) work(run *job.Run) (*work, error) {
	w := &work{k: k}
	if err := errors.Join(run.Load(&w.c), run.Params(&w.r)); err != nil {
		return nil, err
	}
	if w.r.Adds && w.c.State.Tape == "" {
		t, err := k.Library.Tape(context.Background(), w.r.Tape)
		if err != nil {
			return nil, err
		}
		w.c.Own = worktape.Own{Tape: t.ID, Cartridge: t.Cartridge, Barcode: t.Barcode, UUID: t.UUID, Row: t.Row}
	}
	w.Work = &relay.Work{
		Base: k.Base, Owner: w, Run: run, Drive: run.Drive(), State: &w.c.State,
		From: w.r.Tape, Becomes: "the rebuilt tape", Fine: "The files are", Adds: w.r.Adds, Used: w.c.Bytes,
	}
	if w.r.Adds {
		w.Only = &worktape.Only{StorageDir: k.c.StorageDir}
	}
	return w, nil
}

// Checkpoint implements relay.Owner.
func (w *work) Checkpoint() any { return &w.c }

// Tapes implements relay.Owner.
func (w *work) Tapes() []string {
	if w.c.Move != nil {
		return w.movedTapes()
	}
	if w.r.Adds {
		return append([]string{w.r.Tape}, w.c.Passed...)
	}
	return append(append([]string{w.r.Tape}, w.c.Passed...), w.c.State.Tape)
}

// Reserve implements relay.Owner.
func (w *work) Reserve(tx *library.Tx) (library.Tape, error) {
	if w.c.Move != nil {
		return w.reserveMoved(tx)
	}
	if w.c.Closed {
		w.c.Instead = w.c.State.Tape
	}
	return reserve(tx, w.Run.ID, w.r.Tape, w.c.Instead)
}

// Steps implements relay.Owner. The staging folder has everything, except for what a move takes straight from tape
// to tape.
func (w *work) Steps() []string {
	if w.c.Move != nil {
		return w.c.moveSteps()
	}
	return []string{job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
}

func (w *work) format(ctx context.Context) (job.Outcome, error) {
	if err := w.stillStaged(); err != nil {
		return job.Outcome{}, err
	}
	return w.Format(ctx)
}

// stillStaged is relay.ErrFolder if the staging folder has lost files since they were collected. It is asked
// before a blank tape is formatted: later, the job would need another one, see Again.
func (w *work) stillStaged() error {
	if w.c.UUID != "" {
		return nil
	}
	whole, err := w.Open()
	if err == nil && !whole {
		return relay.ErrFolder
	}
	return err
}

// maxAgain is how many times the job begins from the start. After that, the folder is of no use.
const maxAgain = 2

// Again implements relay.Owner.
func (w *work) Again() (job.Outcome, error) {
	if w.c.Move != nil {
		return w.againMoved()
	}
	if w.c.Instead != "" { // what the old tape lacks is on the list of this one now
		return job.Outcome{}, relay.Failure(nil, "%s was complete and had taken the place of %s, but it has no end of data after a power cut. The staging folder does not have everything any more for another tape. So rebuild %s.", w.c.Instead, w.r.Tape, w.c.Instead)
	}
	if w.c.Again++; w.c.Again > maxAgain || w.r.Adds && w.c.Named {
		return job.Outcome{}, relay.Failure(nil, "The staging folder %s does not keep what is written to it, so nothing can be rebuilt through it.", w.StagingDir)
	}
	if err := w.Files.Clear(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	if w.c.UUID != "" && !w.r.Adds {
		// Files from other places would get other names the next time.
		if err := w.Leave("The staging folder has lost some files of " + w.c.State.Tape); err != nil {
			return job.Outcome{}, err
		}
	}
	if err := w.fromStart("The staging folder does not have everything any more as it was read. So all of it is read again."); err != nil {
		return job.Outcome{}, err
	}
	steps := []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	if w.r.Adds {
		steps = slices.Delete(steps, 1, 2)
	}
	return job.End(steps...), nil
}

// fromStart forgets everything that was read.
func (w *work) fromStart(why string) error {
	old, err := w.Library.Tape(context.Background(), w.r.Tape)
	if err != nil {
		return err
	}
	w.c.Phase, w.c.Read, w.c.Ask, w.c.At, w.c.Passed = readOld, checking.State{}, checking.State{}, catalog.MissingAt{}, nil
	w.c.Staged, w.c.Bytes, w.c.Lacks, w.c.Files = false, 0, 0, 0
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).ResetMissing(old.Row, !w.r.Adds)
	})
	if err != nil {
		return err
	}
	return w.Tell("%s", why)
}

// Whole implements relay.Owner. Every file that the volume should have is on the new tape, or on the
// list of what it lacks. If not, the job ends: everything in the staging folder was written and compared, so
// another blank tape would lack the same.
func (w *work) Whole(ctx context.Context, q *gen.Queries) error {
	if w.c.Move != nil {
		return w.wholeMove(ctx, q)
	}
	tx, err := w.Library.In(ctx, q)
	if err != nil {
		return err
	}
	old, err := tx.Tape(w.r.Tape)
	if err != nil {
		return err
	}
	files := catalog.In(ctx, q)
	_, made, err := files.CountOnTape(w.c.Row)
	if err != nil {
		return err
	}
	var want int64
	if w.c.Instead != "" {
		before, err := tx.Tape(w.c.Instead)
		if err != nil {
			return err
		}
		if want, _, err = files.CountOnTape(before.Row); err != nil {
			return err
		}
	} else if w.r.Adds {
		found, err := files.SumMissing(old.Row, catalog.MissingFound)
		if err != nil {
			return err
		}
		want = w.c.Had + found.Files
	} else {
		all, _, err := files.CountOnTape(old.Row)
		if err != nil {
			return err
		}
		lacks, err := files.SumMissing(old.Row, catalog.MissingWanted)
		if err != nil {
			return err
		}
		want = all + old.Missing - lacks.Files
	}
	if want != made {
		w.Log.ErrorContext(ctx, "a rebuilt tape has not everything", "job", w.Run.ID, "tape", w.c.State.Tape, "has", made, "should", want)
		return w.lacking(files, old, want-made)
	}
	return nil
}

// lacking says why a rebuilt tape is not finished.
func (w *work) lacking(files catalog.Tx, old library.Tape, left int64) error {
	if w.r.Adds {
		return relay.Failure(nil, "%s What was read back on it counts, and its page lists what it still lacks.",
			relay.Lacking(old.ID, "that the job has found for it", left, nil))
	}
	_, some, err := files.WhichNotMade(old.Row, w.c.Row, 3)
	if err != nil {
		return err
	}
	return relay.Failure(nil, "%s So it does not count, and nothing has changed for %s. The job takes no other blank tape, because that one would lack the same. If something was added to %s while the job was at work, rebuild it again. Otherwise the log of tapeshelf says more.",
		relay.Lacking(w.c.State.Tape, "that belongs on "+old.ID, left, some), old.ID, old.ID)
}

// Complete implements relay.Owner.
func (w *work) Complete(ctx context.Context, q *gen.Queries, tx *library.Tx) error {
	if w.c.Move != nil {
		w.c.Move.now().Done = true
		return nil
	}
	old, err := tx.Tape(w.r.Tape)
	if err != nil {
		return err
	}
	files := catalog.In(ctx, q)
	if w.r.Adds {
		return errors.Join(files.FoundMissing(old.Row), files.ResetMissing(old.Row, false))
	}
	if w.c.Instead != "" {
		if old, err = tx.Tape(w.c.Instead); err != nil {
			return err
		}
	}
	return files.MoveMissing(old.Row, w.c.Row)
}

// Finished implements job.Finisher. The new tape is described only when it has everything that any source
// has; see Whole. A move is never finished here: whoever replaces the old tapes relies on that, and must not
// do so because of a copy of the catalog that is older than the end of the job.
func (k *Kind) Finished(r job.Record, volume string) (result string, ok bool) {
	var c checkpoint
	var p Request
	if errors.Join(r.Load(&c), r.Params(&p)) != nil || c.Move != nil || c.Fine || !c.State.Finished(volume) {
		return "", false
	}
	result = fmt.Sprintf("%s has everything that could be found of %s.", c.State.Tape, p.Tape)
	if p.Adds {
		result = fmt.Sprintf("%s has files now that it lacked.", c.State.Tape)
	}
	if c.Lacks > 0 {
		result += fmt.Sprintf(" It still lacks %s, which the page about it lists.", words.Count(c.Lacks, "file"))
	}
	return result, true
}

func (w *work) finalize(ctx context.Context) (job.Outcome, error) {
	old, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	if w.c.Fine {
		text := w.fine()
		if old.Unlisted {
			text += fmt.Sprintf(" But %s can have files that the catalog does not know, and these were not read. Check it now that it counts.", old.ID)
		}
		w.Run.Detail(text)
		return job.End(), w.Tell("%s", text)
	}
	return w.Finalize(ctx, func(made library.Tape) string {
		text := fmt.Sprintf("%s has taken the place of %s as copy %d of %s.", made.ID, w.r.Tape, made.Copy, made.Name)
		if w.r.Adds {
			text = fmt.Sprintf("%s has files now that it lacked.", made.ID)
		}
		switch {
		case w.c.Lacks > 0:
			text += fmt.Sprintf(" It still lacks %s, which the page about %s lists.", words.Count(w.c.Lacks, "file"), made.ID)
		case old.Unlisted:
			text += fmt.Sprintf(" It has every file of %s that the catalog knows.", old.ID)
		default:
			text += " It has everything."
		}
		if old.Unlisted {
			text += fmt.Sprintf(" %s can have had more that nobody has a list of.", old.ID)
		}
		return text
	})
}

func (w *work) fine() string {
	return strings.TrimSpace(fmt.Sprintf("%s was read back as a whole, and nothing is wrong with it. So it counts, and it needs no other tape in its place. No blank tape was used.", w.r.Tape))
}
