package relay

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Format makes a tape of the library out of a blank one.
func (w *Work) Format(ctx context.Context) (job.Outcome, error) {
	if w.State.UUID != "" {
		return job.End(), nil
	}
	in, err := tape.Inside(ctx, w.Drive)
	if err != nil {
		return job.Outcome{}, err
	}
	if w.State.LeftFormatted(in) {
		return w.formatted(ctx)
	}
	// The drive can be another one than the job was planned for.
	if why := w.unfit(w.Drive.Info().Generation, nil); why != "" {
		return job.Outcome{}, Failure(nil, "%s", why)
	}
	if room := w.RoomOn(w.Drive.Info().Generation); w.Used > room {
		return job.Outcome{}, Failure(nil, "%s has %s on it, and a tape that this drive writes has room for %s. All of it must go on one tape.", w.all(), words.Size(w.Used), words.Size(room))
	}
	in, out, err := w.Blank.Find(ctx, w.Run, w.next())
	if in == nil {
		return out, err
	}
	if why := w.unfit(0, in); why != "" {
		return w.OnTape().Eject(why, in, w.next())
	}
	if room := w.capacityOf(in); w.Used > room {
		return w.OnTape().Eject(fmt.Sprintf("The tape has room for %s, and %s has %s on it.", words.Size(room), w.all(), words.Size(w.Used)), in, w.next())
	}
	// The number is stored before it is on a tape, so no other tape ever gets it.
	var begun library.Tape
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) (err error) {
			if begun, err = tx.Begin(w.Run.ID, *in); err == nil {
				w.State.Tape, w.State.Cartridge, w.State.Barcode = begun.ID, in.Cartridge, begun.Barcode
			}
			return err
		})
	})
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.Conflict {
		// The catalog counts on this cartridge, although it is blank.
		return w.OnTape().Eject(f.Message, in, w.next())
	}
	if err != nil {
		return job.Outcome{}, err
	}
	if err := w.setTapes(); err != nil {
		return job.Outcome{}, err
	}
	if out, done, err := w.OnTape().Format(ctx, w.Blank, in, begun, w.next()); !done {
		return out, err
	}
	return w.formatted(ctx)
}

// formatted puts the tape that the job has formatted into the registry.
func (w *Work) formatted(ctx context.Context) (out job.Outcome, err error) {
	v, usage, err := w.OnTape().Formatted(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	return job.End(), w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return w.In(ctx, q, func(tx *library.Tx) error {
			made, err := tx.Formatted(w.Run.ID, v.Info(), usage)
			w.State.UUID, w.State.Row, w.State.CutOff = made.UUID, made.Row, nil
			return err
		})
	})
}

// mount opens the new tape; see worktape.Job.Mount. fills is for a step that writes the files, or nil.
func (w *Work) mount(ctx context.Context, mode tape.MountMode, fills *tape.SpoolOptions) (*worktape.Mounted, job.Outcome, error) {
	j := w.OnTape()
	j.Fills = fills
	v, out, err := j.Mount(ctx, mode, func() error {
		w.Run.Detail(w.State.Beginning())
		now := time.Now()
		w.State.Session = &worktape.Session{Step: w.Run.Step(), Boot: tape.BootOf(w.Run.Drive(), w.Boot), Synced: now, Alive: now}
		return w.Save(nil)
	})
	if v == nil || len(v.Lost) == 0 {
		return v, out, err
	}
	err = w.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Forget(v.Lost)
	})
	if err != nil {
		return nil, job.Outcome{}, v.End(ctx, err)
	}
	return v, out, nil
}

// Options are those of the pipeline.
func (w *Work) Options(ctx context.Context) (pipeline.Options, error) {
	s, err := w.Settings(ctx)
	if err != nil {
		return pipeline.Options{}, StoreError{err}
	}
	o := pipeline.Configured(s.Writing, "", 0)
	o.StageBelow = 0 // it comes from the staging folder already
	o.Stop = w.Run.PauseRequested
	if w.Tune != nil {
		w.Tune(&o)
	}
	return o, nil
}

// writing is one call of the step write with a mounted volume.
type writing struct {
	*Work
	v       *worktape.Mounted
	every   int64   // bytes between two syncs
	pending []*File // written since the last sync, or mark
	bytes   int64   // of them
	batches []batch // with a spool
	meter   *Meter
	flow    pipeline.Meter // what Flows is told next
	// last is the function of the batch that leave makes. It may be nil.
	last func() (undo func())
}

