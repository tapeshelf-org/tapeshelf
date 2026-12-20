package app

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking/drivecheck"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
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
	if err != nil {
		return DriveHistory{}, err
	}
	check, err := a.driveCheck(ctx, serial)
	return DriveHistory{Serial: serial, History: h, Check: check}, err
}

// CheckDrive adds a job that finds out whether a drive can read tapes that others have written: some
// tapes, or all that the drive has neither written nor checked.
func (a *App) CheckDrive(ctx context.Context, serial string, tapes []string) (*job.Job, error) {
	params, err := json.Marshal(drivecheck.Request{Drive: serial, Tapes: tapes})
	if err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, job.Spec{Kind: drivecheck.Name, Params: params})
}

// driveCheck returns what a drive has checked, or nil if nobody has asked for it.
func (a *App) driveCheck(ctx context.Context, serial string) (*DriveCheck, error) {
	if a.driveChecks == nil {
		return nil, nil
	}
	d, err := a.drives.Get(serial)
	if err != nil {
		return nil, err
	}
	results, left, err := a.driveChecks.Results(ctx, d.DriveInfo)
	if err != nil {
		return nil, err
	}
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, unfinished, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	c := &DriveCheck{Files: drivecheck.Files}
	for _, t := range left {
		c.Left = append(c.Left, t.ID)
	}
	i := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind == drivecheck.Name && j.OnlyDrive == serial })
	if i < 0 && len(results) == 0 {
		return nil, nil
	}
	var open []string
	if i >= 0 {
		c.Job, open = page.Items[i].ID, page.Items[i].Tapes
	}
	for _, r := range results {
		if i >= 0 && slices.Contains(open, r.Tape.ID) && r.At.Before(page.Items[i].CreatedAt.Truncate(time.Second)) {
			continue // the job checks it once more
		}
		open = slices.DeleteFunc(slices.Clone(open), func(id string) bool { return id == r.Tape.ID })
		c.Checked = append(c.Checked, CheckedTape{Tape: r.Tape.ID, Name: r.Tape.Name, Readable: r.Readable, At: r.At, Files: r.Files, Unreadable: r.Unreadable})
	}
	if len(open) > 0 {
		c.Next = open[0]
	}
	c.Total = len(c.Checked) + len(open)
	return c, nil
}

// UseDriveDevice sets where tapeshelf looks for drives. Call it before anything else.
func (a *App) UseDriveDevice(device string) { a.driveDevice = device }

// DriveDevice is where tapeshelf looks for drives: config.AnyDrive, the path of one device,
// or "" if it does not look at all.
func (a *App) DriveDevice() string { return a.driveDevice }

// ManyDrives reports whether the pages offer to let two drives work at the same time. They do so
// with tapeshelf-hrr.5. Until then only the API does.
func (a *App) ManyDrives() bool { return false }

// DriveCheck is how far a drive has read the tapes that other drives have written.
type DriveCheck struct {
	Files   int // that it reads from each tape
	Checked []CheckedTape
	Next    string // the number of the tape that comes next, or "" at the end
	Total   int    // tapes
	// Job is the one that checks them now, or 0. Left are the tapes that the drive should be able to
	// read and has neither written nor checked, also without a job.
	Job  int64
	Left []string
}

// CheckedTape is a tape that a drive has tried to read.
type CheckedTape struct {
	Tape, Name string
	Readable   bool
	At         time.Time
	// Unreadable of these Files did not come back as they were written. Without any, LTFS could
	// not open the tape.
	Files, Unreadable int
}
