// Package simulator is the hardware of TAPESHELF_DEV=1: a simulated drive and a
// shelf of tapes in one directory. Only the page /dev/drive uses it.
//
// It has what a person does with the hardware, and the faults that can happen to
// it. Everything that the application does with the drive goes through the
// package app, as with a real one.
package simulator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// Serial is the serial number of the simulated drive.
const Serial = "SIMULATOR"

// speed makes a minute of a real drive take a second. Loading a tape takes a third
// of a second then, and writing a whole one three minutes.
const speed = 60

// Simulator is one drive with the shelf, which it can share with more drives; see At. It is safe for
// concurrent use.
//
// It changes nothing outside the directory: tapes are found by their id on the
// shelf, and no name from outside becomes a part of a path there.
type Simulator struct {
	shelf *fake.Shelf
	drive *fake.Drive
	room  *room
}

// room has all drives, the first one first.
type room struct {
	speed float64

	mu     sync.Mutex
	drives []*fake.Drive
}

// Open opens the shelf in a directory, which is created if necessary, with an LTO-5 drive.
// The tapes are still there after a restart, and one that was in the drive is
// loaded again. Call it only with TAPESHELF_DEV=1.
func Open(dir string) (*Simulator, error) { return OpenWith(dir, 5) }

// OpenWith is Open with a drive of any generation. It may be another one than the last time.
func OpenWith(dir string, g tape.Generation) (*Simulator, error) { return open(dir, g, speed, Serial) }

// OpenFor is OpenWith for the drive agent on the same computer as tapeshelf, whose drive needs
// another serial number than that of tapeshelf.
func OpenFor(dir string, g tape.Generation, serial string) (*Simulator, error) {
	return open(dir, g, speed, serial)
}

func open(dir string, g tape.Generation, speed float64, serial string) (*Simulator, error) {
	shelf, err := fake.Open(dir)
	if err != nil {
		return nil, err
	}
	shelf.ShowFiles() // a developer can look at them
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: g, Speed: speed})
	if err != nil {
		return nil, err
	}
	s := &Simulator{shelf, drive, &room{speed: speed, drives: []*fake.Drive{drive}}}
	for _, g := range tape.Generations { // the others from before
		if _, err := os.Stat(filepath.Join(dir, "drives", another(g)+".json")); err == nil {
			if _, err := s.AddDrive(int(g)); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// another is the serial number of one more drive. There is one of each generation at most, so its name
// says everything that has to be known about it after a restart.
func another(g tape.Generation) string { return fmt.Sprintf("%s-LTO%d", Serial, int(g)) }

// AddDrive connects one more drive and returns its serial number. It stays, also after a restart; who does not
// want it any more can switch it off.
func (s *Simulator) AddDrive(generation int) (serial string, err error) {
	g := tape.Generation(generation)
	if !slices.Contains(tape.Generations, g) {
		return "", fault.Invalid("generation", "must be from 5 to 10.")
	}
	s.room.mu.Lock()
	defer s.room.mu.Unlock()
	serial = another(g)
	if slices.ContainsFunc(s.room.drives, func(d *fake.Drive) bool { return d.Info().Serial == serial }) {
		return "", fault.New(fault.Conflict, "There is another %s drive already.", g.Printed())
	}
	d, err := s.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: g, Speed: s.room.speed})
	if err != nil {
		return "", err
	}
	s.room.drives = append(s.room.drives, d)
	return serial, nil
}

// At returns the same for another drive: what a person does at that one. "" is the first.
func (s *Simulator) At(serial string) (*Simulator, error) {
	for _, d := range s.all() {
		if serial == "" || d.Info().Serial == serial {
			return &Simulator{s.shelf, d, s.room}, nil
		}
	}
	return nil, fault.New(fault.NotFound, "There is no such drive.")
}

func (s *Simulator) all() []*fake.Drive {
	s.room.mu.Lock()
	defer s.room.mu.Unlock()
	return slices.Clone(s.room.drives)
}

// Find is the drives.Source of the simulated drives.
func (s *Simulator) Find(context.Context) (found []tape.Drive, err error) {
	for _, d := range s.all() {
		found = append(found, d)
	}
	return found, nil
}

// State is what a person would see in the room.
type State struct {
	Serial     string
	Generation tape.Generation  // of the drive
	Drives     []tape.DriveInfo // all that there are
	PoweredOn  bool
	EndHidden  bool             // the drive cannot say whether a tape has its end of data
	Tapes      []fake.TapeState // also those in the drives
}

func (s *Simulator) State() State {
	state := State{Serial: s.drive.Info().Serial, Generation: s.drive.Info().Generation, PoweredOn: s.drive.PoweredOn(), EndHidden: s.drive.HidesEnd()}
	for _, d := range s.all() {
		state.Drives = append(state.Drives, d.Info())
	}
	for _, t := range s.shelf.Tapes() {
		state.Tapes = append(state.Tapes, t.State())
	}
	return state
}

