package fake

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// newCleaningCartridge is how often a cleaning cartridge can be used.
const newCleaningCartridge = 50

// Tape is a simulated cartridge. Faults stay with it, also after Open.
type Tape struct {
	shelf *Shelf
	id    string
	meta  cartridge
	drive *Drive // nil on the shelf
}

// cartridge is the content of tape.json.
type cartridge struct {
	Serial         string
	Generation     tape.Generation
	Variant        tape.Variant `json:",omitempty"`
	Capacity       int64
	Content        tape.Content
	WriteProtected bool
	Label          string
	Volume         tape.VolumeInfo

	// Mounted is true from a ReadWrite mount until Unmount, so a tape that has it
	// later was not unmounted properly.
	Mounted bool

	// Calibration is what TapeOptions.Calibration says, until a drive has done it.
	Calibration time.Duration `json:",omitempty"`

	Cleaning      bool
	CleaningsLeft int

	// BadSpot and End are offsets, or 0 when there is none.
	BadSpot, End int64
	// Final is true if the tape takes no change at all once it has ended.
	Final  bool
	Damage []damage
}

// damage is a fault of one file that shows when the file is read.
type damage struct {
	Path   string
	Offset int64
	// Flip changes the byte at the offset. Otherwise everything from there on is
	// unreadable.
	Flip bool
	// Data is the number of the damaged file. It is 0 until the path is written,
	// so that a replacement of the file is not damaged too.
	Data int
}

// index is the content of index.json.
type index struct {
	Position int64 // the end of the data, in bytes
	Block    int64 // the same in tape blocks
	Next     int   // number of the next file in data/
	Files    []entry
}

type entry struct {
	Path    string
	Data    int // number in data/
	Size    int64
	ModTime time.Time
	Start   int64 // offset on the tape
	Block   int64
}

// blockSize is how much of a file goes into one block of the simulated tape.
const blockSize = 1024

// dataPartition has the files, as with LTFS. The other one has only the index.
const dataPartition = "b"

// firstBlock comes after the labels that LTFS writes first.
const firstBlock = 5

// indexSize is the space that each sync takes. It is a larger part of the tape
// than in reality, so that it cannot be overlooked.
func (t *Tape) indexSize() int64 { return t.meta.Capacity/10_000 + 1 }

// ID returns the name of the tape on the shelf.
func (t *Tape) ID() string { return t.id }

// FilesDir returns the directory with the files of the last sync under their
// names, as another program would see them. Do not change them. On a file system
// that ignores case, such as the one of macOS, of two files whose names differ
// only in case one is missing.
func (t *Tape) FilesDir() string { return t.path("files") }

// Files returns the files of the last sync in the order on the tape, as List does
// after the next mount. It needs no drive and takes no time, so a test can look
// at a tape at any moment.
func (t *Tape) Files() ([]tape.File, error) {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	if t.meta.Content != tape.ContentVolume {
		return nil, tape.ErrNoVolume
	}
	idx, err := t.readIndex()
	if err != nil {
		return nil, err
	}
	var files []tape.File
	for _, e := range idx.Files {
		f := tape.File{Path: e.Path, Size: e.Size, ModTime: e.ModTime}
		if e.Size > 0 {
			f.Position = tape.Position{Partition: dataPartition, Block: e.Block}
		}
		files = append(files, f)
	}
	return files, nil
}

