package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// DiskSpeed is how fast the staging folder can be written and read at the same time. That is
// the hardest a job can ask for, so a disk that can do it is fast enough.
type DiskSpeed struct {
	State SpeedState
	// Write and Read are the last result in bytes per second, or 0. They stay while the next
	// test waits or runs.
	Write, Read int64
	MeasuredAt  time.Time // when the last test ended, whatever came of it
}

// diskTest is the test that CheckStaging has asked for.
type diskTest struct {
	result DiskSpeed
	disk   string // that the result is about, as OwnFolder.Disk
	busy   func(context.Context) bool
}

var errTooLittleRoom = errors.New("not enough free space to measure the speed")

// errBusy ends a test because a job needs the disk.
var errBusy = errors.New("a job has begun")

// busyEvery is how often a test asks whether a job needs the disk.
const busyEvery = 250 * time.Millisecond

// StagingSpeed returns what is known about the disk of the folder, which is from OwnStaging.
func (f *Folders) StagingSpeed(o OwnFolder) DiskSpeed {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.staging.result.State == "" || f.staging.disk != o.Disk {
		return DiskSpeed{State: NotMeasured}
	}
	return f.staging.result
}

// CheckStaging has Run measure how fast the folder can be written and read. It returns before
// that begins, and does nothing while a test waits or runs. The test ends without a result as
// soon as busy says that a job needs the disk.
func (f *Folders) CheckStaging(o OwnFolder, busy func(context.Context) bool) {
	f.mu.Lock()
	now := &f.staging
	if now.disk != o.Disk {
		*now = diskTest{disk: o.Disk}
	}
	begins := now.result.State != Waiting && now.result.State != Measuring
	if begins {
		now.result.State, now.busy = Waiting, busy
	}
	f.mu.Unlock()
	if !begins {
		return
	}
	f.Bus.Publish(events.BufferUpdated{})
	select {
	case f.wake <- struct{}{}:
	default: // Run will look anyway
	}
}

// measureStaging does the test that waits, if there is one.
func (f *Folders) measureStaging(ctx context.Context) {
	f.mu.Lock()
	now := f.staging
	if now.result.State != Waiting {
		f.mu.Unlock()
		return
	}
	f.staging.result.State = Measuring
	f.mu.Unlock()
	f.Bus.Publish(events.BufferUpdated{})

	test, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var asking sync.WaitGroup
	asking.Go(func() {
		for !now.busy(test) {
			select {
			case <-test.Done():
				return
			case <-time.After(busyEvery):
			}
		}
		stop(errBusy)
	})
	type speeds struct{ write, read int64 }
	s, err := guard.Within(test, &f.guard, "staging speed", speedLimit, func(ctx context.Context) (speeds, error) {
		write, read, err := f.trial(ctx, f.Staging)
		return speeds{write, read}, err
	})
	if context.Cause(test) == errBusy {
		err = errBusy
	}
	stop(nil)
	asking.Wait()
	if ctx.Err() != nil {
		return
	}

	result := DiskSpeed{State: Measured, Write: s.write, Read: s.read, MeasuredAt: time.Now()}
	switch {
	case errors.Is(err, errBusy):
		result = now.result // what was known before stays
		if result.State = NotMeasured; !result.MeasuredAt.IsZero() && result.Read > 0 {
			result.State = Measured
		}
	case errors.Is(err, errTooLittleRoom):
		result.State = TooLittleRoom
	case err != nil:
		result.State = Failed
		f.Log.Warn("cannot measure how fast the staging folder is", "path", f.Staging, "err", err)
	}
	f.mu.Lock()
	f.staging.result = result
	f.mu.Unlock()
	f.Bus.Publish(events.BufferUpdated{})
}

// diskMeter writes a part of a file, and then reads it while it writes another part.
type diskMeter struct {
	part    int64         // of the file, which has two of them
	limit   time.Duration // for each of the two steps
	reserve int64         // that stays free
	block   int
	sync    int64 // after so many bytes, the disk has to have them, and not only the memory
}

