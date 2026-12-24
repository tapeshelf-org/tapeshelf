package archiving

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about the way of what was written into the catalog. At each interval the job
// announces what it has written since the last one: it stores what the files are. Then the tape gets
// an index, and after that the files are recorded.
//
//	without a spool   announce, Sync, record
//	with one          announce, Mark … once the mark is safe, record
//
// With a spool, many intervals can be on their way at once, and the job goes on meanwhile. Whatever
// happens, a file is recorded only if the tape has it, and what it is was stored before the tape has
// it for certain.

// interval is what was written between two syncs, or marks, and is announced, but not recorded.
type interval struct {
	mark tape.Mark // with a spool
	rows []row
	// next and done are those of the checkpoint once all of it is recorded.
	next int
	done job.Amount
}

// row is one of the table announced_files. One transaction records what it has.
type row struct {
	id    int64
	files []announced
}

const (
	// atOneTime is how many files a transaction records. One that is too long keeps the rest of the
	// program waiting.
	atOneTime = 5000
	// mostAnnounced is how many files can wait for a spool to be recorded, with those in packs.
	mostAnnounced = 500_000
)

// interrupted is an error that says that the user wants a pause, or that the context has ended, while
// the job did something that it can do again: wait for the spool.
type interrupted struct{ error }

func (i interrupted) Unwrap() error { return i.error }