// ReadFile returns the content of one of Files, with its damage, as the drive
// would read it.
func (t *Tape) ReadFile(path string) ([]byte, error) {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	idx, err := t.readIndex()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(idx.Files, func(e entry) bool { return e.Path == path })
	if i < 0 {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	content, err := os.ReadFile(t.dataPath(idx.Files[i].Data))
	if err != nil {
		return nil, err
	}
	for _, d := range t.meta.Damage {
		switch {
		case d.Data != idx.Files[i].Data || d.Offset >= int64(len(content)):
		case d.Flip:
			content[d.Offset] ^= 0xff
		default:
			return nil, fmt.Errorf("%s: %w", path, tape.ErrMedia)
		}
	}
	return content, nil
}

// TapeState is what a person could know about a tape.
type TapeState struct {
	ID             string
	Generation     tape.Generation // 0 for a cleaning cartridge
	Capacity       int64
	Content        tape.Content
	Volume         tape.VolumeInfo
	WriteProtected bool
	Cleaning       bool
	CleaningsLeft  int
	Drive          string // serial number of the drive that it is in, or ""
	Ejected        bool   // it only has to be taken out of that drive
	Faulty         bool   // ClearFaults would change it
}

// State describes the tape, for a page that shows the shelf.
func (t *Tape) State() TapeState {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	m := t.meta
	s := TapeState{
		ID: t.id, Generation: m.Generation, Capacity: m.Capacity, Content: m.Content, Volume: m.Volume,
		WriteProtected: m.WriteProtected, Cleaning: m.Cleaning, CleaningsLeft: m.CleaningsLeft,
		Faulty: m.BadSpot > 0 || m.End > 0 || len(m.Damage) > 0,
	}
	if t.drive != nil {
		s.Drive, s.Ejected = t.drive.info.Serial, t.drive.saved.Ejected
	}
	return s
}

// SetWriteProtected moves the write-protect tab, which is possible only while
// the tape is not in a drive.
func (t *Tape) SetWriteProtected(on bool) error {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	if t.drive != nil {
		return fmt.Errorf("tape %s is in a drive", t.id)
	}
	t.meta.WriteProtected = on
	return t.save()
}

// FailWritesAt makes the tape unwritable from an offset on. Offsets on the tape
// are in bytes and include the old indexes, as in tape.Usage.Used. The error
// comes late, as from a real drive: the Write that reaches the spot and the
// Close after it succeed, and the next Write, Create, Remove or Sync fails.
func (t *Tape) FailWritesAt(offset int64) error {
	return t.change(func() { t.meta.BadSpot = offset })
}

// EndAt lets the tape end at an offset before its capacity, as with bad spots
// that the drive skips. Usage does not tell before the end is reached.
func (t *Tape) EndAt(offset int64) error {
	return t.change(func() { t.meta.End, t.meta.Final = offset, false })
}

// EndWithoutWarningAt is EndAt on a drive that gives no warning before the end. LTFS then
// keeps no room for changes, so after ErrNoSpace also Remove and Rename fail with it. Sync
// and Unmount still work, but after that the tape can only be mounted for reading.
func (t *Tape) EndWithoutWarningAt(offset int64) error {
	return t.change(func() { t.meta.End, t.meta.Final = offset, true })
}

// MakeUnreadable damages a file, so that reading it fails from an offset on. If
// no file has the path yet, it damages the next one written there. A file that
// is written to the same path later is fine.
func (t *Tape) MakeUnreadable(path string, offset int64) error {
	return t.addDamage(damage{Path: path, Offset: offset})
}

// Corrupt changes the byte at an offset of a file, so that reading succeeds
// with wrong content. It chooses the file as MakeUnreadable does.
func (t *Tape) Corrupt(path string, offset int64) error {
	return t.addDamage(damage{Path: path, Offset: offset, Flip: true})
}

// ClearFaults removes all faults of the tape.
func (t *Tape) ClearFaults() error {
	return t.change(func() { t.meta.BadSpot, t.meta.End, t.meta.Final, t.meta.Damage = 0, 0, false, nil })
}

func (t *Tape) change(f func()) error {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	f()
	return t.save()
}

func (t *Tape) addDamage(d damage) error {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	if t.drive != nil && t.drive.vol != nil {
		d.Data = t.drive.vol.files[d.Path].Data
	} else if t.meta.Content == tape.ContentVolume {
		idx, err := t.readIndex()
		if err != nil {
			return err
		}
		for _, e := range idx.Files {
			if e.Path == d.Path {
				d.Data = e.Data
			}
		}
	}
	t.meta.Damage = append(t.meta.Damage, d)
	return t.save()
}

// The methods below need the mutex of the shelf.

func (t *Tape) path(name string) string { return filepath.Join(t.shelf.dir, "tapes", t.id, name) }

func (t *Tape) dataPath(n int) string {
	return filepath.Join(t.path("data"), fmt.Sprintf("%06d", n))
}

func (t *Tape) save() error { return writeJSON(t.path("tape.json"), t.meta) }

func (t *Tape) readIndex() (index, error) {
	var idx index
	err := readJSON(t.path("index.json"), &idx)
	return idx, err
}

// clear deletes everything on the tape and says what it is now.
func (t *Tape) clear(content tape.Content) error {
	err := errors.Join(os.RemoveAll(t.path("data")), os.RemoveAll(t.path("files")), os.RemoveAll(t.path("index.json")))
	if err != nil {
		return err
	}
	t.meta.Content, t.meta.Volume, t.meta.Label = content, tape.VolumeInfo{}, ""
	t.meta.Mounted = false
	// Damage of a file goes with the file.
	t.meta.Damage = slices.DeleteFunc(t.meta.Damage, func(d damage) bool { return d.Data != 0 })
	return t.save()
}

func (t *Tape) writeEmptyVolume(info tape.VolumeInfo) error {
	err := errors.Join(os.MkdirAll(t.path("data"), 0o755), os.MkdirAll(t.path("files"), 0o755),
		writeJSON(t.path("index.json"), index{Block: firstBlock, Next: 1}))
	if err != nil {
		return err
	}
	t.meta.Content, t.meta.Volume, t.meta.Label = tape.ContentVolume, info, tape.FitLabel(info.Name)
	return t.save()
}

// repair brings a volume that was not unmounted back to its last sync. What was
// written later is gone, but its space stays used.
func (t *Tape) repair() (index, error) {
	idx, err := t.readIndex()
	if err != nil {
		return idx, err
	}
	names, err := os.ReadDir(t.path("data"))
	if err != nil {
		return idx, err
	}
	next := idx.Next
	for _, f := range names {
		n, err := strconv.Atoi(f.Name())
		if err != nil || n < next {
			continue // in the index, or left from a removed file
		}
		info, err := f.Info()
		if err != nil {
			return idx, err
		}
		idx.Position += info.Size()
		idx.Block += blocks(info.Size())
		idx.Next = max(idx.Next, n+1)
	}
	return idx, t.writeIndex(idx, 0)
}

// writeIndex stores an index and makes data/ and files/ match it. Data with a
// number below linked is in files/ already; 0 means to start files/ afresh,
// which is necessary after a file was removed.
func (t *Tape) writeIndex(idx index, linked int) error {
	if err := writeJSON(t.path("index.json"), idx); err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, e := range idx.Files {
		keep[filepath.Base(t.dataPath(e.Data))] = true
	}
	names, err := os.ReadDir(t.path("data"))
	if err != nil {
		return err
	}
	for _, f := range names {
		if !keep[f.Name()] {
			if err := os.Remove(filepath.Join(t.path("data"), f.Name())); err != nil {
				return err
			}
		}
	}
	if linked == 0 {
		if err := os.RemoveAll(t.path("files")); err != nil {
			return err
		}
	}
	for _, e := range idx.Files {
		if e.Data < linked {
			continue
		}
		if err := t.linkFile(e); err != nil {
			return err
		}
	}
	return os.MkdirAll(t.path("files"), 0o755)
}

// linkFile shows a file under its name in files/. It leaves out files that the
// file system below cannot show next to the others.
func (t *Tape) linkFile(e entry) error {
	name := filepath.Join(t.path("files"), filepath.FromSlash(e.Path))
	err := os.MkdirAll(filepath.Dir(name), 0o755)
	if err == nil {
		err = os.Link(t.dataPath(e.Data), name)
	}
	for _, harmless := range []error{fs.ErrExist, syscall.ENOTDIR, syscall.ENAMETOOLONG} {
		if errors.Is(err, harmless) {
			return nil
		}
	}
	return err
}

// free is the space for more data.
func (t *Tape) free(position int64) int64 {
	if t.meta.End > 0 && position >= t.meta.End {
		return 0
	}
	return max(0, t.meta.Capacity-position)
}

func blocks(size int64) int64 { return (size + blockSize - 1) / blockSize }

func sortedEntries(files map[string]entry) []entry {
	return slices.SortedFunc(maps.Values(files), func(a, b entry) int { return cmp.Compare(a.Data, b.Data) })
}

func randomHex(bytes int) string {
	b := make([]byte, bytes)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

func newSerial() string { return "FAKE" + randomHex(4) }

func newUUID() string {
	h := randomHex(16)
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:]
}