// defaultDiskMeter writes 1 GB at most, in up to ten seconds.
var defaultDiskMeter = diskMeter{part: 512e6, limit: 5 * time.Second, reserve: 1e9, block: 4 << 20, sync: 32 << 20}

// trialPattern is for the name of the file, which nobody but this test uses.
const trialPattern = "tapeshelf-speed-*.tmp"

// trialFile returns a new file without a name. The system gives its room back when it is
// closed, also when the process is killed. A name is only left if that happens right after
// creating the file, which is empty then; the next test removes it.
func trialFile(dir string) (*os.File, error) {
	names, err := filepath.Glob(filepath.Join(dir, trialPattern))
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	f, err := os.CreateTemp(dir, trialPattern)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil { // as on some network shares
		f.Close()
		_ = os.Remove(f.Name())
		return nil, fmt.Errorf("remove the name of an open file: %w", err)
	}
	return f, nil
}

func (m diskMeter) measure(ctx context.Context, dir string) (write, read int64, err error) {
	free, err := FreeSpace(dir)
	if err != nil {
		return 0, 0, err
	}
	if free < 2*m.part+m.reserve {
		return 0, 0, errTooLittleRoom
	}
	f, err := trialFile(dir)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()

	first := m.begin(ctx, nil)
	if err := first.write(f, 0); err != nil {
		return 0, 0, err
	}
	filled := first.bytes.Load()
	forget(int(f.Fd()), 0, filled)

	// Whichever of the two is done first ends the other, so both numbers are from the time in
	// which the disk had to do both.
	var done atomic.Bool
	out, in := m.begin(ctx, &done), m.begin(ctx, &done)
	var both sync.WaitGroup
	var failed [2]error
	both.Go(func() { failed[0] = out.write(f, m.part) })
	both.Go(func() { failed[1] = in.read(f, filled) })
	both.Wait()
	return out.speed(), in.speed(), errors.Join(failed[:]...)
}

// stream is one direction of the test.
type stream struct {
	diskMeter
	ctx   context.Context
	start time.Time
	took  time.Duration
	bytes atomic.Int64
	done  *atomic.Bool // nil for a stream that is alone
}

func (m diskMeter) begin(ctx context.Context, done *atomic.Bool) *stream {
	return &stream{diskMeter: m, ctx: ctx, start: time.Now(), done: done}
}

func (s *stream) speed() int64 {
	return int64(float64(s.bytes.Load()) / max(s.took, time.Microsecond).Seconds())
}

// goesOn is true for the first block at least, so that there is always a speed.
func (s *stream) goesOn(of int64) bool {
	n := s.bytes.Load()
	return s.ctx.Err() == nil && n < of && (n == 0 || time.Since(s.start) < s.limit && (s.done == nil || !s.done.Load()))
}

func (s *stream) end() {
	s.took = time.Since(s.start)
	if s.done != nil {
		s.done.Store(true)
	}
}

// write fills a part of the file. The data is random, because some disks compress it.
func (s *stream) write(f *os.File, at int64) error {
	defer s.end()
	block := make([]byte, s.block)
	for i := range block {
		block[i] = byte(rand.Uint32())
	}
	for since := int64(0); s.goesOn(s.part); {
		n, err := f.WriteAt(block[:min(int64(len(block)), s.part-s.bytes.Load())], at+s.bytes.Load())
		if err != nil {
			return err
		}
		s.bytes.Add(int64(n))
		if since += int64(n); since >= s.sync {
			if err := f.Sync(); err != nil {
				return err
			}
			since = 0
		}
	}
	if err := s.ctx.Err(); err != nil {
		return context.Cause(s.ctx)
	}
	return f.Sync()
}

// read reads the first bytes of the file.
func (s *stream) read(f *os.File, of int64) error {
	defer s.end()
	block := make([]byte, s.block)
	for s.goesOn(of) {
		n, err := f.ReadAt(block[:min(int64(len(block)), of-s.bytes.Load())], s.bytes.Load())
		if err != nil {
			return err
		}
		s.bytes.Add(int64(n))
	}
	if err := s.ctx.Err(); err != nil {
		return context.Cause(s.ctx)
	}
	return nil
}
