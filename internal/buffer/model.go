package buffer

import (
	"math"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Model calculates what happens to a full tape of Capacity bytes that is written from a source
// with the speed R, by a drive that writes between D_min and D_max. All speeds are in bytes per
// second.
//
// Without a buffer, the drive slows down to the source as long as R is at least D_min, and the
// tape does not stop. If R is less, the memory M of the drive runs empty although the drive
// is as slow as it can be. The tape stops until M is full again, and then runs until
//
//	M + R·t = D_min·t, which is M·D_min / (D_min − R) bytes later
//
// The memory of tapeshelf, TAPESHELF_BUFFER_MB, is filled once, before the first file, and makes
// no difference afterwards.
//
// With a buffer of the size S on a disk, the pipeline first fills it at the speed R. Then it
// empties it to the tape at the speed D of the drive and goes on filling it, so that the tape runs
// for
//
//	S·D / (D − R) bytes
//
// until the buffer is empty and has to be filled again. The other ways are worse for the same S:
// two halves, of which one is filled while the other one is emptied, give S/2, and filling and
// emptying in turns gives S. If R is at least D, as for a source with gaps, the tape does not stop.
//
// The tape takes about as long as reading the source, because reading goes on all the time, and
// the pipeline begins the last run before the buffer is full, so that both end together.
//
// What the disk has to do: it is written with R and read with D at the same time. The drive takes
// what it gets as long as that is D_min at least, so D can be less than D_max, and then the tape
// runs for longer. A disk that gives less than D_min while it is written is emptied and filled in
// turns. That costs the time of emptying, which is 3 hours for a full LTO-5 tape. One that cannot
// even do that is of no use, and neither is the disk of the source.
type Model struct {
	Capacity         int64
	Slowest, Fastest int64 // D_min and D_max
	Memory           int64 // of the drive
	Source           int64 // R
}

// ModelOf returns the model for a tape and the speed of a source.
func ModelOf(t Tape, source int64) Model {
	_, fastest := t.Generation.Native()
	return Model{Capacity: t.Capacity, Slowest: t.Generation.Slowest(), Fastest: fastest, Memory: t.Generation.Memory(), Source: source}
}

// Estimate is what a full tape costs.
type Estimate struct {
	// Stops is how often the tape stops for data between its beginning and its end.
	Stops int
	// Time is how long writing takes, without syncs and without reading back. It is 0 if the
	// speed of the source is not known.
	Time time.Duration
}

// Direct is the estimate without a buffer.
func (m Model) Direct() Estimate {
	return Estimate{Stops: m.stopsAt(m.Source), Time: m.at(min(m.Source, m.Fastest))}
}

// Through is the estimate with a buffer of a size on a disk that can be written and, at the same
// time, read with a speed. 0 is one that is as fast as the drive.
func (m Model) Through(size, disk int64) Estimate {
	if disk == 0 || disk > m.Fastest {
		disk = m.Fastest
	}
	e := Estimate{Time: m.at(min(m.Source, disk))}
	if m.Source < disk {
		run := float64(size) * float64(disk) / float64(disk-m.Source)
		e.Stops = int(math.Ceil(float64(m.Capacity)/run)) - 1
	}
	return e
}

func (m Model) stopsAt(speed int64) int {
	if speed <= 0 || speed >= m.Slowest || m.Memory == 0 {
		return 0
	}
	run := float64(m.Memory) * float64(m.Slowest) / float64(m.Slowest-speed)
	return int(float64(m.Capacity) / run)
}

func (m Model) at(speed int64) time.Duration {
	if speed <= 0 {
		return 0
	}
	return time.Duration(float64(m.Capacity) / float64(speed) * float64(time.Second)).Round(time.Second)
}

const (
	// FirstSize is the size that is proposed first, and the default of the setting.
	FirstSize = 100e9
	// sizeStep is for larger ones.
	sizeStep = 50e9
)

// SizeFor returns the size to propose for a tape: the first one, or so much that a full tape
// stops no more than MostStops times, however slow the source is. That begins with LTO-8.
func SizeFor(t Tape) int64 {
	steps := (t.Capacity/MostStops + sizeStep - 1) / sizeStep
	return max(FirstSize, steps*sizeStep)
}

// RoomFor returns how much the disk needs free for a buffer. Larger files go through it as well.
func RoomFor(size int64) int64 { return size + pipeline.StagingReserve }

// TapeFor returns the ordinary tape of a generation.
func TapeFor(g tape.Generation) Tape {
	capacity, _ := g.Native()
	return Tape{g, capacity}
}
