package app

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// UseRebuilds sets the kind of the jobs that rebuild a volume.
func (a *App) UseRebuilds(k *rebuilding.Kind) { a.rebuilds = k }

// RebuildTape adds a job that makes a new tape in place of one, or that looks once more for what a
// rebuilt tape lacks. With waitForCopy, the job also asks for tapes that are away. Otherwise it goes
// on without the files that only they have, and they follow when such a tape is in a drive.
func (a *App) RebuildTape(ctx context.Context, id string, waitForCopy bool) (*job.Job, error) {
	p, err := a.rebuilds.Plan(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := p.Refused(); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, rebuilding.Request{Tape: p.Tape.ID, WaitForCopy: waitForCopy, Adds: p.Adds}.Spec())
}

// UnreadForRebuild returns the tapes for which a rebuild of a tape would not ask because of some files, although
// nothing else has them: the last check could not read them there. With gone, it is as if the tape were lost
// already. It is quick, unlike RecoveryPlan.
func (a *App) UnreadForRebuild(ctx context.Context, id string, gone bool) ([]rebuilding.Unread, error) {
	if a.rebuilds == nil { // as in a test without jobs
		return nil, nil
	}
	return a.rebuilds.UnreadForRebuild(ctx, id, gone)
}

// JobRebuilding returns the unfinished job that rebuilds a tape, or nil. It is quick, unlike
// RecoveryPlan, which has the same job.
func (a *App) JobRebuilding(ctx context.Context, id string) (*job.Job, error) {
	return a.rebuildOf(ctx, id)
}

// rebuildOf returns the unfinished job that rebuilds a tape, or nil.
func (a *App) rebuildOf(ctx context.Context, id string) (*job.Job, error) {
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(page.Items, func(j job.Job) bool {
		return j.Kind == rebuilding.Name && len(j.Tapes) > 0 && j.Tapes[0] == id // the new tape comes after it
	})
	if i < 0 {
		return nil, nil
	}
	return &page.Items[i], nil
}

// MissingFiles returns what a rebuilt tape lacks, in the order in which an older tape of the volume
// had it, with every other place where each file is now.
func (a *App) MissingFiles(ctx context.Context, id string, page paging.Request) (paging.Page[UnreadableFile], error) {
	tape, err := a.library.Tape(ctx, id)
	if err != nil {
		return paging.Page[UnreadableFile]{}, err
	}
	files, err := a.catalog.catalog.MissingFiles(ctx, tape.Row, page)
	if err != nil {
		return paging.Page[UnreadableFile]{}, err
	}
	return a.elsewhere(ctx, files)
}