// announce stores what was written since the last interval. If the job is interrupted before it can
// record that, the next call knows what these files are.
//
// It is also the moment to leave out the items with a file that has changed since the last scan.
// The catalog takes the version of the scan for the one on the NAS until the next one, so the
// job would write the file to one tape after the other.
func (t *writing) announce() error {
	for _, f := range t.pending {
		if f.changed {
			t.c.leave(f.item.id)
		}
	}
	i := interval{}
	i.next, i.done = t.place(false)
	for from, files, n := 0, 0, 0; n < len(t.pending); {
		files += t.pending[n].files()
		if n++; files >= atOneTime || n == len(t.pending) {
			i.rows = append(i.rows, row{files: t.pending[from:n:n]})
			from, files = n, 0
		}
	}
	err := t.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if t.stale {
			if err := q.DeleteAnnouncedFilesOfJob(ctx, t.run.ID); err != nil {
				return nil, err
			}
		}
		for n := range i.rows {
			files, err := json.Marshal(i.rows[n].files)
			if err != nil {
				return nil, err
			}
			if i.rows[n].id, err = q.AddAnnouncedFiles(ctx, gen.AddAnnouncedFilesParams{Job: t.run.ID, Tape: t.c.Row, Files: string(files)}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	if err != nil {
		return err
	}
	if t.stale = false; len(i.rows) > 0 {
		t.intervals = append(t.intervals, i)
	}
	t.pending, t.bytes = nil, 0
	return nil
}

// wrote is called after each unit, and ends the interval when that is long enough.
func (t *writing) wrote(ctx context.Context) error {
	tooMany := t.waits >= t.most
	switch {
	case t.v.Spool == nil:
		if t.bytes >= t.every {
			return t.flush(ctx, false)
		}
		return nil
	case tooMany:
		// Nobody knows when the tape gets to a mark, so the job has to ask for it.
		return t.flush(ctx, false)
	case t.bytes >= t.every:
		if err := t.mark(); err != nil {
			return err
		}
	}
	return t.collect()
}

// mark ends the interval. It does not wait for the tape.
func (t *writing) mark() error {
	if len(t.pending) == 0 {
		return nil
	}
	if err := t.announce(); err != nil {
		return err
	}
	m, err := t.v.Spool.Mark()
	if err != nil {
		return &pipeline.TapeError{Err: err}
	}
	t.intervals[len(t.intervals)-1].mark = m
	return nil
}

// collect records what the tape has got in the meantime.
func (t *writing) collect() error {
	safe := t.v.Spool.Spool().Safe
	for len(t.intervals) > 0 && t.intervals[0].mark > 0 && t.intervals[0].mark <= safe {
		if err := t.recordNext(false, nil, ""); err != nil {
			return err
		}
	}
	return nil
}

// drain waits until the tape has everything that is in the spool. Meanwhile, it records what gets
// there.
func (t *writing) drain(ctx context.Context) error {
	err := t.v.Spool.Drain(ctx, func() error {
		t.alive(ctx)
		t.show(0)
		return t.collect()
	})
	switch {
	case err == nil, errors.As(err, new(storeError)):
		return err
	case ctx.Err() != nil, errors.Is(err, pipeline.ErrStopped):
		return interrupted{err}
	}
	if _, ok := errors.AsType[*pipeline.TapeError](err); ok {
		return err
	}
	return &pipeline.TapeError{Err: err}
}

// flush brings everything on the tape and records it. all says that the whole list is dealt with.
func (t *writing) flush(ctx context.Context, all bool) error {
	switch {
	case t.v.Spool != nil:
		if err := t.mark(); err != nil { // so the spool keeps them if the drive is gone
			return err
		}
		if err := t.drain(ctx); err != nil {
			return err
		}
		if n := len(t.intervals); n > 0 { // files can have failed since the last mark
			t.intervals[n-1].next, t.intervals[n-1].done = t.place(false)
		}
	case len(t.pending) > 0:
		if err := t.announce(); err != nil {
			return err
		}
		began := time.Now()
		err := t.v.Sync()
		if t.syncing += time.Since(began); err != nil {
			return &pipeline.TapeError{Err: err}
		}
	}
	end := ending("")
	if all && t.fills() {
		end = filled
	} else if all && t.stays {
		end = noSpace
	}
	if err := t.record(all, nil, end); err != nil {
		return err
	}
	t.tell(t.ctx)
	return nil
}

// record stores where everything is that was announced, now that a sync has put it on the tape, and
// takes other entries out of the catalog. After an interruption before that, adopt does it.
func (t *writing) record(all bool, forget []int64, end ending) error {
	if len(t.intervals) == 0 {
		i := interval{}
		i.next, i.done = t.place(false)
		t.intervals = []interval{i}
	}
	for len(t.intervals) > 1 {
		if err := t.recordNext(false, nil, ""); err != nil {
			return err
		}
	}
	if err := t.recordNext(all, forget, end); err != nil {
		return err
	}
	t.show(0)
	return nil
}

// recordNext records the first interval. end is why nothing comes after it on this tape, or "".
func (t *writing) recordNext(all bool, forget []int64, end ending) error {
	i := t.intervals[0]
	if all {
		i.next, i.done = t.place(true)
	}
	if len(i.rows) == 0 {
		i.rows = []row{{}}
	}
	if err := t.ask(); err != nil {
		return err
	}
	for n, r := range i.rows {
		found, err := t.find(r.files)
		if err != nil {
			return err
		}
		if err := t.store(found, r.id, forget, func() {
			if n == len(i.rows)-1 {
				t.arrive(i.next, i.done)
				t.c.End = end
			}
		}); err != nil {
			return err
		}
		forget = nil
	}
	t.intervals = t.intervals[1:]
	return nil
}

// ask asks the volume how much room it has.
func (t *writing) ask() error {
	usage, err := t.v.Usage()
	if errors.Is(err, tape.ErrMedia) {
		return nil // it has got nothing more since the last time
	}
	if err == nil {
		t.usage = usage
	}
	return err
}

// find asks the volume where files are that are on the tape.
func (t *writing) find(files []announced) ([]catalog.Written, error) {
	found := make([]catalog.Written, len(files))
	for n, f := range files {
		at, err := t.v.Stat(f.Name)
		if err != nil {
			return nil, &pipeline.TapeError{Name: f.Name, Err: err}
		}
		found[n] = f.at(at.Position)
	}
	return found, nil
}

func (a *announced) at(p tape.Position) catalog.Written {
	w := a.Written
	w.Partition, w.Block = p.Partition, p.Block
	return w
}

// store records files in one transaction, and forgets others. Their row goes, unless it is 0. also is
// called before the checkpoint is stored.
func (t *writing) store(files []catalog.Written, row int64, forget []int64, also func()) error {
	also()
	if t.c.Session != nil {
		now := time.Now()
		t.c.Session.Synced, t.c.Session.Alive = now, now
	}
	for _, f := range files {
		t.waits--
		if f.Pack != nil {
			t.waits -= len(f.Pack.Members)
		}
	}
	return t.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		tx := catalog.In(ctx, q)
		if err := tx.Forget(forget); err != nil {
			return nil, err
		}
		if row != 0 {
			if err := q.DeleteAnnouncedFiles(ctx, row); err != nil {
				return nil, err
			}
		}
		known, err := stillKnown(ctx, q, files)
		if err != nil || len(known) == 0 {
			return nil, err
		}
		if err := t.recordWritten(tx, known); err != nil {
			return nil, err
		}
		return t.in(ctx, q, func(tx *library.Tx) error { return tx.Written(t.c.Tape, t.usage) })
	})
}

