package relay

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// errWrong means that the new tape does not have what was written to it.
var errWrong = errors.New("the tape does not have what was written")

// storeEvery is how much reading a crash can cost, besides that of one file.
const storeEvery = time.Minute

// back is one call of the step verify with a mounted volume.
type back struct {
	*Work
	v      *worktape.Mounted
	at     *worktape.Places
	o      pipeline.Options
	right  []int64 // what was read back and is not stored yet
	stored time.Time
	meter  *Meter
}

// Verify reads back everything that nobody has read back yet. The volume was unmounted since, so
// nothing comes from a buffer.
func (w *Work) Verify(ctx context.Context) (out job.Outcome, err error) {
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
	if _, err := w.Open(); err != nil {
		return job.Outcome{}, err
	}
	v, out, err := w.mount(ctx, tape.ReadOnly, nil)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	b := &back{Work: w, v: v, stored: time.Now(), meter: NewMeter(w.Run, "Everything on "+w.State.Tape+" is read again and compared", left)}
	if b.at, err = worktape.PlacesOf(ctx, v); err != nil {
		return job.Outcome{}, err
	}
	if b.o, err = w.Options(ctx); err != nil {
		return job.Outcome{}, err
	}
	b.meter.Start(job.Amount{})
	b.o.Progress = func(p pipeline.Progress) { b.meter.Show(p.Bytes) }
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

// unverified lists what is on the new tape and was not read back, in the order of the tape.
func (w *Work) unverified(ctx context.Context, each func([]catalog.Unverified) error) error {
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.Unverified(ctx, w.State.Row, after, atOnce)
		if err != nil {
			return StoreError{err}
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

// page reads some files back. Each of them is compared as a whole with what is in the
// folder, also a pack. What the folder does not have, because it came straight from the old tape, is
// compared with the catalog.
func (b *back) page(ctx context.Context, page []catalog.Unverified) error {
	var expected []pipeline.Expected
	first := 0 // of those in expected
	for i, u := range page {
		f, ok := b.at.Find(u.Recorded, u.Path)
		if !ok {
			return fmt.Errorf("%w: nothing is in block %d", errWrong, u.Block)
		}
		one := pipeline.Expected{Name: f.Path, Size: u.Size, SHA256: u.SHA256}
		switch read := b.Files.named[f.Path]; {
		case read != nil:
			one.Size, one.SHA256 = read.Size, read.hash()
		case !b.State.Direct:
			return ErrFolder
		case u.Pack != 0:
			// The catalog has no hash for a pack, but one for each file in it.
			if err := b.files(ctx, page[first:i], expected); err != nil {
				return err
			}
			if err := b.pack(ctx, u, f.Path); err != nil {
				return err
			}
			expected, first = nil, i+1
			continue
		case u.Part() && u.PartSHA256 != nil:
			one.SHA256 = *u.PartSHA256
		}
		expected = append(expected, one)
	}
	return b.files(ctx, page[first:], expected)
}

// pack reads a pack back and compares every file in it.
func (b *back) pack(ctx context.Context, u catalog.Unverified, name string) error {
	if b.Run.PauseRequested() {
		return pipeline.ErrStopped
	}
	members, err := b.Catalog.PackMembers(ctx, u.Pack)
	if err != nil {
		return StoreError{err}
	}
	entries := make([]pack.Entry, len(members))
	for i, m := range members {
		entries[i] = pack.Entry{Name: m.Path, Offset: m.Offset, Size: m.Size, SHA256: m.SHA256}
	}
	b.meter.Again()
	err = pack.Read(ctx, b.v, name, entries, nil, func(e pack.Entry, err error) error {
		if err != nil {
			return b.wrong(err)
		}
		b.meter.Show(e.Offset + e.Size)
		return nil
	})
	if err != nil {
		return err
	}
	return b.isRight(u)
}

// wrong is for a file that did not come back as it was written.
func (b *back) wrong(err error) error {
	if errors.Is(err, pipeline.ErrMismatch) {
		drives.ReadWrong(b.Drive) // it notices by itself what cannot be read
	}
	return fmt.Errorf("%w: %w", errWrong, err)
}

func (b *back) isRight(u catalog.Unverified) error {
	b.right = append(b.right, u.ID)
	b.meter.Add(u.Size)
	if time.Since(b.stored) < storeEvery {
		return nil
	}
	return b.store()
}

// files reads files that follow each other.
func (b *back) files(ctx context.Context, page []catalog.Unverified, expected []pipeline.Expected) error {
	if len(page) == 0 {
		return nil
	}
	next := 0
	b.meter.Again()
	_, err := b.Pipeline(b.Drive.Info().Serial).Verify(ctx, b.v, slices.Values(expected), b.o, func(v pipeline.Verified) error {
		u := page[next]
		next++
		if v.Err != nil {
			return b.wrong(v.Err)
		}
		return b.isRight(u)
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
	return b.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Verified(ids, time.Now())
	})
}

// Finalize lets the tape describe itself, and lets it count as complete. is says what it is then.
func (w *Work) Finalize(ctx context.Context, is func(library.Tape) string) (job.Outcome, error) {
	w.Run.Progress(job.Amount{}, job.Amount{})
	if !w.State.Closed {
		if out, done, err := w.describe(ctx); !done || err != nil {
			return out, err
		}
	}
	// A power cut in the last unmount can have taken the end of the tape.
	if why, err := w.WithoutEnd(ctx, w.State); err != nil {
		return job.Outcome{}, StoreError{err}
	} else if why != "" {
		return job.Outcome{}, tape.ErrNoEnd
	}
	if !w.State.Undescribed {
		why, err := w.Unusable(ctx, w.State, w.Drive.Info())
		if err != nil {
			return job.Outcome{}, StoreError{err}
		}
		if why != "" {
			if err := w.Tell("%s, so its description was not read back.", why); err != nil {
				return job.Outcome{}, err
			}
		} else if out, done, err := w.checkDescription(ctx); !done || err != nil {
			return out, err
		}
	}
	w.Writer.Backups.StartAfterTape()
	made, err := w.Library.Tape(ctx, w.State.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	text := is(made)
	if !made.InUse() {
		text = fmt.Sprintf("%s was complete, and somebody has marked it as %s since. So it does not count.", made.ID, made.Condition)
	}
	w.Run.Detail(text)
	return job.End(), w.Tell("%s", text)
}

// Finished says whether a copy of the catalog on a volume, in which this is what a job has stored in its
// last step, was made by describe. Everything that has to be on the tape was there then, and was read back.
func (s *State) Finished(volume string) bool {
	return volume != "" && s.UUID == volume && !s.DescribedFrom.IsZero() && !s.Undescribed
}

// describe writes /_tapeshelf/ and closes the tape. done is false if the job has to wait.
func (w *Work) describe(ctx context.Context) (out job.Outcome, done bool, err error) {
	c, err := w.described(ctx)
	if err != nil {
		return out, false, err
	}
	v, out, err := w.mount(ctx, tape.ReadWrite, nil)
	if v == nil {
		return out, false, err
	}
	defer func() { err = v.End(ctx, err) }()
	w.Run.Detail("Writing the manifest and a copy of the catalog on the tape.")
	if w.State.DescribedFrom.IsZero() {
		w.State.DescribedFrom = time.Now()
		if err := w.Save(nil); err != nil {
			return out, false, err
		}
	}
	var info ontape.Info
	if v.Known.Full = w.Joins == nil || !w.Joins.Open; w.Joins != nil {
		info, err = w.Writer.WriteMoved(ctx, v, *v.Known, c, w.Joins.Manifests)
	} else {
		info, err = w.Writer.Write(ctx, v, *v.Known, c)
	}
	switch {
	case errors.Is(err, tape.ErrNoSpace):
		// Everything else is there and was read back, and the catalog knows it.
		w.State.Undescribed = true
		if err := w.Tell("%s has no room for its manifest, but it has everything that came from %s.", w.State.Tape, w.all()); err != nil {
			return out, false, err
		}
	case err != nil:
		return out, false, w.ofStore(ctx, err)
	}
	usage, err := v.Usage()
	if err != nil {
		return out, false, err
	}
	w.State.Closed = true
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			if err := w.changed(tx, usage, nil); err != nil {
				return err
			}
			if !w.State.Undescribed {
				if err := tx.Describes(w.State.Tape, info.OwnBytes()); err != nil {
					return err
				}
			}
			if v.Known.Full {
				if err := tx.Fill(w.State.Tape); err != nil {
					return err
				}
			}
			return errors.Join(w.Complete(ctx, q, tx), tx.Complete(w.State.Tape))
		})
	})
	if err != nil {
		w.State.Closed = false
	}
	return out, err == nil, err
}

