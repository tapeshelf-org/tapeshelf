package app

import (
	"context"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/cleaning"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

// Drives returns all drives that were ever connected, the oldest first. There may
// be none.
func (a *App) Drives() []drives.Drive {
	if a.drives == nil {
		return nil // in tests without a drive
	}
	list := a.drives.List()
	off := a.DriveAgents().Off
	for i := range list {
		list[i].OffSince = offSince(list[i], off)
	}
	return list
}

// NeedYou counts the computers and drives on the page Drives that wait for a person: a computer that can
// be accepted, and a drive with an active TapeAlert flag or without a decision. It is the number next to Drives
// in the menu.
// The page decides with the same methods what it asks for, so the two agree. No drive is asked.
func NeedYou(hub remote.HubState, list []drives.Drive) (n int) {
	for _, k := range hub.Knocks {
		if k.CanBeAccepted() {
			n++
		}
	}
	for _, d := range list {
		if d.NeedsYou() {
			n++
		}
	}
	return n
}

// offSince is drives.Drive.OffSince. off is remote.HubState.Off.
func offSince(d drives.Drive, off map[string]time.Time) time.Time {
	if d.State != drives.StateGone || d.Computer == "" {
		return time.Time{}
	}
	return off[d.Computer]
}

// CannotRead says that no drive here can read a tape, so nothing that has to read it is possible.
// A page says so in place of the button.
func (a *App) CannotRead(t library.Tape) bool {
	return a.drives != nil && drives.NoneReads(a.drives.List(), t.Generation) // it is nil in tests without a drive
}

// RefusedDrives returns the drives that are connected but that tapeshelf cannot use, such as
// an LTO-4 drive. No other method knows them.
func (a *App) RefusedDrives() []drives.Refused { return a.drives.Refused() }

// ListedDrive is a drive for a list of everything that is connected. If Refusal is not "",
// only its DriveInfo has a meaning.
type ListedDrive struct {
	drives.Drive
	Refusal string
}

// ListDrives returns Drives, and then RefusedDrives.
func (a *App) ListDrives() (all []ListedDrive) {
	for _, d := range a.Drives() {
		all = append(all, ListedDrive{Drive: d})
	}
	for _, d := range a.RefusedDrives() {
		all = append(all, ListedDrive{drives.Drive{DriveInfo: d.DriveInfo}, d.Why})
	}
	return all
}

// ListedDrive returns a drive by its serial number, also one that cannot be used.
func (a *App) ListedDrive(serial string) (ListedDrive, error) {
	d, err := a.Drive(serial)
	if err != nil {
		for _, one := range a.ListDrives() {
			if one.Serial == serial {
				return one, nil
			}
		}
	}
	return ListedDrive{Drive: d}, err
}

// Drive returns the drive with a serial number, or a fault.NotFound.
func (a *App) Drive(serial string) (drives.Drive, error) {
	d, err := a.drives.Get(serial)
	d.OffSince = offSince(d, a.DriveAgents().Off)
	return d, err
}

// EjectDrive ejects the tape and returns when it is out, which can take two
// minutes. It goes on when ctx is cancelled, and the drive also when the server
// stops. It is refused while a job uses the drive, but not while a job only waits
// for another tape. Without a tape it does nothing.
//
// stay is drives.Loaded.Stay of the tape that the caller has seen, so that no other one is
// ejected that somebody has inserted since. With "", it is whatever tape is in the drive.
func (a *App) EjectDrive(ctx context.Context, serial, stay string) error {
	defer a.DrivesUsed()
	return a.drives.EjectStay(ctx, serial, stay)
}

// KeepTape leaves the tape in the drive that tapeshelf would eject by itself, until somebody
// takes it out. stay is as for EjectDrive. It is refused if tapes are not ejected, and when the
// tape is on its way out.
func (a *App) KeepTape(ctx context.Context, serial, stay string) error {
	defer a.DrivesUsed()
	return a.ejector.Keep(ctx, serial, stay)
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
