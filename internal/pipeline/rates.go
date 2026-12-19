package pipeline

import (
	"sync"
	"time"
)

// rates remembers how fast each disk or share is, from the time that its reads
// took. Time in which nobody reads does not count.
type rates struct {
	mu       sync.Mutex
	byDevice map[uint64]*rate
}

type rate struct {
	bytes int64
	busy  time.Duration
	last  time.Time
}

const (
	// enough is how long a device must have been read before its speed is known.
	enough = 3 * time.Second
	// longestOp is how much one read counts at most. A disk that has to spin up
	// first is not slow.
	longestOp = time.Second
	// window is after how much reading the past begins to count less.
	window = time.Minute
	// forgetAfter lets a device be measured again that was not used for some time.
	forgetAfter = time.Hour
)

func newRates() *rates { return &rates{byDevice: map[uint64]*rate{}} }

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
	if s.busy > window {
		s.bytes, s.busy = s.bytes/2, s.busy/2
	}
}

// below reports whether a device is known to be slower than limit, in bytes per
// second.
func (r *rates) below(device uint64, limit int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.byDevice[device]
	return s != nil && time.Since(s.last) <= forgetAfter && s.busy >= enough &&
		float64(s.bytes) < float64(limit)*s.busy.Seconds()
}
