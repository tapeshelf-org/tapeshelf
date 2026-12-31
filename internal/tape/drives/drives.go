// Package drives is the registry of the tape drives: which ones there are, what
// is in them, and who may use one.
//
// # Who uses a drive
//
// A drive does one thing at a time, so one of three uses it:
//
//   - a job, or whatever else needs a tape, inside Registry.Use
//   - a person who ejects the tape, through Registry.Eject
//   - the registry itself, which asks every drive for its state every few seconds
//
// The first two exclude each other: the second one gets an error and changes
// nothing. The third one always makes way. It does not ask while somebody uses
// the drive, because a command to the drive between two steps of a job could
// keep LTFS from starting, or swallow an error that LTFS has to see. A question
// that is still open is cancelled, and Use and Eject wait until it is over.
//
// So during a job the registry knows only what the job sees: the drive that Use
// passes on reports what it finds out.
//
// # What is stored
//
// The catalog has what a drive is (serial number, model, role) and its last
// known health. The state and the tape are true only now, so they come from the
// drive. Between the start of the process and the first answer, a drive is busy
// without a tape. It becomes gone when the first scan does not find it.
//
// A drive is identified by its serial number. One that comes back under another
// device name is the same drive, with its role.
//
// # Whether somebody has inserted a wrong tape
//
// Only the registry knows that: a tape that a job has worked with since it was inserted is not
// wrong when the next job needs another one. used.go decides it, for every drive by itself.
//
// # Which drive gets the jobs
//
// Those with a role. An instance that finds exactly one drive when it looks for the
// first time takes that one. From then on only Registry.Choose, Add and SetRole change it,
// so only a person does: a drive that is gone may just be switched off, and one that appears
// may be there for something else. A drive without a role gets no job. What the roles mean
// for one job is decided in the package job. docs/product.md, "Two drives at work" and
// "Another drive takes over", has the rules for the user.
package drives

