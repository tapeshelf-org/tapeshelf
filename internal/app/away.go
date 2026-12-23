package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
)

// DriveAgents says which computers with tape drives are connected, what runs there, and what
// happened last; see remote.Hub.State. It is empty without a Hub.
func (a *App) DriveAgents() remote.HubState {
	if a.agents == nil {
		return remote.HubState{Agents: []remote.AgentState{}}
	}
	return a.agents.State()
}

// Away is what waits for another computer with a drive that is not connected, such as one that is
// on only for backups. docs/drive-agent.md has the design.
type Away struct {
	// Jobs are the jobs that wait for it, in the order of the queue. Each of them could run on no
	// drive but on one of those computers.
	Jobs []job.Job
	// Computers are the names of those computers, each once.
	Computers []string
	// Time is about how long the jobs take once the drive is there, or 0 if nobody can say.
	Time time.Duration
	// Since is when the connection of such a computer has ended, or zero if nobody knows, because
	// it has not connected since tapeshelf has started. Off says that tapeshelf has switched all of
	// them off, the last one at Since.
	Since time.Time
	Off   bool
}

// waitingForADrive are the states of a job that runs as soon as its drive is there. A paused or a
// stopped one waits for the user, and a scheduled one for its time.
var waitingForADrive = []job.State{job.Queued, job.Waiting}

// Away returns the jobs that wait for the computer with their drive. It is empty while the computer
// is connected, and when the jobs wait for something else.
func (a *App) Away(ctx context.Context) (Away, error) {
	var away Away
	list := a.drives.List()
	if !slices.ContainsFunc(list, func(d drives.Drive) bool { return d.Computer != "" && d.State == drives.StateGone }) {
		return away, nil // the usual case, without a query
	}
	page, err := a.jobs.List(ctx, waitingForADrive, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return away, err
	}
	for _, j := range page.Items {
		if computers, ok := awayFor(j, list); ok && !j.Cancelling {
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
	away.see(a.DriveAgents())
	times, err := a.JobTimes(ctx, away.Jobs)
	for _, t := range times {
		away.Time += t.Sum()
	}
	return away, err
}

// see fills in Since and Off.
func (away *Away) see(hub remote.HubState) {
	away.Off = true
	var last time.Time
	for _, c := range away.Computers {
		at, off := hub.Off[c]
		away.Off = away.Off && off
		if at.After(last) {
			last = at
		}
	}
	if away.Off {
		away.Since = last
	} else if e := hub.Ended; e != nil && slices.Contains(away.Computers, e.Computer) {
		away.Since = e.At
	}
}

// awayFor says whether every drive that may run a job is gone, and which of them are in other
// computers. A job that waits for a tape counts too: nobody can insert one before the computer is on.
func awayFor(j job.Job, list []drives.Drive) (computers []string, ok bool) {
	candidates := j.Drives
	if j.HoldsDrive && j.Drive != "" {
		candidates = []string{j.Drive}
	}
	for _, serial := range candidates {
		i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == serial })
		if i < 0 || list[i].State != drives.StateGone {
			return nil, false
		}
		if c := list[i].Computer; c != "" && !slices.Contains(computers, c) {
			computers = append(computers, c)
		}
	}
	return computers, len(computers) > 0
}
