package archiving

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file is about what an interruption leaves: a tape that nobody has unmounted, and files
// on it that the catalog does not know.

// session is the last time that the job has mounted its tape to write on it. It is stored
// before that happens, so the next process knows that the tape can need a repair.
type session struct {
	Step string
	// Boot is Config.Boot of that time.
	Boot string
	// Synced is until when everything that was written is on the tape, and Alive is when the
	// job was seen at work for the last time, to the minute.
	Synced, Alive time.Time
}

// begins notes that the tape is going to be mounted for writing.
func (w *work) begins() error {
	// An interrupted job can have left the tape to another one, so nobody knows before the mount.
	w.run.Detail("Mounting " + w.c.Tape + ". If it was not unmounted the last time, its end is checked first. On a full tape that can take long.")
	now := time.Now()
	w.c.Session = &session{Step: w.run.Step(), Boot: w.Boot, Synced: now, Alive: now}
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
	if err := run.Load(&w.c); err != nil {
		return job.Outcome{}, err
	}
	// A tape that the job leaves needs no repair, so there is nothing to ask.
	if why, err := k.unusable(ctx, &w.c, w.drive.Info()); why != "" || err != nil {
		return w.explain(ctx, job.Continue(), err)
	}
	ask, err := w.powerWasGone(ctx)
	if err != nil || !ask {
		return w.explain(ctx, job.Continue(), err)
	}
	p := problem.New{
		Kind: problem.PowerCut, Tape: w.c.Tape, Drive: w.drive.Info().Serial,
		Facts: problem.PowerCutFacts{StoppedAt: w.c.Session.Alive, SafeUntil: w.c.Session.Synced},
		Message: "The power was gone while tapeshelf wrote on " + w.c.Tape + ". Everything up to the last index on the tape is safe. " +
			"To go on, tapeshelf checks the end of the tape and writes only what is missing.",
	}
	return job.Stop(p.Message, 0).Opening(p), nil
}

// powerWasGone says whether a power cut has ended the job while its tape was mounted for
// writing, and nobody has answered that yet. A restart of tapeshelf or of its container is
// none, whatever it leaves on the tape, and neither is a drive that was gone for a while.
func (w *work) powerWasGone(ctx context.Context) (bool, error) {
	s := w.c.Session
	if s == nil || s.Step != w.run.Step() || w.c.UUID == "" {
		return false, nil // the tape was not mounted, or nothing was on it yet
	}
	if s.Boot == w.Boot {
		return false, nil
	}
	if a := w.run.Wait; a == nil || a.Reason != job.ReasonDrive {
		// The user has answered, or has resumed the job after "Later".
		return false, w.log("The end of %s is checked after the power cut.", w.c.Tape)
	}
	in, err := tape.Inside(ctx, w.drive)
	if err != nil {
		return false, err
	}
	if in == nil || in.WriteProtected || w.c.foreign(in) != "" {
		return true, nil // nobody can look at the end of the tape
	}
	w.run.Detail("Looking whether " + w.c.Tape + " was unmounted.")
	v, err := w.drive.Mount(ctx, tape.ReadOnly)
	if errors.Is(err, tape.ErrNeedsRepair) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// It was, so the power has failed right before or after it, or the computer was shut down.
	return false, v.Unmount()
}

// announced is a file that the next sync puts on the tape.
type announced struct {
	Name string
	catalog.Written
}

// maxAnnounced limits how many files the checkpoint has, those in packs too.
const maxAnnounced = 10_000

// announce stores what the next sync puts on the tape. If the job is interrupted before it can
// record that, the next call knows what these files are, and does not write them again. What
// has no room there is written again.
//
// It is also the moment to leave out the items with a file that has changed since the last scan.
// The catalog takes the version of the scan for the one on the NAS until the next one, so the
// job would write the file to one tape after the other.
func (t *writing) announce() error {
	for _, f := range t.pending {
		if f.changed() {
			t.c.leave(f.u.item.id)
		}
	}
	t.c.Announced = nil
	files := 0
	for _, f := range t.pending {
		if files += 1 + len(f.members); files > maxAnnounced {
			break
		}
		t.c.Announced = append(t.c.Announced, announced{f.name, f.written(tape.Position{})})
	}
	return t.save(nil)
}

// adopt brings the catalog and a tape together that has more than the catalog knows. What the
// last sync has put there is recorded now, and read back like everything else. LTFS can also
// have written an index by itself, when tapeshelf was killed. Such files go off the tape if the
// NAS still has exactly the same ones, because then they are written again. Everything else
// stays, because nobody can tell whose it is.
func (w *work) adopt(ctx context.Context, v *mounted) error {
	byName := map[string]announced{}
	for _, a := range w.c.Announced {
		byName[a.Name] = a
	}
	var found []catalog.Written
	var again []string
	for _, f := range v.unknown {
		if a, ok := byName[f.Path]; ok && a.Size == f.Size {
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
		if err := w.log("%s had %s that nobody has recorded before the interruption. They are written again.", w.c.Tape, count(len(again), "new file")); err != nil {
			return err
		}
	}
	if w.c.Announced = nil; len(found) == 0 {
		return nil // the next checkpoint is early enough
	}
	usage, err := v.Usage()
	if err != nil {
		return err
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) (func(), error) {
		known, err := stillKnown(ctx, q, found)
		if err != nil || len(known) == 0 {
			return nil, err
		}
		if _, err := catalog.In(ctx, q).RecordWritten(w.c.Row, w.run.ID, time.Now(), known); err != nil {
			return nil, err
		}
		return w.in(ctx, q, func(tx *library.Tx) error { return tx.Written(w.c.Tape, usage) })
	})
	if err != nil {
		return err
	}
	return w.log("%s had reached %s before the interruption. Nothing of that is written again.", count(len(found), "new file"), w.c.Tape)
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
	if f.NAS != catalog.Present || catalog.Copies(f.Size, f.Locations) > 0 || f.HeldBy(w.c.Row) ||
		f.Size != size || f.ModTime.Unix() != modTime.Unix() {
		return false
	}
	now, err := os.Stat(filepath.Join(w.StorageDir, filepath.FromSlash(f.Path))) // since the last scan
	return err == nil && now.Size() == size && now.ModTime().Unix() == modTime.Unix()
}
