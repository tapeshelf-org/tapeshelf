package tape

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Volume is the mounted volume of a tape.
//
// # What is on the tape
//
// Only Sync decides that. Until it has returned nil, nothing written since the
// Sync before it counts as written, even if every Write and Close succeeded:
// the data may still be in a buffer, and the index on the tape does not know the
// files. The same goes for Remove and Rename. So record a file as archived only after a
// successful Sync.
//
// After a power cut, a lost tape or a failed Sync, the next ReadWrite mount shows
// the volume as it was at the last successful Sync, or at some moment after it.
// The second case is real: a power cut can hit between the index reaching the
// tape and the answer reaching the caller. So compare List with what was
// recorded. Files of the last successful Sync that were not removed later are
// always there and unchanged, and a file is complete or absent, never truncated.
//
// That needs the end of the data on the tape. If a power cut has taken it, see EndMissing, there is no
// ReadWrite mount any more, and a ReadOnly one shows the volume as the last proper Unmount has left it. So
// only a file that was there after an Unmount outlives every power cut.
//
// # Failures
//
// Three errors are final for the mounted volume: ErrDriveGone, ErrNoTape (the
// tape left the drive) and ErrMedia from a method that writes. They may show up
// late, in a call for another file than the damaged one, but at the latest in
// Sync. Afterwards every change fails with the same error, and nothing written
// since the last Sync may be counted. Without the drive or the tape, reading
// fails too. After ErrMedia the files of the last Sync may still be readable.
// Call Unmount in any case, then mount again to see what is there. A tape that
// comes back does not revive the volume.
//
// Other errors concern only the file or the call that returned them. That
// includes ErrMedia from a reader: the other files may be fine.
//
// # One file at a time
//
// A tape has one head. While a file is open for writing or reading, Create,
// Open, Remove, Rename, Sync, SetLabel and Unmount fail with ErrBusy, as do two such
// calls at once. Info, Usage, List and Stat work meanwhile, also from other
// goroutines. After Unmount, every method except Info and Unmount fails with
// ErrUnmounted.
//
// # Space
//
// Data is only appended. The space of a removed, aborted or lost file is not
// free again until the whole tape is erased. Each Sync with changes takes some
// space too. Usage leaves out the reserve that a backend needs for its index,
// so Sync and Unmount work on a full tape.
type Volume interface {
	Info() VolumeInfo

	// Usage returns the space on the tape. See Usage about its precision.
	Usage() (Usage, error)

	// List returns all files in the order of their data on the tape. It includes
	// changes that are not synced.
	List(ctx context.Context) ([]File, error)

	// Stat returns one file, as List would. It fails with fs.ErrNotExist when
	// there is none.
	Stat(path string) (File, error)

	// Create starts a new file after everything that is on the tape. There is no
	// way to change or extend an existing file: for a path that is in use, as a
	// file or as a folder, Create fails with fs.ErrExist. To replace a file,
	// Remove it first; both changes take effect with the next Sync.
	//
	// The path must pass ValidatePath. A name is kept exactly as given, or refused
	// with ErrInvalidPath when the backend cannot do that. A zero modTime means
	// now; it is kept at least to the second.
	//
	// The context applies until the file is closed.
	Create(ctx context.Context, path string, modTime time.Time) (FileWriter, error)

	// Open reads length bytes of a file from offset on, or up to its end when
	// length is ToEnd. A range that is not inside the file is an error. Open and
	// the reads of other ranges position the tape, so read in the order of List.
	//
	// The data comes from the tape, never from a cache in memory, because this is
	// how a written file is verified.
	//
	// The context applies until the reader is closed. The reader is for one
	// goroutine.
	Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error)

	// Remove takes a file out of the index. It is for files that do not belong on
	// the tape, such as those of an item that did not fit, and for replacing a
	// file.
	//
	// After ErrNoSpace it can fail with ErrNoSpace, too, and so can Rename: LTFS takes no
	// change when the drive gives no warning before its end. The file stays then.
	Remove(path string) error

	// Rename gives a file another name, and replaces the file that has it. That is one
	// step: whatever moment a power cut leaves on the tape, the name belongs to the
	// old file or to the new one, and both are complete. Remove and Create cannot
	// promise that. So write a file that must never be missing under another name
	// first.
	//
	// It fails with fs.ErrNotExist without the file, and as Create does for a new
	// path that is not valid or that a folder has. Only the index changes, so the data
	// stays where it is.
	Rename(from, to string) error

	// Sync writes all changes to the tape, with the index. See "What is on the
	// tape" above. Without changes it does nothing.
	Sync() error

	// SetLabel changes the text in the chip of the cartridge, cut by FitLabel. It
	// may be written as late as in Unmount. A backend that cannot write it then only
	// logs that, because the label is for people and no data is lost.
	SetLabel(text string) error

	// Unmount syncs and releases the tape, also after an error. An error means
	// that changes since the last successful Sync are lost. While a file is open
	// it fails with ErrBusy and changes nothing. A second call does nothing.
	Unmount() error
}

