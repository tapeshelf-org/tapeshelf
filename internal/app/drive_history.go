package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// DriveHistory is what tapeshelf remembers about a drive, besides what the drive itself
// says in drives.Drive.
type DriveHistory struct {
	Serial string
	drives.History
	// Check is the compatibility check of a drive that came later, or nil if there was
	// none.
	Check *DriveCheck
}

// DriveHistories has an entry for every drive in Drives. It reads a few rows for each.
func (a *App) DriveHistories(ctx context.Context) ([]DriveHistory, error) {
	var all []DriveHistory
	for _, d := range a.drives.List() {
		one, err := a.DriveHistory(ctx, d.Serial)
		if err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, nil
}

// DriveHistory returns that of one drive.
func (a *App) DriveHistory(ctx context.Context, serial string) (DriveHistory, error) {
	h, err := a.drives.History(ctx, serial)
	return DriveHistory{Serial: serial, History: h}, err
}

// UseDriveDevice sets where tapeshelf looks for drives. Call it before anything else.
func (a *App) UseDriveDevice(device string) { a.driveDevice = device }

// DriveDevice is where tapeshelf looks for drives: config.AnyDrive, the path of one device,
// or "" if it does not look at all.
func (a *App) DriveDevice() string { return a.driveDevice }

// ManyDrives reports whether two drives can get jobs at the same time. They cannot yet
// (tapeshelf-hrr), so a drive can only take the place of the other one.
func (a *App) ManyDrives() bool { return false }

// DriveCheck is how far a drive has read the tapes that other drives have written.
type DriveCheck struct {
	Files   int // that it reads from each tape
	Checked []CheckedTape
	Next    string // the number of the tape that comes next, or "" at the end
	Total   int    // tapes
}

// CheckedTape is a tape that a drive has tried to read.
type CheckedTape struct {
	Tape, Name string
	Readable   bool
}
