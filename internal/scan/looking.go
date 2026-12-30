package scan

import (
	"context"
	"time"
)

// QuietAfter is how long nothing may come from a folder before a scan says so. A large folder
// or a disk that has to wake up takes seconds. After a minute, somebody wonders whether it hangs.
const QuietAfter = time.Minute

// spot is where a scan is on one disk.
type spot struct {
	folder string    // relative to the storage folder
	news   time.Time // when something came from the disk at last, or when the scan began there
}

// enter says into which folder the scan looks on a disk now. That alone is no news: a share that
// is gone does not answer for the next folder either.
func (s *Scanner) enter(disk, folder string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.spots[disk]
	if !ok {
		at.news = time.Now()
	}
	at.folder = folder
	s.spots[disk] = at
}

// news says that something has come from a disk.
func (s *Scanner) news(disk string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, ok := s.spots[disk]; ok {
		at.news = time.Now()
		s.spots[disk] = at
	}
}

// leave says that the scan needs nothing from a disk now.
func (s *Scanner) leave(disk string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.spots, disk)
}

// where fills in Folder and QuietSince. It needs s.mu. With several disks, it is the one that
// has been silent for the longest time, so one that hangs is not hidden by the others.
func (s *Scanner) where(status *Status) {
	if status.State == Idle || status.WaitsForJob != 0 {
		return
	}
	var oldest spot
	var disk string
	for d, at := range s.spots {
		if disk == "" || at.news.Before(oldest.news) || at.news.Equal(oldest.news) && d < disk {
			oldest, disk = at, d
		}
	}
	if disk == "" {
		return
	}
	status.Folder = s.absolute(oldest.folder)
	if time.Since(oldest.news) >= QuietAfter {
		status.QuietSince = &oldest.news
	}
}

// tellQuiet publishes the progress of a scan from which nothing comes, because nothing else
// does. It ends with ctx.
func (s *Scanner) tellQuiet(ctx context.Context) {
	tick := time.NewTicker(QuietAfter / 6)
	defer tick.Stop()
	told := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var now Status
		s.mu.Lock()
		now.State, now.WaitsForJob = s.status.State, s.status.WaitsForJob
		s.where(&now)
		progress := s.progress
		s.mu.Unlock()
		if quiet := now.QuietSince != nil; quiet != told && progress != nil {
			told = quiet
			progress.Report()
		}
	}
}
