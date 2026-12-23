package checking

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

const (
	// atOnce is how many files of the tape are in memory.
	atOnce = 1000
	// storeEvery is how much reading a crash can cost, besides that of one file.
	storeEvery = time.Minute
	// maxTries is how many files in packs that are close to an unreadable place are tried
	// one by one, until one can be read. A drive can need minutes for each, so a tape that is
	// dead would otherwise keep it for weeks. The others count as unreadable then.
	maxTries = 10
)

var errNotThere = errors.New("the tape does not have the file")

// reading is one call of Step with a mounted volume.
type reading struct {
	*work
	v       tape.Volume
	at      *places
	options pipeline.Options
	before  int64 // what was done before the present call of the pipeline
	stored  time.Time
	tries   int // that have failed one after the other; see maxTries
	began   time.Time
	from    int64 // what was done when it began
}

// mounted reads everything that is left from a tape.
func (w *work) mounted(ctx context.Context, v tape.Volume) (out job.Outcome, done bool, err error) {
	all, err := v.List(ctx)
	if errors.Is(err, tape.ErrMedia) {
		return out, true, w.nothing(ctx)
	}
	if err != nil {
		return out, false, err
	}
	if !w.c.Looked {
		if err := w.unlisted(ctx, v, all); errors.Is(err, pipeline.ErrStopped) {
			return job.Pause(), false, nil
		} else if err != nil {
			return out, false, err
		}
	}
	if w.beside != nil {
		if err := w.beside.Opened(ctx, slices.Clone(all)); err != nil {
			return out, false, err
		}
	}
	s, err := w.Settings(ctx)
	if err != nil {
		return out, false, storeError{err}
	}
	r := &reading{work: w, v: v, at: newPlaces(all, w.c.After), options: pipeline.Configured(s.Writing, "", 0), stored: time.Now(), began: time.Now(), from: w.c.Done.Bytes}
	r.options.Stop = w.run.PauseRequested
	r.options.Progress = func(p pipeline.Progress) { r.show(r.before + p.Bytes) }
	if w.beside != nil {
		r.options.Buffer /= 2
	}
	if w.tune != nil {
		w.tune(&r.options)
	}
	err = r.all(ctx)
	// Also after an error, so that nothing is read twice. An error of the database is enough.
	if _, storing := errors.AsType[storeError](err); !storing {
		if stored := w.save(); stored != nil {
			return out, false, stored
		}
	}
	if errors.Is(err, pipeline.ErrStopped) {
		return job.Pause(), false, nil
	}
	return out, err == nil, err
}

func (r *reading) all(ctx context.Context) error {
	r.show(r.c.Done.Bytes)
	for {
		page, err := r.Catalog.ToCheck(ctx, r.c.Row, r.c.After, atOnce)
		if err != nil {
			return storeError{err}
		}
		if len(page) == 0 {
			break
		}
		if err := r.page(ctx, page); err != nil {
			return err
		}
	}
	if err := r.unknown(r.at.rest()); err != nil {
		return err
	}
	if err := r.description(ctx, r.v); err != nil {
		return err
	}
	r.c.Read = true
	return nil
}

// page reads some files.
func (r *reading) page(ctx context.Context, page []catalog.ToCheck) error {
	for len(page) > 0 {
		r.before = r.c.Done.Bytes
		n := 1
		var err error
		if page[0].Pack != 0 {
			err = r.pack(ctx, r.at.next(page[0]))
		} else {
			// Single files that follow each other go through the pipeline together, so that
			// the tape keeps running.
			if n = slices.IndexFunc(page, func(f catalog.ToCheck) bool { return f.Pack != 0 }); n < 0 {
				n = len(page)
			}
			err = r.files(ctx, page[:n])
		}
		if err != nil {
			return err
		}
		page = page[n:]
		if r.run.PauseRequested() {
			return pipeline.ErrStopped
		}
	}
	return nil
}

