package jobs

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file has the name of a drive, its state, the tape in it, and what can be done with that tape.
// Overview, Jobs and Settings › Drives take all of it from NewDrives and show it with InDrive, so
// that one drive is the same on each of them.

// DriveModel names a drive in a sentence: "HP Ultrium 3000". It has the serial number if among has
// another drive of the same model.
func DriveModel(d drives.Drive, among []drives.Drive) string {
	model := func(d drives.Drive) string { return strings.TrimSpace(d.Vendor + " " + d.Model) }
	if slices.ContainsFunc(among, func(o drives.Drive) bool {
		return o.Serial != d.Serial && model(o) == model(d) && !o.Forgotten()
	}) {
		return strings.TrimSpace(model(d) + " " + d.Serial)
	}
	return model(d)
}

// DriveName is what every page calls a drive: "HP Ultrium 3000 · LTO-5 in workshop". It is DriveModel
// with the generation, and with the computer if the drive is in another one.
func DriveName(d drives.Drive, among []drives.Drive) string {
	name := DriveModel(d, among)
	if d.Generation > 0 {
		name = copy.JobDriveName(name, format.Generation(d.Generation))
	}
	if d.Computer != "" {
		name = copy.JobDriveOn(name, d.Computer)
	}
	return name
}

// DrivesVM has all drives.
type DrivesVM struct{ Drives []DriveVM }

type DriveVM struct {
	Name, State string
	Tone        ui.Tone
	Tape, Code  string // Code is the number of the tape, such as "T008"
	Job         string // "job #57"
	Room        string // on a tape of the catalog, when somebody has written to it last
	Note        string // what is going on, if that needs an explanation
	// Eject has no URL if there is no tape, or if a job uses it.
	Eject  ui.Action
	Leaves LeavesVM
}

// LeavesVM says what becomes of the tape in a drive without a person. It is empty unless
// tapeshelf ejects tapes by itself. Keep has no URL if there is nothing to keep it from.
type LeavesVM struct {
	Text string
	Keep ui.Action
}

// NewDrives gets the jobs that are under way too, because a drive is idle for the
// registry while a job is paused on it. fragment is the one that shows the drives, for their buttons.
func NewDrives(list []drives.Drive, hub remote.HubState, jobs []job.Job, now time.Time, fragment string) DrivesVM {
	var vm DrivesVM
	for _, d := range list {
		holder := jobOf(d, jobs)
		one := newDrive(d, holder, now, fragment)
		one.Name = DriveName(d, list)
		on := slices.ContainsFunc(hub.Agents, func(a remote.AgentState) bool { return a.Computer.Name == d.Computer })
		if d.Computer != "" && d.State == drives.StateGone && !on && one.Note == "" {
			one.Note = copy.JobDriveComputerOff
		}
		// The tape of a paused job stays, because it goes on with it.
		if d.Loaded != nil && d.State != drives.StateGone && d.Job == 0 && (holder == nil || holder.State == job.Waiting) {
			one.Eject = ejectTape(d, fragment)
		}
		vm.Drives = append(vm.Drives, one)
	}
	return vm
}

// jobOf returns the job that uses a drive or keeps it, or nil.
func jobOf(d drives.Drive, jobs []job.Job) *job.Job {
	i := slices.IndexFunc(jobs, func(j job.Job) bool { return j.ID == d.Job })
	if i < 0 {
		i = slices.IndexFunc(jobs, func(j job.Job) bool { return j.Holds(d.Serial) })
	}
	if i < 0 {
		return nil
	}
	return &jobs[i]
}

