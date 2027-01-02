// Package tape defines what the rest of tapeshelf knows about a tape drive: the
// interfaces Drive and Volume, their errors, and the generations of LTO.
//
// Two kinds of backend must be able to implement them: LTFS through its FUSE
// mount, and an own format on the raw tape device. So nothing here mentions a
// mount point or a device block, data is only ever appended, and what is on the
// tape for certain is decided by one call, Volume.Sync. The package tapetest
// checks an implementation against the rules in these comments.
//
// # Cancellation
//
// A method that takes a context can be interrupted and then returns the error
// of the context. Its comment says what that leaves behind. A method without a
// context always runs to its end, because stopping it halfway would help nobody
// or would leave the tape in an unknown state.
//
// # Errors
//
// Test errors with errors.Is; implementations wrap them with details. Besides
// the errors of this package, fs.ErrExist and fs.ErrNotExist are used for files.
package tape

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Drive is one tape drive. Its methods may be called from several goroutines.
//
// A drive does one thing at a time. While Format, Erase, Mount or Eject runs,
// or a volume is mounted, another of these calls fails with ErrBusy; it does not
// wait. Format, Erase and Mount also fail with ErrBusy while a tape is being
// loaded or the drive is being cleaned, so call Load first. Status and Info
// always work. If it is another program that has the drive, the error is ErrInUse, which is an
// ErrBusy too. A real drive tries again for some seconds before that.
//
// A tape whose End is EndMissing is never written again, because every attempt to write an end mark has
// made blocks far in front of it unreadable. Mount with ReadWrite, Format and ChipWriter.WriteChip fail
// with ErrNoEnd for it and change nothing, also if the tape is write-protected. It can still be read, see
// Mount, and Erase works as for any other tape.
//
// Every method except Info fails with ErrDriveGone while the drive is switched
// off or disconnected. The same Drive works again when the drive is back. The error is
// ErrProgramEnded, which is an ErrDriveGone too, if only LTFS has ended. After Format or Erase, nobody
// knows then what is on the tape.
type Drive interface {
	// Info says which drive this is. It does not change and needs no access to
	// the drive.
	Info() DriveInfo

	// Status is meant to be polled and returns quickly, with one exception: the
	// first call after a tape was inserted may read the beginning of the tape to
	// identify it, which can take a minute. Until the tape is identified, the
	// state is StateMoving.
	//
	// While an operation runs or a volume is mounted, the alerts, the counters,
	// the temperature and the tape may be as old as the beginning of the operation,
	// because not every backend can ask the drive then. Asking for the Status never
	// disturbs what runs, so a caller may do it at any time.
	Status(ctx context.Context) (Status, error)

	// Load waits until the tape in the drive is ready and identified. A tape that
	// was ejected but not taken out is pulled in again. It fails with ErrNoTape
	// when there is none, also after a cleaning cartridge has done its work. When
	// it is interrupted, the drive goes on loading. For a tape that the drive has to
	// calibrate, see Status.Calibrating, that can take hours.
	Load(ctx context.Context) error

	// Eject rewinds and ejects the tape. Without a tape it does nothing. It never
	// unmounts: with a mounted volume it fails with ErrBusy, as it does while the
	// drive is being cleaned or calibrates a tape. A backend locks the eject button of the drive while
	// a volume is mounted.
	Eject() error

	// Format puts an empty volume on a blank tape. It fails with ErrNotBlank on
	// any other tape, so it cannot destroy data; only Erase can.
	//
	// After an interruption, a power cut or another error during Format, the tape
	// may be neither blank nor hold a volume. Erase it and format it again.
	Format(ctx context.Context, opts FormatOptions) error

	// Erase makes the tape blank, whatever is on it. It is the only method that
	// destroys data. cartridge must be the Cartridge of the tape that the caller
	// means, from Status; Erase fails with ErrWrongTape if another one is in the
	// drive by now. What Format says about interruptions applies here too.
	Erase(ctx context.Context, cartridge string) error

	// Mount opens the volume on the tape. It fails with ErrNoVolume when there is
	// none. Only one volume can be mounted at a time, and the caller must unmount
	// it.
	//
	// When the last mount did not end with Unmount, for example after a power cut,
	// a ReadWrite mount first repairs the volume to its state at the last sync.
	// This can take long. A ReadOnly mount may fail with ErrNeedsRepair then.
	// An interrupted Mount does no harm.
	//
	// A tape whose End is EndMissing is not repaired. A ReadOnly mount returns a volume with the files as
	// the last proper Unmount has left them, and what was synced after that is not there. Only if a power cut
	// during an Unmount has taken that list, they are the files that this Unmount was to leave. It needs no
	// write-protect tab and never fails with ErrNeedsRepair. Like every read-only volume, it takes no change.
	// It fails with ErrMedia if the list of these files cannot be read or contradicts itself, and never
	// returns an older one instead. Nothing was changed then either.
	//
	// If End is EndUnknown, nobody knows before the mount whether the end is there, and everything above
	// applies as if it were. When it turns out to be missing, Mount fails with ErrNoEnd in both modes and
	// has changed nothing. End is EndMissing from then on, so the next ReadOnly mount reads the tape.
	// Whoever knows already that the end is missing mounts with ReadNoEnd, and then the drive need not say it.
	Mount(ctx context.Context, mode MountMode) (Volume, error)
}

