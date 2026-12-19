package lab

import "time"

// activity is what the writer does in a moment.
type activity string

const (
	priming  activity = "priming"  // it fills the buffer before it starts a file
	starving activity = "starving" // it has to go on with a file, but the buffer is empty
	writing  activity = "writing"  // it has handed a block to LTFS or the drive and waits
)

// stall is a pause in the stream to the tape.
type stall struct {
	// Kind is "blocked" when data was there and the drive did not take it, and
	// "starved" when no data was there.
	Kind    string  `json:"kind"`
	At      float64 `json:"at_seconds"` // since the start of the case
	Seconds float64 `json:"seconds"`
}

// stallDetector finds pauses in the times of the writer.
//
// A drive that repositions takes no data for a few seconds. The host notices it
// only when the memory of the drive (256 MB in an LTO-5 drive) is full, which is
// when the source is faster than the tape. So stalls show repositions of a drive
// that is fed too fast, and they miss those of a drive that is fed too slowly.
// Only the counters of the drive show all of them. A tape also stops for 1 to 3
// seconds at its end, which is once per 19 GB on LTO-5.
type stallDetector struct {
	begin     time.Time
	threshold time.Duration
	stalls    []stall
	lastEnd   time.Time // of the last stall

	total map[activity]time.Duration
	// firstEmpty is when the buffer ran empty for the first time in a file.
	firstEmpty time.Time
}

// mergeWithin is the pause between two stalls that belong together.
const mergeWithin = 250 * time.Millisecond

func newStallDetector(begin time.Time, threshold time.Duration) *stallDetector {
	return &stallDetector{begin: begin, threshold: threshold, total: map[activity]time.Duration{}}
}

// observe gets every activity once, in the order of time.
func (d *stallDetector) observe(a activity, start, end time.Time) {
	duration := end.Sub(start)
	d.total[a] += duration
	if a == starving && d.firstEmpty.IsZero() {
		d.firstEmpty = start
	}
	if a == priming || duration < d.threshold {
		return
	}
	kind := "blocked"
	if a == starving {
		kind = "starved"
	}
	if n := len(d.stalls); n > 0 && d.stalls[n-1].Kind == kind && start.Sub(d.lastEnd) < mergeWithin {
		last := &d.stalls[n-1]
		last.Seconds = round(end.Sub(d.begin).Seconds()-last.At, 3)
	} else {
		d.stalls = append(d.stalls, stall{kind, round(start.Sub(d.begin).Seconds(), 3), round(duration.Seconds(), 3)})
	}
	d.lastEnd = end
}

// stallSummary counts the stalls of one kind.
type stallSummary struct {
	Count   int     `json:"count"`
	Seconds float64 `json:"seconds"`
	Longest float64 `json:"longest_seconds"`
}

func (d *stallDetector) summary(kind string) stallSummary {
	var s stallSummary
	for _, stall := range d.stalls {
		if stall.Kind == kind {
			s.Count++
			s.Seconds = round(s.Seconds+stall.Seconds, 3)
			s.Longest = max(s.Longest, stall.Seconds)
		}
	}
	return s
}
