package rebuilding

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/relay"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

const (
	// retryEvery and retryFor are those of a write job; see archiving/source.go.
	retryEvery = 15 * time.Minute
	retryFor   = 6 * time.Hour
	// checkAgain is for how long a share counts as there after it was.
	checkAgain = 10 * time.Second
)

// nas reads what is missing from the NAS. The catalog knows where the last scan has seen the same
// content, and the hash says whether it is still that.
func (w *work) nas(ctx context.Context, old library.Tape) (out job.Outcome, done bool, err error) {
	n := &nasReader{collector: collector{work: w, old: old}}
	if w.c.Move != nil {
		n.from = &w.c.Move.now().from().FromNAS
	}
	sum, err := w.Catalog.SumMissing(ctx, old.Row, catalog.MissingWanted)
	if err != nil {
		return out, false, relay.OfStore(err)
	}
	if sum.Files == 0 || w.c.NoNAS {
		return out, true, nil
	}
	n.total = sum.Files
	if err := n.begin(ctx, "What is still missing is read from the NAS"); err != nil {
		return out, false, err
	}
	for {
		page, last, err := n.next(ctx, w.c.At)
		if err != nil {
			return out, false, err
		}
		if last == w.c.At {
			return out, true, n.store(ctx)
		}
		for _, m := range page {
			if w.Run.PauseRequested() {
				return job.Pause(), false, n.store(ctx)
			}
			for _, file := range m.NAS {
				err := n.keep(m, func(to io.Writer) (time.Time, error) {
					r, err := w.pour(ctx, pipeline.Disk{Path: path.Join(w.k.c.StorageDir, file), Offset: m.PartOffset, Length: m.PartSize}, to, w.Run.PauseRequested)
					return r.Source.ModTime, errors.Join(err, r.Err)
				})
				if err == nil {
					n.inRow = 0
					if err := w.Run.Solved(); err != nil {
						return out, false, relay.OfStore(err)
					}
					break
				}
				why, err := n.came(ctx, file, err)
				if errors.Is(err, pipeline.ErrStopped) {
					return job.Pause(), false, n.store(ctx)
				}
				if err != nil {
					return out, false, errors.Join(err, n.store(ctx))
				}
				if why.text != "" {
					return w.unreachable(why, n.total), false, n.store(ctx)
				}
			}
		}
		w.c.At = last
		if err := n.store(ctx); err != nil {
			return out, false, err
		}
	}
}

// nasReader reads missing files from the NAS.
type nasReader struct {
	collector
	total   int64
	checked time.Time // when the share was there the last time
	told    int
}

// gone says why nothing can be read that is in a folder.
type gone struct{ folder, text string }

// came finds out why a file could not be taken. An error ends the job, and a text in gone means that
// it is not about this file.
func (n *nasReader) came(ctx context.Context, file string, err error) (gone, error) {
	if _, folder := errors.AsType[relay.FolderError](err); folder || ctx.Err() != nil || errors.Is(err, pipeline.ErrStopped) {
		return gone{}, err
	}
	if errors.Is(err, pipeline.ErrMismatch) || errors.Is(err, pipeline.ErrChanged) {
		n.inRow = 0
		if n.c.Move != nil {
			n.c.Move.now().from().Changed++
		}
		if n.told++; n.told > maxTold {
			return gone{}, nil
		}
		return gone{}, n.Tell("“%s” on the NAS is not the file any more that was archived, so it was not used.", shown(file))
	}
	n.Log.InfoContext(ctx, "a missing file cannot be read from the NAS", "job", n.Run.ID, "err", err)
	unreachable := errors.Is(err, pipeline.ErrUnreachable)
	if !unreachable && !errors.Is(err, fs.ErrNotExist) {
		return gone{}, nil // it is somebody else's, for example
	}
	if unreachable {
		n.inRow++
	}
	if n.inRow < maxInRow && !n.checked.IsZero() && time.Since(n.checked) < checkAgain {
		return gone{}, nil
	}
	places, err := n.k.c.Folders.Places(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return gone{}, ctx.Err()
		}
		n.Log.WarnContext(ctx, "cannot find out what is mounted", "err", err)
		return gone{n.k.c.StorageDir, "The storage folder does not answer. Look at it."}, nil
	}
	scanned, err := n.Catalog.ScannedMounts(ctx)
	if err != nil {
		return gone{}, relay.OfStore(err)
	}
	if mount, why := storage.Unmounted(places, scanned, n.k.c.StorageDir, file); why != "" {
		return gone{path.Join(n.k.c.StorageDir, mount), why}, nil
	}
	if n.inRow >= maxInRow {
		folder := shown(path.Dir(path.Join(n.k.c.StorageDir, file)))
		return gone{folder, "Many files one after the other could not be read, the last one in " + folder + ". Look at the disk or the share."}, nil
	}
	n.checked = time.Now()
	return gone{}, nil
}

// unreachable lets the job try again for some hours. Then the user can let it go on without the NAS.
func (w *work) unreachable(g gone, files int64) job.Outcome {
	return job.TryAgain(job.Retry{
		Every: retryEvery, For: retryFor, Waiting: g.text + " tapeshelf tries again every 15 minutes for 6 hours.",
		GivenUp: g.text + " tapeshelf has tried again for 6 hours. Try once more, or finish without the files.",
	}).Opening(problem.New{
		Kind: problem.Source, Tape: w.c.State.Tape, Drive: w.Drive.Info().Serial,
		Facts: problem.SourceFacts{Path: g.folder, Why: g.text, Items: files, ItemsLeft: 0, RetryEvery: retryEvery, RetryFor: retryFor},
	})
}

// pour writes the content of a source somewhere, with the buffer and the limits of time that a tape
// has when it is written. stop is as in pipeline.Options.
func (w *work) pour(ctx context.Context, from pipeline.Source, to io.Writer, stop func() bool) (result pipeline.Result, err error) {
	o, err := w.Options(ctx)
	if err != nil {
		return result, err
	}
	o.Stop = stop
	_, err = w.Pipeline(w.Drive.Info().Serial).Write(ctx, sink{to: to}, func(yield func(pipeline.File) bool) {
		yield(pipeline.File{Name: "file", Source: from})
	}, o, func(r pipeline.Result) error { result = r; return nil })
	return result, err
}

// sink is a volume for one file.
type sink struct {
	tape.Volume
	to io.Writer
}

// Create implements tape.Volume.
func (s sink) Create(context.Context, string, time.Time) (tape.FileWriter, error) {
	return sunk{s.to}, nil
}

type sunk struct{ io.Writer }

func (sunk) Close() error { return nil }
func (sunk) Abort()       {}