func (r *reading) files(ctx context.Context, files []catalog.ToCheck) error {
	entries := make([]entry, len(files))
	for i, f := range files {
		entries[i] = r.at.next(f)
	}
	readable := func(e entry) bool { return e.Verified && e.there && (!e.Part() || e.PartSHA256 != nil) }
	next := 0
	// others passes the files that the pipeline does not get, so that the checkpoint never is
	// ahead of one that was not compared.
	others := func() error {
		for ; next < len(entries) && !readable(entries[next]); next++ {
			if err := r.compared(entries[next], 1, []int64{0}, errNotThere); err != nil {
				return err
			}
		}
		return nil
	}
	if err := others(); err != nil {
		return err
	}
	var to func(pipeline.Expected) (io.Writer, error) // nil means that nobody wants the content
	if r.taker != nil {
		to = func(pipeline.Expected) (io.Writer, error) { return r.taker.To(entries[next].at) }
	}
	_, err := r.pipeline(r.drive.Info().Serial).Read(ctx, r.v, func(yield func(pipeline.Expected) bool) {
		for _, e := range entries {
			if !readable(e) {
				continue
			}
			hash := e.SHA256
			if e.Part() {
				hash = *e.PartSHA256
			}
			if !yield(pipeline.Expected{Name: e.at.Path, Size: e.Size, SHA256: hash}) {
				return
			}
		}
	}, r.options, to, func(v pipeline.Verified) error {
		var unreadable []int64
		if v.Err != nil {
			unreadable = []int64{0}
			r.wrong(v.Err)
		}
		if err := r.taken(entries[next], v.Err); err != nil {
			return err
		}
		if err := r.compared(entries[next], 1, unreadable, v.Err); err != nil {
			return err
		}
		next++
		return others()
	})
	return err
}

// pack reads a pack and compares every file in it.
func (r *reading) pack(ctx context.Context, e entry) error {
	if !e.Verified {
		return r.compared(e, 0, nil, nil)
	}
	members, err := r.Catalog.PackMembers(ctx, e.Pack)
	if err != nil {
		return storeError{err}
	}
	var unreadable []int64
	if !e.there {
		for _, m := range members {
			unreadable = append(unreadable, m.Offset)
		}
		return r.compared(e, len(members), unreadable, errNotThere)
	}
	entries := make([]pack.Entry, len(members))
	for i, m := range members {
		entries[i] = pack.Entry{Name: m.Path, Offset: m.Offset, Size: m.Size, SHA256: m.SHA256}
	}
	if r.taker != nil {
		if right, err := r.takePack(ctx, e, entries); err != nil {
			return err
		} else if right {
			return r.compared(e, len(members), nil, nil)
		}
	}
	var near []pack.Entry
	var why error
	wrong := func(e pack.Entry, err error) {
		unreadable, why = append(unreadable, e.Offset), err
		r.wrong(err)
	}
	err = pack.Read(ctx, r.v, e.at.Path, entries, nil, func(one pack.Entry, err error) error {
		switch {
		case errors.Is(err, tape.ErrMedia):
			near = append(near, one) // perhaps it is only close to what cannot be read
		case err != nil:
			wrong(one, err)
		}
		r.show(r.before + one.Offset + one.Size)
		return nil
	})
	if err != nil {
		return err
	}
	for _, one := range near {
		err := tape.ErrMedia
		if r.tries < maxTries {
			err = pack.ReadOne(ctx, io.Discard, r.v, e.at.Path, one)
			if tape.IsFinal(err) || ctx.Err() != nil {
				return err
			}
			if r.tries++; err == nil {
				r.tries = 0
			}
		}
		if err != nil {
			wrong(one, err)
		}
	}
	if r.taker != nil && len(unreadable) == 0 {
		// Every file in it can be read after all, so the pack may come in one piece now.
		right, err := r.takePack(ctx, e, entries)
		if err == nil && !right {
			err = r.taken(e, errPack)
		}
		if err != nil {
			return err
		}
	}
	return r.compared(e, len(members), unreadable, why)
}

// wrong tells the history of the drive that a file came back with another content. The drive
// notices by itself what cannot be read.
func (r *reading) wrong(err error) {
	if errors.Is(err, pipeline.ErrMismatch) {
		drives.ReadWrong(r.drive)
	}
}