// DriveInfo identifies a drive. Serial is the only field that is unique and
// stays the same when the drive moves to another port.
type DriveInfo struct {
	Serial     string
	Vendor     string
	Model      string
	Firmware   string
	Device     string // where it is attached now, for display only
	Generation Generation
	// Simulated is true for the drive of TAPESHELF_DEV=1, which must never show up
	// in an instance without that variable.
	Simulated bool
	// Computer is the name of another computer that has the drive, see docs/drive-agent.md, or ""
	// for this one. Only the main program knows it, from the connection, so it never travels.
	Computer string `json:"-"`
}

// Status is the state of a drive at one moment.
type Status struct {
	State State
	// Tape is nil unless the state is StateLoaded.
	Tape *Tape
	// Calibrating is since when the drive has been measuring a new tape, as far as this Drive
	// has seen, or zero if it does not. The state is StateMoving meanwhile. A drive does that
	// with every new LTO-9 tape, once, and it can take two hours; see Generation.Calibration.
	// It must not be interrupted, because then it begins again. So Eject fails with ErrBusy,
	// Load waits for the end, and nothing that stops tapeshelf stops the drive.
	Calibrating time.Time
	// Alerts are the active TapeAlert flags in ascending order. Reading them from
	// a drive may clear them there, so the backend keeps each one until the next
	// tape is loaded, and a request for cleaning until the drive was cleaned. Only
	// AlertLostStatistics goes as soon as the drive does not set it any more.
	Alerts []Alert
	// AlertsKnown is false as long as the drive has not said which flags are active. No
	// alerts mean nothing then.
	AlertsKnown bool
	// PowerOnHours and Loads are nil if the drive does not say them.
	PowerOnHours, Loads *int
	// CorrectedReads is how many read errors the drive has corrected while this Drive
	// was watched. It only grows, so a user of the drive compares two values. It is nil
	// if the drive does not count.
	CorrectedReads *int64
	// Temperature is the last one that the drive has said, or nil if it says none.
	Temperature *Temperature
	// CleanedAt is when a cleaning cartridge last did its work while this Drive was
	// watched, or zero. A cartridge that is used up has not cleaned anything.
	CleanedAt time.Time
}

// Temperature is that of a drive, as its own sensor says, in degrees Celsius.
type Temperature struct {
	Celsius int
	// Limit is up to where the drive may work all the time, as it says itself, or nil. Nothing else
	// in tapeshelf has a limit: what is too warm differs from drive to drive.
	Limit *int
	// ReadAt is when the drive said so.
	ReadAt time.Time
}

