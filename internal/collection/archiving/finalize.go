package archiving

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (w *work) finalize(ctx context.Context) (job.Outcome, error) {
	if w.c.Volume == 0 {
		return job.End(), nil // there was nothing more to write
	}
	if w.dealt() {
		// The tape is done, and the rest goes on the next one.
		w.c = w.c.again()
		return job.End(job.StepPlan), w.save(nil)
	}
	w.run.Progress(job.Amount{}, job.Amount{})
	if !w.c.Described {
		// What is on the tape counts already, and only now does the tape say so. No later job
		// comes back to it for that alone, so a cancel waits until it has. A chain of snapshots
		// goes on on this tape, and its next snapshot describes it.
		settling, settled := ctx, func() {}
		if !w.p.snapshot {
			settling, settled = job.ThroughCancel(ctx)
		}
		out, done, err := w.settle(settling)
		settled()
		if !done || err != nil {
			return out, err
		}
	}
	if w.c.End != damaged && !w.c.Undescribed && !w.c.Unchecked {
		why, err := w.unusable(ctx, &w.c, w.drive.Info())
		if err != nil {
			return job.Outcome{}, storeError{err}
		}
		if why != "" {
			if err := w.log("%s, so its description was not read back.", why); err != nil {
				return job.Outcome{}, err
			}
		} else if out, done, err := w.checkDescription(ctx); !done || err != nil {
			return out, err
		}
	}
	if w.p.snapshot && w.c.End == noSpace && w.c.Read != (job.Amount{}) {
		now, err := w.chainNow(ctx)
		if err != nil {
			return job.Outcome{}, err
		}
		w.stays = now.GoesOn
	}
	if w.c.Snapshot.Done { // otherwise the next tape gets another try
		for _, f := range slices.Concat(w.c.Tried, w.c.Changed) {
			if err := w.logLacking(f); err != nil {
				return job.Outcome{}, err
			}
		}
	}
	result := w.summary()
	if err := w.log("%s", result); err != nil {
		return job.Outcome{}, err
	}
	w.Writer.Backups.StartAfterTape()
	if w.c.Undescribed {
		result += " The catalog has everything that is on the tape, and its backup is on the NAS. The tape did not take a new manifest."
	}
	w.run.Detail(result) // the history shows it
	if w.c.End.suspect() {
		return w.suspect(ctx)
	}
	more, err := w.goesOn(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if more {
		return job.End(job.StepPlan), nil // it adds the others
	}
	return job.End(), w.run.SetTapeCount(len(w.c.Before), len(w.c.Before))
}

// settle takes off the tape what was not right, describes the tape, and stores its state.
func (w *work) settle(ctx context.Context) (out job.Outcome, done bool, err error) {
	if w.c.End == damaged {
		return job.Outcome{}, true, w.closeDamaged(ctx)
	}
	out, mounted, err := w.describeAll(ctx)
	if w.c.Described && errors.Is(err, tape.ErrMedia) {
		w.Log.WarnContext(ctx, "a tape that is described could not be unmounted properly", "job", w.run.ID, "tape", w.c.Tape, "err", err)
		return job.Outcome{}, true, w.closeDescribed(ctx)
	}
	if mounted && errors.Is(err, tape.ErrMedia) && ctx.Err() == nil {
		w.Log.WarnContext(ctx, "a tape cannot be written any more", "job", w.run.ID, "tape", w.c.Tape, "err", err)
		w.c.End = damaged
		if err := w.log("The drive could not write a new manifest on %s. Nothing more is written to it.", w.c.Tape); err != nil {
			return job.Outcome{}, false, err
		}
		return job.Outcome{}, true, w.closeDamaged(ctx)
	}
	return out, mounted, err
}

// closeDescribed is for an error of the last unmount. What counts is decided by then: everything was read
// back, the description is on the tape, and other jobs can know of the snapshot already. So the tape
// only takes nothing more, and has to be checked.
func (w *work) closeDescribed(ctx context.Context) error {
	w.c.End = damaged
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			known, err := tx.Tape(w.c.Tape)
			if err != nil || known.Condition != library.OK {
				return err // somebody has said already what is wrong with it
			}
			return errors.Join(tx.Fill(w.c.Tape), tx.Suspect(w.c.Tape))
		})
	})
	if err != nil {
		return err
	}
	return w.log("The drive reported an error when it unmounted %s. Everything that counts on it was read back before that. Nothing more is written to it, and it needs a check.", w.c.Tape)
}

