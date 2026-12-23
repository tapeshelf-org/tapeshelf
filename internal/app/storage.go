package app

import (
	"context"
	"path"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

type storageUse struct {
	folders  *storage.Folders
	settings func(context.Context) (config.Settings, error)
}

// UseStorage gives the application the folders with the data of the user. Call it
// once, before anything else uses the application. Without it, the methods in this
// file do not work, except BackupPlaces. StorageTree also needs UseCollections. The caller runs folders.
func (a *App) UseStorage(folders *storage.Folders, settings func(context.Context) (config.Settings, error)) {
	a.storage = &storageUse{folders, settings}
}

// Storage is where the data of the user comes from, and what tapeshelf has for
// itself.
type Storage struct {
	Mounts []storage.Mount
	Own    []storage.OwnFolder
	Drives []drives.Drive // the tape devices; there may be none
	// Backups are the folders in which the backups of the catalog would go on tape.
	Backups []BackupPlace
	// Limits are what the advice in Mounts and Own is based on.
	Limits storage.Limits
}

// Storage returns what is mounted under the storage folder, with the last known
// speeds, and the state of tapeshelf's own folders. A share that does not answer
// makes it take some seconds, once.
func (a *App) Storage(ctx context.Context) (Storage, error) {
	mounts, err := a.storage.folders.Mounts(ctx)
	if err != nil {
		return Storage{}, err
	}
	return a.describeStorage(ctx, mounts)
}

// CheckStorage looks at the mounts again and starts to measure how fast they can be
// read, which takes up to 20 seconds for each. It returns at once, and
// events.SetupUpdated says when there is something new. Calling it again meanwhile
// starts nothing twice.
//
// It is refused while a job uses the files, because both would slow each other.
func (a *App) CheckStorage(ctx context.Context) (Storage, error) {
	if err := a.refuseWhileReading(ctx); err != nil {
		return Storage{}, err
	}
	mounts, err := a.storage.folders.Check(ctx)
	if err != nil {
		return Storage{}, err
	}
	return a.describeStorage(ctx, mounts)
}

// refuseWhileReading returns the error for a measurement that has to wait for a job.
func (a *App) refuseWhileReading(ctx context.Context) error {
	reading, err := a.readingJob(ctx, 0, job.Running, job.Pausing)
	if err != nil || reading == 0 {
		return err
	}
	f := fault.New(fault.Conflict, "Job %d is using the drive and your files now. Check again when it is done, because both would slow each other.", reading)
	f.Details = map[string]any{"job": reading}
	return f
}

// FirstStorageCheck measures the mounts when the server starts, so that the speeds
// are there when somebody looks. It does nothing while there are jobs that may
// begin at any moment, as after a restart in the middle of one.
func (a *App) FirstStorageCheck(ctx context.Context) error {
	soon, err := a.readingJob(ctx, 0, job.Running, job.Pausing, job.Waiting, job.Queued)
	if err != nil || soon != 0 {
		return err
	}
	_, err = a.storage.folders.Check(ctx)
	return err
}

// readingJob returns the number of a job in one of the states that may read files
// of the user, or 0. except does not count, and neither does a job that waits for a scan.
func (a *App) readingJob(ctx context.Context, except int64, states ...job.State) (int64, error) {
	page, err := a.jobs.List(ctx, states, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return 0, err
	}
	for _, j := range page.Items {
		// The test of a drive writes data of its own.
		if j.Kind != selftest.Name && j.ID != except && !waitsForScan(j) {
			return j.ID, nil
		}
	}
	return 0, nil
}

// waitsForScan says whether a job is about to take a snapshot. It reads no files in that step
// and lets the scanner look at them, which would wait for the job otherwise.
func waitsForScan(j job.Job) bool {
	return j.Kind == archiving.SnapshotName && slices.ContainsFunc(j.Steps, func(s job.Step) bool {
		return s.Name == job.StepPrepare && s.State == job.StepRunning
	})
}

func (a *App) describeStorage(ctx context.Context, mounts []storage.Mount) (Storage, error) {
	settings, err := a.storage.settings(ctx)
	if err != nil {
		return Storage{}, err
	}
	own, err := a.storage.folders.Own(ctx)
	if err != nil {
		return Storage{}, err
	}
	s := Storage{
		Mounts: mounts, Own: own, Drives: a.drives.List(),
		Limits: storage.Limits{BackupDir: settings.Catalog.BackupDir.Value, RestoreDir: path.Join(a.storage.folders.Root, storage.RestoreFolder)},
	}
	if s.Backups, err = a.findBackups(ctx, s.Mounts, s.Limits.BackupDir); err != nil {
		return Storage{}, err
	}
	slowest := int64(0) // of the drive that needs the most
	for _, d := range s.Drives {
		if d.State != drives.StateGone {
			capacity, speed := d.Generation.Native()
			s.Limits.TapeBytes = max(s.Limits.TapeBytes, capacity)
			s.Limits.DriveBytesPerSecond = max(s.Limits.DriveBytesPerSecond, speed)
			slowest = max(slowest, d.Generation.Slowest())
		}
	}
	s.Limits.StageBelow = settings.Writing.StageBelow(slowest)
	storage.Advise(s.Mounts, s.Limits)
	for i, o := range s.Own {
		s.Own[i].Advice = storage.AdviseOwn(o, s.Limits)
	}
	return s, nil
}

// BackupPlace is a folder in the storage folder in which the backups of the catalog would go on
// tape, a new one every night.
type BackupPlace struct {
	Folder string // absolute
	// Another says that the settings have another path for the same folder, because a share is
	// mounted as a source, and a folder in it once more for the backups; see Mount.BackupsAt.
	Another bool
	// Collection is the id of the collection that has the folder, and Name its name. Both can be
	// empty only with Another.
	Collection, Name string
	// Chosen says that the collection has just this folder, and not one around it. Then it
	// cannot be left out, only removed from the collection.
	Chosen bool
}

// BackupPlaces returns the folders in which the backups of the catalog would go on tape. What is
// left out is not among them. A share that does not answer makes it take some seconds, once.
func (a *App) BackupPlaces(ctx context.Context) ([]BackupPlace, error) {
	if a.storage == nil { // a test of the settings can be without the folders
		return nil, nil
	}
	settings, err := a.storage.settings(ctx)
	if err != nil {
		return nil, err
	}
	mounts, err := a.storage.folders.Mounts(ctx)
	if err != nil {
		return nil, err
	}
	return a.findBackups(ctx, mounts, settings.Catalog.BackupDir.Value)
}

// findBackups is BackupPlaces for mounts that the caller has. It fills in Mount.BackupsAt.
func (a *App) findBackups(ctx context.Context, mounts []storage.Mount, dir string) (places []BackupPlace, err error) {
	a.storage.folders.FindBackups(ctx, mounts, dir)
	var layout collection.Layout
	owners := map[int64]collection.Collection{} // by the number of the folder
	if a.collections != nil {
		if layout, err = a.collections.Layout(ctx); err != nil {
			return nil, err
		}
		all, err := a.collections.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, c := range all {
			for _, f := range c.Folders {
				if c.State != collection.Stopped { // that one writes nothing new
					owners[f.ID] = c
				}
			}
		}
	}
	look := func(folder string) (place BackupPlace, leftOut bool) {
		place.Folder = folder
		at, err := a.storage.folders.Relative(folder)
		if err != nil {
			return place, false // the storage folder itself, or outside of it
		}
		if source, ok := layout.Owner(at); ok {
			c := owners[source.ID]
			place.Collection, place.Name, place.Chosen = c.ID, c.Name, source.Path == at
		}
		return place, layout.LeftOut(at)
	}
	if own, _ := look(dir); own.Collection != "" {
		places = append(places, own)
	}
	for i, m := range mounts {
		if m.BackupsAt == "" {
			continue
		}
		place, leftOut := look(m.BackupsAt)
		if leftOut {
			mounts[i].BackupsAt = "" // it needs no advice any more
			continue
		}
		place.Another = true
		places = append(places, place)
	}
	return places, nil
}

// StorageTree returns the folders directly in a folder under the storage folder, or
// in the storage folder itself if the path is empty.
func (a *App) StorageTree(ctx context.Context, path string) ([]storage.Node, error) {
	return a.storage.folders.Tree(ctx, path, a.collections.Known)
}
