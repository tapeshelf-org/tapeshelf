package jobs

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// A job that writes to a drive on another computer says what waits there, and which part of the
// way is the slowest: design/screens/JobsAgent.html.
func TestJobOnAnotherComputer(t *testing.T) {
	info := tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 3000", Generation: 5, Computer: "workshop"}
	hub := remote.HubState{Agents: []remote.AgentState{{
		Computer: remote.Computer{Name: "workshop"}, Sent: 1_210e9, Took: 19516 * time.Second,
		Drives: []remote.OfferState{{Info: info, Spool: 200e9}},
	}}}
	writes := job.Job{
		ID: 57, Title: "PS5: 2 new items → Vol. 3", State: job.Running, HoldsDrive: true, Drive: info.Serial, Tapes: []string{"T008"}, TapeIndex: 1,
		Steps: []job.Step{{Name: job.StepWrite, State: job.StepRunning}},
		Spool: &tape.SpoolState{Waiting: 34e9, Room: 200e9, Writing: true, Stops: 2, Speed: tape.SpoolSpeed{Alone: 231e6, Both: 182e6, Source: 62e6}},
	}
	list := []drives.Drive{{DriveInfo: info, State: drives.StateBusy}}
	vm := withSpools(newRunningCard([]job.Job{writes}, list, nil, golden.Now), []job.Job{writes}, list, hub)
	if c := vm.Cards[0]; c.Spool != "34 GB wait in the spool on workshop." || c.Way == nil {
		t.Errorf("%+v", c)
	}
	golden.Check(t, "running-card-spool", RunningCard(vm))

	// Without a measured network, the advice is left out.
	if c := withSpools(newRunningCard([]job.Job{writes}, list, nil, golden.Now), []job.Job{writes}, list, remote.HubState{}).Cards[0]; c.Way != nil || c.Spool == "" {
		t.Errorf("without the computer: %+v", c)
	}

	// The connection has ended: the job waits for its drive, and the computer goes on alone.
	waits := writes
	waits.State, waits.Spool, waits.Wait = job.Waiting, nil, &job.Wait{Reason: job.ReasonDrive, Since: golden.Now}
	list[0].State = drives.StateGone
	vm = withSpools(newRunningCard([]job.Job{waits}, list, nil, golden.Now), []job.Job{waits}, list, remote.HubState{})
	if c := vm.Cards[0]; !strings.Contains(c.Spool, "goes on alone") || c.Way != nil {
		t.Errorf("after the end: %+v", c)
	}
	golden.Check(t, "running-card-connection-ended", RunningCard(vm))

	// A drive of this computer says nothing of the kind.
	list[0].Computer = ""
	if c := withSpools(newRunningCard([]job.Job{waits}, list, nil, golden.Now), []job.Job{waits}, list, remote.HubState{}).Cards[0]; c.Spool != "" {
		t.Errorf("a drive here: %+v", c)
	}
}
