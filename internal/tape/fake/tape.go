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

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// newCleaningCartridge is how often a cleaning cartridge can be used.
const newCleaningCartridge = 50

// Tape is a simulated cartridge. Faults stay with it, also after Open.
type Tape struct {
	shelf *Shelf
	id    string
	meta  cartridge
	drive *Drive // nil on the shelf

	// last is what index.json has, or nil if it was not read yet.
	last *index
	// before is what unmounted.json has, or nil if it was not read yet or is not there.
	before *index
	// linked says that files/ has all of last whose number in data/ is lower. 0 means that it
	// has to be made afresh, because a file was removed or has another name.
	linked int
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
	// NoEnd means that a power cut has taken the end of the data, see Drive.LoseEnd. The index is that of
	// the last proper unmount then, or of the one that was interrupted, and Mounted is false, because there is
	// nothing to repair.
	NoEnd bool `json:",omitempty"`
	// NoIndex is a fault, see LoseIndex.
	NoIndex bool `json:",omitempty"`

	// Calibration is what TapeOptions.Calibration says, until a drive has done it.
	Calibration time.Duration `json:",omitempty"`

	Cleaning      bool
	CleaningsLeft int

	// BadSpot and End are offsets, or 0 when there is none.
	BadSpot, End int64
	// Final is true if the tape takes no change at all once it has ended.
	Final bool
	// Holds is how much the tape has room for in place of Capacity, or 0 for all of it.
	Holds int64 `json:",omitempty"`
	// NoMount means that LTFS cannot read the tape.
	NoMount bool `json:",omitempty"`
	Damage  []damage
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
//
// The directory is made by this call. After the next sync, call it again, or use
// Shelf.ShowFiles.
func (t *Tape) FilesDir() string {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	if t.meta.Content == tape.ContentVolume {
		if err := t.show(); err != nil {
			panic(fmt.Sprintf("fake: show the files of %s: %v", t.id, err)) // only tests and people look
		}
	}
	return t.path("files")
}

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
	Mounted        bool   // for writing, or a power cut came before it was unmounted
	NoEnd          bool   // a power cut has taken the end of the data, see Drive.LoseEnd
}

