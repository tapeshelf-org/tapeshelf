package fixture

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Jobs lists them in the order of the real queue. All of them fit on one page.
func (a *App) Jobs(_ context.Context, states []job.State, _ paging.Request) (paging.Page[job.Job], error) {
	all := slices.Clone(a.home.jobs)
	if len(states) > 0 {
		all = slices.DeleteFunc(all, func(j job.Job) bool { return !slices.Contains(states, j.State) })
	}
	return paging.Page[job.Job]{Items: all}, nil
}

// Job returns one job.
func (a *App) Job(_ context.Context, id int64) (*job.Job, error) {
	for _, j := range a.home.jobs {
		if j.ID == id {
			return &j, nil
		}
	}
	return nil, fault.New(fault.NotFound, "There is no job %d.", id)
}

// JobLog has what the steps of the job say.
func (a *App) JobLog(ctx context.Context, id int64) (lines []job.LogLine, _ error) {
	j, err := a.Job(ctx, id)
	if err != nil {
		return nil, err
	}
	at := j.CreatedAt
	if j.FinishedAt != nil {
		at = *j.FinishedAt
	}
	for _, s := range j.Steps {
		if s.Detail != "" {
			lines = append(lines, job.LogLine{At: at, Text: s.Detail})
		}
	}
	return lines, nil
}

// JobTimes says about the jobs in the queue what Overview says, too.
func (a *App) JobTimes(_ context.Context, jobs []job.Job) (map[int64]app.JobTime, error) {
	times := map[int64]app.JobTime{}
	for _, j := range jobs {
		if j.Progress == nil {
			continue
		}
		total := j.Progress.Total.Bytes
		switch {
		case j.State == job.Running:
			times[j.ID] = app.JobTime{Write: j.Progress.Remaining, Verify: reading(total)}
		case j.Kind == "copy":
			times[j.ID] = app.JobTime{Read: reading(total), Write: reading(total), Verify: reading(total)}
		default:
			times[j.ID] = app.JobTime{Write: a.home.writing(total), Verify: reading(total)}
		}
	}
	return times, nil
}

// JobSetbacks returns what has held up jobs of the history.
func (a *App) JobSetbacks(context.Context, []job.Job) (map[int64][]app.Setback, error) {
	return a.home.setbacks, nil
}

// JobsUnderWay returns how many jobs have begun and not ended.
func (a *App) JobsUnderWay(context.Context) (int64, error) {
	n := int64(0)
	for _, j := range a.home.jobs {
		switch j.State {
		case job.Running, job.Pausing, job.Waiting, job.Paused, job.Stopped:
			n++
		}
	}
	return n, nil
}

// Drives returns the drives of the household.
func (a *App) Drives() []drives.Drive { return slices.Clone(a.home.drives) }

func (a *App) CannotRead(t library.Tape) bool { return drives.NoneReads(a.home.drives, t.Generation) }

func (a *App) RefusedDrives() []drives.Refused { return nil }

// Drive returns one drive.
func (a *App) Drive(serial string) (drives.Drive, error) {
	for _, d := range a.home.drives {
		if d.Serial == serial {
			return d, nil
		}
	}
	return drives.Drive{}, fault.New(fault.NotFound, "There is no drive %s.", serial)
}

// The actions.

func (a *App) PauseJob(context.Context, int64) (*job.Job, error)  { return nil, Refused() }
func (a *App) ResumeJob(context.Context, int64) (*job.Job, error) { return nil, Refused() }
func (a *App) CancelJob(context.Context, int64) (*job.Job, error) { return nil, Refused() }
func (a *App) RunJobNow(context.Context, int64) (*job.Job, error) { return nil, Refused() }
func (a *App) RemoveJob(context.Context, int64) error             { return Refused() }
func (a *App) EjectDrive(context.Context, string, string) error   { return Refused() }
func (a *App) KeepTape(context.Context, string, string) error     { return Refused() }
func (a *App) MoveJob(context.Context, int64, job.Direction) (*job.Job, error) {
	return nil, Refused()
}
func (a *App) SkipJob(context.Context, int64, *time.Time) (*job.Job, error) {
	return nil, Refused()
}
func (a *App) SnoozeJob(context.Context, int64, time.Duration, *time.Time) (*job.Job, error) {
	return nil, Refused()
}
