package archiving

import (
	"context"
	"errors"
	"io/fs"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func (w *work) finalize(ctx context.Context) (job.Outcome, error) {
	if w.c.Volume == 0 {
		return job.End(), nil // there was nothing to write
	}
	w.run.Progress(job.Amount{}, job.Amount{})
	w.run.Detail("Writing the manifest and a copy of the catalog on the tape.")
	if !w.c.Described {
		if out, done, err := w.settle(ctx); !done || err != nil {
			return out, err
		}
	}
	if w.c.End != damaged && !w.c.Undescribed {
		if out, done, err := w.checkDescription(ctx); !done || err != nil {
			return out, err
		}
	}
	if err := w.log("%s", w.summary()); err != nil {
		return job.Outcome{}, err
	}
	w.Writer.Backups.StartAfterTape()
	w.run.Detail("Manifest and catalog copy on the tape, catalog backup on the NAS")
	if w.c.End == damaged || w.c.Undescribed {
		w.run.Detail("The catalog has everything that is on the tape, and its backup is on the NAS. The tape had no room for a new manifest.")
	}
	return job.End(), nil
}

// settle takes off the tape what was not right, describes the tape, and stores its state.
func (w *work) settle(ctx context.Context) (out job.Outcome, done bool, err error) {
	if w.c.End == damaged {
		return job.Outcome{}, true, w.closeDamaged(ctx)
	}
	out, mounted, err := w.describeAll(ctx)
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

// closeDamaged is for a tape on which every change fails. What was read back counts, and
// the rest is forgotten.
func (w *work) closeDamaged(ctx context.Context) error {
	var ids []int64
	err := w.unverifiedPages(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			ids = append(ids, u.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	known, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return err
	}
	w.c.Wrong += len(ids)
	return w.close(ids, known.Usage)
}

// describeAll does that on a tape that can be written. mounted is false if the job has to
// wait for the tape.
func (w *work) describeAll(ctx context.Context) (out job.Outcome, mounted bool, err error) {
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, false, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	if err := w.dropWrong(ctx, v); err != nil {
		return job.Outcome{}, true, err
	}
	v.known.Full = w.c.End != ""
	if err := w.describe(ctx, v); errors.Is(err, tape.ErrNoSpace) {
		// The old description is still there, and whole. The catalog has everything.
		w.c.End, w.c.Undescribed = noSpace, true
		if err := w.log("%s has no room for a new manifest. It keeps the one from before this job, and the catalog has what came since.", w.c.Tape); err != nil {
			return job.Outcome{}, true, err
		}
	} else if err != nil {
		return job.Outcome{}, true, err
	}
	usage, err := v.Usage()
	if err != nil {
		return job.Outcome{}, true, err
	}
	return job.Outcome{}, true, w.close(nil, usage)
}

// dropWrong removes everything that was read back and is not right. It never counted, and
// nobody should find it on the tape and take it for the file.
func (w *work) dropWrong(ctx context.Context, v *mounted) error {
	var ids []int64
	var names []string
	at, err := placesOf(ctx, v)
	if err != nil {
		return err
	}
	err = w.unverifiedPages(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			ids = append(ids, u.ID)
			if f, ok := at.find(u.Recorded, u.Path); ok {
				names = append(names, f.Path)
			}
		}
		return nil
	})
	if err != nil || len(ids) == 0 {
		return err
	}
	for _, name := range names {
		if err := v.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := v.Sync(); err != nil {
		return err
	}
	w.c.Wrong += len(ids)
	return w.forget(ids)
}

// close stores the state of the tape.
func (w *work) close(forget []int64, usage tape.Usage) error {
	w.c.Described = true
	return w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := catalog.In(ctx, q).Forget(forget); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error {
			err := tx.Written(w.c.Tape, usage)
			if err == nil && w.c.End != "" {
				err = tx.Fill(w.c.Tape)
			}
			if err == nil {
				err = tx.Complete(w.c.Tape)
			}
			return err
		})
	})
}

// checkDescription reads the description back.
func (w *work) checkDescription(ctx context.Context) (out job.Outcome, done bool, err error) {
	v, out, err := w.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, false, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	folder, err := ontape.Open(ctx, v)
	if err == nil {
		err = folder.Check(ctx)
	}
	if errors.Is(err, ontape.ErrDamaged) || errors.Is(err, ontape.ErrNone) {
		return job.Outcome{}, false, failure(err, "All files are archived and were read back, but the description of %s in /_tapeshelf/ is damaged. The next job for this tape writes it again.", w.c.Tape)
	}
	return job.Outcome{}, true, err
}

// summary is the last line in the log.
func (w *work) summary() string {
	text := "Archived " + count(w.c.Read.Files, "file") + ", " + size(w.c.Read.Bytes) + ", on " + w.c.Tape + "."
	if w.c.Left > 0 {
		text += " " + count(w.c.Left, "file") + " could not be read and go on waiting."
	}
	if w.c.Wrong > 0 {
		text += " " + count(w.c.Wrong, "file") + " on the tape were not right, so they were taken off it and go on waiting."
	}
	return text
}
