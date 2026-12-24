package archiving

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about jobs that take a snapshot of a collection. They are write jobs with three
// differences:
//
//   - The step prepare comes first. It runs the command of the collection, and then scans, so
//     that the catalog knows what the folders have now. plan freezes that. So what a snapshot
//     has, also what is deleted in it, comes from the catalog, and never from a look at the
//     folders while they are read.
//   - Everything goes on one volume or nothing does. The plan has the snapshot as one item: on
//     the newest volume, if that has room for what its chain lacks. Otherwise it goes on a new one,
//     which goes on with the chain and gets the same, or begins a chain and gets everything.
//   - If a tape has less room than it says and its chain may go on, what the job has written there
//     stays, and a new tape gets the rest. That is the only way in which a snapshot is written
//     to two tapes. If the chain may not go on, everything goes off again, the tape is closed with the
//     snapshots that it has, and a new chain begins.
//   - A file is written if no tape of this chain has the content. It does not matter whether
//     another tape has it. One that has changed since the freeze is left out, because neither
//     its old nor its new content would be right.
//   - An earlier tape of the chain can be marked as lost while the job writes. Then the chain is over,
//     and the snapshot goes as a full copy on a new one, because it would lack files here.
//
// The snapshot exists for everybody else from the transaction that closes finalize. If the job
// ends before that, it is gone, and the next job only uses the files that are on the tape.

// SnapshotName is the name of the kind that takes snapshots.
const SnapshotName = collection.SnapshotJob

const noSnapshot = "Finished without the files that could not be reached, so there is no snapshot. The next one uses what is on the tape already."

// noSnapshot says what it means that the user has finished the job without the rest.
func (w *work) noSnapshot() string {
	if w.p.Copy > 1 {
		return fmt.Sprintf("Finished without the files that could not be reached, so the snapshot is not on copy %d. What copy 1 has is as it was.", w.p.Copy)
	}
	return noSnapshot
}

// Snapshots returns the kind under its other name. Register it as SnapshotName.
func (k *Kind) Snapshots() job.Kind { return snapshots{k} }

type snapshots struct{ *Kind }

// SnapshotSpec describes a job that takes a snapshot of a collection.
func SnapshotSpec(slug string) job.Spec {
	s := Spec(slug, false)
	s.Kind = SnapshotName
	return s
}

