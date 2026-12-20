package copying

import (
	"cmp"
	"context"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// taker gives what the package checking reads to the staging folder.
type taker struct {
	*relay.Folder
	w *work
}

// Save implements checking.Taker.
func (t taker) Save(also func(context.Context, *gen.Queries) error) error {
	if err := t.Flush(); err != nil {
		return relay.FolderError{Err: err}
	}
	t.w.c.Files = len(t.Files)
	return t.w.Run.Save(&t.w.c, also)
}

// Taken implements checking.Taker. As soon as one file is missing, there will be no copy, so the
// others need no room any more.
func (t taker) Taken(id int64, f tape.File, wrong error) error {
	if err := t.Folder.Taken(id, f, wrong); err != nil {
		return err
	}
	if wrong == nil {
		return nil
	}
	t.w.c.Missing++
	if !t.Idle {
		if err := t.Clear(); err != nil {
			return relay.FolderError{Err: err}
		}
		t.Idle = true
	}
	return nil
}

// read copies the original into the staging folder and checks it on the way.
func (w *work) read(ctx context.Context) (job.Outcome, error) {
	if w.c.Staged {
		return job.End(), w.Eject(w.c.Read.UUID)
	}
	whole, err := w.Open()
	if err != nil {
		return job.Outcome{}, err
	}
	begun := w.c.Read.Tape != ""
	if w.c.Missing > 0 {
		w.Files.Idle = true
	} else if !whole || !begun || w.c.Read.Read && len(w.Files.Files) == 0 {
		if err := w.Files.Clear(); err != nil {
			return job.Outcome{}, relay.FolderError{Err: err}
		}
		if begun && w.c.Files > 0 {
			if err := w.Tell("The staging folder does not have everything any more that was read from %s, so the tape is read from its beginning.", w.r.Tape); err != nil {
				return job.Outcome{}, err
			}
		}
		w.c.Read, w.c.Files = checking.State{}, 0
	}
	if !w.Files.Idle {
		from, err := w.Library.Tape(ctx, w.r.Tape)
		if err != nil {
			return job.Outcome{}, err
		}
		w.Used = from.Usage.Used()
		if out, ok, err := w.Room("what is on " + w.r.Tape); !ok || err != nil {
			return out, err
		}
	}
	out, done, err := w.Checking.Take(ctx, w.Run, w.r.Tape, &w.c.Read, taker{w.Files, w})
	if !done || err != nil {
		return out, err
	}
	if missing := cmp.Or(w.c.Read.Unreadable, int64(w.c.Missing)); missing > 0 {
		return job.Outcome{}, relay.Failure(nil, "%s was not copied, because %s on it cannot be read, or not as it was written. A copy without them would not protect them. The page about %s lists them, and where else they are. No blank tape was used.", w.r.Tape, relay.Count(missing, "file"), w.r.Tape)
	}
	if err := w.Files.Flush(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	w.c.Staged, w.c.Files = true, len(w.Files.Files)
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("Everything on %s is in the staging folder: %s, %s.", w.r.Tape, relay.Count(w.c.Read.Done.Files, "file"), relay.Size(w.Files.Bytes))
	w.Run.Detail(text)
	if err := w.Tell("%s", text); err != nil {
		return job.Outcome{}, err
	}
	return job.End(), w.Eject(w.c.Read.UUID)
}

// begin finds out which tape the job goes on with, or which number it has for a new one.
func (w *work) begin() error {
	err := w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			from, err := tx.Tape(w.r.Tape)
			if err != nil {
				return err
			}
			to, err := tx.Begun(library.CopyOf{Collection: from.Collection, Volume: from.Volume, Copy: w.r.Copy})
			if err != nil {
				return err
			}
			if to == nil { // somebody has marked it since the job was added
				made, err := w.Reserve(tx)
				w.c.Own = worktape.Own{Tape: made.ID}
				return err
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
	if err := w.Run.SetTapes(w.r.Tape, w.c.Tape); err != nil {
		return relay.OfStore(err)
	}
	return nil
}

// maxAgain is how many times the job reads the original again. After that, the folder is of no
// use.
const maxAgain = 2

// Again implements relay.Owner. It reads the original once more, because the staging folder has lost
// something or returns something else than it got. The copy stays as it is.
func (w *work) Again() (job.Outcome, error) {
	if w.c.Again++; w.c.Again > maxAgain {
		return job.Outcome{}, relay.Failure(nil, "The staging folder %s does not keep what is written to it, so %s cannot be copied through it.", w.StagingDir, w.r.Tape)
	}
	if err := w.Files.Clear(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	w.c.Staged, w.c.Files, w.c.Read = false, 0, checking.State{}
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	if err := w.Tell("The staging folder does not have everything any more as it was read. So %s is read again.", w.r.Tape); err != nil {
		return job.Outcome{}, err
	}
	steps := []string{job.StepRead, job.StepWrite, job.StepVerify, job.StepFinalize}
	if w.c.UUID == "" {
		steps = []string{job.StepRead, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	}
	return job.End(steps...), nil
}
