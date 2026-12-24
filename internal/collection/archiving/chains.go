package archiving

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
)

// This file is about jobs that write a snapshot to copy 2 or 3 of its collection, which is a chain
// on tapes of its own. They are like the jobs of snapshot.go, with these differences:
//
//   - They take no snapshot. They begin with the newest one that the first chain has, and write
//     the files of its list. So there is no command, no scan and no new time: the output of the
//     command is on the NAS since the first write, and running it again would change that.
//   - They never change what the snapshot has. A file that is not any more as it was then is not
//     written, and the catalog says how many the tape lacks for that reason.
//   - If another snapshot was taken before something is on the tape, they go on with that one.
//
// While such a job waits for its tape, other jobs can use the drive, and the tape of the first
// chain stays in it. So the next snapshot needs nobody, although nobody has come for the last one.
// The job does not need that tape, so the package ejecting can take it out if the user wants that.
//
// Whatever becomes of such a job, the snapshot and the first chain are as they were.

// SnapshotCopyName is the name of the kind that writes a snapshot to another chain.
const SnapshotCopyName = collection.SnapshotCopyJob

// SnapshotCopies returns the kind under its third name. Register it as SnapshotCopyName.
func (k *Kind) SnapshotCopies() job.Kind { return snapshotCopies{k} }

type snapshotCopies struct{ *Kind }

// SnapshotCopySpec describes a job that writes the newest snapshot of a collection to a copy.
func SnapshotCopySpec(slug string, copy int) job.Spec {
	content, err := json.Marshal(params{Collection: slug, Copy: copy})
	if err != nil {
		panic(err) // a string and a number are always valid
	}
	return job.Spec{Kind: SnapshotCopyName, Params: content}
}

