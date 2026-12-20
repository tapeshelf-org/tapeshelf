package copying

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// errWrong means that the copy does not have what was written to it.
var errWrong = errors.New("the copy is not what was written")

// storeEvery is how much reading a crash can cost, besides that of one file.
const storeEvery = time.Minute

// back is one call of the step verify with a mounted volume.
type back struct {
	*work
	v      *worktape.Mounted
	at     *worktape.Places
	o      pipeline.Options
	right  []int64 // what was read back and is not stored yet
	stored time.Time
	meter  meter
}

// verify reads back everything that nobody has read back yet. The volume was unmounted since, so
// nothing comes from a buffer.
func (w *work) verify(ctx context.Context) (out job.Outcome, err error) {
	var left job.Amount
	err = w.unverified(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			left.Files, left.Bytes = left.Files+1, left.Bytes+u.Size
		}
		return nil
	})
	if err != nil || left.Files == 0 {
		return job.End(), err
	}
	if _, err := w.open(); err != nil {
		return job.Outcome{}, err
	}
	v, out, err := w.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	b := &back{work: w, v: v, stored: time.Now(), meter: meter{run: w.run, what: "Everything on " + w.c.Tape + " is read again and compared", total: left, began: time.Now()}}
	if b.at, err = worktape.PlacesOf(ctx, v); err != nil {
		return job.Outcome{}, err
	}
	if b.o, err = w.options(ctx); err != nil {
		return job.Outcome{}, err
	}
	b.meter.start(job.Amount{})
	b.o.Progress = func(p pipeline.Progress) { b.meter.show(p.Bytes) }
	err = w.unverified(ctx, func(page []catalog.Unverified) error { return b.page(ctx, page) })
	// Also after an error, so that nothing is read twice.
	if stored := b.store(); stored != nil {
		return job.Outcome{}, stored
	}
	if errors.Is(err, pipeline.ErrStopped) {
		return job.Pause(), nil
	}
	return job.End(), err
}

// unverified lists what is on the copy and was not read back, in the order of the tape.
func (w *work) unverified(ctx context.Context, each func([]catalog.Unverified) error) error {
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.Unverified(ctx, w.c.Row, after, atOnce)
		if err != nil {
			return storeError{err}
		}
		if len(page) == 0 {
			return nil
		}
		if err := each(page); err != nil {
			return err
		}
		after = page[len(page)-1].Recorded
	}
}

// page reads some files back. Each of them is compared as a whole with what came from the
// original, also a pack.
func (b *back) page(ctx context.Context, page []catalog.Unverified) error {
	expected := make([]pipeline.Expected, len(page))
	for i, u := range page {
		f, ok := b.at.Find(u.Recorded, u.Path)
		if !ok {
			return fmt.Errorf("%w: nothing is in block %d", errWrong, u.Block)
		}
		read := b.files.named[f.Path]
		if read == nil {
			return errStaged
		}
		expected[i] = pipeline.Expected{Name: f.Path, Size: read.Size, SHA256: read.hash()}
	}
	next := 0
	b.meter.again()
	_, err := b.pipeline(b.drive.Info().Serial).Verify(ctx, b.v, slices.Values(expected), b.o, func(v pipeline.Verified) error {
		u := page[next]
		next++
		if v.Err != nil {
			if errors.Is(v.Err, pipeline.ErrMismatch) {
				drives.ReadWrong(b.drive) // it notices by itself what cannot be read
			}
			return fmt.Errorf("%w: %w", errWrong, v.Err)
		}
		b.right = append(b.right, u.ID)
		b.meter.add(u.Size)
		if time.Since(b.stored) < storeEvery {
			return nil
		}
		return b.store()
	})
	return err
}

// store says which files are right.
func (b *back) store() error {
	b.stored = time.Now()
	if len(b.right) == 0 {
		return nil
	}
	ids := b.right
	b.right = nil
	return b.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Verified(ids, time.Now())
	})
}