// ToEnd as the length in Volume.Open means everything up to the end of the file.
const ToEnd = -1

// FileWriter writes one new file. It is for one goroutine.
//
// After the first error the file cannot be completed: Write and Close return
// that error again and the file is dropped. Nothing can be said about how much
// of it reached the tape, so a file that met ErrNoSpace must be written again
// from its start on another tape.
type FileWriter interface {
	// Write appends to the file. When it returns fewer bytes than len(p), it also
	// returns an error, and the file is dropped. When the context ends, Write
	// returns its error.
	Write(p []byte) (int, error)

	// Close completes the file. This does not mean that it is on the tape; see
	// Volume. When the context has ended, Close drops the file and returns the
	// error of the context. A second call returns the same as the first.
	Close() error

	// Abort drops the file. After Close it does nothing, so it can be deferred.
	// Should a backend fail to drop the file, its next Sync fails.
	Abort()
}

// File is an entry in the index of a volume.
type File struct {
	Path    string
	Size    int64
	ModTime time.Time
	// Position is where the data begins. It is certain only after Sync, and the
	// zero value before that and for an empty file.
	Position Position
}

// Position is a place on a tape, as LTFS and the standard tape tools name it.
type Position struct {
	Partition string // "a" or "b"
	Block     int64
}

// Usage is the space on a tape in bytes. It is an estimate. Bad spots on the
// tape can make a Write fail with ErrNoSpace before Free bytes are written, and
// compression in the drive can make more data fit.
type Usage struct {
	Capacity int64
	Free     int64
}

// Used is the space that cannot be written any more: files, also removed ones,
// and old indexes.
func (u Usage) Used() int64 { return u.Capacity - u.Free }

// Limits of Linux: one part of a path, and a path that a system call takes, with
// room for the folder in which the volume is mounted.
const (
	maxNameBytes = 255
	maxPathBytes = 3800
)

// ValidatePath checks a path on a volume. Paths are relative to the root of the
// volume and use slashes, such as "_tapeshelf/README.txt". They must be valid
// UTF-8 without control characters, because LTFS keeps its index as XML. The
// error is an ErrInvalidPath.
//
// LTFS stores every name in the Unicode form NFC, so a name in another form, as
// macOS makes them, would come back with other bytes. It is refused. So is a name
// with a character that is newer than the Unicode tables of Go, because LTFS may
// know a composed form for it.
func ValidatePath(path string) error {
	// fs.ValidPath checks UTF-8, empty and dotted parts and slashes at the ends.
	if path == "." || !fs.ValidPath(path) {
		return fmt.Errorf("%w %q", ErrInvalidPath, path)
	}
	for part := range strings.SplitSeq(path, "/") {
		if len(part) > maxNameBytes {
			return fmt.Errorf("%w %q: a name is longer than %d bytes", ErrInvalidPath, path, maxNameBytes)
		}
	}
	if strings.ContainsFunc(path, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return fmt.Errorf("%w %q: control character", ErrInvalidPath, path)
	}
	if len(path) > maxPathBytes {
		return fmt.Errorf("%w of %d bytes, longer than %d", ErrInvalidPath, len(path), maxPathBytes)
	}
	if !keepsForm(path) {
		return fmt.Errorf("%w %q: LTFS would change the name, because it is not in the Unicode form NFC", ErrInvalidPath, path)
	}
	return nil
}

// keepsForm reports whether LTFS stores a text with the same bytes.
func keepsForm(text string) bool {
	return norm.NFC.IsNormalString(text) &&
		!strings.ContainsFunc(text, func(r rune) bool { return r > unicode.MaxLatin1 && unicode.Is(unicode.Cn, r) })
}
