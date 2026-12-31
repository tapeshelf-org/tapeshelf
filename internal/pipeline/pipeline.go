// Package pipeline moves files from the NAS to a mounted volume so that the tape
// keeps running, and reads them back to compare them. It knows nothing about jobs
// or the catalog: the caller says which files, and is told what came of each.
//
//	source → [staging] → blocks of memory → sha256 → Volume
//
// One goroutine reads ahead, also beyond the end of a file, a second one hashes,
// and the goroutine of the caller writes. Nothing else uses the volume. The files of a
// slow source go through a buffer on a disk, which a fourth one empties while the
// first one fills it; see pour.go.
//
// # What is on the volume afterwards
//
// The hash of a Result is made from the same memory that was handed to the
// volume, after the last change to it. A file is only closed on the volume when
// all of it was read and its source did not change meanwhile. In every other case
// it is aborted: it is not on the volume, its name is free again, and only the
// space is lost. So there is never a part of a file or a mixture of two versions
// to clean up, and to repeat a file means to pass it to Write again.
//
//	what happens                       on the volume   what the caller learns
//	the file is complete               the file        Result with Err nil
//	size or mtime changed              nothing         Result, ErrChanged
//	the source cannot be read          nothing         Result, ErrUnreachable
//	a read does not return             nothing         the same, then Write ends with it
//	missing, no permission, no file    nothing         Result, fs.ErrNotExist, …
//	the copy in staging is damaged     nothing         Result, ErrStaging
//	the volume refuses the name        nothing         Result, tape.ErrInvalidPath, fs.ErrExist
//	the tape is full                   nothing         Write ends: *TapeError, tape.ErrNoSpace
//	the drive or the tape fails        see tape.Volume Write ends: *TapeError
//	the context ends                   nothing         Write ends with the error of the context
//	Stop returns true                  —               Write ends with ErrStopped, between two files
//
// "Nothing" is about this file. The files with a Result before it are on the
// volume, and a file without a Result is not. None of them counts as written
// before Volume.Sync has returned nil: that is the duty of the caller, as is the
// comparison afterwards. Verify reads from the tape only if the backend does; to
// be safe against everything that is still in a buffer, unmount the volume and
// mount it again first.
//
// # Files larger than a tape
//
// Disk can read a part of a file, and a part is written like a file of its own. A
// part that meets the end of the tape is lost as a whole, because tape.FileWriter
// cannot keep the beginning: 0 bytes of it are on this tape, and all parts with a
// Result are there in full. So choose the length from Volume.Usage, and write a
// very long part in several pieces if losing it would cost too much. Pass the
// Stamp of the first part as Disk.Expect for the others.
//
// # Memory
//
// The memory for data is never more than Options.Buffer, in every state and for
// files of any size, because reading, hashing, staging and writing share the same
// blocks. A file takes at least one block, so the number of files on the way is
// limited too. How many wait in staging has a limit of its own, mostFiles, which also
// has the numbers. Blocks are taken from the operating system one by one when they are
// needed for the first time, are used again without being cleared, and go back when
// Write or Verify returns. They are not in the heap of Go.
//
// If the container has less free memory than that, the buffer uses half of what is
// free, because the kernel would kill the process otherwise. Stats.Buffer says how
// much it was. A small buffer makes the tape stop more often, but nothing fails.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

var (
	// ErrUnreachable means that the source could not be read, or that a read did
	// not return for Options.StallAfter. The share may be gone. Nothing is wrong
	// with the volume.
	ErrUnreachable = errors.New("the source is unreachable")
	// ErrChanged means that the file was changed while it was read, or since the
	// moment of Disk.Expect. Write it again later.
	ErrChanged = errors.New("the file has changed")
	// ErrNotRegular means that the source is a folder, a device or the like.
	ErrNotRegular = errors.New("not a regular file")
	// ErrStaging means that the staging folder did not return what was written to
	// it. The source is fine.
	ErrStaging = errors.New("the staging folder failed")
	// ErrStopped means that Options.Stop has returned true.
	ErrStopped = errors.New("stopped between two files")
	// ErrBusy means that this Pipeline is in use.
	ErrBusy = errors.New("the pipeline is in use")
	// ErrMismatch means that the tape does not have what was written to it.
	ErrMismatch = errors.New("the content on the tape is not what was written")
)

// TapeError is an error of the volume. It ends Write or Verify. Its cause, such as
// tape.ErrNoSpace or tape.ErrDriveGone, is found with errors.Is.
type TapeError struct {
	Name string // the file on the volume that was being written or read
	// Lost is how much of the file the volume had accepted. The file is not there,
	// but this space is used.
	Lost int64
	Err  error
}

func (e *TapeError) Error() string { return fmt.Sprintf("%s on the tape: %v", e.Name, e.Err) }
func (e *TapeError) Unwrap() error { return e.Err }

