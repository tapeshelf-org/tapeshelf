package setup

import (
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// agentOf is a computer that is connected, with LTFS and without a drive.
func agentOf(name string, change func(*remote.AgentState)) remote.AgentState {
	a := remote.AgentState{
		Name: name + " drive", From: "192.0.2.40:50112", Since: *at(-10), Drives: []remote.OfferState{},
		Computer: remote.Computer{Name: name, Version: "1.0.0", LTFS: "2.4.9.0", Scheme: "https"},
	}
	if change != nil {
		change(&a)
	}
	return a
}

// inWorkshop is a drive of the registry in another computer.
func inWorkshop(state drives.State) drives.Drive {
	return drive(func(d *drives.Drive) { d.Computer, d.State = "workshop", state })
}

// What the first step says about other computers, in every state that Settings › Drives knows, and what
// the later steps say then.
func TestOtherComputers(t *testing.T) {
	offers := func(o remote.OfferState) func(*remote.AgentState) {
		return func(a *remote.AgentState) { a.Drives = append(a.Drives, o) }
	}
	info := inWorkshop(drives.StateIdle).DriveInfo
	ended := &remote.Event{At: *at(-5), Name: "workshop drive", From: "192.0.2.40:50112", Computer: "workshop", Reason: "the other side does not answer", Silent: true}
	const (
		variables = "TAPESHELF_DRIVE_DEVICE"
		noDrive   = "workshop is connected, but has no tape drive yet"
	)
	for name, tt := range map[string]struct {
		hub    remote.HubState
		list   []drives.Drive
		noLTFS bool // in the computer that runs tapeshelf
		device string
		says   []string
		not    []string
		first  string // on the page First tape
		own    string // on the page Storage
	}{
		"nobody": {
			says: []string{copy.SetupDriveHere, copy.SetupDriveElsewhere, copy.SetupDriveReturn, `href="` + routes.SettingsAccess() + `"`, variables},
			not:  []string{`class="setup-way" open`, "is connected"}, first: copy.FirstTapeNoDriveHow, own: copy.SetupOwnNoDriveIs,
		},
		// Somebody has begun with the drive in this computer.
		"looking": {device: config.AnyDrive, says: []string{copy.SetupDriveHere, copy.SetupDriveElsewhere, `<details id="setup-drive-here" class="setup-way" open`}},
		"connecting": {
			hub:  remote.HubState{Agents: []remote.AgentState{{Name: "workshop drive", From: "192.0.2.40:50112", Connecting: true, Drives: []remote.OfferState{}}}},
			says: []string{"192.0.2.40:50112 is connecting", copy.ElsewhereSaysDrives, copy.SetupDriveNone}, not: []string{"is connected"},
		},
		"no-drive": {
			hub:  remote.HubState{Agents: []remote.AgentState{agentOf("workshop", nil)}},
			says: []string{noDrive, "workshop is connected</h2>", copy.ElsewhereNoDrive, copy.SetupDriveThereWait, copy.SetupDriveHereToo},
			not:  []string{copy.SetupDriveNone, copy.SetupDriveElsewhere, `class="setup-way" open`}, first: noDrive + ". Switch the drive on there", own: noDrive,
		},
		// The one that has none is as important here as the other.
		"two": {
			hub:  remote.HubState{Agents: []remote.AgentState{agentOf("workshop", nil), agentOf("garage", func(a *remote.AgentState) { a.Computer.LTFS = "" })}},
			says: []string{"workshop and garage are connected, but have no tape drive yet", "workshop is connected</h2>", "garage is connected</h2>", copy.SetupComputerNoLTFS}, first: "workshop and garage are",
		},
		"with-drive": {
			hub:  remote.HubState{Agents: []remote.AgentState{agentOf("workshop", offers(remote.OfferState{Info: info, Spool: 200e9}))}},
			list: []drives.Drive{inWorkshop(drives.StateIdle)},
			says: []string{"workshop is connected</h2>", "Its tape drive is HP Ultrium 3000 · LTO-5.", "serial number HU1"}, not: []string{variables, copy.SetupDriveNone, "setup-way"},
			own: "HP Ultrium 3000 in the computer workshop.",
		},
		// The registry does not have it, but nobody should look for a cable.
		"drive-busy": {
			hub:  remote.HubState{Agents: []remote.AgentState{agentOf("workshop", offers(remote.OfferState{Info: info, Work: remote.Writing, Left: "The drive still finishes what it began."}))}},
			says: []string{"The drive still finishes what it began."}, not: []string{variables, "has no tape drive"},
		},
		"ltfs-there": {
			hub:  remote.HubState{Agents: []remote.AgentState{agentOf("workshop", nil)}},
			says: []string{"LTFS is installed on workshop", copy.SetupDriveLTFSOnly}, not: []string{copy.SetupDriveNoLTFS}, noLTFS: true,
		},
		"away": {
			hub: remote.HubState{Ended: ended}, list: []drives.Drive{inWorkshop(drives.StateGone)}, noLTFS: true,
			says: []string{"workshop is not connected</h2>", "Not connected since Dec 18, 20:55", copy.ElsewhereSilent, "The drive is in workshop, which is not connected.", copy.SetupDriveNoLTFS},
			not:  []string{"Check its power", "is connected</h2>", "setup-way"}, first: "The drive is in workshop, which is not connected.", own: "The drive is in workshop, which is not connected.",
		},
		// It never had a drive, so only the connection that has ended is known.
		"away-without-drive": {hub: remote.HubState{Ended: ended}, says: []string{"workshop is not connected</h2>", copy.SetupDriveElsewhere}, first: copy.FirstTapeNoDriveHow},
		"switched-off": {
			hub:  remote.HubState{Ended: ended, Off: map[string]time.Time{"workshop": *at(-5)}},
			says: []string{"workshop is switched off</h2>", "Switched off by tapeshelf at 20:55."}, not: []string{"workshop is not connected"},
		},
		"refused-computer": {
			hub:  remote.HubState{Refused: &remote.Event{At: *at(-1), From: "192.0.2.40:50112", Code: fault.Unauthorized, Reason: "The API token is wrong or was revoked."}},
			says: []string{copy.ElsewhereRefused, "Dec 18, 20:59, from 192.0.2.40:50112:", "The API token is wrong or was revoked.", copy.SetupDriveElsewhere},
		},
		// The proxy was fixed, and the computer has connected since.
		"refused-before": {
			hub: remote.HubState{Agents: []remote.AgentState{agentOf("workshop", nil)}, Refused: &remote.Event{At: *at(-20), Name: "workshop drive", Reason: "The request has no upgrade."}},
			not: []string{copy.ElsewhereRefused},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var tested []app.TestedDrive
			for _, d := range tt.list {
				tested = append(tested, app.TestedDrive{Drive: d})
			}
			ltfs := "2.4.9.0"
			if tt.noLTFS {
				ltfs = ""
			}
			there := settings.StatesOf(tt.hub, tt.list, now)
			html := check(t, "drive-there-"+name, DriveChecks(newDriveChecks(tested, nil, ltfs, tt.device, there)))
			for _, text := range tt.says {
				if !strings.Contains(html, text) {
					t.Errorf("the page does not say %q", text)
				}
			}
			for _, text := range tt.not {
				if strings.Contains(html, text) {
					t.Errorf("the page says %q", text)
				}
			}
			summary := newDriveSummary(tested, 0, there)
			if on := len(tt.hub.Agents) > 0 && !tt.hub.Agents[0].Connecting && len(tt.list) == 0; strings.Contains(summary, "connected, but tapeshelf can use no drive there yet") != on {
				t.Errorf("the page begins with %q", summary)
			}
			if first := newFirstTape(app.FirstTape{Drives: tt.list, Next: nextTape(t)}, there, now); !strings.HasPrefix(first.How, tt.first) {
				t.Errorf("First tape says %q, want %q", first.How, tt.first)
			}
			own := newOwn(app.Storage{Drives: tt.list}, there)
			if text := own[len(own)-1].Text; !strings.HasPrefix(text, tt.own) {
				t.Errorf("Storage says %q, want %q", text, tt.own)
			}
		})
	}
}
