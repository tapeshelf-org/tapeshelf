package fixture

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// TapeRoom is that of the tape. In the sample data, a tape has nothing yet of the job that
// writes to it now: T008 has the 1.15 TB of the mockups, from before job 57, and T001 of the
// fresh install is empty.
func (a *App) TapeRoom(ctx context.Context, id string, writer *job.Job) (app.TapeRoom, error) {
	t, err := a.Tape(ctx, id)
	if err != nil {
		return app.TapeRoom{}, err
	}
	return app.RoomOf(t, writer, false), nil
}