// State describes the tape, for a page that shows the shelf.
func (t *Tape) State() TapeState {
	t.shelf.mu.Lock()
	defer t.shelf.mu.Unlock()
	m := t.meta
	s := TapeState{
		ID: t.id, Generation: m.Generation, Capacity: t.capacity(), Content: m.Content, Volume: m.Volume,
		Mounted: m.Mounted, NoEnd: m.NoEnd,
		WriteProtected: m.WriteProtected, Cleaning: m.Cleaning, CleaningsLeft: m.CleaningsLeft,
		Faulty: m.BadSpot > 0 || m.End > 0 || m.Holds > 0 || m.NoMount || m.NoIndex || len(m.Damage) > 0,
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

// Shrink gives the tape less room than its generation says. Nobody knows that before it is
// mounted, and then Usage tells, other than with EndAt. It does not change how long writing takes.
func (t *Tape) Shrink(capacity int64) error {
	return t.change(func() { t.meta.Holds = capacity })
}

// FailMounts makes the tape one that LTFS cannot read. The chip still says what is on it, and a
// blank one can be formatted, but not mounted after that.
func (t *Tape) FailMounts() error {
	return t.change(func() { t.meta.NoMount = true })
}

// LoseIndex takes every index from a volume that can be trusted, as a power cut during an unmount can do. Nothing
// can be read then, and only Erase makes the tape usable. If the tape has lost its end too, see Drive.LoseEnd, the
// drive still says the UUID of the label.
func (t *Tape) LoseIndex() error {
	return t.change(func() { t.meta.NoIndex = t.meta.Content == tape.ContentVolume })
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
	return t.change(func() {
		t.meta.BadSpot, t.meta.End, t.meta.Final, t.meta.Holds, t.meta.NoMount, t.meta.NoIndex, t.meta.Damage = 0, 0, false, 0, false, false, nil
	})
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
	if t.last != nil {
		return *t.last, nil
	}
	var idx index
	if err := readJSON(t.path("index.json"), &idx); err != nil {
		return idx, err
	}
	t.last = &idx
	return idx, nil
}

// clear deletes everything on the tape and says what it is now.
func (t *Tape) clear(content tape.Content) error {
	err := errors.Join(os.RemoveAll(t.path("data")), os.RemoveAll(t.path("files")), os.RemoveAll(t.path("index.json")), os.RemoveAll(t.path("unmounted.json")))
	if err != nil {
		return err
	}
	t.meta.Content, t.meta.Volume, t.meta.Label = content, tape.VolumeInfo{}, ""
	t.meta.Mounted, t.meta.NoIndex = false, false
	if content == tape.ContentBlank { // an Erase that was interrupted may not have come so far
		t.meta.NoEnd = false
	}
	t.last, t.before, t.linked = nil, nil, 0
	// Damage of a file goes with the file.
	t.meta.Damage = slices.DeleteFunc(t.meta.Damage, func(d damage) bool { return d.Data != 0 })
	return t.save()
}

func (t *Tape) writeEmptyVolume(info tape.VolumeInfo) error {
	idx := index{Block: firstBlock, Next: 1}
	if err := errors.Join(os.MkdirAll(t.path("data"), 0o755), writeJSON(t.path("index.json"), idx)); err != nil {
		return err
	}
	t.last, t.linked = &idx, 0
	if t.shelf.show {
		if err := t.show(); err != nil {
			return err
		}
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
	before, err := t.readBefore()
	if err != nil {
		return idx, err
	}
	keep := idx.numbers()
	maps.Copy(keep, before.numbers())
	next := idx.Next
	for _, f := range names {
		n, err := strconv.Atoi(f.Name())
		if err != nil || keep[n] {
			continue
		}
		if n < next { // left from a removed file, because the process was killed
			if err := os.Remove(t.dataPath(n)); err != nil {
				return idx, err
			}
			continue
		}
		info, err := f.Info()
		if err != nil {
			return idx, err
		}
		idx.Position += info.Size()
		idx.Block += blocks(info.Size())
		idx.Next = max(idx.Next, n+1)
	}
	return idx, t.writeIndex(idx, false)
}

// readBefore returns the index of the last proper unmount, or nil if no sync came after it. Then it is the
// one in index.json.
func (t *Tape) readBefore() (*index, error) {
	if t.before != nil {
		return t.before, nil
	}
	var idx index
	if err := readJSON(t.path("unmounted.json"), &idx); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	t.before = &idx
	return t.before, nil
}

// unmounted makes the index of the last sync that of a proper unmount. If the process is killed in here,
// the tape still has Mounted, and repair deletes what is left.
func (t *Tape) unmounted() error {
	before, err := t.readBefore()
	if err != nil {
		return err
	}
	if before != nil {
		idx, err := t.readIndex()
		if err != nil {
			return err
		}
		if err := os.Remove(t.path("unmounted.json")); err != nil {
			return err
		}
		t.before = nil
		keep := idx.numbers()
		for n := range before.numbers() {
			if !keep[n] {
				if err := os.Remove(t.dataPath(n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
		}
	}
	t.meta.Mounted = false
	return t.save()
}

// loseEnd takes the end of the data from the tape, and with it everything since the last proper unmount, or
// only what the index of the last sync does not have if synced is true.
func (t *Tape) loseEnd(synced bool) error {
	before, err := t.readBefore()
	if err != nil {
		return err
	}
	t.meta.NoEnd, t.meta.Mounted = true, false
	if err := t.save(); err != nil {
		return err
	}
	switch {
	case before == nil:
	case synced:
		if err := os.Remove(t.path("unmounted.json")); err != nil {
			return err
		}
		t.before = nil
	default:
		if err := os.Rename(t.path("unmounted.json"), t.path("index.json")); err != nil {
			return err
		}
		t.last, t.before, t.linked = before, nil, 0
	}
	idx, err := t.readIndex()
	if err != nil {
		return err
	}
	names, err := os.ReadDir(t.path("data"))
	if err != nil {
		return err
	}
	keep := idx.numbers()
	for _, f := range names {
		if n, err := strconv.Atoi(f.Name()); err == nil && !keep[n] {
			if err := os.Remove(t.dataPath(n)); err != nil {
				return err
			}
		}
	}
	if t.shelf.show {
		return t.show()
	}
	return nil
}

// numbers returns which files in data/ belong to the index. Without an index there are none.
func (idx *index) numbers() map[int]bool {
	if idx == nil {
		return nil
	}
	all := make(map[int]bool, len(idx.Files))
	for _, e := range idx.Files {
		all[e.Data] = true
	}
	return all
}

// writeIndex stores an index and deletes the data that neither it nor the last proper unmount has. removed means that a file
// of the index before is gone or has another name.
func (t *Tape) writeIndex(idx index, removed bool) error {
	before, err := t.readIndex()
	if err != nil {
		return err
	}
	unmounted, err := t.readBefore()
	if err != nil {
		return err
	}
	if unmounted == nil { // this is the first sync since then
		if err := os.Link(t.path("index.json"), t.path("unmounted.json")); err != nil {
			return err
		}
		unmounted = &before
		t.before = unmounted
	}
	if err := writeJSON(t.path("index.json"), idx); err != nil {
		return err
	}
	t.last = &idx
	if removed {
		t.linked = 0
	}
	// Data has numbers that only grow, so nothing else can be there.
	keep := idx.numbers()
	maps.Copy(keep, unmounted.numbers())
	gone := slices.Collect(maps.Keys(before.numbers()))
	for n := before.Next; n < idx.Next; n++ {
		gone = append(gone, n)
	}
	for _, n := range gone {
		if !keep[n] {
			if err := os.Remove(t.dataPath(n)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	if t.shelf.show {
		return t.show()
	}
	return nil
}

// show makes files/ match the index.
func (t *Tape) show() error {
	idx, err := t.readIndex()
	if err != nil || t.linked == idx.Next {
		return err
	}
	if t.linked == 0 {
		if err := os.RemoveAll(t.path("files")); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(t.path("files"), 0o755); err != nil {
		return err
	}
	for _, e := range idx.Files {
		if e.Data < t.linked {
			continue
		}
		if err := t.linkFile(e); err != nil {
			return err
		}
	}
	t.linked = idx.Next
	return nil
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
	return max(0, t.capacity()-position)
}

// capacity is how much the tape has room for.
func (t *Tape) capacity() int64 {
	if t.meta.Holds > 0 {
		return t.meta.Holds
	}
	return t.meta.Capacity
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
