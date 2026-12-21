package fixture

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
)

// Only AnotherComputer and ComputerOff have a drive on another computer; another_computer.go
// has its facts. The drives of the others are in the NAS.

// Away returns the jobs that wait for the computer with their drive, as app.App.Away does.
func (a *App) Away(ctx context.Context) (app.Away, error) {
	var away app.Away
	for _, j := range a.home.jobs {
		if j.State != job.Queued && j.State != job.Waiting || j.Cancelling {
			continue
		}
		if computers, ok := a.awayFor(j); ok {
			away.Jobs = append(away.Jobs, j)
			for _, c := range computers {
				if !slices.Contains(away.Computers, c) {
					away.Computers = append(away.Computers, c)
				}
			}
		}
	}
	if len(away.Jobs) == 0 {
		return away, nil
	}
	if e := a.home.agents.Ended; e != nil && slices.Contains(away.Computers, e.Computer) {
		away.Since = e.At
	}
	times, err := a.JobTimes(ctx, away.Jobs)
	for _, t := range times {
		away.Time += t.Sum()
	}
	return away, err
}

// awayFor says whether every drive that may run a job is gone, and which of them are in other
// computers.
func (a *App) awayFor(j job.Job) (computers []string, ok bool) {
	candidates := j.Drives
	if j.HoldsDrive && j.Drive != "" {
		candidates = []string{j.Drive}
	}
	for _, serial := range candidates {
		d, err := a.Drive(serial)
		if err != nil || d.State != drives.StateGone {
			return nil, false
		}
		if d.Computer != "" && !slices.Contains(computers, d.Computer) {
			computers = append(computers, d.Computer)
		}
	}
	return computers, len(computers) > 0
}

// DriveAgents returns the computers with drives that are connected, and what happened last.
func (a *App) DriveAgents() remote.HubState {
	s := a.home.agents
	s.Agents = slices.Clone(s.Agents)
	if s.Agents == nil {
		s.Agents = []remote.AgentState{}
	}
	return s
}
