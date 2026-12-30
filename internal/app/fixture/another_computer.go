package fixture

import (
	"fmt"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
)

// The computer workshop has the LTO-5 drive of everyday, and is on only for backups:
// design/screens/DrivesAgent.html and JobsAgent.html. Everything else is as in everyday.
const (
	workshop = "workshop"
	// workshopToken is the name of the token with which it connects.
	workshopToken = "Workshop drive"
	// workshopFrom is its address, from the range for documentation.
	workshopFrom = "192.0.2.40:50112"
	// workshopNetwork is how fast files go there, in bytes per second.
	workshopNetwork = 62e6
)

// workshopSpool is the size of the spool of its drive, workshopDisk how fast the disk of the
// spool is read for the tape, and workshopSince when the computer has connected.
var (
	workshopSpool = 200 * gb
	workshopDisk  = remote.DiskSpeed{Alone: 231e6, Both: 182e6}
	workshopSince = on(19, 2)
)

// garage is a second computer with a drive, from before. It has a token that this tapeshelf does not know,
// and somebody can accept it.
func garage() remote.Knock {
	return remote.Knock{
		ID: "knock_garage", Name: "garage", Program: "tapeshelf/" + version, From: "192.0.2.41",
		Code: "K7QF-3MXA-P2TD", First: on(21, 17), Last: on(21, 23),
	}
}

// anotherComputer is everyday with its drive in workshop, which is connected, while garage knocks. Job 57
// writes through the spool there.
func anotherComputer() *household {
	h := inWorkshop()
	j := h.findJob(57)
	j.Spool = &tape.SpoolState{
		Waiting: 34 * gb, Room: workshopSpool, Writing: true, Stops: 2,
		Speed: tape.SpoolSpeed{Alone: workshopDisk.Alone, Both: workshopDisk.Both, Source: workshopNetwork},
	}
	// The tape gets what waits as fast as the drive writes, while the network brings more.
	j.Progress.Rate = 140e6
	j.Progress.Remaining = time.Duration((j.Progress.Total.Bytes-j.Progress.Done.Bytes)/j.Progress.Rate) * time.Second
	j.Buffer = &job.Buffer{
		Arrived: j.Progress.Done.Bytes + j.Spool.Waiting, Waiting: j.Spool.Waiting, Room: workshopSpool, Runs: true, Stops: j.Spool.Stops, Rate: workshopNetwork,
	}
	// Everything that the job has sent: what the tape has, and what waits in the spool.
	sent := j.Progress.Done.Bytes + j.Spool.Waiting
	h.agents.Agents = []remote.AgentState{{
		Name: workshopToken, From: workshopFrom, Program: "tapeshelf/" + version, Since: workshopSince,
		Computer: remote.Computer{Name: workshop, Version: version, LTFS: "2.4.8.1", Scheme: "http", Power: &remote.PowerState{}},
		Sent:     sent, Took: time.Duration(sent/workshopNetwork) * time.Second,
		Drives: []remote.OfferState{{Info: h.drives[0].DriveInfo, Spool: workshopSpool, Disk: &workshopDisk}},
	}}
	h.agents.Knocks = []remote.Knock{garage()}
	return h
}

// computerOff is everyday with its drive in workshop, which was switched off while job
// 57 wrote. The job waits for the drive, and so do those after it.
func computerOff() *household {
	h := inWorkshop()
	ended := on(21, 20)
	h.agents.Ended = &remote.Event{
		At: ended, Name: workshopToken, From: workshopFrom, Computer: workshop,
		Reason: "the other side does not answer", Silent: true,
	}
	h.drives[0].State, h.drives[0].Job, h.drives[0].Temperature = drives.StateGone, 0, nil
	j := h.findJob(57)
	j.State, j.Wait = job.Waiting, &job.Wait{Reason: job.ReasonDrive, Since: ended}
	return h
}

// inWorkshop is everyday with its drive in workshop.
func inWorkshop() *household {
	h := everyday()
	h.drives[0].Computer = workshop
	// Two facts of the job engine that Everyday leaves out: which drives may run a job that
	// has not ended, which pages ask about a drive on another computer, and at which of its
	// tapes job 57 is, by which the spool names the tape.
	for i, j := range h.jobs {
		if j.FinishedAt == nil {
			h.jobs[i].Drives = []string{h.drives[0].Serial}
		}
	}
	j := h.findJob(57)
	j.TapeIndex = 1
	// The network needs 25 minutes for what the job has sent until now, so it began earlier.
	j.CreatedAt, j.StartedAt = on(20, 56), new(on(20, 57))
	h.agents = remote.HubState{Agents: []remote.AgentState{}}
	return h
}

// findJob returns a job of the household.
func (h *household) findJob(id int64) *job.Job {
	for i := range h.jobs {
		if h.jobs[i].ID == id {
			return &h.jobs[i]
		}
	}
	panic(fmt.Sprintf("there is no job %d", id))
}
