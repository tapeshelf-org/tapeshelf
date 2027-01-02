// Package ltfs is the real tape drive. Device runs the LTFS programs: mkltfs
// formats a tape, ltfs mounts it as a FUSE filesystem, and ltfsck checks and
// repairs it. Drive makes a tape.Drive of them and of package scsi.
//
// What it relies on was read in the source of LTFS 2.4.9.0, the version in the
// Dockerfile. Comments name the source file or the number of the message. The
// tests run the real programs with a directory in place of the tape and on
// virtual drives; docs/hardware-runs.md has what only a real drive can show.
//
// # What changes a tape
//
// LTFS writes in more cases than its options suggest:
//
//   - mkltfs refuses only a tape that has an LTFS volume. It formats a tape with
//     any other data, such as a tar archive, without a question. See Existing.
//   - ltfs repairs the index partition while it mounts, even read-only.
//     Mount.Repaired tells that it did.
//   - ltfsck has no mode that only looks. See Device.Check and Device.Repair.
//
// No method repeats a command with more force after a failure.
//
// A tape without an end of data, as after a power cut during a write, is never repaired:
// writing to it has made data unreadable that could be read before. Drive asks the drive
// for the end when it identifies a tape, and starts no program for a tape without one,
// except mkltfs for Erase.
//
// # A tape without an end of data
//
// Drive.Mount reads such a tape with SCSI commands alone; see direct.go. The files are those of the last
// index of the index partition. LTFS writes an index there when it unmounts a tape or repairs one, and Sync
// writes one only to the data partition. So this is the tape as the last proper unmount has left it, or a
// repair after that, and what the interrupted session has synced is missing. Nothing looks for its indexes,
// because they are close to the place of the cut, where the drive tries for minutes to read a block. For 1.0
// that is enough: a file counts only after an unmount, so every file that counts is in that index.
//
// There is one way around an unmount. A check can learn files from a tape, and after an
// interrupted session that LTFS could repair, these files are in no index of an unmount yet. So the check
// closes such a tape (tape.Tape.Unmounted is false), and nobody writes to it again.
//
// The list is taken from the last complete index or not at all. If that index contradicts itself, an older
// one could miss files that count, and nobody would notice.
//
// # A power cut during the unmount
//
// This was read in the source of LTFS, and what three cuts with an HP LTO-5 drive have left fits it; see run 4 in
// docs/hardware-runs.md. ltfs_write_index in libltfs/ltfs.c writes the indexes of an unmount in this order:
//
//  1. The index of the data partition, behind everything that is there, and a file mark that the drive has
//     to confirm. It is left out if nothing has changed since the last sync, which has written and noted
//     the same one.
//  2. The notes in the chip (ltfs_update_cart_coherency in libltfs/ltfs_internal.c): the attribute of the data
//     partition gets the generation and the block of that index. The one of the index partition keeps both
//     from the unmount before.
//  3. The index of the index partition. It begins at the place of the last one and so overwrites it, except on
//     a WORM tape.
//  4. The notes again, now with the same generation for both partitions.
//
// So a cut during step 3 can leave an index partition without any index, and then the chip names a whole index
// of the data partition that is newer than the last proper unmount. openDirect reads that one; see standIn for
// when it may. Its files are those of the interrupted session too, as far as they were written.
//
// A repair (ltfs_check_medium in libltfs/ltfs_internal.c) has the same order, but it writes to the data
// partition only if that does not end with an index. Otherwise the index partition gets a generation more
// than the chip names for the data partition, and standIn refuses that one, although it has the same files.
// LTFS ignores it if the chip does not take a note, and it writes none if the drive has no usable volume change
// reference. Both are why the chip has to prove more than that it names an index.
//
// If only LTFS ends during step 3, the drive marks the end of the data, and identify sees the end where the index
// should be. It takes the tape for the volume by the same proof, and Drive.Mount lets LTFS repair it without
// options. That state was made by hand on a virtual drive, with a file mark in place of the index: ltfs asks for
// ltfsck then (11220E), and ltfsck copies the index of the data partition. Without the proof, the tape is
// tape.ContentUnknown, unless nothing follows the first index of the data partition, as in a format that was
// broken off.
//
// If a cut has taken the end of the data and there is no such proof, the tape is tape.ContentUnknown too, and
// identify reads nothing more to find out why. So a format that a power cut has broken off behind the label of the
// index partition is unknown as well, and not other data. tape.Tape.LabelUUID has the UUID of the label then, for
// the name alone: Drive.Mount fails with the reason.
//
// After those three cuts, the chip still had the last note. LTFS asks the drive not to hold it back
// (sg_write_attribute in tape_drivers/linux/sg/sg_tape.c). Other drives were not tried.
//
// Neither identify nor openDirect reads the index partition behind its label if the drive says that it has no end:
// a LOCATE of the HP drive to block 4, in front of the index, tried for 988 s and failed.
//
// # Interruptions
//
// When a context ends, the program gets SIGTERM and the method waits until the
// program has exited. LTFS notices the signal between two steps and never
// within one, so an index that it has begun to write is complete. This can take
// minutes on a real drive. A program is killed only if it does not react and
// has not reached the tape yet. The comment of each method says what an
// interruption leaves behind.
//
// # When tapeshelf ends
//
// LTFS runs in the foreground (option -f) as a child process, in a session of
// its own. In the background it would discard its messages and its exit status.
// It writes its messages to a file and not to a pipe: without a reader, a pipe
// kills LTFS with SIGPIPE at the first message of the unmount, before it has
// written the index.
//
// If tapeshelf alone is killed, LTFS goes on and the tape stays mounted. The
// next start calls Device.FinishLeftover. If the container is killed, the kernel
// kills LTFS too. Everything since the last Sync is lost then, and the tape may
// need Device.Repair.
package ltfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Config says which drive a Device uses.
type Config struct {
	// Name is the SCSI generic device, such as /dev/sg1, or the serial number of
	// the drive. The tape must be in the drive and loaded.
	Name string
	// Backend is the LTFS plug-in for the drive. Empty means the default, which is
	// "sg" for real drives. With "file", Name is a directory that takes the place
	// of the tape.
	Backend string
	// StateDir is a directory that belongs to this drive alone, as an absolute
	// path. It is created if needed. It holds the messages of the running program
	// and the work directory of LTFS, and it tells a later start of tapeshelf that
	// LTFS still runs.
	StateDir string
	// Log receives every message of the programs.
	Log *slog.Logger
}