// compared notes what came of one file on the tape, which has some files in it. unreadable is
// as for catalog.Tx.Checked, and why is the last reason.
func (r *reading) compared(e entry, files int, unreadable []int64, why error) error {
	if err := r.unknown(e.unknown, e.names); err != nil {
		return err
	}
	r.c.After = e.Recorded
	if !e.Verified {
		r.c.LeftOut++
		return nil
	}
	if err := r.result(e.ToCheck, files, unreadable); err != nil {
		return err
	}
	if len(unreadable) > 0 {
		r.Log.Warn("a file on a tape is not what was written", "job", r.run.ID, "tape", r.c.Tape, "block", e.Block, "files", len(unreadable), "err", why)
	}
	r.show(r.c.Done.Bytes)
	if time.Since(r.stored) < storeEvery && len(r.found) < atOnce {
		return nil
	}
	r.stored = time.Now()
	return r.save()
}

// result counts a file on the tape, and remembers it if its answer is not the usual one.
func (w *work) result(f catalog.ToCheck, files int, unreadable []int64) error {
	w.c.Done.Files, w.c.Done.Bytes = w.c.Done.Files+int64(files), w.c.Done.Bytes+f.Size
	if len(unreadable) == 0 && !f.Failed {
		return nil
	}
	w.found = append(w.found, finding{f.ID, unreadable})
	if len(unreadable) == 0 {
		return nil
	}
	told := w.c.Unreadable
	w.c.Unreadable += int64(len(unreadable))
	if told >= maxTold {
		return nil
	}
	more := ""
	if w.c.Unreadable >= maxTold {
		more = " The page about the tape has the list of all others."
	}
	if f.Pack != 0 {
		return w.log("%s in the pack in block %d of %s cannot be read, or not as they were written. The whole pack does not count as a copy any more.%s", count(int64(len(unreadable)), "file", "files"), f.Block, w.c.Tape, more)
	}
	return w.log("“%s” on %s cannot be read, or not as it was written.%s", shown(f.Path), w.c.Tape, more)
}

// unknown counts files that are on the tape and not in the catalog.
func (r *reading) unknown(n int64, names []string) error {
	for _, name := range names {
		if r.c.Unknown < maxTold {
			if err := r.log("“%s” is on %s, but the catalog does not know it.", shown(name), r.c.Tape); err != nil {
				return err
			}
		}
		r.c.Unknown, n = r.c.Unknown+1, n-1
	}
	r.c.Unknown += n
	return nil
}

// nothing stores that nothing on the tape can be read.
func (w *work) nothing(ctx context.Context) error {
	for {
		page, err := w.Catalog.ToCheck(ctx, w.c.Row, w.c.After, atOnce)
		if err != nil {
			return storeError{err}
		}
		if len(page) == 0 {
			break
		}
		for _, f := range page {
			w.c.After = f.Recorded
			if !f.Verified {
				w.c.LeftOut++
				continue
			}
			unreadable := []int64{0}
			if f.Pack != 0 {
				members, err := w.Catalog.PackMembers(ctx, f.Pack)
				if err != nil {
					return storeError{err}
				}
				unreadable = unreadable[:0]
				for _, m := range members {
					unreadable = append(unreadable, m.Offset)
				}
			}
			if err := w.result(f, len(unreadable), unreadable); err != nil {
				return err
			}
		}
		if err := w.save(); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	w.previews(ctx, ontape.ZipsRead{Wrong: []int64{0}})
	t, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return storeError{err}
	}
	w.c.Read, w.c.Description, w.c.Unlisted = true, true, w.taker == nil && t.Unlisted
	return w.save()
}

// show tells the user how far the job is.
func (r *reading) show(bytes int64) {
	if !r.tells() {
		return
	}
	done := job.Amount{Bytes: min(max(bytes, r.c.Done.Bytes), r.c.Total.Bytes), Files: r.c.Done.Files}
	r.run.Progress(done, r.c.Total)
	r.run.Detail("Everything on the tape is read and compared")
	if spent := time.Since(r.began); spent >= time.Second && r.c.Done.Bytes > r.from {
		r.run.Measured(int64(float64(r.c.Done.Bytes-r.from) / spent.Seconds()))
	}
}
