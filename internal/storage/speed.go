package storage

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"path"
	"slices"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// Speed is how fast the files of a mount can be read.
type Speed struct {
	State SpeedState
	// BytesPerSecond is the last result, or 0 if there is none. It stays while the
	// next test waits or runs.
	BytesPerSecond int64
	MeasuredAt     time.Time // when the last test ended, whatever came of it
}

// Gigabit is about what a network of one gigabit per second gives, in bytes per second. It stands for
// a share whose speed nobody has measured yet.
const Gigabit = 110e6

// SpeedState is how far the test of a mount is.
type SpeedState string

const (
	NotMeasured SpeedState = "not_measured"
	Waiting     SpeedState = "waiting" // for the tests of other mounts
	Measuring   SpeedState = "measuring"
	Measured    SpeedState = "measured"
	// TooLittleData means that the mount is empty or has only small files.
	TooLittleData SpeedState = "too_little_data"
	// TooLittleRoom is only for the staging folder, whose test has to write something.
	TooLittleRoom SpeedState = "too_little_room"
	Failed        SpeedState = "failed"
)

var errTooLittleData = errors.New("not enough data to measure the speed")

// meter measures how fast the files in a folder can be read, one after the other as
// a job does it. It only reads.
//
// The result should be the speed of the disk or the network and not that of the
// memory. So the operating system is asked to drop what it keeps of a file before
// it is read, and to keep nothing of it afterwards, and every test begins at
// another place. That does not reach the cache of ZFS, of a cloud mount or of the
// server on the other side. Reading files that were used a moment ago may be faster
// there than usual.
type meter struct {
	limit  time.Duration // for everything
	search time.Duration // for finding files, as a part of limit
	most   int64         // how much is read
	// A test has a result if it has read least bytes, or for the time enough.
	least  int64
	enough time.Duration
	// Reading smaller files measures mostly how long it takes to open one, and they
	// go to the tape in packs.
	smallest int64
	// folders and files are how many are looked at.
	folders, files int

	read func(fd int, p []byte) (int, error)
}

// defaultMeter reads a gigabit network for the whole 20 seconds, and a fast local
// disk for about two.
var defaultMeter = meter{
	limit: 20 * time.Second, search: 5 * time.Second,
	most: 4e9, least: 64e6, enough: 5 * time.Second, smallest: 1e6,
	folders: 1000, files: 5000,
	read: unix.Read,
}

// meterBlock is the size of one read. The end of the test is noticed only between
// two, so it is small enough for a slow share.
const meterBlock = 256 << 10

// candidate is a file that can be read for the test.
type candidate struct {
	path string
	size int64
}

// measure returns the speed in bytes per second, or errTooLittleData. skip says for
// a path relative to root that another mount is there.
func (m meter) measure(ctx context.Context, root string, skip func(string) bool) (int64, error) {
	start := time.Now()
	files, err := m.find(ctx, root, skip, start.Add(m.search))
	if err != nil {
		return 0, err
	}
	s := sample{meter: m, deadline: start.Add(m.limit), block: make([]byte, meterBlock)}
	for _, file := range files {
		if err := s.add(ctx, root, file); err != nil {
			return 0, err
		}
		if s.complete() {
			break
		}
	}
	if s.bytes == 0 || s.bytes < m.least && s.elapsed < m.enough {
		switch {
		case s.problem != nil:
			return 0, s.problem
		case s.began && s.complete():
			return 0, guard.ErrNoAnswer // one block has taken the whole time
		}
		return 0, errTooLittleData
	}
	return int64(float64(s.bytes) / max(s.elapsed, time.Microsecond).Seconds()), nil
}

// find looks for files until it has enough of them. It goes through the folders in
// a random order, so that neither a deep nor a wide tree hides them all.
func (m meter) find(ctx context.Context, root string, skip func(string) bool, deadline time.Time) ([]candidate, error) {
	var found []candidate
	var total int64
	seen := 0
	folders := []string{""}
	for n := 0; len(folders) > 0 && n < m.folders && seen < m.files && total < 2*m.most && time.Now().Before(deadline); n++ {
		i := rand.IntN(len(folders))
		folder := folders[i]
		folders[i] = folders[len(folders)-1]
		folders = folders[:len(folders)-1]

		f, err := openFolder(root, folder)
		if err != nil && folder == "" {
			return nil, err
		}
		if err != nil {
			continue // one that may not be read, or was removed
		}
		for seen < m.files && ctx.Err() == nil {
			entries, err := f.ReadDir(200)
			for _, e := range entries {
				name := path.Join(folder, e.Name())
				if e.IsDir() && !skip(name) && len(folders) < 10*m.folders {
					folders = append(folders, name)
				}
				if !e.Type().IsRegular() {
					continue
				}
				seen++
				var info unix.Stat_t
				if unix.Fstatat(int(f.Fd()), e.Name(), &info, unix.AT_SYMLINK_NOFOLLOW) == nil && info.Size >= m.smallest {
					found = append(found, candidate{name, info.Size})
					total += info.Size
				}
			}
			if err != nil || time.Now().After(deadline) {
				break
			}
		}
		f.Close()
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}
	}
	// Large files first, and others than in the last test if there are enough.
	rand.Shuffle(len(found), func(i, j int) { found[i], found[j] = found[j], found[i] })
	large := func(c candidate) int {
		if c.size >= 100*m.smallest {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return large(a) - large(b) })
	return found, nil
}

// sample is what a test has read so far.
type sample struct {
	meter
	deadline time.Time
	block    []byte

	began   bool
	start   time.Time
	bytes   int64
	elapsed time.Duration
	problem error // of the last file that could not be read
}

func (s *sample) complete() bool { return s.bytes >= s.most || !time.Now().Before(s.deadline) }

// add reads a file. One that cannot be opened or read to the end is skipped. It
// returns only the error of the context.
func (s *sample) add(ctx context.Context, root string, file candidate) error {
	dir, name := path.Split(file.path)
	folder, err := openFolder(root, path.Clean("/" + dir)[1:])
	if err != nil {
		return nil
	}
	defer folder.Close()
	fd, err := openForTest(int(folder.Fd()), name)
	if err != nil {
		return nil
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil
	}
	var at int64
	if blocks := info.Size / 2 / meterBlock; blocks > 0 {
		at = rand.Int64N(blocks+1) * meterBlock
	}
	if _, err := unix.Seek(fd, at, io.SeekStart); err != nil {
		return nil
	}
	forget(fd, at, min(info.Size-at, s.most))
	kept := at
	defer func() { forget(fd, kept, at-kept) }()
	for !s.complete() {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		n, err := s.read(fd, s.block)
		switch {
		case err == unix.EINTR:
			continue
		case err != nil:
			s.problem = err
			return nil
		case n <= 0:
			return nil
		}
		at += int64(n)
		if s.began {
			s.bytes += int64(n)
			s.elapsed = time.Since(s.start)
		} else {
			// The clock starts with the first block, because a disk may have to spin up
			// for it.
			s.began, s.start = true, time.Now()
		}
		if at-kept >= 64*meterBlock {
			forget(fd, kept, at-kept)
			kept = at
		}
	}
	return nil
}