// TapeKind is what a new tape is.
type TapeKind string

const (
	TapeBlank    TapeKind = "blank"
	TapeVolume   TapeKind = "volume" // an LTFS volume of somebody else
	TapeOther    TapeKind = "other"  // data of another program
	TapeCleaning TapeKind = "cleaning"
)

// AddTape puts a new tape on the shelf. A blank one of LTO-9 has to be calibrated, as any that
// comes out of its wrapping. A cleaning cartridge has no generation
// and cannot be write-protected, so both are ignored then.
func (s *Simulator) AddTape(kind TapeKind, generation int, writeProtected bool) error {
	opts := fake.TapeOptions{Generation: tape.Generation(generation), WriteProtected: writeProtected}
	switch kind {
	case TapeBlank:
		opts.Content = tape.ContentBlank
		opts.Calibration, _ = opts.Generation.Calibration()
	case TapeVolume:
		opts.Content = tape.ContentVolume
	case TapeOther:
		opts.Content = tape.ContentOther
	case TapeCleaning:
		opts = fake.TapeOptions{Cleaning: true}
	default:
		return fault.Invalid("kind", "must be one of the kinds in the list.")
	}
	if kind != TapeCleaning && (generation < 4 || generation > 10) {
		return fault.Invalid("generation", "must be from 4 to 10.")
	}
	_, err := s.shelf.AddTape(opts)
	return err
}

// Insert puts a tape from the shelf into the drive, in place of an ejected one.
func (s *Simulator) Insert(id string) error {
	t, err := s.tape(id)
	if err != nil {
		return err
	}
	here := s.drive.Info().Serial
	if in := t.State().Drive; in != "" && in != here {
		return fault.New(fault.Conflict, "%s is in another drive. Take it out there first.", id)
	}
	for _, other := range s.shelf.Tapes() {
		if o := other.State(); o.Drive == here && !o.Ejected {
			return fault.New(fault.Conflict, "%s is in the drive. Eject it first.", o.ID)
		}
	}
	return s.drive.Insert(t)
}

// TakeOut puts the ejected tape back on the shelf.
func (s *Simulator) TakeOut() error {
	for _, t := range s.shelf.Tapes() {
		if o := t.State(); o.Drive == s.drive.Info().Serial && !o.Ejected {
			return fault.New(fault.Conflict, "%s is not ejected. Eject it first, or pull it out by force.", o.ID)
		}
	}
	return s.drive.TakeOut()
}

// DriveFault is something that happens to the drive. Some have a number.
type DriveFault string

const (
	FaultPowerOff DriveFault = "power_off"
	FaultPowerOn  DriveFault = "power_on" // the end of a power cut
	// FaultPowerOffAfter cuts the power after a number of bytes was written.
	FaultPowerOffAfter DriveFault = "power_off_after"
	// These two cut the power in a certain sync, before or after the index is on
	// the tape.
	FaultPowerOffBeforeIndex DriveFault = "power_off_before_index"
	FaultPowerOffAfterIndex  DriveFault = "power_off_after_index"
	// FaultPowerOffNoEnd is FaultPowerOffAfter, and the tape has no end of data afterwards.
	FaultPowerOffNoEnd DriveFault = "power_off_no_end"
	FaultPullOut       DriveFault = "pull_out"
	// FaultEndLTFS ends LTFS, as the kernel does when the memory is full. The drive stays on.
	FaultEndLTFS DriveFault = "end_ltfs"
	// FaultSlow makes writing take that many times as long.
	FaultSlow DriveFault = "slow"
	// FaultAlert raises the TapeAlert flag with that number.
	FaultAlert DriveFault = "alert"
	// FaultCorrectedReads adds to the read errors that the drive has corrected. They count
	// for the job that uses the drive.
	FaultCorrectedReads DriveFault = "corrected_reads"
	// FaultEndHidden makes it a drive that cannot say whether a tape has its end of data, and
	// FaultEndShown one that can. It stays so after a restart.
	FaultEndHidden DriveFault = "end_hidden"
	FaultEndShown  DriveFault = "end_shown"
)