// ofStore marks an error as one of the data folder, unless it is one of the tape: the copy of the
// catalog needs room there.
func (w *Work) ofStore(ctx context.Context, err error) error {
	if _, told := errors.AsType[*fault.Error](err); told || ctx.Err() != nil || worktape.OfTape(err) {
		return err
	}
	return StoreError{err}
}

// described returns the collection for the description. It is an error if the tape has not everything.
func (w *Work) described(ctx context.Context) (c ontape.Collection, err error) {
	made, err := w.Library.Tape(ctx, w.State.Tape)
	if err != nil {
		return c, err
	}
	err = w.Store.ReadTx(ctx, func(q *gen.Queries) error {
		if err := w.Whole(ctx, q); err != nil {
			return err
		}
		all, err := catalog.In(ctx, q).Collections()
		of := CollectionOf(all, made)
		c = ontape.Collection{ID: of.Slug, Name: of.Name, Kind: of.Kind}
		return err
	})
	if err != nil && !errors.Is(err, ErrFolder) {
		err = StoreError{err}
	}
	return c, err
}

// CollectionOf returns the collection of a tape.
func CollectionOf(all []catalog.Collection, t library.Tape) catalog.Collection {
	i := slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == t.Collection })
	if i < 0 {
		return catalog.Collection{Slug: t.Collection, Name: t.Collection}
	}
	return all[i]
}

