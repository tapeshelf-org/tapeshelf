package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

// workshop is the computer of design/screens/DrivesAgent.html, which writes job 57 to T008.
var (
	workshopDrive = tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 3000", Firmware: "Z51U", Device: "/dev/nst0", Generation: 5, Computer: "workshop"}
	workshop      = remote.AgentState{
		Name: "Workshop drive", From: "192.0.2.40:50112", Program: "tapeshelf/0.9.0", Since: golden.Now.Add(-2*time.Hour - 22*time.Minute),
		Computer: remote.Computer{Name: "workshop", Version: "0.9.0", LTFS: "2.4.8.1", Scheme: "http"}, Sent: 1_210e9, Took: 19516 * time.Second,
		Drives: []remote.OfferState{{Info: workshopDrive, Spool: 200e9, Disk: &remote.DiskSpeed{Alone: 231e6, Both: 182e6}}},
	}
	writing = job.Job{ID: 57, State: job.Running, Drive: workshopDrive.Serial, Tapes: []string{"T008"}, TapeIndex: 1, Spool: &tape.SpoolState{
		Waiting: 34e9, Room: 200e9, Writing: true, Stops: 2, Speed: tape.SpoolSpeed{Alone: 231e6, Both: 182e6, Source: 62e6},
	}}
)

func TestComputers(t *testing.T) {
	gone := drives.Drive{DriveInfo: workshopDrive, State: drives.StateGone}
	here := drives.Drive{DriveInfo: workshopDrive, State: drives.StateBusy}
	waiting := []job.Job{{ID: 58, State: job.Queued, Drives: []string{workshopDrive.Serial}}, {ID: 59, State: job.Queued, Drives: []string{workshopDrive.Serial}}}
	ended := &remote.Event{At: golden.Now.Add(2*time.Hour + 16*time.Minute), Name: "Workshop drive", From: "192.0.2.40:50112", Computer: "workshop", Reason: "the other side does not answer"}
	busy := workshop
	busy.Computer.Scheme = "https"
	busy.Drives = []remote.OfferState{
		{Info: workshopDrive, Spool: 200e9, Work: remote.Writing},
		{Info: tape.DriveInfo{Serial: "HU2", Vendor: "HP", Model: "Ultrium 3000", Generation: 5}, Without: "The folder /spool/HU2 cannot be written."},
		{Info: tape.DriveInfo{Serial: "HU3", Vendor: "HP", Model: "Ultrium 3000", Generation: 5}, Spool: 200e9, Left: "Another computer has a drive with the same serial number, and is connected since earlier: 192.0.2.41:50100."},
	}
	connecting := remote.AgentState{Name: "Garage drive", From: "192.0.2.41:50100", Since: golden.Now, Connecting: true, Drives: []remote.OfferState{}}
	for name, c := range map[string]struct {
		hub     remote.HubState
		list    []drives.Drive
		away    app.Away
		running []job.Job
	}{
		"computers-none":    {remote.HubState{}, nil, app.Away{}, nil},
		"computers-writing": {remote.HubState{Agents: []remote.AgentState{workshop}}, []drives.Drive{here}, app.Away{}, []job.Job{writing}},
		"computers-off": {
			remote.HubState{Ended: ended}, []drives.Drive{gone}, app.Away{Jobs: waiting, Computers: []string{"workshop"}, Since: ended.At}, nil,
		},
		// It had no drive, so only the Hub knows it.
		"computers-ended": {remote.HubState{Ended: ended}, nil, app.Away{}, nil},
		"computers-back": {
			remote.HubState{Agents: []remote.AgentState{busy, connecting}, Refused: &remote.Event{
				At: golden.Now.Add(2*time.Hour + 28*time.Minute), Name: "Workshop drive", From: "192.0.2.41:50200", Code: fault.Conflict,
				Reason: "Another computer is connected with this token, from 192.0.2.40:50112 since 19:02.",
			}},
			[]drives.Drive{here}, app.Away{}, nil,
		},
	} {
		golden.Check(t, name, Computers(newComputers(c.hub, c.list, c.away, c.running, config.SpoolInTime, golden.Now.Add(3*time.Hour))))
	}
}

// What the computer says counts until a job has measured more, and the setting says when the tape
// starts.
func TestSpoolOfADrive(t *testing.T) {
	vm := newComputers(remote.HubState{Agents: []remote.AgentState{workshop}}, nil, app.Away{}, nil, config.SpoolComplete, golden.Now)
	d := vm.Cards[0].Drives[0]
	if d.Way != nil || len(d.Spool) != 4 || d.Spool[1].Value != "when all files of the tape are there" || d.Spool[2].Value != "231 MB/s" {
		t.Errorf("without a job: %+v", d)
	}
	measured := writing
	measured.Spool = &tape.SpoolState{Waiting: 1e9, Speed: tape.SpoolSpeed{Alone: 300e6, Both: 250e6, Source: 62e6}}
	vm = newComputers(remote.HubState{Agents: []remote.AgentState{workshop}}, nil, app.Away{}, []job.Job{measured}, config.SpoolInTime, golden.Now)
	d = vm.Cards[0].Drives[0]
	if d.Way == nil || d.Spool[1].Value != "1.0 GB for T008" || d.Spool[3].Value != "300 MB/s" || d.Spool[4].Value != "250 MB/s" {
		t.Errorf("with a job: %+v", d)
	}
	// A job that waits for another drive does not count for this computer.
	other := job.Job{ID: 60, State: job.Queued, Drives: []string{"HU1"}}
	vm = newComputers(remote.HubState{}, []drives.Drive{{DriveInfo: workshopDrive, State: drives.StateGone}}, app.Away{Jobs: []job.Job{other}}, nil, config.SpoolInTime, golden.Now)
	if text := strings.Join(vm.Cards[0].Text, " "); !strings.Contains(text, "No job waits") || !strings.Contains(text, "since tapeshelf has started") {
		t.Error(text)
	}

	// The proxy was fixed, and the computer has connected since.
	refused := &remote.Event{At: workshop.Since.Add(-time.Minute), Name: workshop.Name, Code: fault.UpgradeRequired, Reason: "The request has no upgrade."}
	if vm := newComputers(remote.HubState{Agents: []remote.AgentState{workshop}, Refused: refused}, nil, app.Away{}, nil, config.SpoolInTime, golden.Now); vm.Refused != nil {
		t.Errorf("a refusal before the connection: %+v", vm.Refused)
	}
	refused.At = workshop.Since.Add(time.Minute)
	if vm := newComputers(remote.HubState{Agents: []remote.AgentState{workshop}, Refused: refused}, nil, app.Away{}, nil, config.SpoolInTime, golden.Now); vm.Refused == nil {
		t.Error("a twin that was refused after the connection is not shown")
	}
}

// The warning about http comes only from a computer that says that it uses http. TLS can end at a
// proxy, so the address that tapeshelf sees says nothing, and an older computer says nothing at all.
func TestPlainHTTP(t *testing.T) {
	t.Parallel()
	for scheme, warns := range map[string]bool{"http": true, "https": false, "": false} {
		a := workshop
		a.Computer.Scheme = scheme
		vm := newComputers(remote.HubState{Agents: []remote.AgentState{a}}, nil, app.Away{}, nil, config.SpoolInTime, golden.Now)
		if got := vm.Cards[0].Plain != ""; got != warns {
			t.Errorf("%q: the warning is %q", scheme, vm.Cards[0].Plain)
		}
	}
}
