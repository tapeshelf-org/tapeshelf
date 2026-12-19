package lab

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sync"
	"time"
)

// The commands write as fast as they can, so without a limit a mistake fills the
// disk of the NAS within minutes. Everything that does not go to a tape asks a
// space before it is written.
const (
	// defaultLimit is how much a directory in place of a tape may hold.
	defaultLimit = 2 * gb
	// reportLimit is for everything that one command writes about itself. A night
	// of writing needs a few megabytes.
	reportLimit = int64(200e6)

	// These stay free on a disk, for the other programs of the NAS.
	freeBesideDirectory = 5 * gb
	freeBesideReport    = 1 * gb

	// The free space is measured again after this much data or time.
	checkBytes = int64(64e6)
	checkTime  = time.Second
)

// errSpace means that a command stopped itself before it filled a disk.
var errSpace = errors.New("stopped to protect the disk")

// space watches what is written below a directory. A nil space is a tape, which
// has its own end.
type space struct {
	dir     string
	free    func(string) (int64, error)
	limit   int64 // of used
	reserve int64 // stays free on the disk
	hint    string
	// stop ends the command.
	stop context.CancelCauseFunc

	mu      sync.Mutex
	used    int64
	checked time.Time // the last look at the disk
	seen    int64     // what was free then
	since   int64     // written after that
}

// take must be called before n bytes are written. After an error they must not be
// written.
func (s *space) take(n int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used+n > s.limit {
		return s.refuse("%s may hold %s, and this is reached%s", s.dir, formatSize(s.limit), s.hint)
	}
	if s.since+n >= checkBytes || s.seen-s.since-n < s.reserve || time.Since(s.checked) >= checkTime {
		if err := s.look(n); err != nil {
			return err
		}
	}
	s.used += n
	s.since += n
	return nil
}

// check looks only at the disk, which other programs fill too.
func (s *space) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.look(0)
}

func (s *space) look(n int64) error {
	free, err := s.free(s.dir)
	if err != nil {
		return fmt.Errorf("measure the free space: %w", err)
	}
	if free-n < s.reserve {
		return s.refuse("the disk with %s has only %s free, and %s must stay free", s.dir, formatSize(max(0, free)/1e6*1e6), formatSize(s.reserve))
	}
	s.checked, s.seen, s.since = time.Now(), free, 0
	return nil
}

func (s *space) refuse(format string, args ...any) error {
	err := fmt.Errorf("%w: %s", errSpace, fmt.Sprintf(format, args...))
	if s.stop != nil {
		s.stop(err)
	}
	return err
}

// left returns how much may still be written.
func (s *space) left() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	free, err := s.free(s.dir)
	return max(0, min(s.limit-s.used, free-s.reserve)), err
}

// count sets used to what the directory holds.
func (s *space) count() error {
	if s == nil {
		return nil
	}
	var total int64
	err := filepath.WalkDir(s.dir, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		info, err := e.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = total
	return err
}

// watch looks at the disks every second until ctx ends, also while nothing asks:
// LTFS writes messages of its own, and other programs use the disk too. check
// stops the command.
func watch(ctx context.Context, spaces ...*space) {
	ticker := time.NewTicker(checkTime)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		for _, s := range spaces {
			// An error of the measurement is not a full disk. take reports it.
			if errors.Is(s.check(), errSpace) {
				return
			}
		}
	}
}
