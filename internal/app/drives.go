package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Drives returns all drives that were ever connected, the oldest first. There may
// be none.
func (a *App) Drives() []drives.Drive { return a.drives.List() }

// Drive returns the drive with a serial number, or a fault.NotFound.
func (a *App) Drive(serial string) (drives.Drive, error) { return a.drives.Get(serial) }

// EjectDrive ejects the tape and returns when it is out, which can take two
// minutes. It goes on when ctx is cancelled. It is refused while a job uses the
// drive, but not while a job only waits for another tape. Without a tape it does
// nothing.
func (a *App) EjectDrive(ctx context.Context, serial string) error {
	return a.drives.Eject(ctx, serial)
}
