package jobs

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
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
	vm := withSpools(newRunningCard([]job.Job{writes}, list, nil, nil, golden.Now), []job.Job{writes}, list, hub, golden.Now)
	if c := vm.Cards[0]; c.SpoolLead != "34 GB wait on workshop" || !strings.Contains(c.Spool, "The bar counts what the tape has") || c.Way == nil {
		t.Errorf("%+v", c)
	}
	golden.Check(t, "running-card-spool", RunningCard(vm))

	// Without a measured network, the advice is left out.
	if c := withSpools(newRunningCard([]job.Job{writes}, list, nil, nil, golden.Now), []job.Job{writes}, list, remote.HubState{}, golden.Now).Cards[0]; c.Way != nil || c.Spool == "" {
		t.Errorf("without the computer: %+v", c)
	}

	// The connection has ended: the job waits for its drive, and the computer goes on alone. The
	// card says when and why once, and what follows.
	waits := writes
	waits.State, waits.Spool, waits.Wait = job.Waiting, nil, &job.Wait{Reason: job.ReasonDrive, Since: golden.Now}
	list[0].State = drives.StateGone
	ended := remote.HubState{Ended: &remote.Event{At: golden.Now.Add(-time.Hour), Computer: "workshop", Reason: "the other side does not answer"}}
	vm = withSpools(newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now), []job.Job{waits}, list, ended, golden.Now)
	c := vm.Cards[0]
	if c.Instruction != "The connection to workshop has ended at 20:24: the other side does not answer." || c.SpoolLead != "The computer goes on alone" || c.Way != nil {
		t.Errorf("after the end: %+v", c)
	}
	if strings.Contains(c.Spool, "has ended") || strings.Count(c.Instruction+c.Spool, "goes on by itself") > 1 {
		t.Errorf("the card says it twice: %q, %q", c.Instruction, c.Spool)
	}
	golden.Check(t, "running-card-connection-ended", RunningCard(vm))

	// Without the end of the connection of this computer, nobody knows when or why.
	other := remote.HubState{Ended: &remote.Event{At: golden.Now, Computer: "attic", Reason: "closed"}}
	if c := withSpools(newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now), []job.Job{waits}, list, other, golden.Now).Cards[0]; c.Instruction != "The connection to workshop has ended." {
		t.Errorf("another computer: %q", c.Instruction)
	}

	// The drive says where it is, and why it is not connected.
	drive := withComputers(NewDrives(list, []job.Job{waits}, golden.Now, drivesID), list, remote.HubState{}).Drives[0]
	if drive.Model != "LTO-5 · Ultrium 3000 in workshop" || drive.Note != "The computer is off. Its drive comes back when it is on." || drive.State != "Not connected" {
		t.Errorf("the drive: %+v", drive)
	}
	golden.Check(t, "drives-computer-off", Drives(withComputers(NewDrives(list, []job.Job{waits}, golden.Now, drivesID), list, remote.HubState{})))
	// A drive that is gone from a computer that is there is not one of a computer that is off.
	if d := withComputers(NewDrives(list, nil, golden.Now, drivesID), list, hub).Drives[0]; d.Note != "" {
		t.Errorf("the computer is on: %+v", d)
	}

	// Tapeshelf has switched it off, so nothing is wrong.
	list[0].OffSince = golden.Now.Add(-time.Hour)
	c = withSpools(newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now), []job.Job{waits}, list, remote.HubState{}, golden.Now).Cards[0]
	if c.Instruction != "workshop was switched off by tapeshelf at 20:24. Switch it on, and the job goes on by itself." {
		t.Errorf("switched off: %q", c.Instruction)
	}
	drive = withComputers(NewDrives(list, []job.Job{waits}, golden.Now, drivesID), list, remote.HubState{}).Drives[0]
	if drive.State != "Switched off" || drive.Tone != ui.Muted || drive.Note != "Switched off by tapeshelf at 20:24. The drive comes back when its computer is on." {
		t.Errorf("switched off: %+v", drive)
	}
	list[0].OffSince = time.Time{}

	list[0].State = drives.StateBusy
	if d := withComputers(NewDrives(list, nil, golden.Now, drivesID), list, remote.HubState{}).Drives[0]; d.Note != "" || !strings.HasSuffix(d.Model, " in workshop") {
		t.Errorf("a drive that is there: %+v", d)
	}
	list[0].State = drives.StateGone

	// A drive of this computer says nothing of the kind.
	list[0].Computer = ""
	if c := withSpools(newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now), []job.Job{waits}, list, remote.HubState{}, golden.Now).Cards[0]; c.Spool != "" {
		t.Errorf("a drive here: %+v", c)
	}
}
