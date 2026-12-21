package settings

import (
	"fmt"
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
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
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
	writing = job.Job{ID: 57, Kind: "write", State: job.Running, Drive: workshopDrive.Serial, HoldsDrive: true, Tapes: []string{"T008"}, TapeIndex: 1, Steps: []job.Step{{Name: job.StepWrite, State: job.StepRunning}}, Spool: &tape.SpoolState{
		Waiting: 34e9, Room: 200e9, Writing: true, Stops: 2, Speed: tape.SpoolSpeed{Alone: 231e6, Both: 182e6, Source: 62e6},
	}}
)

func TestComputers(t *testing.T) {
	gone := drives.Drive{DriveInfo: workshopDrive, State: drives.StateGone}
	here := drives.Drive{DriveInfo: workshopDrive, State: drives.StateBusy, Role: drives.RoleAll, Job: 57, Loaded: &drives.Loaded{Tape: "T008", Cartridge: tape.Tape{Generation: 5}}}
	waiting := []job.Job{{ID: 58, State: job.Queued, Drives: []string{workshopDrive.Serial}}, {ID: 59, State: job.Queued, Drives: []string{workshopDrive.Serial}}}
	ended := &remote.Event{At: golden.Now.Add(2*time.Hour + 16*time.Minute), Name: "Workshop drive", From: "192.0.2.40:50112", Computer: "workshop", Reason: "the other side does not answer", Silent: true}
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
		d := driveData{hub: c.hub, list: c.list, jobs: c.running, tapes: 11, version: "0.9.0"}
		golden.Check(t, name, Computers(newComputers(d, c.away, config.SpoolInTime, golden.Now.Add(3*time.Hour))))
	}
}

// The computer says which version it has, and the card compares it with this one. Only a computer that
// did not answer any more was perhaps switched off, and only a drive with a job says which goes on.
func TestComputerTexts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ there, here, want string }{
		{"0.9.0", "0.9.0", "0.9.0, the same as here"}, {"1.2.0", "0.9.0", "1.2.0, here 0.9.0"}, {"1.2.0", "", "1.2.0"}, {"", "0.9.0", ""},
	} {
		there := workshop
		there.Computer.Version = tt.there
		vm := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{there}}, version: tt.here}, app.Away{}, config.SpoolInTime, golden.Now)
		if got := vm.Cards[0].Facts[2]; got != (FactVM{Label: copy.ElsewhereVersion, Value: tt.want}) {
			t.Errorf("%+v: %+v", tt, got)
		}
	}
	for _, silent := range []bool{false, true} {
		ended := &remote.Event{At: golden.Now, Name: "Workshop drive", Computer: "workshop", Reason: "its token was revoked", Silent: silent}
		text := newComputers(driveData{hub: remote.HubState{Ended: ended}}, app.Away{}, config.SpoolInTime, golden.Now).Cards[0].Text[0]
		if strings.HasSuffix(text, copy.ElsewhereSilent) != silent {
			t.Errorf("silent %t: %s", silent, text)
		}
	}
	busy := workshop
	busy.Drives = []remote.OfferState{{Info: workshopDrive, Work: remote.Ejecting}}
	idle := drives.Drive{DriveInfo: workshopDrive, State: drives.StateBusy}
	note := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{busy}}, list: []drives.Drive{idle}}, app.Away{}, config.SpoolInTime, golden.Now).Cards[0].Drives[0].Note
	if note != "The computer is connected. Its drive still ejects a tape, from before the connection ended. After that it comes back by itself." {
		t.Error(note)
	}
}

// What the computer says counts until a job has measured more, and the setting says when the tape
// starts.
func TestSpoolOfADrive(t *testing.T) {
	here := []drives.Drive{{DriveInfo: workshopDrive, State: drives.StateIdle}}
	vm := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{workshop}}, list: here}, app.Away{}, config.SpoolComplete, golden.Now)
	d := vm.Cards[0].Drives[0].Spool
	if d.Way != nil || len(d.Facts) != 4 || d.Facts[1].Value != "when all files of the tape are there" || d.Facts[2].Value != "231 MB/s" {
		t.Errorf("without a job: %+v", d)
	}
	measured := writing
	measured.Spool = &tape.SpoolState{Waiting: 1e9, Speed: tape.SpoolSpeed{Alone: 300e6, Both: 250e6, Source: 62e6}}
	vm = newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{workshop}}, list: here, jobs: []job.Job{measured}}, app.Away{}, config.SpoolInTime, golden.Now)
	d = vm.Cards[0].Drives[0].Spool
	if d.Way == nil || d.Facts[1].Value != "1.0 GB for T008" || d.Facts[3].Value != "300 MB/s" || d.Facts[4].Value != "250 MB/s" {
		t.Errorf("with a job: %+v", d)
	}
	// Only a job that runs has something in the spool.
	paused := measured
	paused.State = job.Paused
	if d := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{workshop}}, list: here, jobs: []job.Job{paused}}, app.Away{}, config.SpoolInTime, golden.Now).Cards[0].Drives[0].Spool; d.Way != nil || len(d.Facts) != 4 {
		t.Errorf("with a paused job: %+v", d)
	}
	// A job that waits for another drive does not count for this computer.
	other := job.Job{ID: 60, State: job.Queued, Drives: []string{"HU1"}}
	vm = newComputers(driveData{list: []drives.Drive{{DriveInfo: workshopDrive, State: drives.StateGone}}}, app.Away{Jobs: []job.Job{other}}, config.SpoolInTime, golden.Now)
	if text := strings.Join(vm.Cards[0].Text, " "); !strings.Contains(text, "No job waits") || !strings.Contains(text, "since tapeshelf has started") {
		t.Error(text)
	}

	// The proxy was fixed, and the computer has connected since.
	refused := &remote.Event{At: workshop.Since.Add(-time.Minute), Name: workshop.Name, Code: fault.UpgradeRequired, Reason: "The request has no upgrade."}
	if vm := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{workshop}, Refused: refused}}, app.Away{}, config.SpoolInTime, golden.Now); vm.Refused != nil {
		t.Errorf("a refusal before the connection: %+v", vm.Refused)
	}
	refused.At = workshop.Since.Add(time.Minute)
	if vm := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{workshop}, Refused: refused}}, app.Away{}, config.SpoolInTime, golden.Now); vm.Refused == nil {
		t.Error("a twin that was refused after the connection is not shown")
	}
}

