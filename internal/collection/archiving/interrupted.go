package archiving

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/worktape"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about what an interruption leaves: a tape that nobody has unmounted, and files
// on it that the catalog does not know.

// begins notes that the tape is going to be mounted for writing.
func (w *work) begins() error {
	w.run.Detail(w.c.Beginning())
	now := time.Now()
	w.c.Session = &worktape.Session{Step: w.run.Step(), Boot: tape.BootOf(w.drive, w.Boot), Synced: now, Alive: now}
	return w.save(nil)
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
		w.Log.WarnContext(ctx, "a write job cannot store that it is at work", "job", w.run.ID, "err", err)
	}
}

// Resume implements job.Kind. Every step finds out by itself what is on the tape and in the
// catalog, so there is only one thing to decide: whether the user has to know that the power
// was gone.
func (k *Kind) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	var err error
	w.p, err = paramsOf(&run.Record)
	if err := errors.Join(err, run.Load(&w.c)); err != nil {
		return job.Outcome{}, err
	}
	// A tape that the job leaves needs no repair, so there is nothing to ask.
	if why, err := k.unusable(ctx, &w.c, w.drive.Info()); why != "" || err != nil {
		return w.explain(ctx, job.Continue(), err)
	}
	gone, answered, err := w.onTape().PowerWasGone(ctx, w.c.Session, w.Boot)
	if answered {
		err = w.log("The end of %s is checked after the power cut.", w.c.Tape)
	}
	if err != nil || !gone {
		return w.explain(ctx, job.Continue(), err)
	}
	p := w.onTape().PowerCut(w.c.Session)
	return job.Stop(p.Message, 0).Opening(p), nil
}

// announced is a unit that a sync puts on the tape. The job stores it before that. If it is
// interrupted before it can record the unit, the next call knows what it is, and does not write it
// again.
type announced struct {
	Name string
	// ModTime is the one that the file gets on the tape. It is zero if an older version has
	// announced it.
	ModTime time.Time
	catalog.Written

	// The rest is only for the call that writes it.
	item itemOnList
	// before is how much of the list came in front of the item.
	before job.Amount
	piece  bool // of a file that is larger than a tape
	// changed means that it has a file with another size or time than the last scan has found.
	changed bool
}

// files is how many files it has, with those in a pack.
func (a *announced) files() int {
	if a.Pack != nil {
		return 1 + len(a.Pack.Members)
	}
	return 1
}

// is says whether a file on the tape is the announced one. The tape can also have an older one with
// the same name.
func (a *announced) is(f tape.File) bool {
	return a.Size == f.Size && (a.ModTime.IsZero() || a.ModTime.Unix() == f.ModTime.Unix())
}

// announcements returns what earlier calls have announced for the tape of the job and not recorded.
func (w *work) announcements(ctx context.Context) ([]announced, error) {
	all := w.c.Announced
	rows, err := w.run.Announced(ctx)
	if err != nil {
		return nil, storeError{err}
	}
	for _, row := range rows {
		if row.Tape != w.c.Row {
			continue // the job has left that one
		}
		var files []announced
		if err := json.Unmarshal([]byte(row.Files), &files); err != nil {
			return nil, storeError{fmt.Errorf("decode what job %d has announced: %w", w.run.ID, err)}
		}
		all = append(all, files...)
	}
	return all, nil
}

// adopt brings the catalog and a tape together that has more than the catalog knows. What was
// announced is recorded now, and read back like everything else. LTFS can also have written an index
// by itself, when tapeshelf was killed. Such files go off the tape if the NAS still has exactly the
// same ones, because then they are written again. Everything else stays, because nobody can tell
// whose it is.
func (w *work) adopt(ctx context.Context, v *mounted, known []announced) error {
	byName := map[string]announced{}
	for _, a := range known {
		byName[a.Name] = a
	}
	var found []catalog.Written
	var again []string
	for _, f := range v.unknown {
		if a, ok := byName[f.Path]; ok && a.is(f) {
			a.Partition, a.Block = f.Position.Partition, f.Position.Block
			found = append(found, a.Written)
			continue
		}
		same, err := w.waits(ctx, v, f)
		if err != nil {
			return err
		}
		if same {
			again = append(again, f.Path)
		}
	}
	v.unknown = nil
	if len(again) > 0 {
		if err := w.takeOff(v, again); err != nil {
			return err
		}
		if err := w.log("%s had %s that nobody has recorded before the interruption. They are written again.", w.c.Tape, words.Count(len(again), "new file")); err != nil {
			return err
		}
	}
	if w.c.Announced = nil; len(found) == 0 && len(known) == 0 {
		return nil
	}
	usage, err := v.Usage()
	if err != nil {
		return err
	}
	// What of it is not on the tape now never will be.
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		if err := q.DeleteAnnouncedFilesOfJob(ctx, w.run.ID); err != nil {
			return nil, err
		}
		known, err := stillKnown(ctx, q, found)
		if err != nil || len(known) == 0 {
			return nil, err
		}
		if err := w.recordWritten(catalog.In(ctx, q), known); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error { return tx.Written(w.c.Tape, usage) })
	})
	if err != nil || len(found) == 0 {
		return err
	}
	return w.log("%s had reached %s before the interruption. Nothing of that is written again.", words.Count(len(found), "new file"), w.c.Tape)
}

// waits says whether a file on the tape is a copy of one that still waits on the NAS, or a pack
// in which all are.
func (w *work) waits(ctx context.Context, v *mounted, f tape.File) (bool, error) {
	name := ontape.Original(f.Path)
	if !pack.IsName(path.Base(name)) {
		whole, offset, part := ontape.CutPart(name)
		files, err := w.Catalog.FilesAt(ctx, w.p.Collection, []string{name, whole})
		if err != nil {
			return false, storeError{err}
		}
		if at, ok := files[name]; ok {
			return w.isWaiting(at, f.Size, f.ModTime), nil
		}
		at, ok := files[whole]
		return part && ok && offset+f.Size <= at.Size && w.isWaiting(at, at.Size, f.ModTime), nil
	}
	members, err := pack.Members(ctx, v, f.Path)
	if tape.IsFinal(err) || ctx.Err() != nil {
		return false, err
	}
	if err != nil || len(members) == 0 {
		return false, nil // it is no pack
	}
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = m.Name
	}
	files, err := w.Catalog.FilesAt(ctx, w.p.Collection, names)
	if err != nil {
		return false, storeError{err}
	}
	for _, m := range members {
		if at, ok := files[m.Name]; !ok || !w.isWaiting(at, m.Size, m.ModTime) {
			return false, nil
		}
	}
	return true, nil
}

// isWaiting says whether a file is going to be written that has this size and time in the
// catalog and on the NAS. Not every tape keeps parts of a second.
func (w *work) isWaiting(f catalog.File, size int64, modTime time.Time) bool {
	if needed, held := w.needs(f); f.NAS != catalog.Present || !needed || held ||
		f.Size != size || f.ModTime.Unix() != modTime.Unix() {
		return false
	}
	now, err := os.Stat(filepath.Join(w.StorageDir, filepath.FromSlash(f.Path))) // since the last scan
	return err == nil && now.Size() == size && now.ModTime().Unix() == modTime.Unix()
}
