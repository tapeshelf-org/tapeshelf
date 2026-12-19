package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/cleaning"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/selftest"
)

// Drives returns all drives that were ever connected, the oldest first. There may
// be none.
func (a *App) Drives() []drives.Drive { return a.drives.List() }

// Drive returns the drive with a serial number, or a fault.NotFound.
func (a *App) Drive(serial string) (drives.Drive, error) { return a.drives.Get(serial) }

// EjectDrive ejects the tape and returns when it is out, which can take two
// minutes. It goes on when ctx is cancelled, and the drive also when the server
// stops. It is refused while a job uses the drive, but not while a job only waits
// for another tape. Without a tape it does nothing.
func (a *App) EjectDrive(ctx context.Context, serial string) error {
	return a.drives.Eject(ctx, serial)
}

// TestDrive adds a job that writes test data to a blank tape, reads it back and
// erases the tape. It is refused with drive_busy while a job holds the drive, also
// one that waits or is paused, and while there is another test of the drive.
func (a *App) TestDrive(ctx context.Context, serial string) (*job.Job, error) {
	return a.QueueJob(ctx, selftest.Spec(serial))
}

// CleanDrive adds a job that goes before the queue, ejects the tape that is in the drive and
// waits until somebody has inserted a cleaning cartridge. It is refused while another job
// keeps the drive and waits, because the cartridge can be inserted at once then.
func (a *App) CleanDrive(ctx context.Context, serial string) (*job.Job, error) {
	return a.QueueJob(ctx, cleaning.Spec(serial))
}
