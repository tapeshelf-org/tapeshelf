package restoring

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"path"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// This file decides whether files can go where the user wants them.

// destination returns the folder relative to the storage folder, and the place where it is,
// or a *fault.Error that says why no files can go there.
func (k *Kind) destination(ctx context.Context, folder string) (string, storage.Place, error) {
	to, at, err := k.Folders.Destination(ctx, folder)
	if err != nil {
		return "", at, err
	}
	if to == "" {
		return to, at, nil // where the files were; room looks at each of those places
	}
	layout, err := k.Collections.Layout(ctx)
	if err != nil {
		return "", at, err
	}
	// The next scan would take what comes back for new files.
	if owner, ok := layout.Owner(to); ok && owner.Path == to {
		return "", at, fault.Invalid("to", "is a folder of a collection. Choose a folder that is in none, or "+k.StorageDir+" to have the files where they were.")
	} else if ok {
		return "", at, fault.Invalid("to", "is in "+path.Join(k.StorageDir, owner.Path)+", which is a folder of a collection. Choose a folder that is in none, or "+k.StorageDir+" to have the files where they were.")
	}
	for _, s := range layout.Sources() {
		if strings.HasPrefix(s.Path, to+"/") {
			return "", at, fault.Invalid("to", "has "+path.Join(k.StorageDir, s.Path)+" in it, which is a folder of a collection. Choose a folder that has none, or "+k.StorageDir+" to have the files where they were.")
		}
	}
	settings, err := k.Settings(ctx)
	if err != nil {
		return "", at, err
	}
	if backups := settings.Catalog.BackupDir.Value; backups != "" && within(path.Join(k.StorageDir, to), backups) {
		return "", at, fault.Invalid("to", "is in "+backups+", where the backups of the catalog are.")
	}
	if why, err := k.unusable(ctx, at, to, nil); why != "" || err != nil {
		if err != nil {
			return "", at, err
		}
		return "", at, fault.New(fault.Conflict, "%s", why)
	}
	return to, at, nil
}

// aboutFolder names the field "to" in a fault, also in one that is no mistake in the request,
// such as a full disk. So a form can show it where somebody can choose another folder.
func aboutFolder(err error) error {
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || f.Details["field"] != nil {
		return err
	}
	about := *f
	about.Details = map[string]any{"field": "to"}
	maps.Copy(about.Details, f.Details)
	return &about
}

// within says whether a path is a folder or something in it.
func within(file, folder string) bool {
	return folder == "" || file == folder || strings.HasPrefix(file, strings.TrimSuffix(folder, "/")+"/")
}

// unusable says why nothing can be written to a path that is on a place, or "". places are
// all of them, or nil if they are not known yet.
func (k *Kind) unusable(ctx context.Context, at storage.Place, file string, places []storage.Place) (string, error) {
	where := path.Join(k.StorageDir, at.Path)
	switch {
	case at.InContainer:
		return path.Join(k.StorageDir, shown(file)) + " is in the container itself, so what comes back would be gone with the container. Give the container a folder of the NAS there. docs/install.md shows how.", nil
	case at.ReadOnly:
		return where + " is mounted read-only, so nothing can come back there. Choose another folder, or take “:ro” off its line in compose.yml.", nil
	}
	if places == nil {
		var err error
		if places, err = k.Folders.Places(ctx); err != nil {
			return "", err
		}
	}
	// A share that is not mounted leaves an empty folder behind. What is written there fills
	// another disk, and is hidden as soon as the share is back.
	scanned, err := k.Catalog.ScannedMounts(ctx)
	if err != nil {
		return "", err
	}
	mount, known := "", false
	for p := range scanned {
		if within(file, p) && (!known || len(p) > len(mount)) {
			mount, known = p, true
		}
	}
	if !known || within(at.Path, mount) && at.Path != mount {
		return "", nil // something that no scan has seen is mounted further in
	}
	// After the catalog was recovered, the last scan can be one of a NAS that is lost. On another
	// one, nothing is where it was.
	if scanned[at.Path] != at.Identity {
		layout, err := k.Collections.Layout(ctx)
		if err != nil {
			return "", err
		}
		for _, s := range layout.Sources() {
			if s.Unseen && (within(s.Path, mount) || within(mount, s.Path)) {
				return "", nil
			}
		}
	}
	for _, p := range places {
		if p.Path == mount && p.Identity == scanned[mount] {
			return "", nil
		}
	}
	return "The share that was mounted at " + path.Join(k.StorageDir, mount) + " at the last scan is not there. Mount it again, or scan the storage folder if that is how it shall be.", nil
}