// Device runs the LTFS programs for one drive, one at a time. While one of them
// runs, also from an earlier start of tapeshelf, another one fails with
// tape.ErrBusy.
//
// If another program has the drive, they fail at once with tape.ErrInUse and have done nothing
// with the tape. They do not try again, because the tape can be another one by then, or have
// something else on it: the caller has to look at it before.
type Device struct {
	name, backend, stateDir string

	log    *slog.Logger
	kernel kernel
	// patience is how long a program that has not reached the tape may ignore
	// SIGTERM.
	patience time.Duration
}

// New checks the configuration. It does not touch the drive.
func New(c Config) (*Device, error) {
	if c.Name == "" || strings.HasPrefix(c.Name, "-") || !plainOption(c.Name) {
		return nil, fmt.Errorf("invalid name of a tape device: %q", c.Name)
	}
	if !plainOption(c.Backend) {
		return nil, fmt.Errorf("invalid LTFS backend: %q", c.Backend)
	}
	if !filepath.IsAbs(c.StateDir) || !plainOption(c.StateDir) {
		return nil, fmt.Errorf("invalid state directory for LTFS: %q", c.StateDir)
	}
	if c.Log == nil {
		return nil, errors.New("LTFS needs a logger")
	}
	return &Device{
		name:     c.Name,
		backend:  c.Backend,
		stateDir: filepath.Clean(c.StateDir),
		log:      c.Log.With("device", c.Name),
		kernel:   systemKernel{},
		patience: 30 * time.Second,
	}, nil
}

// plainOption reports whether FUSE takes s as the value of an -o option as it
// is. FUSE splits options at commas and treats backslashes as escapes.
func plainOption(s string) bool {
	return !strings.ContainsAny(s, `,\`) && printable(s)
}

// FinishLeftover ends an LTFS that an earlier run of tapeshelf left behind. Call
// it once at the start, before anything else uses the drive. mountpoint is the
// one that the earlier run passed to Mount.
//
// It unmounts the tape, waits until LTFS has written the index, and returns nil
// when that succeeded or when nothing was left behind. It returns tape.ErrBusy
// when a program still uses files on the tape. After an interruption the old
// LTFS goes on, and FinishLeftover can be called again.
func (d *Device) FinishLeftover(ctx context.Context, mountpoint string) error {
	lock, err := d.lock()
	if err == nil {
		defer lock.Close()
		return d.dropDeadMount(mountpoint)
	}
	if !errors.Is(err, tape.ErrBusy) {
		return err
	}
	d.log.Warn("an earlier LTFS program still runs, waiting for it", "mountpoint", mountpoint)

	unmounted := false
	for {
		if !unmounted {
			// LTFS may still be mounting, so this is tried again until it works.
			if unmounted, err = d.unmountLeftover(ctx, mountpoint); err != nil {
				return err
			}
		}
		lock, err := d.lock()
		if err == nil {
			defer lock.Close()
			break
		}
		if !errors.Is(err, tape.ErrBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("an earlier LTFS program still runs: %w", ctx.Err())
		case <-time.After(pollInterval):
		}
	}

	output, err := os.ReadFile(d.path(logFile))
	if err != nil {
		return err
	}
	var messages []Message
	for line := range strings.Lines(string(output)) {
		m := parseMessage(strings.TrimRight(line, "\r\n"))
		m.log(d.log, "leftover")
		messages = append(messages, m)
	}
	if err := d.dropDeadMount(mountpoint); err != nil {
		return err
	}
	if unmounted && !indexWritten(messages) {
		return &Error{Program: "ltfs", Status: unknownStatus, Messages: worthReporting(messages),
			Err: join(ErrIndexNotWritten, classify(messages))}
	}
	return nil
}

func (d *Device) unmountLeftover(ctx context.Context, mountpoint string) (bool, error) {
	if _, err := attribute(ctx, d.kernel, mountpoint, "volumeUUID"); err != nil {
		return false, ctx.Err()
	}
	_, err := call(ctx, func() (struct{}, error) {
		return struct{}{}, d.kernel.setxattr(mountpoint, syncAttribute, "1")
	})
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// The unmount below still writes the index if that is possible at all.
		d.log.Warn("cannot sync the index of an earlier mount", "err", err)
	}
	if err := d.kernel.unmount(mountpoint); err != nil {
		return false, unmountError(mountpoint, err)
	}
	return true, nil
}

func (d *Device) path(name string) string { return filepath.Join(d.stateDir, name) }

// backendArgs returns the option that selects the plug-in for mkltfs and ltfsck.
func (d *Device) backendArgs() []string {
	if d.backend == "" {
		return nil
	}
	return []string{"--backend=" + d.backend}
}
