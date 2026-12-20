package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// DriveChange is what is different when a drive gets the jobs in place of another one.
type DriveChange struct {
	drives.Change
	// Tapes says what the drive can do with the tapes of the library.
	Tapes library.ForDrive
	// CountBlank means that the drive cannot write the blank tapes that were meant for the
	// old one, so somebody has to count them again.
	CountBlank bool
}

// AdoptMode says what becomes of the drive that gets the jobs now.
type AdoptMode string

const (
	// AdoptReplace means that it gets none any more.
	AdoptReplace AdoptMode = "replace"
	// AdoptAdd means that both get jobs. That comes with tapeshelf-hrr.
	AdoptAdd AdoptMode = "add"
)

func (m AdoptMode) check() error {
	switch m {
	case AdoptReplace:
		return nil
	case AdoptAdd:
		return fault.Invalid("mode", "must be replace. tapeshelf works with one drive at a time so far.")
	}
	return fault.Invalid("mode", "must be replace.")
}

// DriveChange returns what AdoptDrive changes. A drive that is not connected is tape.ErrDriveGone.
func (a *App) DriveChange(ctx context.Context, serial string) (DriveChange, error) {
	c, err := a.drives.ChangeTo(serial)
	if err != nil {
		return DriveChange{}, err
	}
	tapes, err := a.library.Drive(ctx, c.To.Generation)
	if err != nil {
		return DriveChange{}, err
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return DriveChange{}, err
	}
	before := writer(c)
	return DriveChange{c, tapes, blank.Count != nil && before != 0 && !c.To.Generation.Writes(before)}, nil
}

// writer returns the generation of the drive that wrote the tapes until now, or 0.
func writer(c drives.Change) (g tape.Generation) {
	for _, d := range c.From {
		g = max(g, d.Generation)
	}
	return g
}

// TryAdoptDrive returns DriveChange, or the error that AdoptDrive would return now.
func (a *App) TryAdoptDrive(ctx context.Context, serial string, mode AdoptMode) (DriveChange, error) {
	if err := mode.check(); err != nil {
		return DriveChange{}, err
	}
	c, err := a.DriveChange(ctx, serial)
	if err != nil {
		return DriveChange{}, err
	}
	return c, a.jobs.MayTakeOver(ctx, c.Change)
}

// AdoptDrive gives all jobs to a drive, also those that have begun with another one. The other
// one gets nothing any more, also if it comes back, until somebody chooses it again. Doing it
// twice changes nothing more.
//
// docs/product.md, "Another drive takes over", says what happens to the jobs and to the tapes.
// All of it is one transaction. It is refused while a job runs on the other drive.
func (a *App) AdoptDrive(ctx context.Context, serial string, mode AdoptMode) (drives.Drive, error) {
	if err := mode.check(); err != nil {
		return drives.Drive{}, err
	}
	c, err := a.drives.Choose(serial, func(c drives.Change, store drives.Store) error {
		return a.jobs.TakeOver(ctx, c, a.library.TakingOver(c.To.Generation, writer(c), store))
	})
	return c.To, err
}