// place returns from where on the next call reads the list if everything up to here is recorded, and
// how much that is. Files that wait for a second try hold it up, because only this call knows them.
func (t *writing) place(all bool) (next int, done job.Amount) {
	switch {
	case all:
		return t.c.Items, t.c.Total
	case len(t.again) > 0:
		return t.again[0].item.n - 1, t.again[0].before
	case t.at != nil && t.at.piece != nil:
		return 0, t.at.upto // the catalog says how many pieces are there
	case t.at != nil:
		return t.at.item.n - 1, t.at.before
	}
	return t.c.Next, t.c.Done
}

// arrive sets that place in the checkpoint.
func (t *writing) arrive(next int, done job.Amount) {
	t.c.Next, t.c.Done = next, done
	// Those of the other items are found once more.
	t.left = slices.DeleteFunc(t.left, func(item itemOnList) bool {
		if item.n > t.c.Next {
			return false
		}
		t.c.Left++
		t.c.leave(item.id)
		return true
	})
}

// settle brings everything that is on its way back into pending, so that the caller can take some of
// it off the tape. With a spool, it waits until the tape has that. If the tape has turned out to be
// shorter than it had said, full has to be true, and the result is the first unit that is not there.
// Call announce afterwards.
func (t *writing) settle(ctx context.Context, full bool) (missing *announced, err error) {
	if t.v.Spool != nil {
		// The volume says only once that something is missing.
		if err = t.drain(ctx); full && errors.Is(err, tape.ErrNoSpace) {
			err = t.drain(ctx)
		}
		if err != nil {
			return nil, err
		}
	}
	var all []announced
	for _, i := range t.intervals {
		for _, r := range i.rows {
			all = append(all, r.files...)
		}
	}
	all = append(all, t.pending...)
	if t.v.Spool != nil {
		for n := range all {
			_, err := t.v.Stat(all[n].Name)
			if errors.Is(err, fs.ErrNotExist) {
				missing, all = &all[n], all[:n]
				break
			}
			if err != nil {
				return nil, &pipeline.TapeError{Name: all[n].Name, Err: err}
			}
		}
	}
	t.stale = t.stale || len(t.intervals) > 0
	t.pending, t.intervals = all, nil
	return missing, nil
}

// leave ends the writing for a pause, or because the context has ended. With a spool, it does not
// wait for that. What has not reached the tape stays announced, and the spool keeps it for the next
// call.
func (t *writing) leave(ctx context.Context) error {
	if t.v.Spool == nil {
		return t.flush(ctx, false)
	}
	if len(t.pending) > 0 {
		if err := t.announce(); err != nil {
			return err
		}
	}
	gone, err := t.v.Spool.Leave(ctx)
	if gone || err != nil {
		return err
	}
	if err := t.ask(); err != nil {
		return err
	}
	for _, i := range t.intervals {
		for n, r := range i.rows {
			there := 0
			for ; there < len(r.files); there++ {
				if _, err := t.v.Stat(r.files[there].Name); errors.Is(err, fs.ErrNotExist) {
					break
				} else if err != nil {
					return &pipeline.TapeError{Name: r.files[there].Name, Err: err}
				}
			}
			found, err := t.find(r.files[:there])
			if err != nil {
				return err
			}
			if there < len(r.files) {
				return t.store(found, 0, nil, func() {}) // the row stays for the others
			}
			if err := t.store(found, r.id, nil, func() {
				if n == len(i.rows)-1 {
					t.arrive(i.next, i.done)
				}
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