// checkDescription reads the description back.
func (w *Work) checkDescription(ctx context.Context) (out job.Outcome, done bool, err error) {
	v, out, err := w.mount(ctx, tape.ReadOnly, nil)
	if v == nil {
		return out, false, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	var previews map[int64][]catalog.SHA256
	folder, err := ontape.Open(ctx, v)
	if err == nil {
		previews, err = folder.CheckNew(ctx, w.State.DescribedFrom)
	}
	if errors.Is(err, ontape.ErrDamaged) || errors.Is(err, ontape.ErrNone) {
		return out, false, Failure(err, "Everything on %s was read back, so it counts. But its description in /_tapeshelf/ is damaged.", w.State.Tape)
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
			w.Log.WarnContext(ctx, "cannot store which previews are on a tape, so they all stay here", "job", w.Run.ID, "tape", w.State.Tape, "err", err)
			break
		}
	}
	return out, true, nil
}

// Meter tells the user how far a step is.
type Meter struct {
	run         *job.Run
	what        string
	done, total job.Amount
	before      int64 // what was done before the present call of the pipeline
	from        int64 // what was done when the step began
	began       time.Time
	spool       *worktape.Spool // of the drive that writes, or nil
}

// NewMeter returns one for a step that does what, with this much in all.
func NewMeter(run *job.Run, what string, total job.Amount) *Meter {
	return &Meter{run: run, what: what, total: total, began: time.Now()}
}

// Start is called once, with what was done before.
func (m *Meter) Start(done job.Amount) {
	m.done, m.before, m.from = done, done.Bytes, done.Bytes
	if m.spool != nil {
		m.spool.From(done)
	}
	m.Show(0)
}

// At says what is done in all. bytes is how much the present call of the pipeline has done of it.
func (m *Meter) At(done job.Amount, bytes int64) {
	m.done, m.before = done, done.Bytes-bytes
	m.handed()
}

func (m *Meter) handed() {
	if m.spool != nil {
		m.spool.Handed(m.done)
	}
}

// Again is called before the next call of the pipeline.
func (m *Meter) Again() { m.before = m.done.Bytes }

// Add counts a file.
func (m *Meter) Add(bytes int64) { m.Got(job.Amount{Files: 1, Bytes: bytes}) }

// Got counts several files.
func (m *Meter) Got(some job.Amount) {
	m.done.Files, m.done.Bytes = m.done.Files+some.Files, m.done.Bytes+some.Bytes
	m.handed()
	m.Show(m.done.Bytes - m.before)
}

// Moved is Show for a pipeline that writes. The files come from the staging folder or from a tape, for
// which a long wait is no news.
func (m *Meter) Moved(p pipeline.Progress) {
	p.Quiet = time.Time{}
	if m.spool != nil {
		m.spool.Seen(p)
	} else {
		worktape.Buffered(m.run, p, max(m.done.Bytes, m.before+p.Bytes))
	}
	m.Show(p.Bytes)
}

// Show gets how much the present call of the pipeline has done.
func (m *Meter) Show(bytes int64) {
	done, more := m.done, max(0, m.before+bytes-m.done.Bytes)
	if m.spool != nil {
		if done, more = m.spool.Gotten(done, more); done.Bytes == m.from {
			m.began = time.Now() // the tape has not started
		}
	}
	m.run.Progress(job.Amount{Bytes: min(done.Bytes+more, m.total.Bytes), Files: done.Files}, m.total)
	m.run.Detail(m.what)
	if spent := time.Since(m.began); spent >= time.Second && done.Bytes > m.from {
		m.run.Measured(int64(float64(done.Bytes-m.from) / spent.Seconds()))
	}
}