// atOnce is how many files a transaction records, and how many are listed at once. One that is
// too long keeps the rest of the program waiting.
const atOnce = 1000

// ErrFolder means that the staging folder does not have a file any more as the tape has given it.
// The job has to fill it again.
var ErrFolder = errors.New("the staging folder has something else than what was read")

// Write puts everything on the new tape that is not there yet.
func (w *Work) Write(ctx context.Context) (out job.Outcome, err error) {
	whole, err := w.Open()
	if err != nil {
		return job.Outcome{}, err
	}
	s, err := w.Settings(ctx)
	if err != nil {
		return job.Outcome{}, StoreError{err}
	}
	left, err := w.remaining(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	v, out, err := w.mount(ctx, tape.ReadWrite, worktape.SpoolOptions(s.Writing, left))
	if v == nil {
		return out, err
	}
	defer func() { err = v.End(ctx, err) }()
	if (w.Adds || w.Joins != nil) && !w.State.Named {
		if !whole {
			return job.Outcome{}, ErrFolder // nothing of the folder is on the tape yet
		}
		if w.Joins != nil {
			// What is left of a way that has ended early comes again, and must not keep a name in use.
			if _, _, err := w.there(ctx, v, func(string) (int64, bool) { return 0, false }); err != nil {
				return job.Outcome{}, err
			}
		}
		if err := w.nameFolder(ctx, v); err != nil {
			return job.Outcome{}, err
		}
		w.State.Named, w.State.Files = true, min(w.State.Files, len(w.Files.Files))
		if err := w.Save(nil); err != nil {
			return job.Outcome{}, err
		}
	}
	todo, adopted, err := w.compare(ctx, v)
	if err != nil {
		return job.Outcome{}, err
	}
	if len(w.Files.Files) < w.State.Files || !whole && len(todo) > 0 {
		return job.Outcome{}, ErrFolder
	}
	t := &writing{Work: w, v: v, every: plan.SyncEvery(v.Known.Usage.Capacity, int64(s.Writing.SyncEveryGB.Value)*1e9)}
	if len(adopted) > 0 {
		if err := t.record(adopted, nil); err != nil {
			return job.Outcome{}, err
		}
		if err := w.Tell("%s had reached %s before the interruption. Nothing of that is written again.", words.Count(len(adopted), "file"), w.State.Tape); err != nil {
			return job.Outcome{}, err
		}
	}
	o, err := w.Options(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if v.Spool != nil {
		o = v.Spool.Options(o)
	}
	left = 0
	for _, f := range todo {
		left += f.Size
	}
	t.meter = NewMeter(w.Run, "The files go from the staging folder to "+w.State.Tape, job.Amount{Bytes: w.Files.Bytes, Files: int64(len(w.Files.Files))})
	t.meter.spool = v.Spool
	t.meter.Start(job.Amount{Bytes: w.Files.Bytes - left, Files: int64(len(w.Files.Files) - len(todo))})
	var moved atomic.Int64
	o.Progress = func(p pipeline.Progress) { moved.Store(p.Bytes); t.meter.Moved(p); t.alive(ctx) }
	o.Slowest, o.DriveMemory, o.Meter = v.Known.Generation.Slowest(), v.Known.Generation.Memory(), &t.flow
	defer t.tell(ctx) // also after an error

	next := 0
	err = t.fill(ctx, &moved, func(ctx context.Context) error {
		_, err := w.Pipeline(w.Drive.Info().Serial).Write(ctx, v, func(yield func(pipeline.File) bool) {
			for _, f := range todo {
				if !yield(pipeline.File{Name: f.Name, Source: pipeline.Disk{Path: w.Files.path(f.File)}, From: w.StagingDir}) {
					return
				}
			}
		}, o, func(r pipeline.Result) error {
			f := todo[next]
			next++
			return t.written(ctx, f, r)
		})
		return err
	})
	if err == nil {
		err = t.flush(ctx)
	}
	end := t.sync
	if v.Spool != nil {
		end = func() error { return t.leave(ctx) }
	}
	switch {
	case errors.Is(err, ErrFolder):
		if stored := end(); stored != nil {
			return job.Outcome{}, stored
		}
		return job.Outcome{}, err
	case errors.Is(err, pipeline.ErrStopped):
		return job.Pause(), end()
	case ctx.Err() != nil && v.Spool != nil:
		return job.Outcome{}, errors.Join(err, end())
	case err != nil:
		return job.Outcome{}, err
	}
	return job.End(), nil
}

// remaining is how much of the folder is not on the new tape, as far as the library knows.
func (w *Work) remaining(ctx context.Context) (int64, error) {
	if w.Adds || w.Joins != nil {
		return w.Files.Bytes, nil // it has other files too
	}
	known, err := w.Library.Tape(ctx, w.State.Tape)
	if err != nil {
		return 0, StoreError{err}
	}
	return max(0, w.Files.Bytes-(known.Usage.Capacity-known.Usage.Free)), nil
}

// compare finds out which files of the folder are not on the tape yet. adopted are there, but
// the catalog does not know it.
func (w *Work) compare(ctx context.Context, v *worktape.Mounted) (todo, adopted []*File, err error) {
	there, recorded, err := w.there(ctx, v, func(name string) (int64, bool) {
		f := w.Files.named[name]
		if f == nil {
			return 0, false
		}
		if name == w.State.Wrong {
			return -1, true
		}
		return f.Size, true
	})
	if err != nil {
		return nil, nil, err
	}
	if w.State.Wrong != "" {
		w.State.Wrong = ""
		if err := w.Save(nil); err != nil {
			return nil, nil, err
		}
	}
	for _, f := range w.Files.Files {
		if _, ok := there[f.Name]; !ok {
			todo = append(todo, f)
		} else if recorded[f.Name] == 0 {
			adopted = append(adopted, f)
		}
	}
	return todo, adopted, nil
}

// there lists what is on the new tape, and how often the catalog has each of it. expected returns the
// size of a file that belongs there. One that is not whole is removed.
func (w *Work) there(ctx context.Context, v *worktape.Mounted, expected func(name string) (size int64, ok bool)) (there map[string]tape.File, recorded map[string]int, err error) {
	at, err := worktape.PlacesOf(ctx, v)
	if err != nil {
		return nil, nil, err
	}
	recorded = map[string]int{}
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.ToCheck(ctx, w.State.Row, after, atOnce)
		if err != nil {
			return nil, nil, StoreError{err}
		}
		if len(page) == 0 {
			break
		}
		for _, f := range page {
			after = f.Recorded
			if on, ok := at.Find(f.Recorded, f.Path); ok {
				recorded[on.Path]++
			}
		}
	}
	there = map[string]tape.File{}
	for _, f := range at.Files {
		there[f.Path] = f
	}
	for _, f := range at.Empty {
		there[f.Path] = f
	}
	var remove, others []string
	for name, f := range there {
		size, mine := expected(name)
		switch {
		case recorded[name] > 0, mine && size == f.Size, !mine && w.Adds:
			// A tape that counted before can have files that nobody knows.
		case mine:
			remove = append(remove, name)
		default:
			others = append(others, name)
		}
	}
	left, err := w.left(ctx, others)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range others {
		if !left[name] {
			return nil, nil, Failure(nil, "%s has files that are not on %s, such as “%s”. Nothing more was written to it. Mark it as lost if it must not become %s; then the next job takes a blank tape.", w.State.Tape, w.From, ontape.Original(name), w.Becomes)
		}
		w.Log.WarnContext(ctx, "a file that was written before an interruption is removed, because the catalog does not know it", "job", w.Run.ID, "tape", w.State.Tape)
		remove = append(remove, name)
	}
	for _, name := range remove {
		if err := v.Remove(name); err != nil {
			return nil, nil, err
		}
		delete(there, name)
	}
	if len(remove) > 0 {
		if err := v.Sync(); err != nil {
			return nil, nil, err
		}
	}
	return there, recorded, nil
}

// written is called when the pipeline is done with a file.
func (t *writing) written(ctx context.Context, f *File, r pipeline.Result) error {
	switch {
	case errors.Is(r.Err, tape.ErrInvalidPath):
		return Failure(r.Err, "%s does not take the name “%s”, which is on %s.", t.State.Tape, ontape.Original(f.Name), t.From)
	case r.Err != nil:
		t.Log.Warn("a file in the staging folder cannot be read", "job", t.Run.ID, "err", r.Err)
		return ErrFolder
	case catalog.SHA256(r.SHA256) != f.hash() && t.v.Spool != nil:
		// The tape would have to get the whole spool before the file can go, so the next call
		// removes it.
		t.State.Wrong = f.Name
		return errors.Join(t.Save(nil), ErrFolder)
	case catalog.SHA256(r.SHA256) != f.hash():
		// It is on the tape already. Nobody has recorded it, so it only has to go.
		if err := t.v.Remove(f.Name); err != nil {
			return err
		}
		return ErrFolder
	}
	t.pending, t.bytes = append(t.pending, f), t.bytes+f.Size
	t.meter.Add(f.Size)
	if t.v.Spool != nil {
		if t.bytes >= t.every {
			if err := t.mark(nil); err != nil {
				return err
			}
		}
		return t.collect()
	}
	if t.bytes < t.every {
		return nil
	}
	if err := t.sync(); err != nil {
		return err
	}
	t.tell(ctx)
	return nil
}

// tell hands over how steadily the staging folder was read since the last time. With a spool, the tape
// has waited for nothing, so that is no matter.
func (t *writing) tell(ctx context.Context) {
	if flows := t.flow.Take(); t.Flows != nil && t.v.Spool == nil {
		t.Flows.Keep(ctx, t.Run.ID, buffer.Tape{Generation: t.v.Known.Generation, Capacity: t.v.Known.Usage.Capacity}, flows)
	}
}

// alive notes once a minute that the job is at work.
func (w *Work) alive(ctx context.Context) {
	s := w.State.Session
	if s == nil || time.Since(s.Alive) < time.Minute {
		return
	}
	s.Alive = time.Now()
	if err := w.Save(nil); err != nil {
		// The next transaction that matters says so to the user.
		w.Log.WarnContext(ctx, "a job cannot store that it is at work", "job", w.Run.ID, "err", err)
	}
}

// flush brings everything that was written to the tape, and records it. With a spool, a pause can end
// that with pipeline.ErrStopped.
func (t *writing) flush(ctx context.Context) error {
	if t.v.Spool == nil {
		return t.sync()
	}
	if err := t.mark(nil); err != nil {
		return err
	}
	return t.drain(ctx, func() error { t.alive(ctx); t.meter.Again(); t.meter.Show(0); return t.collect() })
}

// sync is flush for a drive without a spool.
func (t *writing) sync() error {
	if len(t.pending) == 0 {
		return nil
	}
	if err := t.v.Sync(); err != nil {
		return err
	}
	if err := t.record(t.pending, nil); err != nil {
		return err
	}
	t.pending, t.bytes = nil, 0
	return nil
}

// changed stores that something was written to the tape. also may be nil.
func (w *Work) changed(tx *library.Tx, usage tape.Usage, also func() error) error {
	f := func() error {
		if also != nil {
			if err := also(); err != nil {
				return err
			}
		}
		return tx.Written(w.State.Tape, usage)
	}
	if w.Adds {
		return tx.Reopened(w.State.Tape, f)
	}
	return f()
}

// record stores where files are that are on the tape. last changes the checkpoint for the last
// transaction of that, and may be nil. undo is called if that fails.
func (t *writing) record(files []*File, last func() (undo func())) error {
	if len(files) == 0 {
		return nil
	}
	usage, err := t.v.Usage()
	if err != nil {
		return err
	}
	synced := time.Now()
	left := len(files)
	for page := range slices.Chunk(files, atOnce) {
		var all []catalog.Written
		for _, f := range page {
			on, err := t.v.Stat(f.Name)
			if err != nil {
				return &pipeline.TapeError{Name: f.Name, Err: err}
			}
			for _, id := range f.IDs {
				all = append(all, catalog.Written{Partition: on.Position.Partition, Block: on.Position.Block, Size: f.Size, CopyOf: id, Repacked: f.Pack})
			}
		}
		if s := t.State.Session; s != nil {
			s.Synced, s.Alive = synced, synced
		}
		undo := func() {}
		if left -= len(page); left == 0 && last != nil {
			undo = last()
		}
		err := t.Save(func(ctx context.Context, q *gen.Queries) (func(), error) {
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
			return t.In(ctx, q, func(tx *library.Tx) error {
				return t.changed(tx, usage, func() error {
					_, err := catalog.In(ctx, q).RecordWritten(t.State.Row, t.Run.ID, time.Now(), known)
					return err
				})
			})
		})
		if err != nil {
			undo()
			return err
		}
	}
	return nil
}
