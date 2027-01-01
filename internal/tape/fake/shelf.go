// Package fake simulates tape drives and tapes in a directory. It is meant to be
// as strict as the real thing: data is only appended and is lost without a sync,
// space runs out, errors arrive late, and everything takes as long as on a real
// drive.
//
// A Shelf holds the tapes and the drives; it stands for the room with the
// hardware. It outlives the application: to simulate a restart, keep the Shelf
// and its drives and start the application again, or open the same directory
// again. Only one Shelf may use a directory at a time.
//
// The type Drive has two sides. The methods of tape.Drive are for the
// application. The others are what a human does with the drive, and faults to
// inject; tests and the developer pages use them.
//
// # Time
//
// The simulation waits with the time package. Run a test inside
// synctest.Test, where the clock jumps forward whenever everything waits, and a
// tape is written in milliseconds. Create the Shelf inside the same bubble. For
// tests that do not care about time, and for developing in the browser, set
// DriveOptions.Speed.
//
// # Directory
//
//	drives/<serial>.json       the drive and the tape in it
//	tapes/<id>/tape.json       the cartridge: generation, chip, faults
//	tapes/<id>/index.json      the index of the last sync
//	tapes/<id>/unmounted.json  the index of the last proper unmount, if a sync came after it
//	tapes/<id>/data/<number>   the data of each file, in the order on the tape
//	tapes/<id>/files/...       the files of the last sync under their names
//
// files/ is what another program would see on the mounted tape. It is made of
// hard links to data/ when somebody asks for it, see Tape.FilesDir and
// Shelf.ShowFiles; nothing here reads it.
package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Shelf is a set of simulated tapes and drives in one directory.
type Shelf struct {
	dir string

	// mu guards everything in the package. It is never held while waiting,
	// because a goroutine that waits for a mutex stops the clock of synctest.
	mu     sync.Mutex
	tapes  map[string]*Tape
	drives map[string]*Drive
	show   bool // see ShowFiles
}

// Open opens the shelf in a directory, which is created if necessary. Its tapes
// are there at once; its drives come back with AddDrive.
func Open(dir string) (*Shelf, error) {
	s := &Shelf{dir: dir, tapes: map[string]*Tape{}, drives: map[string]*Drive{}}
	for _, sub := range []string{"tapes", "drives"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "tapes"))
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		t := &Tape{shelf: s, id: e.Name()}
		err := readJSON(t.path("tape.json"), &t.meta)
		if errors.Is(err, fs.ErrNotExist) {
			continue // not a tape, such as .DS_Store
		}
		if err != nil {
			return nil, err
		}
		s.tapes[t.id] = t
	}
	return s, nil
}

// ShowFiles lets every sync from now on bring Tape.FilesDir up to date, for a person or a
// program that looks into it at any time. Without it, only a call of FilesDir does that: the
// links take more time than everything else that a tape does.
func (s *Shelf) ShowFiles() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.show = true
}

// idPattern keeps names of tapes and drives usable as file names everywhere.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// TapeOptions describes a new tape.
type TapeOptions struct {
	// ID names the tape on the shelf. The application never sees it. The default
	// is "tape-1" and so on.
	ID         string
	Generation tape.Generation
	// Capacity is how many bytes the tape holds. The default is a millionth of the
	// real capacity, such as 1.5 MB for LTO-5.
	Capacity int64
	// Content is what is on the tape. The default, ContentUnknown, means blank.
	// ContentVolume is an empty volume that tapeshelf does not know, and
	// ContentOther is data of another program.
	Content        tape.Content
	WriteProtected bool
	// Variant makes it a tape that is not the ordinary one of its generation.
	Variant tape.Variant
	// Calibration is how long a drive has to measure the tape before its first use, as with
	// a new LTO-9 tape; see tape.Status.Calibrating. It begins again when it is interrupted.
	// The default, 0, means that the tape was calibrated before.
	Calibration time.Duration
	// Cleaning makes it a cleaning cartridge. The fields above except ID do not
	// matter then.
	Cleaning bool
	// UsedUp is a cleaning cartridge that does not clean any more.
	UsedUp bool
}

