package app

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// UseFlows gives the application what the jobs have counted while they wrote. Call it once,
// before anything else uses the application. The methods in this file also need UseStorage.
func (a *App) UseFlows(flows *buffer.Records) { a.flows = flows }

// Buffer is the staging folder as a buffer for slow sources, and which sources need one.
type Buffer struct {
	Folder storage.OwnFolder
	// Size is the setting, StageBelow the speed below which files go through the folder, and
	// Always the folders whose files always do.
	Size, StageBelow int64
	Always           []string
	// Sources are all mounts, and what else the jobs of the last months have read.
	Sources []buffer.Source
}

// Buffer says for every source whether it keeps the tape running, and what to do if not.
func (a *App) Buffer(ctx context.Context) (Buffer, error) {
	settings, err := a.storage.settings(ctx)
	if err != nil {
		return Buffer{}, err
	}
	now := buffer.Now{At: time.Now(), Size: int64(settings.Writing.StagingGB.Value) * 1e9, Always: settings.Writing.StageAlways.Value}
	if now.Mounts, err = a.storage.folders.Mounts(ctx); err != nil {
		return Buffer{}, err
	}
	if now.Folder, err = a.storage.folders.OwnStaging(ctx); err != nil {
		return Buffer{}, err
	}
	for _, d := range drives.ChosenOf(a.drives.List()) {
		now.Generation = max(now.Generation, d.Generation)
	}
	now.StageBelow = settings.Writing.StageBelow(now.Generation.Slowest())
	if now.Answers, err = a.flows.Answers(ctx); err != nil {
		return Buffer{}, err
	}
	records, err := a.flows.Since(ctx, now.At.Add(-buffer.LookBack))
	if err != nil {
		return Buffer{}, err
	}
	return Buffer{now.Folder, now.Size, now.StageBelow, now.Always, buffer.Advise(records, now)}, nil
}

// AnswerBuffer stores what the user says to the question whether a source needs a buffer. ""
// forgets the answer, so that the question can come again.
func (a *App) AnswerBuffer(ctx context.Context, source string, answer buffer.Answer) (Buffer, error) {
	if answer != "" && answer != buffer.NotNow && answer != buffer.Never {
		return Buffer{}, fault.New(fault.BadRequest, "The answer must be “not_now”, “never” or null.")
	}
	b, err := a.Buffer(ctx)
	if err != nil {
		return Buffer{}, err
	}
	if !slices.ContainsFunc(b.Sources, func(s buffer.Source) bool { return s.Path == source }) {
		return Buffer{}, fault.New(fault.NotFound, "Nothing is known about the source “%s”. GET /api/v1/storage/buffer lists them.", source)
	}
	if err := a.flows.SetAnswer(ctx, source, answer); err != nil {
		return Buffer{}, err
	}
	return a.Buffer(ctx)
}

// JobFlow returns how steadily each source has fed the tape in a job. It is empty for a job
// that has written nothing.
func (a *App) JobFlow(ctx context.Context, id int64) ([]buffer.Record, error) {
	if _, err := a.jobs.Get(ctx, id); err != nil {
		return nil, err
	}
	return a.flows.OfJob(ctx, id)
}
