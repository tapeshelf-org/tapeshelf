package fixture

import (
	"context"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// stagingDir is the buffer for slow folders, and the room for copies.
const stagingDir = "/staging"

// In the fresh install, nothing is mounted at the staging folder yet, and the files of the first
// job come in fits and starts. So this is the scenario with the question about a buffer.

func (h *household) stagingFree() int64 {
	if h.noStaging {
		return 0
	}
	return 1800 * gb
}

// ownStaging returns the staging folder.
func (a *App) ownStaging() storage.OwnFolder {
	o := storage.OwnFolder{Path: stagingDir, Use: storage.StagingFolder, Kind: storage.Local}
	if a.home.noStaging {
		o.State = storage.Missing
		return o
	}
	o.Filesystem, o.State, o.FreeBytes, o.Disk = "ext4", storage.Available, a.home.stagingFree(), "device sdb"
	return o
}

// unsteady is what job 1 of the fresh install has counted while it read many small files.
func (a *App) unsteady() []buffer.Record {
	j := a.home.jobs[0]
	if !a.home.noStaging || j.Progress == nil || j.Progress.Rate == 0 {
		return nil // or it has not read anything yet
	}
	written := j.Progress.Done.Bytes
	took := time.Duration(written/j.Progress.Rate) * time.Second
	return []buffer.Record{{
		Job: j.ID, Source: storageDir + "/projects", At: Now, Tape: buffer.TapeFor(5),
		Flow: pipeline.Flow{
			Bytes: written, Took: took, Stops: 46, Idle: 4 * time.Minute, Read: written, ReadTime: took,
		},
	}}
}

// Buffer has the advice of the package buffer.
func (a *App) Buffer(ctx context.Context) (app.Buffer, error) {
	settings, err := a.Settings(ctx)
	if err != nil {
		return app.Buffer{}, err
	}
	const generation = 5 // of the drive that gets the jobs in all scenarios
	least := tape.Generation(generation).Slowest()
	now := buffer.Now{
		At: Now, Folder: a.ownStaging(), Mounts: mounts(), Generation: generation,
		Size: int64(settings.Writing.StagingGB.Value) * gb, StageBelow: settings.Writing.StageBelow(least), Always: settings.Writing.StageAlways.Value,
	}
	b := app.Buffer{
		Folder: now.Folder, Speed: storage.DiskSpeed{State: storage.NotMeasured}, Least: least, Size: now.Size, StageBelow: now.StageBelow, Always: now.Always,
		Sources: buffer.Advise(a.unsteady(), now),
	}
	if now.Folder.State == storage.Available {
		b.Speed = storage.DiskSpeed{State: storage.Measured, Write: 198e6, Read: 212e6, MeasuredAt: on(19, 35)}
	}
	return b, nil
}

func (a *App) BufferNews(ctx context.Context) (app.Buffer, error) {
	b, err := a.Buffer(ctx)
	b.Sources = buffer.News(b.Sources, Now)
	return b, err
}

func (a *App) CheckBuffer(context.Context) (app.Buffer, error) { return app.Buffer{}, Refused() }

func (a *App) AnswerBuffer(context.Context, string, buffer.Answer) (app.Buffer, error) {
	return app.Buffer{}, Refused()
}
