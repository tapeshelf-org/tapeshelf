package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/restoring"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// Restore is what a job that restores files gets: the body of POST /jobs with the kind
// "restore", and the form of the page Restore.
type Restore = restoring.Request

// RestoreFile is a version of a file.
type RestoreFile = restoring.File

// RestoreFolder is a folder of a collection.
type RestoreFolder = restoring.Folder

// RestorePhotos are whole months of the page Photos.
type RestorePhotos = restoring.Photos

// RestoreFolders are the folders that a restore offers.
type RestoreFolders struct {
	// Own is the folder that a restore gets if nobody chooses another one, such as
	// "/storage/restore/2026-12-19". Original is the storage folder.
	Own, Original string
}

// RestoreFolders returns them without a look at the disks.
func (a *App) RestoreFolders() RestoreFolders {
	root := a.storage.folders.Root
	return RestoreFolders{Own: restoring.Own(root, time.Now()), Original: root}
}

// AtPath returns what a restore gets for a path of a file or a folder; see
// collection.Collections.AtPath.
func (a *App) AtPath(ctx context.Context, path string) (collection.SelectedEntry, error) {
	return a.collections.AtPath(ctx, path)
}

// DryRunJob says what a job would do, and changes nothing. It returns the same errors as
// QueueJob, except that a plan which is Unreadable is refused only there. Only restores have it: for
// what a collection would write, see PlanArchive.
func (a *App) DryRunJob(ctx context.Context, kind string, params json.RawMessage) (*restoring.Plan, error) {
	if kind != restoring.Name {
		return nil, fault.Invalid("dry_run", "is only available for the kind restore.")
	}
	if err := a.setupEnded(ctx); err != nil {
		return nil, err
	}
	d, err := a.jobs.DryRun(ctx, job.Spec{Kind: kind, Params: params})
	if err != nil {
		return nil, err
	}
	return d.Details.(*restoring.Plan), nil
}