// Each drive has one full card: below its computer if it is in another one, and in the list of the
// drives otherwise (tapeshelf-cqg.31).
func TestEveryDriveOnce(t *testing.T) {
	t.Parallel()
	nas := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU1", Vendor: "HP", Model: "Ultrium 3000", Generation: 5}, State: drives.StateIdle, Role: drives.RoleAll}
	there := drives.Drive{DriveInfo: workshopDrive, State: drives.StateIdle, Role: drives.RoleFinishVolumes}
	gone := there
	gone.State = drives.StateGone
	twin := workshop
	twin.From, twin.Computer.Name = "192.0.2.41:50100", "garage"
	twin.Drives = []remote.OfferState{{Info: tape.DriveInfo{Serial: workshopDrive.Serial, Generation: 5, Computer: "garage"}, Left: "Another computer has a drive with the same serial number."}}
	for name, tt := range map[string]struct {
		hub        remote.HubState
		list       []drives.Drive
		inList     []string
		onComputer [][]string // the serial numbers below each computer
	}{
		"only the NAS":      {remote.HubState{}, []drives.Drive{nas}, []string{"HU1"}, nil},
		"both":              {remote.HubState{Agents: []remote.AgentState{workshop}}, []drives.Drive{nas, there}, []string{"HU1"}, [][]string{{workshopDrive.Serial}}},
		"the computer off":  {remote.HubState{}, []drives.Drive{nas, gone}, []string{"HU1"}, [][]string{{workshopDrive.Serial}}},
		"the drive is gone": {remote.HubState{Agents: []remote.AgentState{{Name: "Workshop drive", Computer: remote.Computer{Name: "workshop"}, Drives: []remote.OfferState{}}}}, []drives.Drive{gone}, nil, [][]string{{workshopDrive.Serial}}},
		// The other one has the same serial number, so the registry does not have its drive.
		"a twin": {remote.HubState{Agents: []remote.AgentState{workshop, twin}}, []drives.Drive{nas, there}, []string{"HU1"}, [][]string{{workshopDrive.Serial}, {workshopDrive.Serial}}},
		// Nobody knows the computer, as in the browser tests.
		"no computer": {remote.HubState{}, []drives.Drive{nas, there}, []string{"HU1", workshopDrive.Serial}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := driveData{hub: tt.hub, list: tt.list, tapes: 11}
			var inList []string
			list := newDriveList(d, golden.Now)
			for _, c := range list.Cards {
				inList = append(inList, c.Serial)
			}
			var onComputer [][]string
			for _, c := range newComputers(d, app.Away{}, config.SpoolInTime, golden.Now).Cards {
				var serials []string
				for _, card := range c.Drives {
					serials = append(serials, card.Serial)
				}
				onComputer = append(onComputer, serials)
			}
			if fmt.Sprint(inList) != fmt.Sprint(tt.inList) || fmt.Sprint(onComputer) != fmt.Sprint(tt.onComputer) {
				t.Errorf("in the list %v, below the computers %v", inList, onComputer)
			}
			if list.Elsewhere != (len(onComputer) > 0 && len(tt.list) > len(inList)) {
				t.Errorf("Elsewhere is %v", list.Elsewhere)
			}
		})
	}
}

// The warning about http comes only from a computer that says that it uses http. TLS can end at a
// proxy, so the address that tapeshelf sees says nothing, and an older computer says nothing at all.
func TestPlainHTTP(t *testing.T) {
	t.Parallel()
	for scheme, warns := range map[string]bool{"http": true, "https": false, "": false} {
		a := workshop
		a.Computer.Scheme = scheme
		vm := newComputers(driveData{hub: remote.HubState{Agents: []remote.AgentState{a}}}, app.Away{}, config.SpoolInTime, golden.Now)
		if got := vm.Cards[0].Plain != ""; got != warns {
			t.Errorf("%q: the warning is %q", scheme, vm.Cards[0].Plain)
		}
	}
}
