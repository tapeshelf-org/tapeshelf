package copying

import (
	"cmp"
	"context"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// NoEnd implements checking.Ender. A tape that does not count is never the source of a copy.
func (t taker) NoEnd(from library.Tape) error { return relay.NoEnd(from) }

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
	} else if !whole || !begun || w.c.Read.Read && len(w.Files.Files) == 0 && !w.c.Direct {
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
		if w.c.Direct && len(w.Files.Files) == 0 {
			w.Used = max(w.Used-w.c.Read.Done.Bytes, 0) // that much is on the copy
		}
		if out, ok, err := w.Room("what is on " + w.r.Tape); !ok || err != nil {
			return out, err
		}
	}
	out, done, err := w.Checking.Take(ctx, w.Run, w.r.Tape, &w.c.Read, taker{w.Files, w})
	if !done || err != nil {
		return out, err
	}
	if missing := w.missing(); missing > 0 {
		return job.Outcome{}, w.lacks(missing)
	}
	if err := w.Files.Flush(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	w.c.Staged, w.c.Files = true, len(w.Files.Files)
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("Everything on %s is in the staging folder: %s, %s.", w.r.Tape, words.Count(w.c.Read.Done.Files, "file"), words.Size(w.Files.Bytes))
	if w.c.Direct {
		text = fmt.Sprintf("Everything on %s that %s does not have is in the staging folder: %s.", w.r.Tape, w.c.Tape, words.Size(w.Files.Bytes))
	}
	w.Run.Detail(text)
	if err := w.Tell("%s", text); err != nil {
		return job.Outcome{}, err
	}
	return job.End(), w.Eject(w.c.Read.UUID)
}

// missing is how many files of the original cannot be read.
func (w *work) missing() int64 { return cmp.Or(w.c.Read.Unreadable, int64(w.c.Missing)) }

// lacks ends the job because of them.
func (w *work) lacks(missing int64) error {
	made := "No blank tape was used."
	if w.c.UUID != "" {
		made = w.c.Tape + " is not complete and does not count. The next job for this copy goes on with it."
	}
	return relay.Failure(nil, "%s was not copied, because %s on it cannot be read, or not as it was written. A copy without them would not protect them. The page about %s lists them, and where else they are. %s", w.r.Tape, words.Count(missing, "file"), w.r.Tape, made)
}

// begin finds out which tape the job goes on with, or which number it has for a new one.
func (w *work) begin() error {
	w.first, w.c.Both = true, w.Run.Pair() != nil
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
	if w.c.Both || w.lacked {
		return w.lost()
	}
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
	return job.End(w.c.steps()...), nil
}

// lost is Again if the folder is not the reason: the new tape does not have everything.
func (w *work) lost() (job.Outcome, error) {
	if w.c.Again++; w.c.Again > maxAgain {
		return job.Outcome{}, relay.Failure(nil, "%s does not have everything that is on %s, although it was written several times. The log of tapeshelf says more.", w.c.Tape, w.r.Tape)
	}
	if err := w.Files.Clear(); err != nil {
		return job.Outcome{}, relay.FolderError{Err: err}
	}
	w.c.Over, w.c.Staged, w.c.Files, w.c.Read = false, false, 0, checking.State{}
	if err := w.Save(nil); err != nil {
		return job.Outcome{}, err
	}
	if err := w.Tell("%s does not have everything that is on %s. So %s is read again, and only what is missing is written.", w.c.Tape, w.r.Tape, w.r.Tape); err != nil {
		return job.Outcome{}, err
	}
	return job.End(w.c.steps()...), nil
}
