// Package copying is the job kind copy: it makes one more copy of a full tape on a blank one,
// with one drive or with two. It also decides which copies are made without anybody asking for them.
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
// What comes after the step read is in package relay.
//
// If two drives can share the work, there is no step read: one of them reads the original while the
// other one writes the copy, in the step write, and nothing goes through the folder. straight.go has
// that.
//
// # What can go wrong
//
// The step read is a check of the original, made by the package checking: it is only mounted
// read-only, and whatever is wrong with it has the same consequences as in a check. If a single
// file cannot be read, there is no copy: one that lacks files must not count as one, and a
// damaged tape is a matter for a rebuild, which can get the files from elsewhere. The job reads
// to the end all the same, so that the user knows everything that is missing, and no blank tape
// is used up. With two drives, one was begun already, and the next job for the copy goes on with it.
//
// If the new tape is of no use, or the staging folder has lost something, as after a power cut,
// package relay says what happens. In the second case, the job reads the original again.
package copying

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync/atomic"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// Kind implements job.Kind, job.Ender, job.Pairer and job.Chooser.
type Kind struct {
	*relay.Base
	swept atomic.Bool // what earlier processes have left is deleted
}

var (
	_ job.Kind      = (*Kind)(nil)
	_ job.Ender     = (*Kind)(nil)
	_ job.Finisher  = (*Kind)(nil)
	_ job.Pairer    = (*Kind)(nil)
	_ job.Chooser   = (*Kind)(nil)
	_ job.Presenter = (*Kind)(nil)
)

// New returns the kind. Register it as Name.
func New(c relay.Config) *Kind { return &Kind{Base: relay.New(c, Name)} }