// room fills in how much is free, and returns a fault if that is certainly not enough. The
// files can go to several disks if they go back to where they were.
func (k *Kind) room(ctx context.Context, p *Plan, to string, at storage.Place, s *collection.Selected) error {
	type target struct {
		storage.Place
		bytes int64
	}
	targets := map[string]*target{at.Path: {at, p.Bytes}}
	if to == "" {
		targets = map[string]*target{}
		all, err := k.Folders.Places(ctx)
		if err != nil {
			return err
		}
		for _, e := range s.Entries {
			if e.Files == 0 {
				continue
			}
			file := strings.TrimPrefix(strings.TrimPrefix(e.Path, k.StorageDir), "/")
			at, ok := storage.PlaceOf(all, file)
			if !ok {
				continue
			}
			if why, err := k.unusable(ctx, at, file, all); err != nil {
				return err
			} else if why != "" {
				return fault.New(fault.Conflict, "%s", why)
			}
			if targets[at.Path] == nil {
				targets[at.Path] = &target{Place: at}
			}
			if e.Within == "" {
				targets[at.Path].bytes += e.Bytes
			}
		}
	}
	for _, t := range targets {
		free, err := k.Folders.FreeBytes(ctx, t.Place)
		if err != nil {
			return fault.New(fault.SourceUnreachable, "%s does not answer. Check the server or the disk from which it comes.", path.Join(k.StorageDir, t.Path))
		}
		if len(targets) == 1 {
			p.Free = &free
		}
		if free < t.bytes && !p.About && p.OnConflict != storage.Skip {
			f := fault.New(fault.Conflict, "Only %s are free at %s, and %s would come back there.", size(free), path.Join(k.StorageDir, t.Path), size(t.bytes))
			f.Details = map[string]any{"free_bytes": free, "needed_bytes": t.bytes}
			return f
		}
	}
	return nil
}

// begin decides once where the files of the job go.
func (w *work) begin(ctx context.Context) error {
	if w.c.Started {
		return nil
	}
	own := Own(w.StorageDir, time.Now())
	var snapshot collection.SnapshotOf
	if w.r.AsOf != nil {
		var err error
		if snapshot, err = w.Collections.SnapshotAt(ctx, w.r.Selection(), *w.r.AsOf); err != nil {
			return err
		}
		own = OwnOf(w.StorageDir, snapshot)
	}
	to, at, err := w.destination(ctx, cmp.Or(w.r.To, own))
	if err != nil {
		return err
	}
	if w.r.AllowDamagedTapes {
		// Before the list is made: needs finds out about a tape that is marked later.
		all, err := w.Library.Tapes(ctx)
		if err != nil {
			return storeError{err}
		}
		w.c.Damaged = nil
		for _, t := range all {
			if t.Condition == library.Damaged {
				w.c.Damaged = append(w.c.Damaged, t.Row)
			}
		}
	}
	w.c.Snapshot, w.c.TakenAt = snapshot.ID, snapshot.TakenAt
	w.c.Started, w.c.To = true, to
	if to != "" {
		w.c.Mount, w.c.Identity = at.Path, at.Identity
	}
	return nil
}

// grounds are the places below the storage folder at one moment.
type grounds struct {
	w      *work
	places []storage.Place
	usable map[string]bool // by the path of the place
}

func (w *work) look(ctx context.Context) (*grounds, error) {
	places, err := w.Folders.Places(ctx)
	if err != nil {
		w.Log.WarnContext(ctx, "cannot find out what is mounted", "err", err)
		return nil, stopError{"The storage folder does not answer. Look at it, then resume the job."}
	}
	return &grounds{w, places, map[string]bool{}}, nil
}

// of returns the place of a file that comes back. The error is a stopError if nothing can be
// written there now.
func (g *grounds) of(ctx context.Context, file string) (storage.Place, error) {
	at, ok := storage.PlaceOf(g.places, file)
	if !ok {
		return at, stopError{"The storage folder is not there. Look at it, then resume the job."}
	}
	c := &g.w.c
	if c.To != "" {
		if base, ok := storage.PlaceOf(g.places, c.To); !ok || base.Path != c.Mount || base.Identity != c.Identity {
			return at, stopError{"Something else is mounted at " + path.Join(g.w.StorageDir, c.Mount) + " than when the job began. Mount that again, then resume the job, or begin a new restore."}
		}
	}
	if g.usable[at.Path] {
		return at, nil
	}
	why, err := g.w.unusable(ctx, at, file, g.places)
	if err != nil {
		return at, storeError{err}
	}
	if why != "" {
		return at, stopError{why + " Then resume the job."}
	}
	g.usable[at.Path] = true
	return at, nil
}

// diskError turns an error of the disk into what the user has to do.
func (w *work) diskError(ctx context.Context, file string, at storage.Place, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	where := path.Join(w.StorageDir, at.Path)
	w.Log.WarnContext(ctx, "cannot write a file that comes back", "job", w.run.ID, "file", shown(file), "err", err)
	switch storage.WhyNot(err) {
	case storage.DiskFull:
		return stopError{where + " is full. Make room there, then resume the job. What has come back stays."}
	case storage.Hangs:
		return stopError{where + " does not answer. Check the server or the disk from which it comes, then resume the job."}
	case storage.NotAllowed:
		return stopError{"tapeshelf is not allowed to write to " + path.Join(w.StorageDir, shown(path.Dir(file))) + ". Change its permissions, then resume the job."}
	}
	return stopError{"Nothing can be written to " + path.Join(w.StorageDir, shown(path.Dir(file))) + ". Look at the disk or the share, then resume the job."}
}

const noSuchName = "no file can have this name there"

// refusedBecause is the rest of "“x” could not be written, because …" for a reason that
// concerns only this file, or "".
func refusedBecause(err error) string {
	switch storage.WhyNot(err) {
	case storage.BadName:
		return noSuchName
	case storage.InTheWay:
		return "a file or a link is where one of its folders would be"
	case storage.TooLarge:
		return "no file can be so large there"
	}
	return ""
}
