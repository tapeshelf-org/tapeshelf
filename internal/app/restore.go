package app

import (
	"context"
	"encoding/json"
	"time"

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

// RestorePlan is what somebody wants to know before the job is in the queue.
type RestorePlan struct {
	// Own is the folder that a restore gets if nobody chooses another one, such as
	// "/storage/restore/2026-12-19". Original is the storage folder.
	Own, Original string
	// Takes is an estimate, from the moment when the first tape is in the drive.
	Takes time.Duration
}

// DryRunJob says what a job would do, and changes nothing. It returns the same errors as
// QueueJob. Only restores have it: for what a collection would write, see PlanArchive.
//
// The page Find and restore does not use it yet. It is there as soon as App has the method
// PlanRestore of files.RestoreApp, for which this has all answers (tapeshelf-96w.3).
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
