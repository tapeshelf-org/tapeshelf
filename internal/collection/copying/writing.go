package copying

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/worktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// format makes a tape of the library out of a blank one.
func (w *work) format(ctx context.Context) (job.Outcome, error) {
	if w.c.UUID != "" {
		return job.End(), nil
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return job.Outcome{}, err
	}
	if w.c.LeftFormatted(in) {
		return w.formatted(ctx)
	}
	// The drive can be another one than the job was planned for.
	from, err := w.Library.Tape(ctx, w.r.Tape)
	if err != nil {
		return job.Outcome{}, err
	}
	if room := w.roomOn(w.drive.Info().Generation); from.Usage.Used() > room {
		return job.Outcome{}, failure(nil, "%s has %s on it, and a tape that this drive writes has room for %s. A copy is always on one tape.", w.r.Tape, size(from.Usage.Used()), size(room))
	}
	in, out, err := w.Blank.Find(ctx, w.run, w.becomes())
	if in == nil {
		return out, err
	}
	if room := w.capacityOf(in); from.Usage.Used() > room {
		return w.onTape().Eject(fmt.Sprintf("The tape has room for %s, and %s has %s on it.", size(room), w.r.Tape, size(from.Usage.Used())), in, w.becomes())
	}
	// The number is stored before it is on a tape, so no other tape ever gets it.
	var begun library.Tape
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) (err error) {
			if begun, err = tx.Begin(w.run.ID, *in); err == nil {
				w.c.Tape, w.c.Cartridge, w.c.Barcode = begun.ID, in.Cartridge, begun.Barcode
			}
			return err
		})
	})
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.Conflict {
		// The catalog counts on this cartridge, although it is blank.
		return w.onTape().Eject(f.Message, in, w.becomes())
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.run.SetTapes(w.r.Tape, begun.ID); err != nil {
		return job.Outcome{}, storeError{err}
	}
	if out, done, err := w.onTape().Format(ctx, w.Blank, in, begun, w.becomes()); !done {
		return out, err
	}
	return w.formatted(ctx)
}

// formatted puts the tape that the job has formatted into the registry.
func (w *work) formatted(ctx context.Context) (out job.Outcome, err error) {
	v, usage, err := w.onTape().Formatted(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	return job.End(), w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.in(ctx, q, func(tx *library.Tx) error {
			made, err := tx.Formatted(w.run.ID, v.Info(), usage)
			w.c.UUID, w.c.Row = made.UUID, made.Row
			return err
		})
	})
}

// mount opens the tape of the copy; see worktape.Job.Mount.
func (w *work) mount(ctx context.Context, mode tape.MountMode) (*worktape.Mounted, job.Outcome, error) {
	v, out, err := w.onTape().Mount(ctx, mode, func() error {
		w.run.Detail(w.c.Beginning())
		now := time.Now()
		w.c.Session = &worktape.Session{Step: w.run.Step(), Boot: w.Boot, Synced: now, Alive: now}
		return w.save(nil)
	})
	if v == nil || len(v.Lost) == 0 {
		return v, out, err
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Forget(v.Lost)
	})
	if err != nil {
		return nil, job.Outcome{}, errors.Join(err, v.Unmount())
	}
	return v, out, nil
}

// options are those of the pipeline.
func (w *work) options(ctx context.Context) (pipeline.Options, error) {
	s, err := w.Settings(ctx)
	if err != nil {
		return pipeline.Options{}, storeError{err}
	}
	o := pipeline.Configured(s.Writing, "", 0)
	o.StageBelow = 0 // it comes from the staging folder already
	o.Stop = w.run.PauseRequested
	if w.tune != nil {
		w.tune(&o)
	}
	return o, nil
}

// writing is one call of the step write with a mounted volume.
type writing struct {
	*work
	v       *worktape.Mounted
	every   int64     // bytes between two syncs
	pending []*staged // on the tape since the last sync
	bytes   int64     // of them
	meter   meter
}

// atOnce is how many files a transaction records, and how many are listed at once. One that is
// too long keeps the rest of the program waiting.
const atOnce = 1000

// errStaged means that the staging folder does not have a file any more as the tape has given it.
// The job reads the original again.
var errStaged = errors.New("the staging folder has something else than what was read")

