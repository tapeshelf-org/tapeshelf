// Package spool gives the volumes of a tape drive a spool: files wait in a folder on a disk next
// to the drive, and go to the tape from there while more arrive. It is for a drive whose files come
// over a network, see docs/drive-agent.md. Drive goes around any other tape.Drive, and what it
// mounts for writing is a tape.Spooled.
//
//	caller → a piece in memory → a file on the disk → pieces in memory → the volume behind
//
// # What is where
//
// Each drive has one folder, with a journal and the files that wait; store.go has the format. Only
// complete files go to the tape, in the order in which they came, so a file that the caller aborts
// costs no tape. A file leaves the disk only after an index on the tape has it. So whatever the
// tape loses can be written again, and Begin does that after an interruption.
//
// A file for which the spool has no room, even if nothing else is there, passes through: the tape
// gets it while it still arrives, and what the tape has got leaves the disk at once. That is the
// only exception, and nothing of it is left after an interruption.
//
// # When the tape runs
//
// The tape waits until the spool is full, until the rest comes in time (tape.SpoolOptions.Total),
// or until somebody waits for it, as for Sync. Then it runs until the spool is empty, and files
// arrive meanwhile. A disk that cannot be read and written at the same time, as fast as the drive
// needs, does both in turns from then on. These rules are those of the buffer in internal/pipeline,
// which has the code of them.
//
// An index is written at each tape.Mark, when the files without one take a third of the spool,
// because only an index makes room, and when the spool is empty.
//
// # What can fail
//
// A disk that loses a file, does not answer or has no room costs the mount, not the tape: the
// tape gets the index of what it has, and every call fails with tape.ErrDriveGone and the reason.
// If the folder cannot be used at all, a volume has no spool, and the caller finds that out with
// tape.As.
//
// No goroutine runs while nothing is written to the tape, so a volume that nobody unmounts leaves
// none behind. A call to the disk that never returns leaves one, as anywhere.
package spool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Options are for New. The zero value of a field means its default.
type Options struct {
	// Dir has a folder for each drive, named by its serial number. It must exist.
	Dir string
	// Size is how large the spool of a drive may become. Default: 200 GB.
	Size int64
	// Reserve stays free on the disk, for the other programs that use it. Default: 1 GB.
	Reserve int64
	// Least is the room below which a volume is better off without a spool. Default: what the
	// drive writes in ten seconds.
	Least int64
	// Memory is how much may be between the disk and the tape, so that a disk with gaps does not
	// stop the tape. Default: 256 MB.
	Memory int64
	// Fastest and Slowest are between what speeds the drive can write, in bytes per second, and
	// DriveMemory is how much it holds itself. Default: those of the generation of the tape.
	Fastest, Slowest, DriveMemory int64
	// Log gets what the caller does not learn. Default: slog.Default().
	Log *slog.Logger
}

const (
	defaultSize   = 200e9
	defaultMemory = 256e6
	// largestPiece is how much is read and written at once. A small spool has smaller ones, so that
	// piecesThatFit of them fit.
	largestPiece  = 1 << 20
	smallestPiece = 512
	piecesThatFit = 64
	smallestPart  = 4 // pieces
)

// Drive is a drive whose volumes have a spool.
type Drive struct {
	tape.Drive
	o     Options
	files files
	guard guard.Guard
	// disks remembers the speed of the disk from one mount to the next.
	disks pipeline.SpoolDisks
	// piece and most are the size of a piece and how many files may wait. Tests change them.
	piece int64
	most  int
}

// theDisk is the number of the disk in disks.
const theDisk = 1

// New returns a drive around another one. Nobody else may use that one, or the same folder.
func New(d tape.Drive, o Options) *Drive {
	o.Size = cmp.Or(o.Size, defaultSize)
	o.Reserve = cmp.Or(o.Reserve, pipeline.StagingReserve)
	o.Memory = cmp.Or(o.Memory, defaultMemory)
	if o.Log == nil {
		o.Log = slog.Default()
	}
	o.Log = o.Log.With("serial", d.Info().Serial)
	return &Drive{
		Drive: d, o: o, files: folder(filepath.Join(o.Dir, folderName(d.Info().Serial))), disks: pipeline.NewSpoolDisks(),
		piece: min(largestPiece, max(smallestPiece, o.Size/piecesThatFit)), most: pipeline.MostSpooled,
	}
}

// folderName keeps a serial number that is no valid name of a folder inside Dir.
func folderName(serial string) string {
	var name strings.Builder
	for _, c := range []byte(serial) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
			name.WriteByte(c)
		} else {
			fmt.Fprintf(&name, "_%02x", c)
		}
	}
	return "drive-" + name.String()
}

