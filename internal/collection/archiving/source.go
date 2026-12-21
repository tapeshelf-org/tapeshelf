package archiving

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// This file tells a share that is gone from files that are gone, and what a job does then.

// gone is a reason why files cannot be read that is not the files themselves. Why is "" if
// there is none.
type gone struct {
	Path string // the folder, as the user knows it
	Why  string
}

func (g gone) is() bool { return g.Why != "" }

const (
	// retryEvery and retryFor are how often and for how long a job tries again by itself: long
	// enough for a NAS that somebody switches on in the morning.
	retryEvery = 15 * time.Minute
	retryFor   = 6 * time.Hour
)

// unreachable says that the job cannot read what it has to. It tries again by itself, and
// stops after some hours. The user can finish the job without the rest; see without.
func (w *work) unreachable(ctx context.Context, g gone) (job.Outcome, error) {
	items, left := int64(w.c.Items), int64(w.c.Items-w.c.Next)
	if !w.c.Listed {
		// The list is the one of the plan.
		all, err := w.run.Items(ctx, 0, math.MaxInt32)
		if err != nil {
			return job.Outcome{}, storeError{err}
		}
		items = int64(len(all))
		left = items
	}
	return job.TryAgain(job.Retry{
		Every: retryEvery, For: retryFor, Waiting: g.Why + " tapeshelf tries again every 15 minutes for 6 hours.",
		GivenUp: g.Why + " tapeshelf has tried again for 6 hours. Try once more, or finish without the files.",
	}).Opening(problem.New{
		Kind: problem.Source, Tape: w.c.Tape, Drive: w.drive.Info().Serial,
		Facts: problem.SourceFacts{Path: g.Path, Why: g.Why, Items: items, ItemsLeft: left, RetryEvery: retryEvery, RetryFor: retryFor},
	}), nil
}

// Folders is what the kind needs from *storage.Folders.
type Folders interface {
	Places(context.Context) ([]storage.Place, error)
	ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error)
}

// orUnreachable is unreachable for a call that can have an error instead.
func (w *work) orUnreachable(ctx context.Context, g gone, err error) (job.Outcome, error) {
	if err != nil {
		return job.Outcome{}, err
	}
	return w.unreachable(ctx, g)
}

// within says whether a path below the storage folder is a folder or something in it.
func within(file, folder string) bool {
	return folder == "" || file == folder || strings.HasPrefix(file, folder+"/")
}

// unmounted says why the files at a path cannot be those that the last scan has seen. A share
// that is not mounted leaves an empty folder behind, and another one may be in its place. Both
// must not look like files that somebody has deleted or changed.
func (k *Kind) unmounted(ctx context.Context, file string) (gone, error) {
	places, none := k.places(ctx)
	if none.is() {
		return none, ctx.Err()
	}
	scanned, err := k.Catalog.ScannedMounts(ctx)
	if err != nil {
		return gone{}, storeError{err}
	}
	mount, why := storage.Unmounted(places, scanned, k.StorageDir, file)
	if why == "" {
		return gone{}, nil
	}
	return gone{path.Join(k.StorageDir, mount), why}, nil
}

func (k *Kind) places(ctx context.Context) ([]storage.Place, gone) {
	places, err := k.Folders.Places(ctx)
	if err != nil {
		k.Log.WarnContext(ctx, "cannot find out what is mounted", "err", err)
		return nil, gone{k.StorageDir, "The storage folder does not answer. Look at it."}
	}
	return places, gone{}
}

// missing says why nothing of the collection can be read. It is for the time before a tape is
// changed.
func (w *work) missing(ctx context.Context) (gone, error) {
	if w.p.snapshot {
		// Only the scan decides that files are gone. A snapshot can be empty
		// after a scan has counted every file as deleted.
		return w.incomplete(ctx)
	}
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return gone{}, err
	}
	var empty gone
	for _, f := range c.Folders {
		folder := w.relative(f.Path)
		none, err := w.unmounted(ctx, folder)
		if none.is() || err != nil {
			return none, err
		}
		if none, err = w.emptied(ctx, folder); err != nil {
			return gone{}, err
		}
		if !none.is() {
			return gone{}, nil
		}
		empty = none
	}
	return empty, nil
}