// closeDamaged is for a tape on which every change fails. What was read back counts, and
// the rest is forgotten.
func (w *work) closeDamaged(ctx context.Context) error {
	var ids []int64
	files := 0
	err := w.unverified(ctx, func(u catalog.Unverified, members []catalog.PackedFile) error {
		ids, files = append(ids, u.ID), files+filesIn(members)
		return nil
	})
	if err != nil {
		return err
	}
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return err
	}
	w.c.Wrong += files
	w.c.Undescribed = true
	return w.close(ids, known.Usage, true)
}

// describeAll does that on a tape that can be written. mounted is false if the job has to
// wait for the tape.
func (w *work) describeAll(ctx context.Context) (out job.Outcome, mounted bool, err error) {
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, false, err
	}
	defer func() { err = v.End(ctx, err) }()
	w.run.Detail("Writing the manifest and a copy of the catalog on the tape.")
	if err := w.dropWrong(ctx, v); err != nil {
		return job.Outcome{}, true, err
	}
	if v.known.Full, err = w.closes(ctx, v); err != nil {
		return job.Outcome{}, true, err
	}
	if w.p.snapshot && w.c.End == "" && !w.c.Without {
		if err := w.putOnTape(ctx); err != nil {
			return job.Outcome{}, true, err
		}
		v.known.Full = v.known.Full || w.c.End != ""
	}
	if w.c.DescribedFrom.IsZero() {
		w.c.DescribedFrom = time.Now()
		if err := w.save(nil); err != nil {
			return job.Outcome{}, true, err
		}
	}
	var info ontape.Info
	for described := false; !described; {
		described = true
		if info, err = w.describe(ctx, v); errors.Is(err, tape.ErrNoSpace) {
			// The old description is still there, and whole. The catalog has everything.
			w.c.End, w.c.Undescribed, v.known.Full = noSpace, true, true
			if err := w.log("%s has no room for a new manifest. It keeps the one from before this job, and the catalog has what came since.", w.c.Tape); err != nil {
				return job.Outcome{}, true, err
			}
			if err := w.keepsDescription(ctx, v); err != nil {
				return job.Outcome{}, true, err
			}
		} else if err != nil {
			return job.Outcome{}, true, err
		}
		if !v.known.Full {
			// The description takes room too. If that was the last bit, it has to say that the
			// tape is closed.
			if v.known.Full, err = w.closes(ctx, v); err != nil {
				return job.Outcome{}, true, err
			}
			described = !v.known.Full
		}
	}
	if err := w.logPreviews(info.Photos); err != nil {
		return job.Outcome{}, true, err
	}
	usage, err := v.Usage()
	if err != nil {
		return job.Outcome{}, true, err
	}
	return job.Outcome{}, true, w.close(nil, usage, v.known.Full)
}

// keepsDescription records the size of the description that a tape without room for a new one keeps. The
// catalog can have that of an older one, if the job was interrupted just after it had written this one.
func (w *work) keepsDescription(ctx context.Context, v *mounted) error {
	folder, err := ontape.Open(ctx, v)
	if err != nil {
		return ctx.Err() // it is only a number for people, and the next check of the tape records it too
	}
	if err := w.Library.Change(ctx, func(tx *library.Tx) error { return tx.Describes(w.c.Tape, folder.OwnBytes()) }); err != nil {
		return storeError{err}
	}
	return nil
}

// closes says whether nothing more is added to the tape after this job. From then on, no job
// writes to it again, whatever changes in the settings.
func (w *work) closes(ctx context.Context, v *mounted) (bool, error) {
	if w.c.End != "" {
		return true, nil
	}
	usage, err := v.Usage()
	if err != nil {
		return false, err
	}
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return false, err
	}
	files, err := w.Catalog.FilesOnTapes(ctx)
	if err != nil {
		return false, storeError{err}
	}
	if c.Settings.Archive == nil || plan.Empty(usage.Capacity, usage.Free, files[w.c.Row]) {
		return false, nil
	}
	return plan.Closes(usage.Capacity, usage.Free, c.Settings.Archive.KeepOpenAbove), nil
}

// dropWrong removes everything that was read back and is not right. It never counted, and
// nobody should find it on the tape and take it for the file. Only a full tape can keep it.
func (w *work) dropWrong(ctx context.Context, v *mounted) error {
	var ids []int64
	var names []string
	files := 0
	at, err := worktape.PlacesOf(ctx, v)
	if err != nil {
		return err
	}
	err = w.unverified(ctx, func(u catalog.Unverified, members []catalog.PackedFile) error {
		ids, files = append(ids, u.ID), files+filesIn(members)
		if f, ok := at.Find(u.Recorded, u.Path); ok {
			names = append(names, f.Path)
		}
		return nil
	})
	if err != nil || len(ids) == 0 {
		return err
	}
	if err := w.takeOff(v, names); err != nil {
		return err
	}
	w.c.Wrong += files
	return w.forget(ids)
}