// Options control Write and Verify. The zero value of a field means its default.
type Options struct {
	// Buffer is the limit for the memory in bytes. Default: 2 GB.
	Buffer int64
	// Block is the size of one write to the volume. Only the last one of a file is
	// smaller. Default: 1 MiB.
	Block int
	// PrimeEveryFile waits for a full buffer before every file. By default, that
	// happens only before the first one, and whenever the tape had to wait for data
	// for longer than a second. The default lets a drive adapt its speed to a
	// source that is a little slower than the tape, instead of stopping for it.
	PrimeEveryFile bool
	// StallAfter is how long one read of the source may take. Default: 2 minutes,
	// because disks need time to spin up and a cloud mount to fetch something.
	StallAfter time.Duration

	// StageBelow is a speed in bytes per second. Files from a source that is slower
	// are collected in Staging before the tape starts. The pipeline measures the
	// sources itself. Default: never.
	StageBelow int64
	// Staging is the folder for that. It may be missing or have no room; then the
	// files are written directly, and Result.NotStaged says why.
	Staging string
	// StagingLimit is how large it may get there. Default: 100 GB.
	StagingLimit int64
	// Total is how much all files have together, if it is known. Then the tape starts before
	// the staging folder is full if the rest comes in time.
	Total int64

	// Fastest is how fast the drive can write. 0 means that it is not known.
	Fastest int64
	// Slowest is the speed below which the drive cannot write the tape, in bytes per
	// second, and DriveMemory how much the drive itself can hold. With them, Flow.Stops
	// has the stops for a source that is always too slow, and the staging folder is too
	// slow only if it is slower than that. 0 means that they are not known.
	Slowest, DriveMemory int64
	// Meter is told how steadily the data came. It may be nil.
	Meter *Meter

	// Stop is asked between two files and while the tape waits for data. When it
	// returns true, Write ends. A job passes run.PauseRequested.
	Stop func() bool
	// Progress is called after every write and at least once a second while the
	// tape waits. It must return quickly.
	Progress func(Progress)
}

// Provisional until the hardware runs; see the issue tapeshelf-ebk.9.
const (
	defaultBuffer       = 2e9
	defaultBlock        = 1 << 20
	defaultStallAfter   = 2 * time.Minute
	defaultStagingLimit = 100e9
)

// Configured returns the options that the user can set. staging is the staging
// folder of the process, and g the generation of the tape.
func Configured(s config.WritingSettings, staging string, g tape.Generation) Options {
	_, fastest := g.Native()
	return Options{
		Buffer:     int64(s.BufferMB.Value) * 1e6,
		StageBelow: s.StageBelow(g.Slowest()),
		Staging:    staging, StagingLimit: int64(s.StagingGB.Value) * 1e9,
		Fastest: fastest, Slowest: g.Slowest(), DriveMemory: g.Memory(),
	}
}

func (o Options) withDefaults() (Options, error) {
	if o.Buffer == 0 {
		o.Buffer = defaultBuffer
	}
	if o.Block == 0 {
		o.Block = defaultBlock
	}
	if o.StallAfter == 0 {
		o.StallAfter = defaultStallAfter
	}
	if o.StagingLimit == 0 {
		o.StagingLimit = defaultStagingLimit
	}
	if o.Block < 0 || o.Buffer < 2*int64(o.Block) {
		return o, fmt.Errorf("a buffer of %d bytes must have at least two blocks of %d bytes", o.Buffer, o.Block)
	}
	if min(int64(o.StallAfter), o.StageBelow, o.StagingLimit, o.Total, o.Fastest, o.Slowest, o.DriveMemory) < 0 {
		return o, errors.New("a limit of the pipeline is negative")
	}
	return o, nil
}

// Progress is what run.Progress of a job needs, and what happens right now.
type Progress struct {
	Phase Phase
	// File is the name of the file that is written, read or copied to staging.
	File string
	// Files are complete, and Bytes are theirs and what is there of the next one.
	// Bytes becomes smaller when that one is dropped.
	Files int
	Bytes int64
	// Left is how much of the file that the volume gets now it has not got.
	Left int64
	// Quiet is since when a source has not answered, or zero if one has within QuietAfter. It says nothing
	// about a reader that waits for room, or that has nothing to read.
	Quiet time.Time
	// Buffer is how full the staging folder is, or nil while the files do not go through it.
	Buffer *Buffered
}

// QuietAfter is how long a source may take for one read before Progress says that nothing arrives. A
// disk that has slept needs up to half a minute to spin up. After Options.StallAfter it counts as gone.
const QuietAfter = time.Minute

// Buffered is what waits for the tape in the staging folder, and behind it in the memory.
type Buffered struct {
	Waiting int64
	Room    int64 // how much the folder takes
	// Starts is how much waits when the tape starts, or 0 while it runs and while nobody can say; see
	// Filling.
	Starts  int64
	Pouring bool // the tape gets files
	Refills int  // how often the tape has waited for a full buffer again
}

// Phase is what Write or Verify does.
type Phase string