// write puts everything on the copy that is not there yet.
func (w *work) write(ctx context.Context) (out job.Outcome, err error) {
	whole, err := w.open()
	if err != nil {
		return job.Outcome{}, err
	}
	v, out, err := w.mount(ctx, tape.ReadWrite)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	todo, adopted, err := w.compare(ctx, v)
	if err != nil {
		return job.Outcome{}, err
	}
	if len(w.files.files) < w.c.Files || !whole && len(todo) > 0 {
		return job.Outcome{}, errStaged
	}
	s, err := w.Settings(ctx)
	if err != nil {
		return job.Outcome{}, storeError{err}
	}
	t := &writing{work: w, v: v, every: plan.SyncEvery(v.Known.Usage.Capacity, int64(s.Writing.SyncEveryGB.Value)*1e9)}
	if len(adopted) > 0 {
		t.pending = adopted
		if err := t.record(); err != nil {
			return job.Outcome{}, err
		}
		if err := w.log("%s had reached %s before the interruption. Nothing of that is written again.", count(len(adopted), "file"), w.c.Tape); err != nil {
			return job.Outcome{}, err
		}
	}
	o, err := w.options(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	var left int64
	for _, f := range todo {
		left += f.Size
	}
	t.meter = meter{run: w.run, what: "The files go from the staging folder to " + w.c.Tape, total: job.Amount{Bytes: w.files.bytes, Files: int64(len(w.files.files))}, began: time.Now()}
	t.meter.start(job.Amount{Bytes: w.files.bytes - left, Files: int64(len(w.files.files) - len(todo))})
	o.Progress = func(p pipeline.Progress) { t.meter.show(p.Bytes); t.alive(ctx) }

	next := 0
	_, err = w.pipeline(w.drive.Info().Serial).Write(ctx, v, func(yield func(pipeline.File) bool) {
		for _, f := range todo {
			if !yield(pipeline.File{Name: f.Name, Source: pipeline.Disk{Path: w.files.path(f.File)}}) {
				return
			}
		}
	}, o, func(r pipeline.Result) error {
		f := todo[next]
		next++
		return t.written(f, r)
	})
	switch {
	case errors.Is(err, errStaged):
		if stored := t.sync(); stored != nil {
			return job.Outcome{}, stored
		}
		return job.Outcome{}, err
	case errors.Is(err, pipeline.ErrStopped):
		return job.Pause(), t.sync()
	case err != nil:
		return job.Outcome{}, err
	}
	return job.End(), t.sync()
}

// compare finds out which files of the original are not on the copy yet. adopted are there, but
// the catalog does not know it.
func (w *work) compare(ctx context.Context, v *worktape.Mounted) (todo, adopted []*staged, err error) {
	at, err := worktape.PlacesOf(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	recorded := map[string]bool{}
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.ToCheck(ctx, w.c.Row, after, atOnce)
		if err != nil {
			return nil, nil, storeError{err}
		}
		if len(page) == 0 {
			break
		}
		for _, f := range page {
			after = f.Recorded
			if on, ok := at.Find(f.Recorded, f.Path); ok {
				recorded[on.Path] = true
			}
		}
	}
	there := map[string]tape.File{}
	for _, f := range at.Files {
		there[f.Path] = f
	}
	for _, f := range at.Empty {
		there[f.Path] = f
	}
	removed := false
	for name, f := range there {
		mine := w.files.named[name]
		switch {
		case recorded[name], mine != nil && mine.Size == f.Size:
			continue
		case mine == nil:
			return nil, nil, failure(nil, "%s has files that are not on %s, such as “%s”. Nothing more was written to it. Mark it as lost if it must not become the copy; then the next job takes a blank tape.", w.c.Tape, w.r.Tape, ontape.Original(name))
		}
		if err := v.Remove(name); err != nil {
			return nil, nil, err
		}
		delete(there, name)
		removed = true
	}
	if removed {
		if err := v.Sync(); err != nil {
			return nil, nil, err
		}
	}
	for _, f := range w.files.files {
		if _, ok := there[f.Name]; !ok {
			todo = append(todo, f)
		} else if !recorded[f.Name] {
			adopted = append(adopted, f)
		}
	}
	return todo, adopted, nil
}

// written is called when the pipeline is done with a file.
func (t *writing) written(f *staged, r pipeline.Result) error {
	switch {
	case errors.Is(r.Err, tape.ErrInvalidPath):
		return failure(r.Err, "%s does not take the name “%s”, which is on %s.", t.c.Tape, ontape.Original(f.Name), t.r.Tape)
	case r.Err != nil:
		t.Log.Warn("a file in the staging folder cannot be read", "job", t.run.ID, "err", r.Err)
		return errStaged
	case catalog.SHA256(r.SHA256) != f.hash():
		// It is on the tape already. Nobody has recorded it, so it only has to go.
		if err := t.v.Remove(f.Name); err != nil {
			return err
		}
		return errStaged
	}
	t.pending, t.bytes = append(t.pending, f), t.bytes+f.Size
	t.meter.add(f.Size)
	if t.bytes < t.every {
		return nil
	}
	return t.sync()
}

// alive notes once a minute that the job is at work.
func (w *work) alive(ctx context.Context) {
	s := w.c.Session
	if s == nil || time.Since(s.Alive) < time.Minute {
		return
	}
	s.Alive = time.Now()
	if err := w.save(nil); err != nil {
		// The next transaction that matters says so to the user.
		w.Log.WarnContext(ctx, "a copy job cannot store that it is at work", "job", w.run.ID, "err", err)
	}
}

// sync brings everything that was written to the tape, and records it.
func (t *writing) sync() error {
	if len(t.pending) == 0 {
		return nil
	}
	if err := t.v.Sync(); err != nil {
		return err
	}
	return t.record()
}

// record stores where the pending files are on the tape.
func (t *writing) record() error {
	usage, err := t.v.Usage()
	if err != nil {
		return err
	}
	synced := time.Now()
	for page := range slices.Chunk(t.pending, atOnce) {
		var all []catalog.Written
		for _, f := range page {
			on, err := t.v.Stat(f.Name)
			if err != nil {
				return &pipeline.TapeError{Name: f.Name, Err: err}
			}
			for _, id := range f.IDs {
				all = append(all, catalog.Written{Partition: on.Position.Partition, Block: on.Position.Block, Size: f.Size, CopyOf: id})
			}
		}
		if s := t.c.Session; s != nil {
			s.Synced, s.Alive = synced, synced
		}
		err := t.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
			known := all[:0:0]
			for _, w := range all {
				// A folder was taken out of the collection meanwhile. On the tape, its files are
				// something unknown.
				if _, err := q.GetTapeFile(ctx, w.CopyOf); errors.Is(err, sql.ErrNoRows) {
					continue
				} else if err != nil {
					return nil, err
				}
				known = append(known, w)
			}
			if _, err := catalog.In(ctx, q).RecordWritten(t.c.Row, t.run.ID, time.Now(), known); err != nil {
				return nil, err
			}
			return t.in(ctx, q, func(tx *library.Tx) error { return tx.Written(t.c.Tape, usage) })
		})
		if err != nil {
			return err
		}
	}
	t.pending, t.bytes = nil, 0
	return nil
}