// close stores the state of the tape. The volume is done then, also if the job ends now.
func (w *work) close(forget []int64, usage tape.Usage, full bool) error {
	before := w.c
	w.c.Described = true
	w.c.Before = append(w.c.Before, done{Volume: w.c.Volume, Tape: w.c.Tape, Cartridge: w.c.Cartridge, Empty: w.c.Read == (job.Amount{}) && w.c.Partly == 0})
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := catalog.In(ctx, q).Forget(forget); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error {
			err := tx.Written(w.c.Tape, usage)
			if err == nil && full {
				err = tx.Fill(w.c.Tape)
			}
			if err == nil && w.c.End.suspect() {
				err = tx.Suspect(w.c.Tape)
			}
			if err == nil {
				err = tx.Complete(w.c.Tape)
			}
			if err == nil && w.p.snapshot {
				if err = w.taken(catalog.In(ctx, q)); err == nil && w.c.Snapshot.Done {
					err = tx.ChainGoesOn(w.c.Tape)
				}
			}
			return err
		})
	})
	if err != nil {
		w.c = before // nothing of it is stored
		return err
	}
	if w.c.Snapshot.Done {
		w.Collections.SnapshotTaken(w.p.Collection)
	}
	return nil
}

// checkDescription reads the description back.
func (w *work) checkDescription(ctx context.Context) (out job.Outcome, done bool, err error) {
	v, out, err := w.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, false, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	var previews map[int64][]catalog.SHA256
	folder, err := ontape.Open(ctx, v)
	if err == nil {
		previews, err = folder.CheckNew(ctx, w.c.DescribedFrom)
	}
	if errors.Is(err, ontape.ErrDamaged) || errors.Is(err, ontape.ErrNone) {
		return job.Outcome{}, false, failure(err, "All files are archived and were read back, but the description of %s in /_tapeshelf/ is damaged. The next job for this tape writes it again.", w.c.Tape)
	}
	if err != nil {
		return job.Outcome{}, true, err
	}
	w.recordPreviews(ctx, folder, previews)
	return job.Outcome{}, true, nil
}

// Finished implements job.Finisher.
func (k *Kind) Finished(r job.Record, volume string) (result string, ok bool) {
	p, err := paramsOf(&r)
	w := &work{Kind: k, p: p}
	if errors.Join(err, r.Load(&w.c)) != nil || !w.c.finished(volume, p.snapshot) {
		return "", false
	}
	return w.summary(), true
}

// finished says whether a copy of the catalog on a volume, in which this is the checkpoint, was made by the
// job when it knew of nothing more to write. The volume is described after everything on it was read back and
// what was wrong is off it, and before the job looks whether anything is left for another one. With an End,
// or with an item that had no room, something can be.
func (c *checkpoint) finished(volume string, snapshot bool) bool {
	switch {
	case volume == "" || c.UUID != volume || c.DescribedFrom.IsZero():
		return false
	case c.End != "" || c.Dropped == c.Volume:
		return false
	case snapshot:
		return c.Taken != nil
	}
	return c.Read != (job.Amount{})
}

// summary is the last line in the log for a volume.
func (w *work) summary() string {
	if w.p.snapshot {
		return w.summaryOfSnapshot()
	}
	text := "Archived " + words.Count(w.c.Read.Files, "file") + ", " + words.Size(w.c.Read.Bytes) + ", on " + w.c.Tape + "."
	if w.c.Partly > 0 {
		large := words.Size(w.c.Partly) + " of a file that is larger than a tape"
		if w.c.Read.Files == 0 {
			text = w.c.Tape + " has " + large + " now."
		} else {
			text += " It also has " + large + "."
		}
		text += " That counts as archived when a tape has the rest."
	}
	if left := w.c.left(); left > 0 {
		text += " " + words.Count(left, "file") + " could not be read and go on waiting."
	}
	if w.c.Again > 0 {
		text += " " + words.Count(w.c.Again, "file") + " had to be written a second time."
	}
	if w.c.Wrong == 1 {
		text += " 1 file on the tape was not right, so it does not count and goes on waiting."
	} else if w.c.Wrong > 0 {
		text += " " + words.Count(w.c.Wrong, "file") + " on the tape were not right, so they do not count and go on waiting."
	}
	return text
}
