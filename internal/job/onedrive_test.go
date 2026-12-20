package job

import (
	"context"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// driveFor is a drive that is alone, for the tests that are about one drive.
type driveFor struct {
	serial string
	role   drives.Role
}

func (d driveFor) fleet() *fleet {
	f, _ := fleetOf(context.Background(), nil, []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: d.serial}, Role: d.role}})
	return f
}

func next(jobs []*gen.Job, d driveFor, look func(*gen.Job) Sight) (take, giveBack *gen.Job) {
	return d.fleet().next(jobs, d.serial, look)
}

func needs(jobs []*gen.Job, d driveFor, tape string, blank bool, before time.Time) int64 {
	return d.fleet().needs(jobs, d.serial, tape, blank, before)
}