// Describe implements job.Kind.
func (s snapshots) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	var p struct {
		Collection string `json:"collection"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A snapshot job has one parameter, collection, the id of a collection.")
	}
	if p.Collection == "" {
		return job.Description{}, fault.Invalid("collection", "must be the id of a collection.")
	}
	return s.describeNow(ctx, params{Collection: p.Collection, snapshot: true})
}

// snapshotWork is what the checkpoint has about the snapshot of the job.
type snapshotWork struct {
	// Commanded means that the command of the collection has done its work.
	Commanded bool `json:",omitempty"`
	// ID is the snapshot, or 0 before it is frozen, and Job the number of its job.
	ID, Job int64
	// Scan is the last scan before that.
	Scan int64
	// Full means that everything is written again, also on a tape that has it.
	Full bool
	// Done means that the snapshot is complete and on its tape.
	Done bool
	// Began means that the job has begun a chain. If the tapes that this one may take are not enough, another
	// chain would not help.
	Began bool `json:",omitempty"`
	// Read is what the job has written for the snapshot to earlier tapes of the same chain.
	Read job.Amount `json:",omitzero"`
}

// Scanner is what the kind needs from *scan.Scanner.
type Scanner interface {
	Start(context.Context, scan.Options) (scan.Status, error)
	Status(context.Context) (scan.Status, error)
}

// scanLook is how often the job looks whether the scan is done.
const scanLook = time.Second

// prepare does what has to be done before the folders are frozen.
func (w *work) prepare(ctx context.Context) (job.Outcome, error) {
	if w.c.Without {
		return w.without()
	}
	if !w.c.Snapshot.Commanded {
		if out, done, err := w.command(ctx); !done || err != nil {
			return out, err
		}
		w.c.Snapshot.Commanded = true
		if err := w.save(nil); err != nil {
			return job.Outcome{}, err
		}
	}
	if none, err := w.incomplete(ctx); none.is() || err != nil {
		return w.orUnreachable(ctx, none, err)
	}
	if w.Scanner == nil {
		return job.End(), nil
	}
	return w.scan(ctx)
}

// incomplete says why the folders are not all there. A snapshot waits for each of them, because
// it is the state of everything. The scan knows a share that is not mounted too, and leaves its
// files as they were. But one that has only lost its disk looks to it like a folder that
// somebody has emptied, if everything from it is on tape.
func (w *work) incomplete(ctx context.Context) (gone, error) {
	folders, err := w.Collections.FoldersWithFiles(ctx, w.p.Collection)
	if err != nil {
		return gone{}, err
	}
	for _, folder := range folders {
		if none, err := w.unmounted(ctx, folder); none.is() || err != nil {
			return none, err
		}
		if none, err := w.emptied(ctx, folder); none.is() || err != nil {
			none.Why += " If you have emptied it on purpose, scan the storage folder."
			return none, err
		}
	}
	return gone{}, nil
}

// scan lets the scanner look at the folders, and waits for it.
func (w *work) scan(ctx context.Context) (job.Outcome, error) {
	began := time.Now()
	for {
		s, err := w.Scanner.Status(ctx)
		if err != nil {
			return job.Outcome{}, err
		}
		if s.State == scan.Idle {
			if s.StartedAt == nil || s.StartedAt.Before(began) {
				// Also after one that had begun before the command was done.
				if _, err := w.Scanner.Start(ctx, scan.Options{}); err != nil {
					return job.Outcome{}, err
				}
				continue
			}
			switch s.Result {
			case scan.Complete:
				w.run.Detail("The storage folder has " + count(s.Found.Files, "file") + " now.")
				return w.seen(ctx)
			case scan.Incomplete:
				if err := w.log("The scan before the snapshot could not look everywhere. Folders that it could not read are in the snapshot as they were before."); err != nil {
					return job.Outcome{}, err
				}
				return w.seen(ctx)
			}
			return job.Stop("The scan before the snapshot did not come to its end, so nobody knows what has changed. Resume the job to scan again.", 0), nil
		}
		if s.WaitsForJob != 0 {
			w.run.Detail(fmt.Sprintf("The scan for changes waits for job %d, which reads files.", s.WaitsForJob))
		} else {
			w.run.Detail("Looking for changes, " + count(s.Found.Files, "file") + " so far")
		}
		if w.run.PauseRequested() {
			return job.Pause(), nil
		}
		select {
		case <-ctx.Done():
			return job.Outcome{}, ctx.Err()
		case <-time.After(scanLook):
		}
	}
}

// seen ends the step, unless the catalog came back from the tapes and the scan has not found most
// files of a folder. The catalog still has them, so the snapshot would have files that are not
// there.
func (w *work) seen(ctx context.Context) (job.Outcome, error) {
	folder, unseen, err := w.Collections.UnseenFolder(ctx, w.p.Collection)
	if err != nil || !unseen {
		return job.End(), err
	}
	shown := path.Join(w.StorageDir, folder)
	return w.unreachable(ctx, gone{shown, "The catalog came back from the tapes, and most files of " + shown + " have not been found since. " +
		"Look whether the folder is complete. If you have deleted the files, scan the storage folder and say so there."})
}

// freeze decides what the snapshot has: what the last scan has found. A job can wait for weeks
// for a blank tape, so if there was another scan since, the snapshot is frozen anew. What an earlier
// tape of the chain has got for it stays there and counts, as far as it has not changed. Call it
// only while nothing of it is on the tape that the job writes.
func (w *work) freeze(ctx context.Context) error {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return err
	}
	if c.Settings.Snapshot == nil {
		return nil // the plan says why that does not work
	}
	scans, err := w.Catalog.LastScans(ctx, 2)
	if err != nil {
		return storeError{err}
	}
	at, last := time.Now(), int64(0)
	for _, s := range slices.Backward(scans) {
		if s.FinishedAt != nil {
			at, last = s.StartedAt, s.ID // what has changed while it ran can be missing
		}
	}
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		tx := catalog.In(ctx, q)
		if w.c.Snapshot.ID != 0 && w.c.Snapshot.Scan == last {
			return nil, tx.TakeSnapshotOffTape(w.c.Snapshot.ID)
		}
		if err := tx.ForgetSnapshotOf(w.run.ID); err != nil {
			return nil, err
		}
		id, err := tx.Freeze(w.p.Collection, w.run.ID, at)
		w.c.Snapshot.ID, w.c.Snapshot.Job, w.c.Snapshot.Scan = id, w.run.ID, last
		w.c.Snapshot.Full = c.Settings.Snapshot.Mode == collection.SnapshotFull
		return nil, err
	})
}

// listSnapshot is list for a snapshot. again means that the tape has no room for it any more.
func (w *work) listSnapshot(ctx context.Context, v *mounted) (again bool, err error) {
	other, err := w.Collections.ArrangeFor(ctx, w.p.Collection, w.run.ID)
	if err != nil {
		return false, err
	}
	if w.p.Copy > 1 {
		if _, err := w.attach(ctx); err != nil {
			return false, err
		}
	} else if other == 0 {
		if err := w.freeze(ctx); err != nil {
			return false, err
		}
	}
	usage, err := v.Usage()
	if err != nil {
		return false, err
	}
	if err := w.stillGoesOn(ctx); err != nil {
		return false, err
	}
	tapes := w.tapesHere(nil)
	tapes.Usage = map[int]tape.Usage{w.c.Volume: usage}
	planned, _, err := w.next(ctx, w.p, &w.c, tapes)
	if err != nil {
		return false, err
	}
	if planned.Collection.State == collection.Stopped {
		return false, whyNot(planned, w.p)
	}
	at := slices.IndexFunc(planned.Plan.Volumes, func(v plan.Volume) bool { return v.Number == w.c.Volume && v.Used() })
	if at < 0 {
		if w.c.New {
			if w.c.Dropped != w.c.Volume {
				return true, w.noRoom(usage)
			}
			return false, w.tooLarge(planned.Collection.Name, planned.Snapshot.May)
		}
		w.c.Dropped = w.c.Volume
		if planned.Snapshot.May > 1 {
			return true, w.log("%s has less room than expected.", w.c.Tape) // plan says what follows
		}
		return true, w.log("%s has no room for the snapshot any more, so a full copy begins on a new tape.", w.c.Tape)
	}
	items := planned.Snapshot.Items
	w.c.Listed, w.c.Items, w.c.Keeps = true, len(items), planned.Plan.Volumes[at].Keeps
	w.c.Total = job.Amount{Files: planned.Snapshot.Files, Bytes: planned.Snapshot.Bytes}
	return false, w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, w.run.SetItems(ctx, q, items, true)
	})
}

// stillNeeded returns the items with files that the chain does not have, and sets the total of
// the job.
func (w *work) stillNeeded(ctx context.Context, q *gen.Queries) (items []int64, err error) {
	job := int64(0)
	if w.c.Snapshot.Full {
		job = w.run.ID
	}
	all, err := catalog.In(ctx, q).SnapshotItems(w.c.Snapshot.ID, w.c.Row, job)
	for _, i := range all {
		items = append(items, i.ID)
		w.c.Total.Files, w.c.Total.Bytes = w.c.Total.Files+i.Files, w.c.Total.Bytes+i.Bytes
	}
	return items, err
}

// recordWritten records what is on the tape, and what that means for the snapshot.
func (w *work) recordWritten(tx catalog.Tx, written []catalog.Written) error {
	if _, err := tx.RecordWritten(w.c.Row, w.run.ID, time.Now(), written); err != nil || !w.p.snapshot || w.p.Copy > 1 {
		return err
	}
	return tx.WrittenForSnapshot(w.c.Snapshot.ID, written)
}

// clear ends the writing on a tape that has no room for the whole snapshot, if the chain may not go
// on on another tape. What the job has written there belongs to no snapshot, so it goes off the tape.
func (t *writing) clear(ctx context.Context) error {
	if _, err := t.settle(ctx, true); err != nil {
		return err
	}
	at, err := worktape.PlacesOf(ctx, t.v)
	if err != nil {
		return err
	}
	var ids []int64
	var names []string
	for _, f := range t.pending {
		names = append(names, f.Name)
	}
	err = t.unverifiedPages(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			ids = append(ids, u.ID)
			if f, ok := at.Find(u.Recorded, u.Path); ok {
				names = append(names, f.Path)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	t.pending = nil
	if err := t.announce(); err != nil {
		return err
	}
	if err := t.takeOff(t.v, names); err != nil {
		return err
	}
	if err := t.log("%s was full earlier than expected. Nothing more is written to it, and the snapshot goes as a whole on a new tape.", t.c.Tape); err != nil {
		return err
	}
	return t.record(false, ids, noSpace)
}

// putOnTape completes the snapshot. The description of the tape has it from now on.
func (w *work) putOnTape(ctx context.Context) error {
	tapes := w.tapesHere(nil)
	changed, err := w.changedBefore(ctx)
	if err != nil {
		return err
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		tx := catalog.In(ctx, q)
		if now, err := w.Collections.ChainNowIn(ctx, q, w.p.Collection, w.p.chain(), tapes); err != nil {
			return nil, err
		} else if !now.Good {
			// Every file that only the lost tape has would be left out.
			w.c.End, w.c.Taken = chainEnded, nil
			return nil, w.offTape(tx) // an interrupted call may have put it there
		}
		chain, err := tx.ChainOf(w.c.Row)
		if err != nil {
			return nil, err
		}
		first := true
		for _, row := range chain.Tapes {
			before, err := tx.SnapshotsOnTape(row)
			if err != nil {
				return nil, err
			}
			first = first && !slices.ContainsFunc(before, func(s catalog.Snapshot) bool { return s.ID != w.c.Snapshot.ID })
		}
		var taken catalog.Snapshot
		if full := first || w.c.Snapshot.Full; w.p.Copy > 1 {
			taken, err = w.putCopyOnTape(tx, full)
		} else {
			taken, err = tx.PutSnapshotOnTape(w.c.Snapshot.ID, w.c.Row, w.writtenFor(), full)
		}
		w.c.Taken = &taken
		if len(changed) > 0 { // a call that was interrupted after this has left them out already, and finds none
			w.c.Changed = changed
		}
		return nil, err
	})
	if err != nil || w.c.End != chainEnded {
		return err
	}
	return w.log("An earlier tape of the chain of %s does not count any more, so the snapshot would lack files there. The chain ends, and a full copy begins on a new tape.", w.c.Tape)
}

// lacking is a file that the snapshot lacks on its tape, with the reason as a sentence without its full stop.
type lacking struct{ Path, Why string }

func (w *work) logLacking(f lacking) error {
	if w.p.Copy > 1 {
		return w.log("“%s” of the snapshot is not on %s. %s.", shown(f.Path), w.c.Tape, f.Why)
	}
	return w.log("“%s” is not in the snapshot. %s.", shown(f.Path), f.Why)
}

// changedBefore returns the files that the job has not tried to read, because a scan after the freeze has found
// that they are not there any more as they were. The log gets no more of them than it has room for besides
// those that the job has tried.
func (w *work) changedBefore(ctx context.Context) (all []lacking, err error) {
	room := maxTold - len(w.c.Told)
	if room <= 0 {
		return nil, nil // the last one says that there are more
	}
	// A later scan can have found one that the log names already.
	files, err := w.Catalog.ChangedInSnapshot(ctx, w.c.Snapshot.ID, w.c.Row, maxTold+1)
	if err != nil {
		return nil, storeError{err}
	}
	for _, f := range files {
		if slices.Contains(w.c.Told, f.ID) {
			continue
		}
		if len(all) == room {
			all[room-1].Why += ". There are more such files"
			break
		}
		why := "It was changed before the job came to it"
		switch f.NAS {
		case catalog.Deleted:
			why, _ = reasonOf(fs.ErrNotExist)
		case catalog.Moved:
			why = "It was moved before the job came to it"
		case catalog.Left:
			why = "It does not belong to the collection any more"
		}
		all = append(all, lacking{f.Path, why})
	}
	return all, nil
}

// taken stores what came of the snapshot on the tape. The tape describes itself already.
func (w *work) taken(tx catalog.Tx) error {
	if w.c.Taken == nil || w.c.End != "" {
		w.c.Taken = nil
		w.c.Snapshot.Read.Files += w.c.Read.Files
		w.c.Snapshot.Read.Bytes += w.c.Read.Bytes
		return w.offTape(tx)
	}
	w.c.Snapshot.Done = true
	if w.p.Copy > 1 {
		return tx.SnapshotCopyDone(w.run.ID)
	}
	return tx.SnapshotDone(w.c.Snapshot.ID)
}

// offTape undoes putOnTape.
func (w *work) offTape(tx catalog.Tx) error {
	if w.p.Copy > 1 {
		return tx.ForgetSnapshotCopyOf(w.run.ID)
	}
	return tx.TakeSnapshotOffTape(w.c.Snapshot.ID)
}

// takesAgain says whether the job goes on with another tape, because the snapshot is not on
// this one.
func (w *work) takesAgain(ctx context.Context) (bool, error) {
	if w.c.Snapshot.Done || w.c.Without {
		return false, nil
	}
	if !w.c.New {
		return true, nil
	}
	now, err := w.chainNow(ctx)
	if err != nil {
		return false, err
	}
	// The job must not use up one blank tape after the other for nothing.
	if w.c.End == noSpace && w.c.Read == (job.Amount{}) || w.c.Snapshot.Began && !now.GoesOn && now.Good {
		c, err := w.Collections.Get(ctx, w.p.Collection)
		if err != nil {
			return false, err
		}
		return false, w.tooLarge(w.p.Collection, c.Settings.Snapshot.ChainTapes)
	}
	return true, nil
}

// tooLarge is for a new tape that has no room for a whole snapshot. Another one would not help.
func (w *work) tooLarge(name string, may int) error {
	if w.p.Copy > 1 {
		return failure(nil, "%s is new and has no room for a whole snapshot of %s, so copy %d does not have it. %s Use a larger tape, or take folders out of the collection.", w.c.Tape, name, w.p.Copy, onOneTape(may))
	}
	return failure(nil, "%s is new and has no room for a whole snapshot of %s, so there is none. %s Use a larger tape, or take folders out of the collection.", w.c.Tape, name, onOneTape(may))
}

// onOneTape says why a snapshot that no tape has room for cannot be written, if a chain may take so many.
func onOneTape(may int) string {
	if may > 1 {
		return "A chain can take several tapes, but what is written for one snapshot has to fit on one."
	}
	return "A snapshot never goes on two tapes."
}

func (w *work) summaryOfSnapshot() string {
	if w.p.Copy > 1 {
		return w.summaryOfCopy()
	}
	s := w.c.Taken
	if s == nil && w.stays {
		return w.c.Tape + " has " + size(w.c.Read.Bytes) + " of the snapshot, and nothing more is written to it. The snapshot counts when another tape has the rest."
	}
	if s == nil {
		return "There is no snapshot on " + w.c.Tape + " from this job. The ones before it are as they were."
	}
	text := "Took a snapshot with " + count(s.Files, "file") + " on " + w.c.Tape + ": "
	if s.Full {
		text += "a full copy, "
	}
	text += size(s.Bytes) + " written, " + fmt.Sprintf("%d new, %d changed, %d deleted.", s.New, s.Changed, s.Deleted)
	if s.LeftOut > 0 {
		text += " It does not have " + count(s.LeftOut, "file") + " that could not be read or have changed since the scan."
	}
	return text
}
