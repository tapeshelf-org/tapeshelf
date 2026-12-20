package app

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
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
	// ToCheck are the tapes that the drive should be able to read and has neither written nor checked,
	// also if nobody has asked for a check.
	ToCheck []string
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
	check, left, err := a.driveCheck(ctx, serial)
	return DriveHistory{Serial: serial, History: h, Check: check, ToCheck: left}, err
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

// driveCheck returns what a drive has checked, or nil if nobody has asked for it, and the tapes that are
// left.
func (a *App) driveCheck(ctx context.Context, serial string) (c *DriveCheck, toCheck []string, err error) {
	if a.driveChecks == nil {
		return nil, nil, nil
	}
	d, err := a.drives.Get(serial)
	if err != nil {
		return nil, nil, err
	}
	results, left, err := a.driveChecks.Results(ctx, d.DriveInfo)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range left {
		toCheck = append(toCheck, t.ID)
	}
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, unfinished, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, nil, err
	}
	c = &DriveCheck{Files: drivecheck.Files, Left: toCheck}
	i := slices.IndexFunc(page.Items, func(j job.Job) bool { return j.Kind == drivecheck.Name && j.OnlyDrive == serial })
	if i < 0 && len(results) == 0 {
		return nil, toCheck, nil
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
	return c, toCheck, nil
}

// UseDriveDevice sets where tapeshelf looks for drives. Call it before anything else.
func (a *App) UseDriveDevice(device string) { a.driveDevice = device }

// DriveDevice is where tapeshelf looks for drives: config.AnyDrive, the path of one device,
// or "" if it does not look at all.
func (a *App) DriveDevice() string { return a.driveDevice }

// DriveWork is what becomes of the jobs with the roles that the drives have.
type DriveWork struct {
	// NoNewVolumes means that drives get jobs, but that none of them begins a tape.
	NoNewVolumes bool
	// Stuck are open tapes that a drive could write, but that get nothing new because of the roles.
	Stuck []string
	// Queued has the jobs in the queue by the serial numbers of the drives that may run them next, and
	// Nobody those that no drive may run.
	Queued map[string][]int64
	Nobody []int64
}

// DriveWork returns that for the drives as they are now.
func (a *App) DriveWork(ctx context.Context) (DriveWork, error) {
	tapes, err := a.library.Tapes(ctx)
	if err != nil {
		return DriveWork{}, err
	}
	page, err := a.jobs.List(ctx, []job.State{job.Queued}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return DriveWork{}, err
	}
	return WorkOf(a.drives.List(), tapes, page.Items), nil
}

// WorkOf is DriveWork for drives, tapes and jobs in the queue that the caller has.
func WorkOf(all []drives.Drive, tapes []library.Tape, queued []job.Job) DriveWork {
	w := DriveWork{Queued: map[string][]int64{}}
	chosen := drives.ChosenOf(all)
	if len(chosen) == 0 {
		return w // nobody has chosen one, and the pages say so
	}
	can := collection.TapesFor(all)
	w.NoNewVolumes = can.New == 0
	for _, t := range tapes {
		writable := slices.ContainsFunc(chosen, func(d drives.Drive) bool { return d.Generation.Writes(t.Generation) })
		if t.CanGetMore() && !t.Leaving && writable && !can.Append(t.Generation) {
			w.Stuck = append(w.Stuck, t.ID)
		}
	}
	for _, j := range queued {
		for _, serial := range j.Drives {
			w.Queued[serial] = append(w.Queued[serial], j.ID)
		}
		if len(j.Drives) == 0 {
			w.Nobody = append(w.Nobody, j.ID)
		}
	}
	return w
}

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

// CopiesDirectly reports whether one drive can write a copy of a tape while another one reads it, for
// the tapes that one of these drives writes.
func CopiesDirectly(list []drives.Drive) bool {
	for _, tape := range list {
		for _, writes := range list {
			for _, reads := range list {
				if drives.Couple(writes, reads, tape.Generation, 0, tape.Generation) {
					return true
				}
			}
		}
	}
	return false
}
