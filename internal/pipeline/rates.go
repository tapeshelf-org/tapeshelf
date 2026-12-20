package pipeline

import (
	"sync"
	"time"
)

// rates remembers how fast each disk or share is, from the time that its reads
// took. Time in which nobody reads does not count.
type rates struct {
	enough   time.Duration // how long a device must have been read before its speed is known
	mu       sync.Mutex
	byDevice map[uint64]*rate
}

type rate struct {
	bytes int64
	busy  time.Duration
	last  time.Time
}

const (
	// enoughSource is for a source: the tape waits for a full buffer meanwhile.
	enoughSource = 3 * time.Second
	// enoughBoth is for a disk that is written and read at the same time. The buffer in memory
	// keeps the tape running meanwhile. It is longer because the system still writes what it has
	// collected when the reading begins.
	enoughBoth = 10 * time.Second
	// enoughDisk is for a disk that is only read. If it is too slow even then, it is not used any
	// more, so this is long enough for all that the system still writes.
	enoughDisk = 3 * time.Minute
	// longestOp is how much one read counts at most. A disk that has to spin up
	// first is not slow.
	longestOp = time.Second
	// window is after how much reading the past begins to count less, or twice as long as enough.
	window = time.Minute
	// forgetAfter lets a device be measured again that was not used for some time.
	forgetAfter = time.Hour
)

func newRates(enough time.Duration) *rates {
	return &rates{enough: enough, byDevice: map[uint64]*rate{}}
}

func (r *rates) add(device uint64, n int, took time.Duration) {
	if device == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	s := r.byDevice[device]
	if s == nil || now.Sub(s.last) > forgetAfter {
		s = &rate{}
		r.byDevice[device] = s
	}
	s.bytes += int64(n)
	s.busy += min(took, longestOp)
	s.last = now
	if s.busy > max(window, 2*r.enough) {
		s.bytes, s.busy = s.bytes/2, s.busy/2
	}
}

// below reports whether a device is known to be slower than limit, in bytes per
// second.
func (r *rates) below(device uint64, limit int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byDevice[device]
	return s != nil && time.Since(s.last) <= forgetAfter && s.busy >= r.enough &&
		float64(s.bytes) < float64(limit)*s.busy.Seconds()
}

// speed returns how fast a device is, in bytes per second, or 0 if that is not known.
func (r *rates) speed(device uint64) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byDevice[device]
	if s == nil || time.Since(s.last) > forgetAfter || s.busy < r.enough {
		return 0
	}
	return int64(float64(s.bytes) / s.busy.Seconds())
}
