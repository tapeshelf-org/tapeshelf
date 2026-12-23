package app

import (
	"context"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// DriveChange is what is different when a drive gets the jobs in place of another one, or next to
// it. Then From is empty, because nobody loses them.
type DriveChange struct {
	drives.Change
	// Roles are the roles that change, without those of From.
	Roles []drives.RoleOf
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
	// AdoptAdd means that both get jobs. See drives.Registry.Add for their roles.
	AdoptAdd AdoptMode = "add"
)

func (m AdoptMode) check() error {
	if m == AdoptReplace || m == AdoptAdd {
		return nil
	}
	return fault.Invalid("mode", "must be replace or add.")
}

// DriveChange returns what AdoptDrive changes. A drive that is not connected is tape.ErrDriveGone.
func (a *App) DriveChange(ctx context.Context, serial string, mode AdoptMode) (DriveChange, error) {
	if mode == AdoptAdd {
		return a.driveAddition(ctx, serial)
	}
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
	var roles []drives.RoleOf
	if !c.Nothing() {
		roles = []drives.RoleOf{{Serial: serial, Role: drives.RoleAll}}
	}
	return DriveChange{c, roles, tapes, blank.Count != nil && before != 0 && !c.To.Generation.Writes(before)}, nil
}

func (a *App) driveAddition(ctx context.Context, serial string) (DriveChange, error) {
	c, err := a.drives.AddTo(serial)
	if err != nil {
		return DriveChange{}, err
	}
	tapes, err := a.library.Drive(ctx, c.To.Generation)
	if err != nil {
		return DriveChange{}, err
	}
	tapes.Closes = nil // the other drive goes on with them
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return DriveChange{}, err
	}
	before, after := writers(append(c.With, c.To), c.Roles)
	return DriveChange{drives.Change{To: c.To}, c.Roles, tapes, blank.Count != nil && before != 0 && !after.Writes(before)}, nil
}

// writers returns the generation of new tapes before and after a change of roles, or 0 if nobody
// writes any.
func writers(all []drives.Drive, roles []drives.RoleOf) (before, after tape.Generation) {
	for _, d := range all {
		role := d.Role
		for _, r := range roles {
			if r.Serial == d.Serial {
				role = r.Role
			}
		}
		if d.Role.Allows(drives.NewVolumes) {
			before = max(before, d.Generation)
		}
		if role.Allows(drives.NewVolumes) {
			after = max(after, d.Generation)
		}
	}
	return before, after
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
	c, err := a.DriveChange(ctx, serial, mode)
	if err != nil {
		return DriveChange{}, err
	}
	return c, a.jobs.MayTakeOver(ctx, c.Change)
}

// AdoptDrive gives jobs to a drive.
//
// With AdoptReplace it gets all of them, also those that have begun with another one. The other
// one gets nothing any more, also if it comes back, until somebody chooses it again. Doing it
// twice changes nothing more.
//
// With AdoptAdd, both get jobs. No job at work is touched, so there can be one. One that waits for a
// tape and has written nothing goes to the new drive if it belongs there now.
//
// docs/product.md, "Another drive takes over", says what happens to the jobs and to the tapes.
// All of it is one transaction. It is refused while a job runs on the other drive.
func (a *App) AdoptDrive(ctx context.Context, serial string, mode AdoptMode) (drives.Drive, error) {
	defer a.DrivesUsed()
	if err := mode.check(); err != nil {
		return drives.Drive{}, err
	}
	if mode == AdoptAdd {
		added, err := a.drives.Add(serial, func(c drives.Addition, store drives.Store) error {
			before, after := writers(append(c.With, c.To), c.Roles)
			return a.jobs.ChangeRoles(ctx, a.library.WritingNow(after, before, store))
		})
		if err != nil {
			return added.To, err
		}
		return added.To, a.followChoices(ctx, job.Waiting)
	}
	c, err := a.drives.Choose(serial, func(c drives.Change, store drives.Store) error {
		return a.jobs.TakeOver(ctx, c, a.library.TakingOver(c.To.Generation, writer(c), store))
	})
	return c.To, err
}

// SetDriveRole says which jobs a drive gets from now on. A job that has begun to write goes on as
// before, and one that has not goes to another drive if this one may not do it any more.
// version is the one that the caller has read.
func (a *App) SetDriveRole(ctx context.Context, serial string, version int64, role drives.Role) (drives.Drive, error) {
	defer a.DrivesUsed()
	d, err := a.drives.SetRole(serial, version, role, func(store drives.Store) error {
		before, after := writers(a.drives.List(), []drives.RoleOf{{Serial: serial, Role: role}})
		return a.jobs.ChangeRoles(ctx, a.library.WritingNow(after, before, store))
	})
	if err != nil {
		return d, err
	}
	return d, a.followChoices(ctx, job.Waiting)
}

// DismissDrive ends the question what to do with a new drive, without giving it any jobs.
func (a *App) DismissDrive(ctx context.Context, serial string) (drives.Drive, error) {
	return a.drives.Dismiss(ctx, serial)
}
