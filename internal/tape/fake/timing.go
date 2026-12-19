package fake

import (
	"math"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Instant as DriveOptions.Speed makes a drive that never waits.
var Instant = math.Inf(1)

// How long a drive takes, rounded from the data sheets of LTO-5 to LTO-8 and
// from experience with LTFS. The hardware runs will give better numbers.
const (
	loadTime    = 20 * time.Second // threading the tape and identifying it
	unloadTime  = 20 * time.Second // without rewinding
	formatTime  = 3 * time.Minute
	eraseTime   = 2 * time.Minute
	mountTime   = 30 * time.Second
	repairTime  = 10 * time.Minute
	syncTime    = 10 * time.Second // writing the index of one partition
	unmountTime = 40 * time.Second // writing both, without rewinding
	cleanTime   = 3 * time.Minute
	seekTime    = 2 * time.Second   // to the next file
	wholeTape   = 100 * time.Second // from one end of the tape to the other
)

// nominal is the native capacity and speed of each generation.
var nominal = map[tape.Generation]struct{ bytes, bytesPerSecond float64 }{
	5: {1.5e12, 140e6},
	6: {2.5e12, 160e6},
	7: {6e12, 300e6},
	8: {12e12, 360e6},
	9: {18e12, 400e6},
}

// transferTime is how long n bytes take. A simulated tape has a small capacity,
// but writing all of it takes as long as writing a whole real tape, which is
// about three hours for LTO-5.
func (t *Tape) transferTime(n int64) time.Duration {
	real := nominal[t.meta.Generation]
	seconds := real.bytes / real.bytesPerSecond * float64(n) / float64(t.meta.Capacity)
	return time.Duration(seconds * float64(time.Second))
}

// travelTime is how long the tape needs to move between two offsets.
func (t *Tape) travelTime(from, to int64) time.Duration {
	if from == to {
		return 0
	}
	part := math.Abs(float64(to-from)) / float64(t.meta.Capacity)
	return seekTime + time.Duration(min(part, 1)*float64(wholeTape))
}