// FailDrive makes a fault happen, also while a job uses the drive.
func (s *Simulator) FailDrive(f DriveFault, n int64) error {
	switch f {
	case FaultPowerOffAfter, FaultPowerOffNoEnd, FaultPowerOffBeforeIndex, FaultPowerOffAfterIndex, FaultSlow, FaultAlert, FaultCorrectedReads:
		if n < 1 || f == FaultAlert && n > 64 {
			return badNumber(f == FaultAlert)
		}
	}
	switch f {
	case FaultPowerOff:
		s.drive.PowerOff()
	case FaultPowerOn:
		s.drive.PowerOn()
	case FaultPowerOffAfter:
		s.drive.PowerOffAfter(n)
	case FaultPowerOffNoEnd:
		s.drive.LoseEnd()
		s.drive.PowerOffAfter(n)
	case FaultPowerOffBeforeIndex:
		s.drive.PowerOffAtSync(int(n), fake.BeforeIndex)
	case FaultPowerOffAfterIndex:
		s.drive.PowerOffAtSync(int(n), fake.AfterIndex)
	case FaultPullOut:
		return s.drive.PullOut()
	case FaultEndLTFS:
		if !s.drive.PoweredOn() {
			return fault.New(fault.Conflict, "The drive is off, so LTFS does not run.")
		}
		s.drive.EndLTFS()
	case FaultSlow:
		s.drive.SlowWrites(float64(n))
	case FaultAlert:
		s.drive.RaiseAlert(tape.Alert(n))
	case FaultCorrectedReads:
		s.drive.CorrectReads(n)
	case FaultEndHidden, FaultEndShown:
		return s.drive.HideEnd(f == FaultEndHidden)
	default:
		return unknownFault()
	}
	return nil
}

// TapeFault is something that is wrong with a tape. It stays with the tape.
type TapeFault string

const (
	// FaultBadSpot makes writing fail from an offset on.
	FaultBadSpot TapeFault = "bad_spot"
	// FaultShort makes the tape end at an offset.
	FaultShort TapeFault = "short"
	// FaultShortFinal is the same, and then nothing on the tape can be changed or removed.
	FaultShortFinal TapeFault = "short_final"
	// FaultSmaller gives the tape less room than its generation says, so many bytes.
	FaultSmaller TapeFault = "smaller"
	// FaultNoMount makes a tape that LTFS cannot read.
	FaultNoMount TapeFault = "no_mount"
	// FaultNoIndex takes every index from a volume, as a power cut during an unmount can do.
	FaultNoIndex TapeFault = "no_index"
	// FaultUnreadable makes a file unreadable from an offset on.
	FaultUnreadable TapeFault = "unreadable"
	// FaultCorrupt changes the byte at an offset of a file.
	FaultCorrupt TapeFault = "corrupt"
	// FaultNone removes all of them.
	FaultNone TapeFault = "none"
	// These two move the write-protect tab.
	FaultProtect   TapeFault = "protect"
	FaultUnprotect TapeFault = "unprotect"
)

// FailTape damages a tape, on the shelf or in the drive. path is the file on the
// tape for the faults of a file; it need not exist yet.
func (s *Simulator) FailTape(id string, f TapeFault, path string, n int64) error {
	t, err := s.tape(id)
	if err != nil {
		return err
	}
	switch f {
	case FaultBadSpot, FaultShort, FaultShortFinal, FaultSmaller:
		if n < 1 {
			return badNumber(false)
		}
	case FaultUnreadable, FaultCorrupt:
		if tape.ValidatePath(path) != nil {
			return fault.Invalid("path", "must be the path of a file on the tape, such as _tapeshelf/README.txt.")
		}
		if n < 0 {
			return fault.Invalid("number", "must not be negative.")
		}
	case FaultProtect, FaultUnprotect:
		if t.State().Drive != "" {
			return fault.New(fault.Conflict, "%s is in the drive. Take it out first.", id)
		}
	}
	switch f {
	case FaultBadSpot:
		return t.FailWritesAt(n)
	case FaultShort:
		return t.EndAt(n)
	case FaultShortFinal:
		return t.EndWithoutWarningAt(n)
	case FaultSmaller:
		return t.Shrink(n)
	case FaultNoMount:
		return t.FailMounts()
	case FaultNoIndex:
		return t.LoseIndex()
	case FaultUnreadable:
		return t.MakeUnreadable(path, n)
	case FaultCorrupt:
		return t.Corrupt(path, n)
	case FaultNone:
		return t.ClearFaults()
	case FaultProtect, FaultUnprotect:
		return t.SetWriteProtected(f == FaultProtect)
	}
	return unknownFault()
}

func (s *Simulator) tape(id string) (*fake.Tape, error) {
	if t := s.shelf.Tape(id); t != nil {
		return t, nil
	}
	return nil, fault.New(fault.NotFound, "There is no such tape on the shelf.")
}

func badNumber(alert bool) error {
	if alert {
		return fault.Invalid("number", "must be a TapeAlert flag, from 1 to 64.")
	}
	return fault.Invalid("number", "must be 1 or more.")
}

func unknownFault() error { return fault.Invalid("fault", "must be one of the faults in the list.") }