// finalize lets the copy describe itself, and lets it count as complete.
func (w *work) finalize(ctx context.Context) (job.Outcome, error) {
	w.run.Progress(job.Amount{}, job.Amount{})
	if !w.c.Closed {
		if out, done, err := w.describe(ctx); !done || err != nil {
			return out, err
		}
	}
	if !w.c.Undescribed {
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
	w.Writer.Backups.StartAfterTape()
	made, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	text := fmt.Sprintf("%s is copy %d of %s now, with everything that is on %s.", made.ID, made.Copy, made.Name, w.r.Tape)
	if made.Condition != library.OK {
		text = fmt.Sprintf("%s was complete, and somebody has marked it as %s since. So it does not count.", made.ID, made.Condition)
	}
	w.run.Detail(text)
	return job.End(), w.log("%s", text)
}

// describe writes /_tapeshelf/ and closes the copy. done is false if the job has to wait.
func (w *work) describe(ctx context.Context) (out job.Outcome, done bool, err error) {
	c, err := w.described(ctx)
	if err != nil {
		return out, false, err
	}
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, false, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	w.run.Detail("Writing the manifest and a copy of the catalog on the tape.")
	if w.c.DescribedFrom.IsZero() {
		w.c.DescribedFrom = time.Now()
		if err := w.save(nil); err != nil {
			return out, false, err
		}
	}
	v.Known.Full = true // nothing is ever added to a copy
	_, err = w.Writer.Write(ctx, v, *v.Known, c)
	switch {
	case errors.Is(err, tape.ErrNoSpace):
		// Everything else is there and was read back, and the catalog knows it.
		w.c.Undescribed = true
		if err := w.log("%s has no room for its manifest, but it has everything that is on %s.", w.c.Tape, w.r.Tape); err != nil {
			return out, false, err
		}
	case err != nil:
		return out, false, w.ofStore(ctx, err)
	}
	usage, err := v.Usage()
	if err != nil {
		return out, false, err
	}
	w.c.Closed = true
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			return errors.Join(tx.Written(w.c.Tape, usage), tx.Fill(w.c.Tape), tx.Complete(w.c.Tape))
		})
	})
	if err != nil {
		w.c.Closed = false
	}
	return out, err == nil, err
}

// ofStore marks an error as one of the data folder, unless it is one of the tape: the copy of the
// catalog needs room there.
func (w *work) ofStore(ctx context.Context, err error) error {
	if _, told := errors.AsType[*fault.Error](err); told || ctx.Err() != nil || worktape.OfTape(err) {
		return err
	}
	return storeError{err}
}

// described returns the collection for the description. It is an error if the catalog does not have
// as much for the copy as for the original: whatever the reason is, such a copy must not count.
func (w *work) described(ctx context.Context) (c ontape.Collection, err error) {
	from, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return c, err
	}
	var original, made catalog.Amount
	err = w.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		tx := catalog.In(ctx, q)
		if original, err = tx.SumToCheck(from.Row); err != nil {
			return err
		}
		if made, err = tx.SumToCheck(w.c.Row); err != nil {
			return err
		}
		all, err := tx.Collections()
		of := of(all, from)
		c = ontape.Collection{ID: of.Slug, Name: of.Name, Kind: of.Kind}
		return err
	})
	switch {
	case err != nil:
		return c, storeError{err}
	case original != made:
		w.Log.ErrorContext(ctx, "a copy has not everything", "job", w.run.ID, "tape", w.c.Tape, "original", original, "copy", made)
		return c, errStaged
	}
	return c, nil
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
		return out, false, failure(err, "Everything on %s was read back, so it counts as a copy. But its description in /_tapeshelf/ is damaged.", w.c.Tape)
	}
	if err != nil {
		return out, false, err
	}
	if w.Previews == nil {
		return out, true, nil
	}
	for _, zip := range slices.Sorted(maps.Keys(previews)) {
		// Without it, the previews only take room here, so an error ends nothing.
		if err := w.Previews.OnTape(ctx, folder.Collection.ID, folder.VolumeUUID, zip, previews[zip]); err != nil {
			w.Log.WarnContext(ctx, "cannot store which previews are on a tape, so they all stay here", "job", w.run.ID, "tape", w.c.Tape, "err", err)
			break
		}
	}
	return out, true, nil
}

// meter tells the user how far a step is.
type meter struct {
	run         *job.Run
	what        string
	done, total job.Amount
	before      int64 // what was done before the present call of the pipeline
	from        int64 // what was done when the step began
	began       time.Time
}

func (m *meter) start(done job.Amount) {
	m.done, m.before, m.from = done, done.Bytes, done.Bytes
	m.show(0)
}

// again is called before the next call of the pipeline.
func (m *meter) again() { m.before = m.done.Bytes }

func (m *meter) add(bytes int64) {
	m.done.Files, m.done.Bytes = m.done.Files+1, m.done.Bytes+bytes
	m.show(m.done.Bytes - m.before)
}

// show gets how much the present call of the pipeline has done.
func (m *meter) show(bytes int64) {
	m.run.Progress(job.Amount{Bytes: min(max(m.before+bytes, m.done.Bytes), m.total.Bytes), Files: m.done.Files}, m.total)
	m.run.Detail(m.what)
	if spent := time.Since(m.began); spent >= time.Second && m.done.Bytes > m.from {
		m.run.Measured(int64(float64(m.done.Bytes-m.from) / spent.Seconds()))
	}
}