import (
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Drive is what the application knows about a drive at one moment. Do not change
// what its pointers and slices lead to.
type Drive struct {
	tape.DriveInfo
	// Role is empty for a drive that gets no jobs: nobody has chosen it yet, or another one
	// was chosen in its place.
	Role Role
	// Dismissed means that nobody wants to be asked about this drive, which has no role.
	Dismissed bool
	// Version counts the changes of the user, see fault.CheckVersion.
	Version int64
	State   State
	// Loaded is nil without a tape, and while it is not known whether there is one.
	// While a job writes, it is as old as the start of the writing.
	Loaded *Loaded
	// Calibrating is tape.Status.Calibrating: since when the drive has been measuring a new
	// LTO-9 tape, or zero. The drive is busy then, and Loaded is nil.
	Calibrating time.Time
	// Job is the job that uses the drive right now, or 0. A job that only waits for
	// a tape does not use it.
	Job int64
	// Cleaning means that a cleaning cartridge is at work right now.
	Cleaning bool
	// Alerts are the active TapeAlert flags. Like the two counters, they are the
	// last known ones if the drive is gone. Nothing is known about them without
	// AlertsKnown, for example before the drive was asked for the first time.
	Alerts      []tape.Alert
	AlertsKnown bool
	// PowerOnHours and Loads are nil as long as the drive has not said them.
	PowerOnHours, Loads *int
	// Temperature is the last one that the drive has said, or nil: also if it is gone, because it cools
	// down then.
	Temperature *tape.Temperature
	// CleanedAt is when a cleaning cartridge last did its work while tapeshelf was
	// there, or zero.
	CleanedAt time.Time
	// AddedAt is when the drive was connected for the first time.
	AddedAt time.Time
	// OffSince is for a drive that is gone because tapeshelf has switched off its computer: when that
	// was, or zero. The registry does not know it; app.App.Drives adds it.
	OffSince time.Time
}

// Refused is a drive that is connected, but that tapeshelf cannot use. It is never stored, and
// no job gets it.
type Refused struct {
	tape.DriveInfo
	Why string // from tape.Refusal
}

// Refusal is tape.Refusal for the tape in the drive. It is "" without one.
func (d Drive) Refusal() string {
	if d.Loaded == nil {
		return ""
	}
	return tape.Refusal(d.DriveInfo, &d.Loaded.Cartridge)
}

// WantsCleaning reports whether the drive has asked for a cleaning cartridge. Unlike
// StateNeedsCleaning, it is also true while a job uses the drive.
func (d Drive) WantsCleaning() bool { return tape.Status{Alerts: d.Alerts}.NeedsCleaning() }

// AsksForCleaning says that somebody should insert a cleaning cartridge: none is at work, and
// the drive is not forgotten.
func (d Drive) AsksForCleaning() bool { return d.WantsCleaning() && !d.Cleaning && !d.Forgotten() }

// CartridgeExpired says that the last cleaning cartridge was used up, so the drive needs another one.
func (d Drive) CartridgeExpired() bool {
	return slices.Contains(d.Alerts, tape.AlertCleaningExpired) && !d.Cleaning && !d.Forgotten()
}

// Undecided says that the drive is new and connected, and gets no jobs until somebody says what it is for.
func (d Drive) Undecided() bool {
	return !d.Chosen() && d.State != StateGone && !d.Replaced() && !d.Dismissed
}

// NeedsYou says that somebody should look after the drive: it is Undecided, or it has an active TapeAlert
// flag, such as that it wants to be cleaned. What a cleaning cartridge is just putting right does not
// count. For a drive that is gone, the last known flags count, as its card shows them.
func (d Drive) NeedsYou() bool {
	if d.Forgotten() {
		return false
	}
	return d.Undecided() || slices.ContainsFunc(d.Alerts, func(a tape.Alert) bool { return !d.Cleaning || !a.AboutCleaning() })
}

// State says whether a drive can be used, in the words of the API. If several
// are true, the first one in this order counts.
type State string

const (
	// StateGone means that the drive is switched off, disconnected or broken.
	StateGone State = "gone"
	// StateNew means that the drive gets no jobs, because nobody has chosen it. It can be an
	// old one in whose place another one was chosen.
	StateNew State = "new"
	// StateBusy means that a job or another program uses the drive, or that it
	// moves a tape, cleans itself or has not answered yet.
	StateBusy          State = "busy"
	StateNeedsCleaning State = "needs_cleaning"
	StateIdle          State = "idle"
)

// BusyWithoutJob says whether the drive works with a tape of the catalog and no job does that. For an old
// tape whose note has begun, that means that the note is being written.
func (d Drive) BusyWithoutJob(tape string) bool {
	return d.State == StateBusy && d.Job == 0 && d.Loaded != nil && d.Loaded.Tape == tape
}

// Chosen says whether the drive gets jobs.
func (d Drive) Chosen() bool { return d.Role != "" }

// Replaced says whether the drive got jobs once, until another one was chosen in its place.
func (d Drive) Replaced() bool { return !d.Chosen() && d.Version > 1 }

// Forgotten says that the drive is gone and gets no jobs, such as a broken one that was
// replaced. Nobody has to do anything about it.
func (d Drive) Forgotten() bool { return !d.Chosen() && d.State == StateGone }

// Model names a drive in a sentence: "HP Ultrium 3000". It has the serial number if among has
// another drive of the same model that is not forgotten.
func Model(d Drive, among []Drive) string {
	model := func(d Drive) string { return strings.TrimSpace(d.Vendor + " " + d.Model) }
	if slices.ContainsFunc(among, func(o Drive) bool { return o.Serial != d.Serial && model(o) == model(d) && !o.Forgotten() }) {
		return strings.TrimSpace(model(d) + " " + d.Serial)
	}
	return model(d)
}

// Around returns the drives that are not forgotten.
func Around(all []Drive) (some []Drive) {
	for _, d := range all {
		if !d.Forgotten() {
			some = append(some, d)
		}
	}
	return some
}

// ChosenOf returns the drives that get jobs, also one that is switched off.
func ChosenOf(all []Drive) (chosen []Drive) {
	for _, d := range all {
		if d.Chosen() {
			chosen = append(chosen, d)
		}
	}
	return chosen
}

// NoneReads says that no drive that gets jobs can read a tape of a generation. Without any drive,
// nobody knows that yet.
func NoneReads(all []Drive, g tape.Generation) bool {
	chosen := ChosenOf(all)
	return len(chosen) > 0 && !slices.ContainsFunc(chosen, func(d Drive) bool { return d.Generation.Reads(g) })
}

// Role says which jobs a drive gets.
type Role string

const (
	RoleAll Role = "all"
	// RoleNewVolumes is for a new drive next to an old one. It leaves open volumes to the other
	// drive, but for those on tapes that the other one cannot write. See Adds.
	RoleNewVolumes Role = "new_volumes"
	// RoleFinishVolumes is for the old drive then: it fills the tapes that are open, makes copies
	// of old ones and reads, and begins no new volume.
	RoleFinishVolumes Role = "finish_volumes"
	RoleReadOnly      Role = "read_only"
)

// Roles returns all roles.
func Roles() []Role { return []Role{RoleAll, RoleNewVolumes, RoleFinishVolumes, RoleReadOnly} }

// Work is what a job does with a drive.
type Work int

const (
	Reading     Work = iota
	OpenVolumes      // adds to a tape that has files
	NewVolumes       // begins a tape for a new volume
	Copies           // writes all of a tape for a volume that is there: a copy or a rebuild
)

// Allows says whether a drive with this role does a kind of work. Without a role, it does nothing.
func (r Role) Allows(w Work) bool {
	switch r {
	case RoleAll:
		return true
	case RoleNewVolumes:
		return w != OpenVolumes
	case RoleFinishVolumes:
		return w != NewVolumes
	case RoleReadOnly:
		return w == Reading
	}
	return false
}

// Adds reports whether a drive adds to open volumes on tapes of a generation, next to all others.
// One for new volumes does so if no drive whose task it is can write them. Otherwise each job
// would begin a new tape, because nobody filled the last one.
func Adds(all []Drive, d Drive, g tape.Generation) bool {
	if !d.Generation.Writes(g) {
		return false
	}
	if d.Role != RoleNewVolumes {
		return d.Role.Allows(OpenVolumes)
	}
	chosen := ChosenOf(all)
	return len(chosen) > 1 && !slices.ContainsFunc(chosen, func(d Drive) bool { return d.Role.Allows(OpenVolumes) && d.Generation.Writes(g) })
}

// Couple reports whether one drive can write a copy while another one reads the original. from is the
// generation of the original, and onto that of the tape which becomes the copy. For a blank one, onto
// is 0, and least is the oldest generation with room for everything. A generation that is 0 is
// unknown, and then the tape itself decides later.
func Couple(writes, reads Drive, from, onto, least tape.Generation) bool {
	switch {
	case writes.Serial == reads.Serial, !writes.Role.Allows(Copies), !reads.Role.Allows(Reading):
		return false
	case from != 0 && !reads.Generation.Reads(from):
		return false
	case onto != 0:
		return writes.Generation.Writes(onto)
	}
	return writes.Generation >= least
}

// Loaded is a short description of the tape in a drive.
type Loaded struct {
	// Tape is the number of the tape, such as "T007", or empty if it is not in the
	// catalog.
	Tape           string
	Blank          bool
	WriteProtected bool
	// LTFS means that there is a volume that can be mounted.
	LTFS bool
	// Foreign means that the tape is not blank and not in the catalog, so it may
	// hold data that exists nowhere else.
	Foreign bool
	// Cartridge is what the drive says about the tape. To find out which tape it
	// is, compare the UUID of the volume, not the barcode.
	Cartridge tape.Tape
	// Stay names the time that the tape has been in the drive without a break, for a
	// question about exactly this tape: an answer counts only as long as the name is the
	// same. It is another one as soon as the registry cannot be certain, so also after the
	// drive was gone or another program has used it, when what is on the tape has changed,
	// and after a restart of tapeshelf. It is "" while the registry does not know.
	Stay string
	// Used means that a job has worked with the tape since it was inserted, or may have: then
	// nobody has inserted a wrong one, whatever the next job needs. See the function Used.
	Used bool
	// Leaving says what becomes of the tape without a person. See Registry.AnnounceEjects.
	Leaving Leaving
}

// Leaving is what tapeshelf does with a tape by itself. Its zero value is that nothing happens,
// which is always so unless the user has switched it on; see the package ejecting.
type Leaving struct {
	// At is when the tape comes out if no job needs it until then, or zero.
	At time.Time
	// Kept means that somebody wants this one to stay in.
	Kept bool
	// Stuck means that the drive did not give it out. Tapeshelf does not try it again.
	Stuck bool
}

// describe summarises a tape. Whether it has a number, and so whether it is
// foreign, is found out by Registry.withNumbers when a Drive is read: a tape can
// get its number later than the drive was asked.
func describe(t *tape.Tape) *Loaded {
	if t == nil {
		return nil
	}
	return &Loaded{
		Blank:          t.Content == tape.ContentBlank,
		WriteProtected: t.WriteProtected,
		LTFS:           t.Content == tape.ContentVolume,
		Cartridge:      *t,
	}
}

const (
	// scanEvery is how often the registry looks for drives that were connected or
	// disconnected.
	scanEvery = 5 * time.Second
	// pollEvery is how often it asks a drive that nobody uses, unless the drive is a
	// Calm one, as real drives are. A person who inserts a tape waits that long for
	// the application to notice.
	pollEvery = 2 * time.Second
)