func read(raw json.RawMessage) (r Request, err error) {
	if err := job.ReadParams(raw, &r); err != nil {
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
		Tapes: []string{p.From.ID, p.To}, Access: job.ReadTape, Next: []string{p.From.ID},
		Steps:   p.steps(),
		Pair:    p.Pair,
		Total:   job.Amount{Bytes: sum.Bytes, Files: sum.Files},
		Details: p,
		Refuse: func(unfinished []job.Job) error {
			for _, j := range unfinished {
				switch {
				case j.ID == p.Job:
				case j.Kind == Name && (p.GoesOn && slices.Contains(j.Tapes[1:], p.To) || p.cutOff != "" && slices.Contains(j.Tapes[1:], p.cutOff)):
					return beingMade(p, j.ID)
				case relay.HasFiles(j):
					// It has files in the staging folder, and they are gone before this job begins.
					p.HasRoom = true
				}
			}
			return p.noRoom()
		},
	}
	of := p.of()
	d.Added = func(ctx context.Context, q *gen.Queries, id int64) (tapes []string, committed func(), err error) {
		committed, err = k.In(ctx, q, func(tx *library.Tx) error {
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

// Ended implements job.Ender: the number of a tape that was never begun is free again, and no
// other job for the same copy is added by itself if this one has not made it.
func (k *Kind) Ended(ctx context.Context, q *gen.Queries, ended job.Record) (func(), error) {
	var r Request
	var c checkpoint
	if err := errors.Join(ended.Params(&r), ended.Load(&c)); err != nil {
		return nil, err
	}
	return k.In(ctx, q, func(tx *library.Tx) error {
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
	if !c.taken() {
		return c.Read.Look(status.Tape), nil
	}
	if c.Foreign(status.Tape) == "" && !status.Tape.WriteProtected {
		return job.Right, nil
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Cleanup implements job.Kind: it empties the staging folder.
func (k *Kind) Cleanup(_ context.Context, r job.Record) error { return os.RemoveAll(k.Folder(r.ID)) }

// checkpoint is what a step needs from the ones before it. Everything else is in the catalog and
// in the staging folder.
type checkpoint struct {
	relay.State // of the copy
	// Read is how far the job is with the original.
	Read checking.State
	// Missing is how many files of the original could not be taken. Staged means that all are in
	// the staging folder.
	Missing int  `json:",omitempty"`
	Staged  bool `json:",omitempty"`
	// Both means that the files go straight from one drive to the other one, and Over that all of
	// them are on the new tape.
	Both bool `json:",omitempty"`
	Over bool `json:",omitempty"`
	// Again is how many times the job had to read the original again, because the staging folder
	// had lost something.
	Again int `json:",omitempty"`
	// Lacked means that the copy did not have everything at the end, although nothing had gone wrong. The
	// job tries that only once more.
	Lacked bool `json:",omitempty"`
}

// taken reports whether the job has everything from the original, so that it needs the new tape only.
func (c *checkpoint) taken() bool { return c.Staged || c.Over }

// steps are those that are left, without the one for what is only done once.
func (c *checkpoint) steps() (steps []string) {
	if !c.Both && !c.taken() {
		steps = append(steps, job.StepRead)
	}
	if c.UUID == "" {
		steps = append(steps, job.StepFormat)
	}
	return append(steps, job.StepWrite, job.StepVerify, job.StepFinalize)
}

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w, err := k.work(run)
	if err != nil {
		return job.Outcome{}, err
	}
	over := w.c.Over
	if err := w.leaveUnusable(ctx); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	if over && !w.c.taken() { // the new tape is gone, and the other drive was free already, so the job asks for both again
		if err := w.sayNext(ctx); err != nil {
			return w.Explain(ctx, job.Outcome{}, relay.OfStore(err))
		}
		return job.Instead(w.c.steps()...), nil
	}
	if err := w.name(); err != nil {
		return w.Explain(ctx, job.Outcome{}, err)
	}
	name := run.Step()
	if !w.c.taken() && (w.c.Both && run.Pair() == nil || !w.c.Both && name != job.StepRead) {
		return w.alone(ctx)
	}
	if w.c.UUID == "" && (name == job.StepWrite || name == job.StepVerify || name == job.StepFinalize) {
		if err := w.sayNext(ctx); err != nil {
			return w.Explain(ctx, job.Outcome{}, relay.OfStore(err))
		}
		return job.End(w.c.steps()...), nil // the last tape was given up
	}
	write := w.Write
	if w.c.Both {
		write = w.straight
	}
	step := map[string]func(context.Context) (job.Outcome, error){
		job.StepRead: w.read, job.StepFormat: w.format, job.StepWrite: write, job.StepVerify: w.Verify, job.StepFinalize: w.finalize,
	}[name]
	out, err := step(ctx)
	// Close can change what comes next: it reads the original again, or gives up the new tape.
	if out, err = w.Close(ctx, out, err); err != nil {
		return out, err
	}
	if err := w.sayNext(ctx); err != nil {
		return w.Explain(ctx, out, relay.OfStore(err))
	}
	return out, nil
}

// sayNext says which tape the job needs from now on: the original until all of it is in the staging
// folder, and then the new one. Another drive can go on with that. With two drives, the job needs both
// until everything is on the new tape.
func (w *work) sayNext(ctx context.Context) error {
	var pair *job.Pair
	if w.c.Both && !w.c.Over {
		from, err := w.Library.Tape(ctx, w.r.Tape)
		if err != nil {
			return err
		}
		pair = w.k.pairOf(from, &w.c)
	}
	access, next := job.ReadTape, w.r.Tape
	switch {
	case w.c.Staged:
		access, next = job.WriteNewTape, w.c.Tape
	case w.c.Over:
		access, next = job.WriteCopy, w.c.Tape
	}
	if err := w.Run.SetPair(pair); err != nil {
		return err
	}
	return w.Run.SetNext(access, next)
}

// name says on the pages which tapes the job works with now, if this call has changed that.
func (w *work) name() error { return w.Uses(w.c.present(w.r.Tape)...) }

// present returns the tapes that the job works with now: the original, the copy, or both if it has two
// drives for them.
func (c *checkpoint) present(original string) []string {
	switch {
	case c.taken():
		return []string{c.Tape}
	case c.Both:
		return []string{original, c.Tape}
	}
	return []string{original}
}

// Present implements job.Presenter.
func (k *Kind) Present(r job.Record, tapes []string, two bool) ([]string, error) {
	var c checkpoint
	var of Request
	if err := errors.Join(r.Load(&c), r.Params(&of)); err != nil {
		return nil, err
	}
	if c.Tape == "" { // the job is new, see begin
		c.Tape, c.Both = tapes[len(tapes)-1], two
	}
	return c.present(of.Tape), nil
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
	k *Kind
	r Request
	c checkpoint
	// first means that this is the first call for the job.
	first bool
	// lacked means that this call has found that the copy does not have everything; see Whole.
	lacked bool
}

func (k *Kind) work(run *job.Run) (*work, error) {
	w := &work{k: k}
	if err := errors.Join(run.Load(&w.c), run.Params(&w.r)); err != nil {
		return nil, err
	}
	w.Work = &relay.Work{
		Base: k.Base, Owner: w, Run: run, Drive: run.Drive(), State: &w.c.State,
		From: w.r.Tape, Becomes: "the copy", Fine: w.r.Tape + " is fine, and its files are",
	}
	return w, nil
}

// Checkpoint implements relay.Owner.
func (w *work) Checkpoint() any { return &w.c }

// Tapes implements relay.Owner.
func (w *work) Tapes() []string { return []string{w.r.Tape, w.c.Tape} }

// Reserve implements relay.Owner.
func (w *work) Reserve(tx *library.Tx) (library.Tape, error) {
	if w.c.Both || w.c.Direct {
		// What was on the last tape is nowhere else but on the original.
		w.c.Read, w.c.Missing, w.c.Staged, w.c.Over = checking.State{}, 0, false, false
	}
	from, err := tx.Tape(w.r.Tape)
	if err != nil {
		return library.Tape{}, err
	}
	return tx.Reserve(w.Run.ID, library.Target{Collection: from.Collection, Volume: from.Volume, Copy: w.r.Copy, Place: w.r.Place})
}

// Steps implements relay.Owner.
func (w *work) Steps() []string { return w.c.steps() }

func (w *work) format(ctx context.Context) (job.Outcome, error) {
	from, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	w.Used = from.Usage.Used()
	if w.c.Both {
		if out, ok, err := w.BothThere(ctx, &w.c.Read); !ok || err != nil {
			return out, err
		}
	}
	return w.Format(ctx)
}

// Whole implements relay.Owner: the catalog must have as much for the copy as for the original. If it does
// not, the original can have got something since the job has read it, or the catalog has lost something of the
// copy. So the job reads the original once more and writes what is missing on the same tape. If that does not
// help, nothing will.
func (w *work) Whole(ctx context.Context, q *gen.Queries) error {
	tx, err := w.Library.In(ctx, q)
	if err != nil {
		return err
	}
	from, err := tx.Tape(w.r.Tape)
	if err != nil {
		return err
	}
	original, err := catalog.In(ctx, q).SumToCheck(from.Row)
	if err != nil {
		return err
	}
	made, err := catalog.In(ctx, q).SumToCheck(w.c.Row)
	if err != nil {
		return err
	}
	if original != made {
		w.Log.ErrorContext(ctx, "a copy has not everything", "job", w.Run.ID, "tape", w.c.Tape, "original", original, "copy", made)
		if !w.c.Lacked {
			w.c.Lacked, w.lacked = true, true
			return relay.ErrFolder
		}
		left := original.Files - made.Files
		found, some, err := catalog.In(ctx, q).WhichNotMade(from.Row, w.c.Row, 3)
		if err != nil {
			return err
		}
		if found > left {
			some = nil // what nobody has read back on the original is there too, and the copy does not need it
		}
		return relay.Failure(nil, "%s The job has read %s twice, and that has not helped, so %s is not complete and does not count. Copy %s again: the next job goes on with %s and needs no blank tape. If it ends in the same way, mark %s as damaged. Then the job after it takes a blank tape.",
			relay.Lacking(w.c.Tape, "that is on "+from.ID, left, some), from.ID, w.c.Tape, from.ID, w.c.Tape, w.c.Tape)
	}
	return nil
}

// Complete implements relay.Owner. What the original lacks, the copy lacks too.
func (w *work) Complete(ctx context.Context, q *gen.Queries, tx *library.Tx) error {
	from, err := tx.Tape(w.r.Tape)
	if err != nil {
		return err
	}
	return catalog.In(ctx, q).CopyMissing(from.Row, w.c.Row)
}

// Finished implements job.Finisher. The copy is described only when it has everything; see Whole.
func (k *Kind) Finished(r job.Record, volume string) (result string, ok bool) {
	var c checkpoint
	var p Request
	if errors.Join(r.Load(&c), r.Params(&p)) != nil || !c.Finished(volume) {
		return "", false
	}
	return fmt.Sprintf("%s has everything that is on %s.", c.Tape, p.Tape), true
}

func (w *work) finalize(ctx context.Context) (job.Outcome, error) {
	return w.Finalize(ctx, func(made library.Tape) string {
		return fmt.Sprintf("%s is copy %d of %s now, with everything that is on %s.", made.ID, made.Copy, made.Name, w.r.Tape)
	})
}