// AddTape puts a new tape on the shelf.
func (s *Shelf) AddTape(opts TapeOptions) (*Tape, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if opts.ID == "" {
		for n := 1; opts.ID == "" || s.taken(opts.ID); n++ {
			opts.ID = fmt.Sprintf("tape-%d", n)
		}
	}
	if !idPattern.MatchString(opts.ID) {
		return nil, fmt.Errorf("tape ID %q must be letters, digits, - and _", opts.ID)
	}
	if s.taken(opts.ID) {
		return nil, fmt.Errorf("tape %s exists already", opts.ID)
	}
	if opts.Content == tape.ContentUnknown {
		opts.Content = tape.ContentBlank
	}
	t := &Tape{shelf: s, id: opts.ID, meta: cartridge{
		Serial:         newSerial(),
		Generation:     opts.Generation,
		Capacity:       opts.Capacity,
		Content:        opts.Content,
		WriteProtected: opts.WriteProtected,
		Variant:        opts.Variant,
		Calibration:    opts.Calibration,
	}}
	if opts.Cleaning {
		t.meta = cartridge{Serial: t.meta.Serial, CleaningsLeft: newCleaningCartridge, Cleaning: true}
		if opts.UsedUp {
			t.meta.CleaningsLeft = 0
		}
	} else {
		capacity, _ := opts.Generation.Native()
		// A drive can be given an LTO-4 tape too; it is of no use to LTFS.
		if capacity == 0 && (opts.Generation < 1 || opts.Generation > 4) {
			return nil, fmt.Errorf("no such tape generation: %d", opts.Generation)
		}
		if t.meta.Capacity == 0 {
			t.meta.Capacity = max(capacity/1e6, 1)
		}
		if t.meta.Capacity < 0 {
			return nil, fmt.Errorf("tape capacity %d is negative", opts.Capacity)
		}
	}
	if err := os.MkdirAll(t.path(""), 0o755); err != nil {
		return nil, err
	}
	if t.meta.Content == tape.ContentVolume {
		foreign := tape.VolumeInfo{UUID: newUUID(), Name: "BACKUP", Barcode: ""}
		if err := t.writeEmptyVolume(foreign); err != nil {
			return nil, err
		}
	}
	if err := t.save(); err != nil {
		return nil, err
	}
	s.tapes[t.id] = t
	return t, nil
}

// taken reports whether a tape cannot have the ID. A directory that is not a tape
// counts too, so that nothing in it is ever overwritten.
func (s *Shelf) taken(id string) bool {
	_, err := os.Lstat(filepath.Join(s.dir, "tapes", id))
	return s.tapes[id] != nil || !errors.Is(err, fs.ErrNotExist)
}

// Tape returns the tape with an ID, or nil.
func (s *Shelf) Tape(id string) *Tape {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tapes[id]
}

// Tapes returns all tapes sorted by ID, including those in a drive.
func (s *Shelf) Tapes() []*Tape {
	s.mu.Lock()
	defer s.mu.Unlock()
	var all []*Tape
	for _, id := range slices.Sorted(maps.Keys(s.tapes)) {
		all = append(all, s.tapes[id])
	}
	return all
}

// DriveOptions describes a simulated drive.
type DriveOptions struct {
	Serial     string
	Generation tape.Generation
	// Speed divides all durations. 0 means 1, the speed of a real drive. Instant
	// removes them.
	Speed float64
	// EndUnknown makes it a drive that cannot say whether a tape has its end of data. See Drive.LoseEnd
	// and Drive.HideEnd.
	EndUnknown bool
}

// AddDrive connects a drive. If the directory has a drive with this serial
// number from before, it comes back with the tape that was in it, which is then
// loaded again as after switching the drive on, but the drive has started already.
func (s *Shelf) AddDrive(opts DriveOptions) (*Drive, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !idPattern.MatchString(opts.Serial) {
		return nil, fmt.Errorf("serial number %q must be letters, digits, - and _", opts.Serial)
	}
	if s.drives[opts.Serial] != nil {
		return nil, fmt.Errorf("drive %s exists already", opts.Serial)
	}
	// A drive that is too old is of no use either, but it can be connected.
	if capacity, _ := opts.Generation.Native(); capacity == 0 && (opts.Generation < 1 || opts.Generation > 4) {
		return nil, fmt.Errorf("no such drive generation: %d", opts.Generation)
	}
	if opts.Speed == 0 {
		opts.Speed = 1
	}
	if !(opts.Speed > 0) {
		return nil, fmt.Errorf("drive speed %v is not positive", opts.Speed)
	}
	d := &Drive{
		shelf: s,
		speed: opts.Speed,
		slow:  1,
		info: tape.DriveInfo{
			Serial:     opts.Serial,
			Vendor:     "HP",
			Model:      fmt.Sprintf("Ultrium %d-SCSI", opts.Generation),
			Firmware:   "FAKE",
			Device:     "fake:" + opts.Serial,
			Generation: opts.Generation,
			Simulated:  true,
		},
	}
	err := readJSON(d.path(), &d.saved)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	d.saved.Silent = d.saved.Silent || opts.EndUnknown
	if id := d.saved.Tape; id != "" {
		t := s.tapes[id]
		if t == nil {
			return nil, fmt.Errorf("drive %s holds tape %s, which is not in %s", opts.Serial, id, s.dir)
		}
		d.tape, t.drive = t, d
	}
	if err := d.save(); err != nil {
		return nil, err
	}
	s.drives[opts.Serial] = d
	d.powerUp(0)
	return d, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces the file as a whole, so that a killed process leaves the
// old or the new content.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}
