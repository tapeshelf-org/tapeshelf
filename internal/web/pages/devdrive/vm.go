package devdrive

import (
	"slices"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

type PageVM struct {
	Shell       layout.ShellVM
	Serial      string // of the drive that the page is about
	Drives      []ui.Tab
	Another     []Option // generations of one more drive
	Error       string   // why the last action was refused; empty for none
	Drive       DriveVM
	Power, Slot string
	PoweredOn   bool
	EndHidden   bool // the drive cannot say whether a tape has its end of data
	Tapes       []TapeVM
	DriveFaults []DriveFaultVM
	// Generations are the choices for a new tape.
	Generations   []Option
	GenerationTip string
}

// DriveVM is the drive as the application sees it. State is empty as long as it
// has not found the drive.
type DriveVM struct {
	Serial                                 string
	State                                  string
	Tone                                   ui.Tone
	Model, Role, Tape, Job, Alerts, Health string
}

// TapeVM is a row of the table.
type TapeVM struct {
	ID, Kind, Content, Where    string
	At                          string // the drive that the page is about
	InDrive, Protected, Damaged bool
	CanBeProtected              bool
}

// DriveFaultVM is one fault with a button. Some need a number or a choice.
type DriveFaultVM struct {
	Fault, Title, Note string
	Number             string // the suggested number; empty if there is none to enter
	Options            []Option
}

// Option is an entry of a <select>.
type Option struct{ Value, Label string }

// The faults that have a button of their own.
const (
	powerOff  = string(simulator.FaultPowerOff)
	powerOn   = string(simulator.FaultPowerOn)
	pullOut   = string(simulator.FaultPullOut)
	endLTFS   = string(simulator.FaultEndLTFS)
	endHidden = string(simulator.FaultEndHidden)
	endShown  = string(simulator.FaultEndShown)
	protect   = string(simulator.FaultProtect)
	unprotect = string(simulator.FaultUnprotect)
)

// driveFaults has all faults of the drive except the ones that have a button of their own.
var driveFaults = []DriveFaultVM{
	{Fault: string(simulator.FaultPowerOffAfter), Title: copy.DevDriveCut, Note: copy.DevDriveCutNote, Number: "100000"},
	{Fault: string(simulator.FaultPowerOffBeforeIndex), Title: copy.DevDriveCutBefore, Note: copy.DevDriveCutBeforeNote, Number: "1"},
	{Fault: string(simulator.FaultPowerOffAfterIndex), Title: copy.DevDriveCutAfter, Note: copy.DevDriveCutAfterNote, Number: "1"},
	{Fault: string(simulator.FaultPowerOffNoEnd), Title: copy.DevDriveCutNoEnd, Note: copy.DevDriveCutNoEndNote, Number: "100000"},
	{Fault: string(simulator.FaultSlow), Title: copy.DevDriveSlow, Note: copy.DevDriveSlowNote, Number: "10"},
	{Fault: string(simulator.FaultAlert), Title: copy.DevDriveAlert, Note: copy.DevDriveAlertNote, Options: alerts},
	{Fault: string(simulator.FaultCorrectedReads), Title: copy.DevDriveReads, Note: copy.DevDriveReadsNote, Number: "12"},
}

// alerts are the flags that the application acts on.
var alerts = []Option{
	{alertValue(tape.AlertCleanNow), copy.DevDriveCleanNow},
	{alertValue(tape.AlertCleanPeriodic), copy.DevDriveCleanPeriodic},
	{alertValue(tape.AlertCleaningExpired), copy.DevDriveCleaningExpired},
	{alertValue(tape.AlertReadFailure), copy.DevDriveReadFailure},
	{alertValue(tape.AlertWriteFailure), copy.DevDriveWriteFailure},
}

func alertValue(a tape.Alert) string { return strconv.Itoa(int(a)) }

var tapeFaults = []Option{
	{string(simulator.FaultBadSpot), copy.DevDriveBadSpot},
	{string(simulator.FaultShort), copy.DevDriveShort},
	{string(simulator.FaultShortFinal), copy.DevDriveShortFinal},
	{string(simulator.FaultSmaller), copy.DevDriveSmaller},
	{string(simulator.FaultNoMount), copy.DevDriveNoMount},
	{string(simulator.FaultNoIndex), copy.DevDriveNoIndex},
	{string(simulator.FaultUnreadable), copy.DevDriveUnreadable},
	{string(simulator.FaultCorrupt), copy.DevDriveCorrupt},
	{string(simulator.FaultNone), copy.DevDriveRepair},
}

var tapeKinds = []Option{
	{string(simulator.TapeBlank), copy.DevDriveBlank},
	{string(simulator.TapeVolume), copy.DevDriveForeign},
	{string(simulator.TapeOther), copy.DevDriveOther},
	{string(simulator.TapeCleaning), copy.DevDriveCleaning},
}

// generations are those of a new tape. The first one is that of the drive, because a browser
// chooses it.
func generations(drive tape.Generation) []Option {
	options := []Option{{strconv.Itoa(int(drive)), generation(drive)}}
	for g := tape.Generation(4); g <= 10; g++ {
		if g != drive {
			options = append(options, Option{strconv.Itoa(int(g)), generation(g)})
		}
	}
	return options
}

// newPage builds the page. drive is nil as long as the application has not found
// it.
func newPage(shell layout.ShellVM, drive *drives.Drive, state simulator.State, problem string) PageVM {
	vm := PageVM{
		Shell:       shell,
		Serial:      state.Serial,
		Error:       problem,
		Power:       copy.DevDriveOff,
		Slot:        copy.DevDriveEmpty,
		PoweredOn:   state.PoweredOn,
		EndHidden:   state.EndHidden,
		DriveFaults: driveFaults,

		Generations: generations(state.Generation), GenerationTip: copy.DevDriveGenerationTip(generation(state.Generation)),
	}
	if state.PoweredOn {
		vm.Power = copy.DevDriveOn
	}
	if drive != nil {
		vm.Drive = newDrive(*drive)
	}
	for _, d := range state.Drives {
		vm.Drives = append(vm.Drives, ui.Tab{Link: ui.Link{Label: copy.DevDriveTab(generation(d.Generation), d.Serial), Href: routes.DevDriveOf(d.Serial)}, Current: d.Serial == state.Serial})
	}
	for _, g := range tape.Generations {
		if !slices.ContainsFunc(state.Drives, func(d tape.DriveInfo) bool { return d.Generation == g && d.Serial != simulator.Serial }) {
			vm.Another = append(vm.Another, Option{strconv.Itoa(int(g)), generation(g)})
		}
	}
	for _, t := range state.Tapes {
		row := newTape(t)
		row.At = state.Serial
		if row.InDrive && t.Drive != state.Serial {
			row.InDrive, row.Where = false, copy.DevDriveInAnother(t.Drive)
		}
		if row.InDrive {
			vm.Slot = t.ID
		}
		vm.Tapes = append(vm.Tapes, row)
	}
	return vm
}

func newDrive(d drives.Drive) DriveVM {
	vm := DriveVM{
		Serial: d.Serial,
		Model:  strings.Join([]string{d.Vendor, d.Model, d.Serial, d.Device}, " · "),
		Role:   string(d.Role),
		Tape:   copy.DevDriveNone,
		Job:    copy.DevDriveNone,
		Alerts: copy.DevDriveNone,
		Health: health(d),
	}
	switch d.State {
	case drives.StateIdle:
		vm.State, vm.Tone = copy.DevDriveIdle, ui.Ok
	case drives.StateBusy:
		vm.State, vm.Tone = copy.DevDriveBusy, ui.Info
	case drives.StateNeedsCleaning:
		vm.State, vm.Tone = copy.DevDriveDirty, ui.Warn
	case drives.StateNew:
		vm.State, vm.Tone = copy.DevDriveNewDrive, ui.Violet
	case drives.StateGone:
		vm.State, vm.Tone = copy.DevDriveGone, ui.Bad
	}
	if !d.Calibrating.IsZero() {
		vm.State = copy.DriveCalibrating
	}
	if t := d.Loaded; t != nil {
		vm.Tape = copy.DevDriveLoaded(content(t.Cartridge.Content, t.Cartridge.Volume.Name), generation(t.Cartridge.Generation), t.Cartridge.Cartridge)
		if t.WriteProtected {
			vm.Tape += " · " + copy.DevDriveProtected
		}
	}
	if d.Job != 0 {
		vm.Job = format.Count(d.Job)
	}
	if len(d.Alerts) > 0 {
		var flags []string
		for _, a := range d.Alerts {
			label := alertValue(a)
			for _, known := range alerts {
				if known.Value == label {
					label = known.Label
				}
			}
			flags = append(flags, label)
		}
		vm.Alerts = strings.Join(flags, ", ")
	}
	return vm
}

// health has nothing for what the drive has not told yet.
func health(d drives.Drive) string {
	if d.PowerOnHours == nil || d.Loads == nil {
		return copy.DevDriveNone
	}
	return copy.DevDriveHealthOf(format.CountOf(*d.PowerOnHours, copy.DevDriveHour, copy.DevDriveHours), format.CountOf(*d.Loads, copy.DevDriveLoad, copy.DevDriveLoads))
}

func newTape(t fake.TapeState) TapeVM {
	vm := TapeVM{
		ID:             t.ID,
		Kind:           copy.DevDriveTapeRow(generation(t.Generation), format.Bytes(t.Capacity)),
		Content:        content(t.Content, t.Volume.Name),
		Where:          copy.DevDriveShelf,
		InDrive:        t.Drive != "",
		Protected:      t.WriteProtected,
		Damaged:        t.Faulty,
		CanBeProtected: t.Drive == "" && !t.Cleaning,
	}
	if t.Cleaning {
		vm.Kind = copy.DevDriveCleaning
		vm.Content = copy.DevDriveCleanings(format.CountOf(t.CleaningsLeft, copy.DevDriveCleaningOne, copy.DevDriveCleaningMany))
	}
	if t.Ejected {
		vm.Where = copy.DevDriveEjected
	} else if vm.InDrive {
		vm.Where = copy.DevDriveInDrive
	}
	return vm
}

func content(c tape.Content, volume string) string {
	switch c {
	case tape.ContentBlank:
		return copy.DevDriveBlank
	case tape.ContentVolume:
		return copy.DevDriveVolume(volume)
	case tape.ContentOther:
		return copy.DevDriveOther
	}
	return copy.DevDriveNotReadable
}

func generation(g tape.Generation) string {
	if g == 0 {
		return copy.DevDriveAnyGeneration
	}
	return format.Generation(g)
}
