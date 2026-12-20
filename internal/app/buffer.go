package app

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// UseFlows gives the application what the jobs have counted while they wrote. Call it once,
// before anything else uses the application. The methods in this file also need UseStorage.
func (a *App) UseFlows(flows *buffer.Records) { a.flows = flows }

// Buffer is the staging folder as a buffer for slow sources, and which sources need one.
type Buffer struct {
	Folder storage.OwnFolder
	// Speed is that of its disk, and Least how fast that has to be read for the drive that gets the
	// jobs. Least is 0 without a drive.
	Speed storage.DiskSpeed
	Least int64
	// Size is the setting, StageBelow the speed below which files go through the folder, and
	// Always the folders whose files always do.
	Size, StageBelow int64
	Always           []string
	// Sources are all mounts, and what else the jobs of the last months have read.
	Sources []buffer.Source
}

// Room returns how much the disk needs free for a buffer of the size that is set.
func (b Buffer) Room() int64 { return buffer.RoomFor(b.Size) }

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
	return Buffer{
		now.Folder, a.storage.folders.StagingSpeed(now.Folder), now.Generation.Slowest(), now.Size, now.StageBelow, now.Always, buffer.Advise(records, now),
	}, nil
}

// BufferNews is Buffer with only the sources that have something to tell now: those that stop the tape and for
// which the user should be asked, and those that have improved. It is for what is asked often, so
// it looks at no mount as long as no job has needed a buffer, and returns nothing then.
func (a *App) BufferNews(ctx context.Context) (Buffer, error) {
	if a.flows == nil { // as in a test
		return Buffer{}, nil
	}
	records, err := a.flows.Since(ctx, time.Now().Add(-buffer.LookBack))
	if err != nil || !buffer.Needed(records) {
		return Buffer{}, err
	}
	b, err := a.Buffer(ctx)
	b.Sources = buffer.News(b.Sources, time.Now())
	return b, err
}

// CheckBuffer looks at the staging folder again, and begins to measure its disk if a folder of
// the host is mounted there. It returns at once, and events.BufferUpdated says when there is
// something new.
//
// It is refused while a job runs, because the job may use the folder, and both would slow each
// other. The measurement ends by itself when a job begins.
func (a *App) CheckBuffer(ctx context.Context) (Buffer, error) {
	if err := a.refuseWhileReading(ctx); err != nil {
		return Buffer{}, err
	}
	b, err := a.Buffer(ctx)
	if err != nil || b.Folder.State != storage.Available || b.Folder.InContainer {
		return b, err
	}
	a.storage.folders.CheckStaging(b.Folder, func(ctx context.Context) bool {
		reading, err := a.readingJob(ctx, 0, job.Running, job.Pausing)
		return err == nil && reading != 0
	})
	b.Speed = a.storage.folders.StagingSpeed(b.Folder)
	return b, nil
}

// FirstBufferCheck measures the disk of the staging folder when the server starts, which is
// after somebody has changed compose.yml. It does nothing if no job has needed a buffer, or if a
// job may begin at any moment.
func (a *App) FirstBufferCheck(ctx context.Context) error {
	soon, err := a.readingJob(ctx, 0, job.Running, job.Pausing, job.Waiting, job.Queued)
	if err != nil || soon != 0 {
		return err
	}
	records, err := a.flows.Since(ctx, time.Now().Add(-buffer.LookBack))
	if err != nil || !buffer.Needed(records) {
		return err
	}
	_, err = a.CheckBuffer(ctx)
	return err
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
