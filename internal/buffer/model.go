package buffer

import (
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
// With a buffer of the size S on a disk, the pipeline first fills it at the speed R, and then
// empties it to the tape in one go. It does not fill it at the same time: so the tape stops once
// for each S bytes, whatever R is. The disk never has to do more than one of the two at full
// speed, and a hard disk is enough. In return, the time for emptying comes on top of the time
// for reading the source, so a tape takes longer than without a buffer, although it stops less.
//
// What the disk has to do: it must be read with D_min at least, or the tape stops for the disk
// as it did for the source, and the buffer is of no use. It should be written with R; if it is
// slower, only the filling takes longer. On the disk of the source, both would halve each other,
// so the pipeline does not use it.
//
// A spool that is filled while it is emptied (tapeshelf-63w.2) does better: the tape runs for
// S·D / (D − R) bytes, for a disk that writes R and reads D at the same time.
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

// Through is the estimate with a buffer of a size on a disk that can be read with a speed. 0 is
// a disk that is fast enough.
func (m Model) Through(size, disk int64) Estimate {
	if disk == 0 {
		disk = m.Fastest
	}
	e := Estimate{Stops: int((m.Capacity+size-1)/size) - 1 + m.stopsAt(disk)}
	if m.Source > 0 {
		e.Time = m.at(m.Source) + m.at(min(disk, m.Fastest))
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
// stops no more than MostStops times. That begins with LTO-8.
func SizeFor(t Tape) int64 {
	steps := (t.Capacity/MostStops + sizeStep - 1) / sizeStep
	return max(FirstSize, steps*sizeStep)
}

// RoomFor returns how much the disk needs free for a buffer. A file never goes through it in
// part, so the largest one has to fit too.
func RoomFor(size, largest int64) int64 { return max(size, largest) + pipeline.StagingReserve }

// TapeFor returns the ordinary tape of a generation.
func TapeFor(g tape.Generation) Tape {
	capacity, _ := g.Native()
	return Tape{g, capacity}
}
