package archiving

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// unverified calls each for everything on the tape of the job that nobody has read back
// yet, in the order of the tape. members are the files of a pack.
func (w *work) unverified(ctx context.Context, each func(u catalog.Unverified, members []catalog.PackedFile) error) error {
	return w.unverifiedPages(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			var members []catalog.PackedFile
			if u.Pack != 0 {
				var err error
				if members, err = w.Catalog.PackMembers(ctx, u.Pack); err != nil {
					return storeError{err}
				}
			}
			if err := each(u, members); err != nil {
				return err
			}
		}
		return nil
	})
}

// filesIn is how many files of the user something on the tape is. members are those of a pack.
func filesIn(members []catalog.PackedFile) int { return max(1, len(members)) }

func (w *work) unverifiedPages(ctx context.Context, each func([]catalog.Unverified) error) error {
	var after catalog.Recorded
	for {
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

// verify reads back everything that nobody has read back yet, also what an earlier job has
// written. The volume was unmounted since, so nothing comes from a buffer.
func (w *work) verify(ctx context.Context) (out job.Outcome, err error) {
	w.run.Progress(job.Amount{}, job.Amount{}) // that of the last step
	var total job.Amount
	err = w.unverifiedPages(ctx, func(page []catalog.Unverified) error {
		for _, u := range page {
			total.Files, total.Bytes = total.Files+1, total.Bytes+u.Size
		}
		return nil
	})
	if err != nil || total.Files == 0 {
		return job.End(), err
	}
	v, out, err := w.mount(ctx, tape.ReadOnly)
	if v == nil {
		return out, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	r := &reading{work: w, v: v, total: total, began: time.Now(), stored: time.Now(), gaps: map[int64]int64{}}
	if r.at, err = worktape.PlacesOf(ctx, v); err != nil {
		return job.Outcome{}, err
	}
	if r.options, err = w.options(ctx, "", 0); err != nil {
		return job.Outcome{}, err
	}
	r.options.Progress = func(p pipeline.Progress) { r.show(r.before + p.Bytes) }
	r.show(r.done.Bytes)
	err = w.unverifiedPages(ctx, func(page []catalog.Unverified) error { return r.page(ctx, page) })
	if err == nil {
		r.itemEnds()
	}
	// Also after an error, so that nothing is read twice. An error of the database is enough.
	if _, storing := errors.AsType[storeError](err); !storing {
		if stored := r.store(); stored != nil {
			return job.Outcome{}, stored
		}
	}
	if errors.Is(err, pipeline.ErrStopped) {
		return job.Pause(), nil
	}
	if err == nil && r.wrong > maxTold {
		err = w.log("%d files on %s were wrong in all.", r.wrong, w.c.Tape)
	}
	if err == nil && r.wrong > 0 {
		return w.wrong(r)
	}
	return job.End(), err
}

// reading is one call of the step verify with a mounted volume.
type reading struct {
	*work
	v       *mounted
	at      *worktape.Places
	options pipeline.Options

	done, total job.Amount
	before      int64   // what was done before the present call of the pipeline
	item        int64   // the one that is being read
	ofItem      []int64 // what was right of it so far, and how much that is
	amount      job.Amount
	right       []int64 // that of the items before it that is not stored yet
	stored      time.Time
	wrong       int
	wrongBytes  int64
	// gaps says from where on a file that is larger than a tape does not count any more,
	// because a piece of it is wrong.
	gaps  map[int64]int64
	began time.Time
}

// page reads some files back.
func (r *reading) page(ctx context.Context, page []catalog.Unverified) error {
	var err error
	for len(page) > 0 && err == nil {
		r.before = r.done.Bytes
		n := 1
		if page[0].Pack != 0 {
			err = r.pack(ctx, page[0])
		} else {
			// Single files that follow each other go through the pipeline together, so that
			// the tape keeps running.
			if n = slices.IndexFunc(page, func(u catalog.Unverified) bool { return u.Pack != 0 }); n < 0 {
				n = len(page)
			}
			err = r.files(ctx, page[:n])
		}
		page = page[n:]
		if err == nil && r.run.PauseRequested() {
			err = pipeline.ErrStopped
		}
	}
	return err
}

// storeEvery is how much reading a crash can cost, besides that of one item or of one piece
// of a large file.
const storeEvery = time.Minute

// itemEnds lets the files of an item count from the next store on, all at once. Otherwise
// half of it could be archived after a cancel, and the other half go to another tape.
func (r *reading) itemEnds() {
	r.right = append(r.right, r.ofItem...)
	r.c.Read.Files, r.c.Read.Bytes = r.c.Read.Files+r.amount.Files, r.c.Read.Bytes+r.amount.Bytes
	r.ofItem, r.amount = nil, job.Amount{}
}

// store says which files are right. It is a transaction, so not one for every item.
func (r *reading) store() error {
	r.stored = time.Now()
	if len(r.right) == 0 {
		return nil
	}
	ids := r.right
	r.right = nil
	return r.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		return nil, catalog.In(ctx, q).Verified(ids, time.Now())
	})
}

// compared notes what came of one file on the tape. files is how many are in it.
func (r *reading) compared(u catalog.Unverified, files int, shownAs string, err error) error {
	r.done.Files, r.done.Bytes = r.done.Files+1, r.done.Bytes+u.Size
	r.show(r.done.Bytes)
	next := u.Item != r.item
	if next {
		r.itemEnds()
		r.item = u.Item
	}
	if (next || u.Part()) && time.Since(r.stored) >= storeEvery {
		if err := r.store(); err != nil {
			return err
		}
	}
	if u.Part() {
		if from, gap := r.gaps[u.File]; err == nil && gap && from < u.PartOffset {
			err = errBefore
		} else if err != nil && !gap {
			r.gaps[u.File] = u.PartOffset
		}
	}
	switch {
	case err == nil && u.Part():
		// Each piece counts at once: the file can go on after it on any tape.
		r.right = append(r.right, u.ID)
		if u.PartOffset+u.Size == u.WholeSize {
			r.c.Read.Files++
			r.c.Read.Bytes += u.Size
		} else {
			r.c.Partly += u.Size
		}
		return nil
	case err == nil:
		r.ofItem = append(r.ofItem, u.ID)
		r.amount.Files, r.amount.Bytes = r.amount.Files+int64(files), r.amount.Bytes+u.Size
		return nil
	}
	if errors.Is(err, pipeline.ErrMismatch) {
		drives.ReadWrong(r.drive) // it notices by itself what cannot be read
	}
	r.Log.Warn("a file on a tape is not what was written", "job", r.run.ID, "tape", r.c.Tape, "block", u.Block, "err", err)
	r.wrongBytes += u.Size
	if r.wrong++; r.wrong > maxTold {
		return nil
	}
	return r.log("“%s” on %s is not what was written, so it does not count as archived and goes on waiting.", shown(shownAs), r.c.Tape)
}

func (r *reading) files(ctx context.Context, files []catalog.Unverified) error {
	var there []catalog.Unverified
	for _, u := range files {
		if _, ok := r.at.Find(u.Recorded, u.Path); ok && (!u.Part() || u.PartSHA256 != nil) {
			there = append(there, u)
		} else if err := r.compared(u, 1, u.Path, errNotThere); err != nil {
			return err
		}
	}
	next := 0
	_, err := r.pipeline(r.drive.Info().Serial).Verify(ctx, r.v, func(yield func(pipeline.Expected) bool) {
		for _, u := range there {
			f, _ := r.at.Find(u.Recorded, u.Path)
			hash := u.SHA256
			if u.Part() {
				hash = *u.PartSHA256
			}
			if !yield(pipeline.Expected{Name: f.Path, Size: u.Size, SHA256: hash}) {
				return
			}
		}
	}, r.options, func(v pipeline.Verified) error {
		u := there[next]
		next++
		return r.compared(u, 1, u.Path, v.Err)
	})
	return err
}

var errNotThere = errors.New("the tape does not have the file")

// pack reads a pack and compares every file in it. One that is wrong is enough for the
// whole pack not to count, because a pack is one file on the tape.
func (r *reading) pack(ctx context.Context, u catalog.Unverified) error {
	members, err := r.Catalog.PackMembers(ctx, u.Pack)
	if err != nil {
		return storeError{err}
	}
	f, ok := r.at.Find(u.Recorded, "")
	if !ok || len(members) == 0 {
		return r.compared(u, len(members), fmt.Sprintf("pack in block %d", u.Block), errNotThere)
	}
	entries := make([]pack.Entry, len(members))
	for i, m := range members {
		entries[i] = pack.Entry{Name: m.Path, Offset: m.Offset, Size: m.Size, SHA256: m.SHA256}
	}
	var wrong error
	wrongAs := f.Path
	err = pack.Read(ctx, r.v, f.Path, entries, nil, func(e pack.Entry, err error) error {
		if err != nil && wrong == nil {
			wrong, wrongAs = err, f.Path+" ("+e.Name+")"
		}
		r.show(r.before + e.Offset + e.Size)
		return nil
	})
	if err != nil {
		return err
	}
	return r.compared(u, len(members), wrongAs, wrong)
}

// show tells the user how far the job is.
func (r *reading) show(bytes int64) {
	r.run.Progress(job.Amount{Bytes: min(max(bytes, r.done.Bytes), r.total.Bytes), Files: r.done.Files}, r.total)
	r.run.Detail("Every new file is read again from the tape")
	if spent := time.Since(r.began); spent >= time.Second && r.done.Bytes > 0 {
		r.run.Measured(int64(float64(r.done.Bytes) / spent.Seconds()))
	}
}