// placeOf returns where a file or a folder is, or nil.
func placeOf(places []storage.Place, file string) (at *storage.Place) {
	for i, p := range places {
		if within(file, p.Path) && (at == nil || len(p.Path) > len(at.Path)) {
			at = &places[i]
		}
	}
	return at
}

// origins returns a function that says for a file which mount it comes from, as the user knows
// it, and whether it goes through the staging folder whatever its speed is. always has the
// folders for which that is so.
func (w *work) origins(ctx context.Context, always []string) (func(file string) (from string, stage bool), error) {
	places, none := w.places(ctx)
	if err := ctx.Err(); none.is() && err != nil {
		return nil, err
	}
	return func(file string) (string, bool) {
		from := w.StorageDir
		if at := placeOf(places, file); at != nil {
			from = path.Join(from, at.Path)
		}
		full := path.Join(w.StorageDir, file)
		return from, slices.ContainsFunc(always, func(folder string) bool { return buffer.Within(full, folder) })
	}, nil
}

// emptied says that a folder has nothing in it any more.
func (w *work) emptied(ctx context.Context, folder string) (gone, error) {
	places, none := w.places(ctx)
	if none.is() {
		return none, ctx.Err()
	}
	at := placeOf(places, folder)
	shown := path.Join(w.StorageDir, folder)
	if at == nil {
		return gone{shown, "The folder " + shown + " is not there. Look whether its share is mounted."}, nil
	}
	entries, err := w.Folders.ReadFolder(ctx, *at, folder)
	if ctx.Err() != nil {
		return gone{}, ctx.Err()
	}
	switch why := storage.Why(err); {
	case why == storage.NoAnswer:
		return gone{shown, "The folder " + shown + " does not answer. Look whether its share is mounted and its server runs."}, nil
	case why == storage.NotThere || why == storage.NoTrouble && len(entries) == 0:
		return gone{shown, "The folder " + shown + " is not there or empty. Look whether its share is mounted."}, nil
	case why != storage.NoTrouble:
		return gone{shown, "The folder " + shown + " cannot be read. Look at its permissions and at the disk."}, nil
	}
	return gone{}, nil
}

func (w *work) relative(file string) string {
	return strings.TrimPrefix(strings.TrimPrefix(file, w.StorageDir), "/")
}

// sources counts the files that could not be read, and finds out when the reason is not the
// file.
type sources struct {
	w       *work
	folders []string // of the collection, below the storage folder
	inRow   int      // files in a row that could not be read
	checked time.Time
}

func (w *work) newSources(ctx context.Context) (sources, error) {
	s := sources{w: w}
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return s, err
	}
	for _, f := range c.Folders {
		s.folders = append(s.folders, w.relative(f.Path))
	}
	return s, nil
}

const (
	// maxInRow is how many files in a row may be unreadable until the job takes the disk
	// or the share for broken.
	maxInRow = 10
	// checkAgain is for how long a share counts as there after it was. A folder that
	// somebody has really deleted can have a million files.
	checkAgain = 10 * time.Second
)

// look is told what came of each file. The result says why the job cannot go on.
func (s *sources) look(ctx context.Context, file string, err error) (gone, error) {
	if err == nil {
		s.inRow = 0
		return gone{}, nil
	}
	if errors.Is(err, pipeline.ErrUnreachable) {
		if s.inRow++; s.inRow >= maxInRow {
			none, err := s.gone(ctx, file)
			if !none.is() && err == nil {
				folder := path.Dir(path.Join(s.w.StorageDir, shown(file)))
				none = gone{folder, "Many files one after the other could not be read, the last one in " + folder + ". Look at the disk or the share."}
			}
			return none, err
		}
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, pipeline.ErrUnreachable) {
		return gone{}, nil
	}
	if !s.checked.IsZero() && time.Since(s.checked) < checkAgain {
		return gone{}, nil
	}
	none, err := s.gone(ctx, file)
	s.checked = time.Now()
	return none, err
}

// gone says why the files around one are gone.
func (s *sources) gone(ctx context.Context, file string) (gone, error) {
	none, err := s.w.unmounted(ctx, file)
	if none.is() || err != nil {
		return none, err
	}
	for _, folder := range s.folders {
		if within(file, folder) {
			return s.w.emptied(ctx, folder)
		}
	}
	return gone{}, nil
}

// shown is a path for the user. It can have bytes that are no text.
func shown(file string) string { return strings.ToValidUTF8(file, "�") }