// newDrive gets the job that keeps the drive, or nil.
func newDrive(d drives.Drive, holder *job.Job, now time.Time, fragment string) DriveVM {
	vm := DriveVM{Name: DriveName(d, nil), Tape: copy.JobDriveEmpty}
	switch d.State {
	case drives.StateIdle:
		vm.State, vm.Tone = copy.JobDriveIdle, ui.Ok
	case drives.StateNeedsCleaning:
		vm.State, vm.Tone = copy.JobDriveCleaning, ui.Warn
	case drives.StateNew:
		vm.State, vm.Tone = copy.JobDriveNew, ui.Violet
		if d.Replaced() {
			vm.State, vm.Tone = copy.JobDriveReplaced, ui.Muted
		}
	case drives.StateGone:
		vm.State, vm.Tone, vm.Tape = copy.JobDriveGone, ui.Bad, ""
		if !d.Chosen() {
			vm.Tone = ui.Muted // no job waits for it
		}
		if !d.OffSince.IsZero() { // nothing is wrong
			vm.State, vm.Tone, vm.Note = copy.PowerSwitchedOff, ui.Muted, copy.PowerDriveOff(format.At(d.OffSince, now))
		}
	default: // drives.StateBusy
		vm.State, vm.Tone = copy.JobDriveBusy, ui.Info
		if d.Cleaning {
			vm.State = copy.JobDriveCleans
		} else {
			vm.Tape = copy.JobDriveMoving // until the tape is known, if there is one
		}
	}
	if l := d.Loaded; l != nil {
		switch {
		case l.Tape != "":
			vm.Tape, vm.Code = l.Cartridge.Volume.Name, l.Tape
		case l.Blank:
			vm.Tape = copy.JobDriveBlank
		default:
			vm.Tape = copy.JobDriveForeign
		}
	}
	if holder != nil && d.State != drives.StateGone && (!d.Cleaning || d.Job != 0) {
		vm.State, vm.Tone = Work(*holder, d.Serial)
	}
	if d.Job != 0 {
		vm.Job = copy.JobDriveJob(strconv.FormatInt(d.Job, 10))
	} else if holder != nil {
		vm.Job = copy.JobDriveJob(strconv.FormatInt(holder.ID, 10))
	}
	if note := Calibrates(d, now); note != "" {
		vm.State, vm.Tone, vm.Tape, vm.Note = copy.DriveCalibrating, ui.Info, copy.JobDriveNewTape, note
	}
	vm.Leaves = newLeaves(d, now, fragment)
	return vm
}

// ejectTape ejects the tape that is in the drive now, and no other one that somebody inserts
// before the button is pressed.
func ejectTape(d drives.Drive, target string) ui.Action {
	return forStay(ui.Action{Label: copy.DriveEject, URL: routes.DriveEject(d.Serial)}, d, target)
}

func forStay(a ui.Action, d drives.Drive, target string) ui.Action {
	a.Of, a.Target = d.Serial, "#"+target
	if stay := d.Loaded.Stay; stay != "" {
		a.Name, a.Value, a.Key = "stay", stay, "tape"
	}
	return a
}

// Calibrates explains why a drive with a new tape is busy for so long, or is "" if it does
// not calibrate one.
func Calibrates(d drives.Drive, now time.Time) string {
	if d.Calibrating.IsZero() {
		return ""
	}
	usual, longest := d.Generation.Calibration()
	return copy.DriveCalibrates(format.Generation(d.Generation), format.About(usual), format.Duration(longest), format.DateTime(d.Calibrating, now))
}

// newLeaves has the same words on every page.
func newLeaves(d drives.Drive, now time.Time, fragment string) LeavesVM {
	if d.Loaded == nil {
		return LeavesVM{}
	}
	switch l := d.Loaded.Leaving; {
	case l.Stuck:
		return LeavesVM{Text: copy.DriveStuck}
	case l.Kept:
		return LeavesVM{Text: copy.DriveKept}
	case !l.At.IsZero():
		keep := ui.Action{Label: copy.DriveKeep, URL: routes.DriveKeep(d.Serial), Size: ui.Size32}
		return LeavesVM{Text: copy.DriveLeaves(format.At(l.At, now)), Keep: forStay(keep, d, fragment)}
	}
	return LeavesVM{}
}