// NeedsCleaning reports whether the drive asks for a cleaning cartridge.
func (s Status) NeedsCleaning() bool {
	for _, a := range s.Alerts {
		if a == AlertCleanNow || a == AlertCleanPeriodic {
			return true
		}
	}
	return false
}

// State says what is in a drive. Whether a job uses the drive is not part of
// it, and a drive that is gone has no state: Status returns ErrDriveGone.
type State int

const (
	// StateNoTape also covers a tape that was ejected and not taken out yet.
	StateNoTape State = iota
	// StateMoving means that a tape is being loaded, identified or ejected.
	StateMoving
	// StateLoaded means that a tape is ready.
	StateLoaded
	// StateCleaning means that a cleaning cartridge is at work. It starts by
	// itself when the cartridge is inserted; then the drive ejects it.
	StateCleaning
)

func (s State) String() string {
	switch s {
	case StateNoTape:
		return "no tape"
	case StateMoving:
		return "moving"
	case StateLoaded:
		return "loaded"
	case StateCleaning:
		return "cleaning"
	}
	return fmt.Sprintf("State(%d)", int(s))
}

// Alert is the number of a TapeAlert flag, 1 to 64. The constants are those
// that tapeshelf acts on.
type Alert int

const (
	AlertReadFailure     Alert = 5
	AlertWriteFailure    Alert = 6
	AlertCleaningMedia   Alert = 11 // the tape in the drive is a cleaning cartridge
	AlertCleanNow        Alert = 20
	AlertCleanPeriodic   Alert = 21
	AlertCleaningExpired Alert = 22 // the cleaning cartridge is used up
	AlertTemperature     Alert = 36 // the drive is outside the temperatures that it allows
	// AlertLostStatistics is set while a drive starts after its power was cut, and goes out by itself.
	AlertLostStatistics Alert = 50
)

// AboutCleaning says whether the flag goes away with a cleaning, or only says that a cleaning cartridge is in
// the drive.
func (a Alert) AboutCleaning() bool {
	return a == AlertCleaningMedia || a == AlertCleanNow || a == AlertCleanPeriodic || a == AlertCleaningExpired
}

// Tape is what a drive knows about the loaded tape without mounting it, from
// the chip in the cartridge (MAM) and from the beginning of the tape.
type Tape struct {
	// Cartridge is the serial number that the manufacturer wrote into the chip.
	// It is empty when the chip cannot be read.
	Cartridge string
	// Generation is 0 when it cannot be found out. See Generation.Reads and
	// Generation.Writes for what the drive can do with the tape.
	Generation Generation
	// Variant is set for a tape that is not the ordinary one of its generation.
	Variant        Variant
	WriteProtected bool
	Content        Content
	// Volume is set only for ContentVolume.
	Volume VolumeInfo
	// LabelUUID is set only for ContentUnknown with EndMissing: the UUID in the label of LTFS at the beginning of a
	// tape on which no index can be trusted. It says which tape this is, and nothing about what can be read: no
	// Mount opens the tape. So whoever wants to use a volume compares Volume, and KnownUUID is for the rest. It is
	// empty if the drive does not say it, as an older drive agent.
	LabelUUID string `json:",omitempty"`
	// Label is the text in the chip: the volume name, unless SetLabel changed it.
	Label string
	// End says whether the end of the data is marked on the tape. See Drive about a tape without it.
	End End
	// Unmounted means that the drive knows that the last ReadWrite mount ended with Unmount, so the files of the
	// volume are safe from every later power cut; see Volume. Otherwise it was interrupted, or the drive cannot
	// tell, also for a tape without a volume. Whether the tape is write-protected makes no difference.
	Unmounted bool
}

// End says whether a tape has its end of data, the mark that a drive writes behind the last block. After a
// power cut during a write it is missing, and LTFS mounts nothing then.
type End int

