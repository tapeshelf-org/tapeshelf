package archiving

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// This file tells a share that is gone from files that are gone.

// Folders is what the kind needs from *storage.Folders.
type Folders interface {
	Places(context.Context) ([]storage.Place, error)
	ReadFolder(ctx context.Context, at storage.Place, folder string) ([]storage.Entry, error)
}

// within says whether a path below the storage folder is a folder or something in it.
func within(file, folder string) bool {
	return folder == "" || file == folder || strings.HasPrefix(file, folder+"/")
}

// unmounted says why the files at a path cannot be those that the last scan has seen, or
// "". A share that is not mounted leaves an empty folder behind, and another one may be in
// its place. Both must not look like files that somebody has deleted or changed.
func (k *Kind) unmounted(ctx context.Context, file string) (string, error) {
	places, why := k.places(ctx)
	if why != "" {
		return why, ctx.Err()
	}
	scanned, err := k.Catalog.ScannedMounts(ctx)
	if err != nil {
		return "", storeError{err}
	}
	mount, known := "", false
	for at := range scanned {
		if within(file, at) && (!known || len(at) > len(mount)) {
			mount, known = at, true
		}
	}
	if !known {
		return "", nil // nothing was scanned, so there is nothing to compare
	}
	shown := path.Join(k.StorageDir, mount)
	for _, p := range places {
		if p.Path == mount && p.Identity == scanned[mount] {
			return "", nil
		}
		if p.Path == mount {
			return "Something else than at the last scan is mounted at " + shown + ". If that is right, scan the storage folder. Then resume the job.", nil
		}
	}
	return "The share that was mounted at " + shown + " is not there. Mount it again, then resume the job.", nil
}

func (k *Kind) places(ctx context.Context) ([]storage.Place, string) {
	places, err := k.Folders.Places(ctx)
	if err != nil {
		k.Log.WarnContext(ctx, "cannot find out what is mounted", "err", err)
		return nil, "The storage folder does not answer. Look at it, then resume the job."
	}
	return places, ""
}

// missing says why nothing of the collection can be read, or "". It is for the time before
// a tape is changed.
func (w *work) missing(ctx context.Context) (string, error) {
	c, err := w.Collections.Get(ctx, w.p.Collection)
	if err != nil {
		return "", err
	}
	empty := ""
	for _, f := range c.Folders {
		folder := w.relative(f.Path)
		why, err := w.unmounted(ctx, folder)
		if why != "" || err != nil {
			return why, err
		}
		if why, err = w.emptied(ctx, folder); err != nil {
			return "", err
		}
		if why == "" {
			return "", nil
		}
		empty = why
	}
	return empty, nil
}

// emptied says that a folder has nothing in it any more, or "".
func (w *work) emptied(ctx context.Context, folder string) (string, error) {
	places, why := w.places(ctx)
	if why != "" {
		return why, ctx.Err()
	}
	var at *storage.Place
	for i, p := range places {
		if within(folder, p.Path) && (at == nil || len(p.Path) > len(at.Path)) {
			at = &places[i]
		}
	}
	shown := path.Join(w.StorageDir, folder)
	if at == nil {
		return "The folder " + shown + " is not there. Look whether its share is mounted, then resume the job.", nil
	}
	entries, err := w.Folders.ReadFolder(ctx, *at, folder)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	switch why := storage.Why(err); {
	case why == storage.NoAnswer:
		return "The folder " + shown + " does not answer. Look whether its share is mounted and its server runs, then resume the job.", nil
	case why == storage.NotThere || why == storage.NoTrouble && len(entries) == 0:
		return "The folder " + shown + " is not there or empty. Look whether its share is mounted, then resume the job.", nil
	case why != storage.NoTrouble:
		return "The folder " + shown + " cannot be read. Look at its permissions and at the disk, then resume the job.", nil
	}
	return "", nil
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

// look is told what came of each file. The result says why the job cannot go on, or is "".
func (s *sources) look(ctx context.Context, file string, err error) (string, error) {
	if err == nil {
		s.inRow = 0
		return "", nil
	}
	if errors.Is(err, pipeline.ErrUnreachable) {
		if s.inRow++; s.inRow >= maxInRow {
			why, err := s.gone(ctx, file)
			if why == "" && err == nil {
				why = "Many files one after the other could not be read, the last one in " + path.Dir(path.Join(s.w.StorageDir, shown(file))) + ". Look at the disk or the share, then resume the job."
			}
			return why, err
		}
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, pipeline.ErrUnreachable) {
		return "", nil
	}
	if !s.checked.IsZero() && time.Since(s.checked) < checkAgain {
		return "", nil
	}
	why, err := s.gone(ctx, file)
	s.checked = time.Now()
	return why, err
}

// gone says why the files around one are gone, or "".
func (s *sources) gone(ctx context.Context, file string) (string, error) {
	why, err := s.w.unmounted(ctx, file)
	if why != "" || err != nil {
		return why, err
	}
	for _, folder := range s.folders {
		if within(file, folder) {
			return s.w.emptied(ctx, folder)
		}
	}
	return "", nil
}

// shown is a path for the user. It can have bytes that are no text.
func shown(file string) string { return strings.ToValidUTF8(file, "�") }