// Describe implements job.Kind.
func (s snapshotCopies) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var p struct {
		Collection string `json:"collection"`
		Copy       int    `json:"copy"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A job that writes a snapshot to another copy has the parameters collection, the id of a collection, and copy, which is 2 or 3.")
	}
	if p.Collection == "" {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection.")
	}
	if p.Copy < 2 || p.Copy > library.MaxCopies {
		return job.Description{}, fault.Invalid("copy", "must be 2 or 3.")
	}
	return s.describeNow(ctx, params{Collection: p.Collection, Copy: p.Copy, snapshot: true})
}

// chain is the number of the copy for which the job writes.
func (p params) chain() int { return max(1, p.Copy) }

// onCopy is the end of the name of a volume, such as ", copy 2", or "" for the first one.
func (p params) onCopy() string {
	if p.Copy < 2 {
		return ""
	}
	return fmt.Sprintf(", copy %d", p.Copy)
}

// attach lets the job write the newest snapshot of its collection, if it has none yet or if there is
// a newer one since. on is the tape of the chain that has it already, or "". Call it only while
// nothing of a snapshot is on a tape because of this job, apart from files that nobody counts.
func (w *work) attach(ctx context.Context) (on string, err error) {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return "", err
	}
	newest, on, err := w.Collections.SnapshotForCopy(ctx, w.p.Collection, w.p.Copy)
	if err != nil || on != "" {
		return on, err
	}
	w.c.Snapshot.ID, w.c.Snapshot.Job = newest.ID, w.run.ID
	w.c.Snapshot.Full = c.Settings.Snapshot.Mode == collection.SnapshotFull
	return "", w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).ForgetSnapshotCopyOf(w.run.ID)
	})
}

// workOnCopy is what a job for another chain asks the plan for before it has begun.
func (k *Kind) workOnCopy(ctx context.Context, p params) (*collection.SnapshotWork, error) {
	c, err := k.Collections.Get(ctx, p.Collection)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return nil, fault.Invalid("collection", "must be the id of a collection that exists.")
	}
	if err != nil {
		return nil, err
	}
	newest, on, err := k.Collections.SnapshotForCopy(ctx, p.Collection, p.Copy)
	if err != nil {
		return nil, err
	}
	if on != "" {
		return nil, fault.New(fault.Conflict, "%s has the newest snapshot of %s already.", on, c.Name)
	}
	return collection.WorkOnCopy(newest.ID, p.Copy, c.Settings), nil
}

// putCopyOnTape is putOnTape for another chain.
func (w *work) putCopyOnTape(tx catalog.Tx, full bool) (catalog.Snapshot, error) {
	if _, err := tx.PutSnapshotCopy(w.c.Snapshot.ID, w.c.Row, w.run.ID, w.writtenFor(), full); err != nil {
		return catalog.Snapshot{}, err
	}
	all, err := tx.SnapshotsOnTape(w.c.Row)
	for _, s := range all {
		if s.ID == w.c.Snapshot.ID {
			return s, err
		}
	}
	return catalog.Snapshot{}, errors.Join(err, errors.New("the snapshot is gone"))
}

// leavesFirstChain lets a job for another chain wait without ejecting the tape in the drive, if
// that is one of the first chain. left is true then, and out is for Step.
func (w *work) leavesFirstChain(ctx context.Context) (out job.Outcome, left bool, err error) {
	if w.p.Copy < 2 || w.run.Step() == job.StepPlan || blanktape.Answered(w.run) {
		return out, false, nil
	}
	in, err := tape.Inside(ctx, w.drive)
	if in == nil || err != nil {
		return out, false, err
	}
	known, err := w.Library.Cartridge(ctx, *in)
	if t := known.Tape; err != nil || known.Keep == "" || t.Collection != w.p.Collection || t.Copy != 1 {
		return out, false, err
	}
	if gone, err := w.leftBehind(ctx, known.Tape.Row); gone || err != nil {
		return out, false, err
	}
	// That tape can come out while the job waits, also by itself, and the text must be true then too.
	again := w.leavesOpen
	if w.run.Step() == job.StepFormat && w.c.Volume != 0 && w.c.UUID == "" {
		again = w.takesOpen
	}
	if other, err := again(ctx); other || err != nil {
		return job.End(job.StepPlan), true, err
	}
	text := "This job has not ejected " + known.Tape.ID + ", because the next snapshot may go there too. It needs "
	if w.run.Step() == job.StepFormat {
		generation := w.drive.Info().Generation
		w.run.Detail(text + "a blank " + generation.Printed() + " tape.")
		return job.WaitFor(job.Wait{Reason: job.ReasonBlankTape, Generation: generation}), true, nil
	}
	w.run.Detail(text + "the tape " + w.c.Tape + ".")
	return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: w.c.Tape}), true, nil
}

func (w *work) summaryOfCopy() string {
	s := w.c.Taken
	if s == nil {
		return "The snapshot is not on " + w.c.Tape + ". What this tape had before is as it was."
	}
	text := w.c.Tape + " has the snapshot of " + s.TakenAt.Format("2006-01-02 15:04") + " now, with " + count(s.Files-s.Lacks, "file") + ": "
	if s.Full {
		text += "a full copy, "
	}
	text += size(s.Bytes) + " written."
	if s.Lacks > 0 {
		text += " It does not have " + count(s.Lacks, "file") + " of the snapshot that had changed, or could not be read, before this job came to them."
	}
	return text
}

// AddSnapshotCopies adds the jobs for other chains that nobody has to ask for, and which are missing
// now. Whether a chain gets one is decided once more in the transaction that adds it, so it may be
// called as often as one likes.
func (k *Kind) AddSnapshotCopies(ctx context.Context, jobs *job.Engine) error {
	tapes := k.tapes()
	all, err := k.Collections.ChainsDue(ctx, tapes)
	if err != nil {
		return err
	}
	for _, d := range all {
		if d.Reason != collection.NotYet {
			continue
		}
		spec := SnapshotCopySpec(d.Collection, d.Copy)
		spec.Automatic, spec.Still = true, k.Collections.StillDueOnChain(d, tapes)
		j, err := jobs.Queue(ctx, spec)
		if f, ok := errors.AsType[*fault.Error](err); ok && f.Cause == nil {
			// Something has changed since the question. There is an event for that, too.
			k.Log.InfoContext(ctx, "a snapshot that a chain lacks gets no job", "collection", d.Collection, "copy", d.Copy, "why", f.Message)
			continue
		}
		if err != nil {
			return err
		}
		k.Log.InfoContext(ctx, "added a job for a snapshot that a chain lacks", "job", j.ID, "collection", d.Collection, "copy", d.Copy)
	}
	return nil
}
