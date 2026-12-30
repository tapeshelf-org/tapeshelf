package fixture

import (
	"context"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/switchoff"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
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

// ComputerStatus is empty, because nobody has chosen that a computer is switched off by itself.
func (a *App) ComputerStatus(string) switchoff.Status { return switchoff.Status{} }

// DriveComputers is DriveAgents, for the same reason.
func (a *App) DriveComputers() app.DriveComputers {
	return app.DriveComputers{HubState: a.DriveAgents()}
}

// PowerOffComputer is refused, as every other action.
func (a *App) PowerOffComputer(context.Context, string) error { return Refused() }

// AcceptComputer is refused, as every other action.
func (a *App) AcceptComputer(context.Context, string) (token.Token, error) {
	return token.Token{}, Refused()
}

// DrivesUsed does nothing.
func (a *App) DrivesUsed() {}
