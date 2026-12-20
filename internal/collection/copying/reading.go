package copying

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// taker gives what the package checking reads to the staging folder.
type taker struct {
	*staging
	w *work
}

// Save implements checking.Taker.
func (t taker) Save(also func(context.Context, *gen.Queries) error) error {
	if err := t.flush(); err != nil {
		return stagingError{err}
	}
	t.w.c.Files = len(t.files)
	return t.w.run.Save(&t.w.c, also)
}

// Taken implements checking.Taker. As soon as one file is missing, there will be no copy, so the
// others need no room any more.
func (t taker) Taken(id int64, f tape.File, wrong error) error {
	if err := t.staging.Taken(id, f, wrong); err != nil {
		return err
	}
	if wrong == nil {
		return nil
	}
	t.w.c.Missing++
	if !t.idle {
		if err := t.clear(); err != nil {
			return stagingError{err}
		}
		t.idle = true
	}
	return nil
}

// open reads what the staging folder has. whole is false if a file that the job has read is not
// there any more.
func (w *work) open() (whole bool, err error) {
	if w.files, err = openStaging(w.folder(w.run.ID)); err != nil {
		return false, stagingError{err}
	}
	whole = len(w.files.files) >= w.c.Files
	for _, f := range w.files.files {
		whole = whole && w.files.whole(f)
	}
	return whole, nil
}

// read copies the original into the staging folder and checks it on the way.
func (w *work) read(ctx context.Context) (job.Outcome, error) {
	if w.c.Staged {
		return job.End(), w.eject()
	}
	whole, err := w.open()
	if err != nil {
		return job.Outcome{}, err
	}
	begun := w.c.Read.Tape != ""
	if w.c.Missing > 0 {
		w.files.idle = true
	} else if !whole || !begun || w.c.Read.Read && len(w.files.files) == 0 {
		if err := w.files.clear(); err != nil {
			return job.Outcome{}, stagingError{err}
		}
		if begun && w.c.Files > 0 {
			if err := w.log("The staging folder does not have everything any more that was read from %s, so the tape is read from its beginning.", w.r.Tape); err != nil {
				return job.Outcome{}, err
			}
		}
		w.c.Read, w.c.Files = checking.State{}, 0
	}
	if !w.files.idle {
		if out, ok, err := w.room(ctx); !ok || err != nil {
			return out, err
		}
	}
	out, done, err := w.Checking.Take(ctx, w.run, w.r.Tape, &w.c.Read, taker{w.files, w})
	if !done || err != nil {
		return out, err
	}
	if missing := cmp.Or(w.c.Read.Unreadable, int64(w.c.Missing)); missing > 0 {
		return job.Outcome{}, failure(nil, "%s was not copied, because %s on it cannot be read, or not as it was written. A copy without them would not protect them. The page about %s lists them, and where else they are. No blank tape was used.", w.r.Tape, count(missing, "file"), w.r.Tape)
	}
	if err := w.files.flush(); err != nil {
		return job.Outcome{}, stagingError{err}
	}
	w.c.Staged, w.c.Files = true, len(w.files.files)
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("Everything on %s is in the staging folder: %s, %s.", w.r.Tape, count(w.c.Read.Done.Files, "file"), size(w.files.bytes))
	w.run.Detail(text)
	if err := w.log("%s", text); err != nil {
		return job.Outcome{}, err
	}
	return job.End(), w.eject()
}

// begin finds out which tape the job goes on with, or which number it has for a new one.
func (w *work) begin() error {
	err := w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			from, err := tx.Tape(w.r.Tape)
			if err != nil {
				return err
			}
			to, err := tx.Begun(library.CopyOf{Collection: from.Collection, Volume: from.Volume, Copy: w.r.Copy})
			if err != nil {
				return err
			}
			if to == nil { // somebody has marked it since the job was added
				return w.reserve(tx)
			}
			if w.c.Tape = to.ID; to.UUID != "" {
				w.c.Cartridge, w.c.Barcode, w.c.UUID, w.c.Row = to.Cartridge, to.Barcode, to.UUID, to.Row
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if err := w.run.SetTapes(w.r.Tape, w.c.Tape); err != nil {
		return storeError{err}
	}
	return nil
}

// eject ejects the original, so that nobody has to ask which tape is in the drive.
func (w *work) eject() error {
	in, err := tape.Inside(context.Background(), w.drive)
	if err != nil || in == nil || in.Volume.UUID != w.c.Read.UUID {
		return nil // the next step looks by itself
	}
	if err := w.drive.Eject(); err != nil && !errors.Is(err, tape.ErrNoTape) {
		return err
	}
	return nil
}

// room looks whether the staging folder takes what is left of the original.
func (w *work) room(ctx context.Context) (job.Outcome, bool, error) {
	from, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, false, err
	}
	free, err := w.free()
	if err != nil {
		return job.Outcome{}, false, stagingError{err}
	}
	if needed := Needs(max(from.Usage.Used()-w.files.bytes, 0)); free < needed {
		return job.Stop("The staging folder "+w.StagingDir+" must have "+size(needed)+" free to take what is on "+w.r.Tape+", and it has "+size(free)+". Make room there. Then resume the job.", 0), false, nil
	}
	return job.Outcome{}, true, nil
}

// maxAgain is how many times the job reads the original again. After that, the folder is of no
// use.
const maxAgain = 2

// again reads the original once more, because the staging folder has lost something or returns
// something else than it got. The copy stays as it is.
func (w *work) again() (job.Outcome, error) {
	if w.c.Again++; w.c.Again > maxAgain {
		return job.Outcome{}, failure(nil, "The staging folder %s does not keep what is written to it, so %s cannot be copied through it.", w.StagingDir, w.r.Tape)
	}
	if err := w.files.clear(); err != nil {
		return job.Outcome{}, stagingError{err}
	}
	w.c.Staged, w.c.Files, w.c.Read = false, 0, checking.State{}
	if err := w.save(nil); err != nil {
		return job.Outcome{}, err
	}
	if err := w.log("The staging folder does not have everything any more as it was read. So %s is read again.", w.r.Tape); err != nil {
		return job.Outcome{}, err
	}
	steps := []string{job.StepRead, job.StepWrite, job.StepVerify, job.StepFinalize}
	if w.c.UUID == "" {
		steps = []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	}
	return job.End(steps...), nil
}