const (
	Buffering Phase = "buffering" // the tape waits until the buffer is full
	Staging   Phase = "staging"   // the tape waits for files that are copied to staging
	Writing   Phase = "writing"
	Reading   Phase = "reading" // Verify
)

// Stats sums up a call of Write or Verify.
type Stats struct {
	// Buffer is the limit for the memory that was in effect.
	Buffer int64
	// Stops and Refills are those of Flow, for all sources together.
	Stops, Refills int
}

// File is a file to write.
type File struct {
	Name   string // path on the volume
	Source Source
	// From is the name of the source for Options.Meter, such as the path of a mount.
	From string
	// Stage sends the file through the staging folder however fast its source is, for one that
	// is fast enough but has gaps.
	Stage bool
	// Files is how many files are in it, if it is a pack. What is known about them is in memory,
	// so only so many are collected in the staging folder.
	Files int
}

// Result is what came of one file. Without an error the file is on the volume,
// and counts as written after the next successful Sync.
type Result struct {
	File   File
	Err    error
	Size   int64
	SHA256 [32]byte
	// Source is the state of the file in which it was read. Compare it with the
	// catalog: the file may have changed since the last scan.
	Source Stamp
	// Lost is the space on the tape that was used for a file with an error.
	Lost int64
	// Staged says that the file went through the staging folder.
	Staged bool
	// NotStaged is the reason why a file from a slow source did not. Flow.Obstacle has it
	// in one word.
	NotStaged error
}

// Expected returns what Verify must find on the tape.
func (r Result) Expected() Expected { return Expected{r.File.Name, r.Size, r.SHA256} }

// Pipeline does one thing at a time. Have one for each drive, and keep it as long
// as the process runs: it knows the speed of the sources and which read has never
// returned. Between two calls it has no memory for data.
type Pipeline struct {
	memory    memory
	available func() int64                  // free memory, or 0 if unknown
	space     func(*os.File) (int64, error) // free on the disk of a file
	// spool and unspool write and read the staging folder.
	spool, unspool func(f *os.File, p []byte, at int64) (int, error)
	// rates are the speeds of the sources, disks those of the staging folder while it is only
	// read, and both while it is written too.
	rates, disks, both *rates

	mu   sync.Mutex
	busy bool
	// stuck is a reader that did not end with its call.
	stuck *flow
}

// New returns a Pipeline. It takes no memory yet.
func New() *Pipeline {
	return &Pipeline{memory: system{}, available: freeMemory, space: freeSpace, spool: (*os.File).WriteAt, unspool: (*os.File).ReadAt,
		rates: newRates(enoughSource), disks: newRates(enoughDisk), both: newRates(enoughBoth)}
}

// Write writes files to the volume, in their order. It calls done once for each
// file that it has finished with, in the same order and on the goroutine of the
// caller. No file is open then, so done may use the volume, for example to sync. An
// error of done ends Write, which returns it. Meanwhile the buffer fills up.
//
// files is iterated over on another goroutine, ahead of the tape. It must not depend on
// results: write files that have changed in a second call. It may block if it ends soon
// after Write, however that ended.
//
// No error means that every file has a Result. See the package comment for the
// others. A file that was only read ahead when Write ended is simply not written.
//
// A read that hangs in the kernel cannot be interrupted. Write returns
// nevertheless and leaves one goroutine with one block of memory behind until the
// read returns. Until then, the next call fails with ErrUnreachable, so there is
// never more than one.
func (p *Pipeline) Write(ctx context.Context, v tape.Volume, files iter.Seq[File], o Options, done func(Result) error) (Stats, error) {
	f, err := p.begin(ctx, o)
	if err != nil {
		return Stats{}, err
	}
	defer p.end(f)
	f.start(ctx, func() { newReader(f).run(files) }, true)
	defer f.stop(patience)
	w := &writer{f: f, ctx: ctx, volume: v, done: done}
	w.supply = NewSupply(f.o.Slowest, f.o.DriveMemory)
	w.prime = true
	err = w.run()
	stats := f.stats()
	stats.Stops, stats.Refills = w.stops, w.refills
	return stats, err
}

// patience is how long Write waits for a read when it ends early. Most return
// within milliseconds. A tape that is still to be unmounted must not wait for the others.
const patience = time.Second

// begin reserves the pipeline for one call.
func (p *Pipeline) begin(ctx context.Context, o Options) (*flow, error) {
	o, err := o.withDefaults()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		return nil, ErrBusy
	}
	p.busy = true
	stuck := p.stuck
	p.mu.Unlock()
	if err := stuck.gone(ctx, o.StallAfter); err != nil {
		p.mu.Lock()
		p.busy = false
		p.mu.Unlock()
		return nil, err
	}
	return newFlow(p, o), nil
}

func (p *Pipeline) end(f *flow) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy, p.stuck = false, f
	select {
	case <-f.readerGone:
		p.stuck = nil
	default:
	}
}