// WriteChip implements tape.ChipWriter.
func (d *Drive) WriteChip(ctx context.Context, cartridge, text string) error {
	return tape.WriteChip(ctx, d.Drive, cartridge, text)
}

// Speeds returns how fast the disk of the spool was read for the tape in the last hour, with nothing
// else to do and while files arrived, in bytes per second. 0 is not known.
func (d *Drive) Speeds() (alone, both int64) { return d.disks.Speeds(theDisk) }

// Around returns a source of drives, as drives.Source has it, that gives each drive of find a spool.
// A drive keeps its spool as long as find returns it.
func Around(find func(context.Context) ([]tape.Drive, error), o Options) func(context.Context) ([]tape.Drive, error) {
	var mu sync.Mutex
	spools := map[tape.Drive]*Drive{}
	return func(ctx context.Context) ([]tape.Drive, error) {
		found, err := find(ctx)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		now := map[tape.Drive]*Drive{}
		list := make([]tape.Drive, 0, len(found))
		for _, d := range found {
			s := spools[d]
			if s == nil {
				s = New(d, o)
			}
			now[d] = s
			list = append(list, s)
		}
		spools = now
		return list, nil
	}
}

// Room returns how large the spool can become now, or why it cannot be used. It writes to the
// folder to find out. The computer with the drive can show it before anything is mounted.
func (d *Drive) Room() (int64, error) { return d.room(d.speeds(d.Info().Generation)) }

func (d *Drive) room(v speeds) (int64, error) {
	s := &store{files: d.files, guard: &d.guard, log: d.o.Log}
	room, err := do(context.Background(), s, onFilling, func() (int64, error) {
		names, err := s.files.Names()
		if err != nil {
			return 0, err
		}
		const trial = "trial"
		if _, left := names[trial]; left {
			if err := s.files.Remove(trial); err != nil {
				return 0, err
			}
		}
		f, err := s.files.Create(trial)
		if err != nil {
			return 0, err
		}
		_, err = f.WriteAt([]byte("x"), 0)
		if err := errors.Join(err, f.Close(), s.files.Remove(trial)); err != nil {
			return 0, err
		}
		free, err := s.files.Free()
		for _, size := range names { // it is used again, or goes
			free += size
		}
		return min(d.o.Size, max(0, free-d.o.Reserve)), err
	})
	if err == nil && room < v.least {
		err = fmt.Errorf("it has room for %d MB, and less than %d is of no use", room/1e6, v.least/1e6)
	}
	if err != nil {
		return 0, fmt.Errorf("the folder for the spool in %s cannot be used: %w", d.o.Dir, err)
	}
	return room, nil
}

// Left returns how many bytes of files are in the spool that no index on a tape has, whichever job
// they belong to. It is for a drive without a mounted volume: a volume says it in its SpoolState.
func (d *Drive) Left() (int64, error) {
	s := &store{files: d.files, guard: &d.guard, log: d.o.Log}
	text, err := s.text()
	if errors.Is(err, fs.ErrNotExist) { // no journal, or no folder: nothing could use what is there
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var left int64
	for _, e := range parse(text).entries {
		left += max(1, e.size) // an empty file is one too
	}
	return left, nil
}

// speeds are those of a drive with a certain tape.
type speeds struct{ fastest, slowest, memory, least int64 }

func (d *Drive) speeds(g tape.Generation) speeds {
	_, fastest := g.Native()
	v := speeds{cmp.Or(d.o.Fastest, fastest), cmp.Or(d.o.Slowest, g.Slowest()), cmp.Or(d.o.DriveMemory, g.Memory()), d.o.Least}
	v.least = cmp.Or(v.least, 10*v.fastest)
	return v
}

// Mount implements tape.Drive. A volume that can only be read has no spool, and what an earlier
// mount has left there stays. Neither has a volume if the folder cannot be used.
func (d *Drive) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	if mode != tape.ReadWrite {
		return d.Drive.Mount(ctx, mode)
	}
	g := d.Info().Generation
	if s, err := d.Status(ctx); err == nil && s.Tape != nil && s.Tape.Generation != 0 {
		g = s.Tape.Generation // a drive writes an older tape more slowly
	}
	behind, err := d.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	v := d.speeds(g)
	room, err := d.room(v)
	if err != nil {
		d.o.Log.Warn("files go to the tape without a spool", "err", err)
		return behind, nil
	}
	return newVolume(d, behind, v, room), nil
}
