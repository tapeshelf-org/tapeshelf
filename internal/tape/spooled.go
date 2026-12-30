package tape

import (
	"context"
	"time"
)

// Spooled is a Volume with a spool: a folder on a disk, next to the drive, in which files wait
// for the tape. Create, Write and Close fill it, as long as it has room, and the backend decides
// when the tape starts and writes meanwhile. Get it with As, because a Volume can be wrapped.
//
// Everything that Volume says holds for it too, so a caller that knows nothing of the spool gets
// a correct result. Sync waits until the spool is empty and the index is on the tape. So do
// Unmount, and before they begin, Open, Digest, Remove, Rename and SetLabel. So what is read comes
// from the tape, and never from the disk. A closed file is in List and Stat at once, but only Sync,
// or a Mark that is safe, says that it is on the tape.
//
// # Syncs in the background
//
// A caller that has much to write calls Mark where it would call Sync, and goes on. Once the tape
// has everything in front of the mark, with an index, Spool says that the mark is safe. So store
// what the files in front of a mark are before the call of Mark, and record them as written after
// the mark is safe, with the Position that Stat has then.
//
// Nobody knows when that will be, because a tape that has not started waits for more files. So a
// caller that has to wait for a mark calls Sync or Drain, and does not look at Spool until it
// changes.
//
// # Errors that come late
//
// The three final errors can come long after the files were closed. Files in front of the last
// safe mark are on the tape, and no others may be counted. ErrDriveGone can also mean that the
// disk of the spool has failed. The tape is fine then, and the next Mount tells what is on it.
//
// ErrNoSpace can come late, too, if the tape ends before the size that Usage promised. Then the
// backend drops the first file that did not fit and everything after it, writes the index, and
// every method that changes something returns ErrNoSpace. Sync does so only once, or Drain, Stop
// or Unmount if Sync was not called. After that, Remove, Rename and SetLabel work as on any full
// tape, and Stat finds the files that are on the tape, and no others. The error names no file,
// because the caller has long been at another one.
//
// # Files that are left
//
// What waits in the spool when the volume is lost, or after Stop and Leave, can stay there, up to
// the last mark. Begin writes it to the tape. That saves the way to the spool and nothing else: a
// backend may throw it away at any time, and nobody may count on it.
type Spooled interface {
	Volume

	// Begin prepares the spool. Call it right after a ReadWrite mount, before anything changes.
	// key stands for one job and one tape, and is random. If the spool has files for this volume
	// with the same key, up to a mark, Begin writes those to the tape that it does not have, syncs
	// and returns then, which can take an hour; List has them after that. It drops all other files
	// in the spool. A file that cannot be written is dropped with everything after it, which is no
	// error.
	//
	// When the context ends, Begin returns its error after the file that is being written, and the
	// rest stays in the spool. Without a call of Begin, the first change drops everything that was
	// left, and the spool works without options.
	Begin(ctx context.Context, key string, o SpoolOptions) error

	// Mark asks for a Sync at this place and does not wait for it. The marks of a mount are 1, 2, 3
	// and so on. Without a change since the last one, it returns that again. It fails with ErrBusy
	// while a file is open, and with the error of the volume after a final one.
	Mark() (Mark, error)

	// Drain is Sync for a caller who cannot wait for all of it. When the context ends, it returns
	// the error of that at once. The tape goes on with what waits, and everything else is as if
	// Drain had not been called. So a caller can call it again and again, and look at Spool and at
	// what the user wants in between.
	Drain(ctx context.Context) error

	// Spool returns at once and works at any time, also while a file is open, while Sync runs and
	// after the volume is lost or unmounted. Safe never goes back and is never too high.
	Spool() SpoolState

	// Stop ends the writing after the file that the tape gets now, and syncs. It returns after that.
	// What has not reached the tape is no longer in List and stays in the spool, up to the last
	// mark. The volume can only be read and unmounted then: changes fail with ErrReadOnly. It is for
	// a pause and for a cancelled job, which do not wait for the whole spool.
	//
	// When the context ends, the file that the tape gets now is dropped there and stays in the
	// spool. Only the index is still written then, so Stop returns soon, and without the error of
	// the context. It is for somebody who cannot wait for a large file.
	//
	// After Leave, Stop shortens what the backend does alone in the same way, and returns when the
	// tape is unmounted, with the error of that.
	Stop(ctx context.Context) error

	// Leave gives the volume back without waiting. If the tape runs, the backend goes on alone up to
	// the last mark. If it does not, what waits stays in the spool. Then it syncs and unmounts, and
	// until that is done the drive fails with ErrBusy, as with any mounted volume. Unmount does
	// nothing after Leave. It is for a program that has to end now.
	Leave() error

	// Done is closed when the tape is unmounted: by Unmount, or some time after Leave.
	Done() <-chan struct{}
}

// Mark is a place in the order of everything that was written since a mount. 0 is its beginning.
type Mark int64

// SpoolOptions say what is going to come.
type SpoolOptions struct {
	// Total is how many bytes the caller is going to write in this mount, or 0 if it does not
	// know. With it, the tape can start before the spool is full.
	Total int64
	// Everything lets the tape wait until a Sync or Unmount, or until the spool is full.
	Everything bool
}

// SpoolState is how far the tape is, and what was seen on the way.
type SpoolState struct {
	Safe    Mark  // everything in front of it is on the tape
	Waiting int64 // bytes of complete files that the tape has not got yet
	// Room is how large the spool can become now. It is less than its configured size while other
	// programs use the disk.
	Room int64
	// Starts is how much waits in the spool when the tape starts, with what has come of the file that
	// still arrives, if files go on to come as fast as they do. It is 0 while the tape runs and while
	// nobody can say, and always with a program on the computer of the drive that does not know it yet.
	Starts  int64
	Writing bool // the tape runs, or syncs
	// Stops is how often the tape has waited for files since the mount, and Idle for how long in
	// all. The time before its first start does not count, and neither do a sync and what a caller
	// waits for.
	Stops int
	Idle  time.Duration
	Speed SpoolSpeed
}

// SpoolSpeed is what was measured while the spool was used, in bytes per second. 0 means that it is
// not known yet, or that it was too long ago.
type SpoolSpeed struct {
	// Alone and Both are how fast the disk of the spool was read for the tape: with nothing else to
	// do, and while files arrived on it.
	Alone, Both int64
	// Turns means that the disk cannot do both fast enough for the drive. So no files are taken
	// while the tape runs, and it waits while they come.
	Turns bool
	// Source is how fast files came the last time that the tape has waited for them, with all gaps.
	Source int64
	// Slowest and Fastest are between what speeds the drive can write this tape, to compare.
	Slowest, Fastest int64
}

// As returns v, or the first volume that v wraps, as a T. A volume that wraps another one has the
// method Unwrap() Volume for it. It is for what only some backends can do, such as Spooled.
func As[T Volume](v Volume) (T, bool) {
	for {
		if t, ok := v.(T); ok {
			return t, true
		}
		w, ok := v.(interface{ Unwrap() Volume })
		if !ok {
			var none T
			return none, false
		}
		v = w.Unwrap()
	}
}