const (
	// EndUnknown means that the drive does not say it, or was not asked. It does not mean that the tape is
	// fine, so never show it that way.
	EndUnknown End = iota
	// EndMarked means that the drive has found the end on every partition.
	EndMarked
	// EndMissing means that at least one partition has no end: the drive says so, or a mount has found it
	// out. Only Erase changes that. What a mount has found out is forgotten when the tape leaves the drive
	// or the drive starts again.
	EndMissing
)

func (e End) String() string {
	switch e {
	case EndUnknown:
		return "unknown"
	case EndMarked:
		return "marked"
	case EndMissing:
		return "missing"
	}
	return fmt.Sprintf("End(%d)", int(e))
}

// Content says what is on a tape.
type Content int

const (
	// ContentUnknown means that the tape cannot be read in this drive, because of
	// its kind or a defect. Never treat it as blank.
	ContentUnknown Content = iota
	ContentBlank
	// ContentVolume is a volume that Mount can open. It is not necessarily one
	// that tapeshelf wrote; compare the UUID with the catalog.
	ContentVolume
	// ContentOther is data in another format, or a volume that was not formatted
	// to the end.
	ContentOther
)

func (c Content) String() string {
	switch c {
	case ContentUnknown:
		return "unknown"
	case ContentBlank:
		return "blank"
	case ContentVolume:
		return "volume"
	case ContentOther:
		return "other data"
	}
	return fmt.Sprintf("Content(%d)", int(c))
}

// VolumeInfo identifies a volume. Format sets it once.
type VolumeInfo struct {
	// UUID is created by Format, so it changes when a tape is formatted again.
	UUID string
	// Name is the volume name, such as "Retro Games Vol. 1".
	Name string
	// Barcode is the tape number in the form of a barcode, such as "T00007L5".
	Barcode string
}

// FormatOptions are the names of a new volume.
type FormatOptions struct {
	Name    string
	Barcode string
}

// A barcode is a volume serial of six characters and a MediaID. LTFS stores
// the two parts separately and accepts no other length.
var barcodePattern = regexp.MustCompile(`^[A-Z0-9]{6}(L[5-9]|M8|[LP]A)$`)

// Validate returns an error for names that a tape cannot store. Format calls it
// before it touches the tape.
func (o FormatOptions) Validate() error {
	if o.Name == "" || o.Name != FitVolumeName(o.Name) {
		return fmt.Errorf("volume name %q must be text that LTFS can store, such as %q", o.Name, FitVolumeName(o.Name))
	}
	if !barcodePattern.MatchString(o.Barcode) {
		return fmt.Errorf("barcode %q must be six capital letters or digits and a media ID, such as T00007L5", o.Barcode)
	}
	return nil
}

// FitVolumeName makes a name for FormatOptions of any text: LTFS stores no slash, no
// control characters and only the Unicode form NFC, and the name of a volume is at
// most as long as that of a file. The result is empty if nothing is left.
func FitVolumeName(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '/':
			return '-'
		case unicode.IsControl(r), unicode.Is(unicode.Cn, r), r == utf8.RuneError:
			return -1
		}
		return r
	}, text)
	return strings.TrimSpace(Cut(strings.TrimSpace(norm.NFC.String(text)), maxNameBytes))
}

// maxLabelBytes is the size of the attribute "user medium text label".
const maxLabelBytes = 160

// FitLabel cuts a text to what fits into the chip of a cartridge, without
// cutting a character in half.
func FitLabel(text string) string { return Cut(text, maxLabelBytes) }

// Cut returns what of a text fits into a number of bytes, without cutting a character in half.
func Cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	end := limit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// MountMode says whether a mounted volume may be changed.
type MountMode int

const (
	// ReadOnly guarantees that nothing is written to the tape.
	ReadOnly MountMode = iota
	ReadWrite
	// ReadNoEnd is ReadOnly for a tape of which the caller knows that its end is missing, from the library for
	// example. The drive takes that as the truth, whatever it can say itself: it mounts the tape as one whose End
	// is EndMissing, and End is that from then on, until the tape is ejected or erased. So nobody is asked for
	// the write-protect tab of a tape that was not unmounted properly.
	ReadNoEnd
)
