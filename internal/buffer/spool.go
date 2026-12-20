package buffer

import (
	"math"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Part is a part of the way of the files to a tape in a drive on another computer, which has a
// spool; see docs/drive-agent.md. Each home has others, so the spool measures them.
type Part string

const (
	// PartSource is the NAS, which reads the files.
	PartSource Part = "source"
	// PartNetwork is the way from the NAS to the computer with the drive.
	PartNetwork Part = "network"
	// PartDisk is the disk of the spool, from which the tape gets the files.
	PartDisk Part = "disk"
	// PartDrive is the drive itself: everything else is faster.
	PartDrive Part = "drive"
)

// Way is what was measured on the way of the files to a tape in a drive with a spool. Speeds are in
// bytes per second, and 0 is one that is not measured yet.
type Way struct {
	// Generation is that of the tape, whose drive has to write it.
	Generation tape.Generation
	// Spool is how large the spool is.
	Spool int64
	// Arrive is how fast the files came the last time that the tape has waited for them, with all
	// gaps: tape.SpoolSpeed.Source. Whatever is slower, the NAS or the network, decides it.
	Arrive int64
	// Network is how fast the files went over the network once the NAS had them ready: the bytes
	// and the time of remote.Connection.Sent.
	Network int64
	// Alone and Both are how fast the disk of the spool was read for the tape, with nothing else
	// to do and while files arrived; Turns says that it cannot do both fast enough for the drive.
	// See tape.SpoolSpeed.
	Alone, Both int64
	Turns       bool
}

// SpoolAdvice is what a Way means for a full tape.
type SpoolAdvice struct {
	// Slowest is the part that decides how fast a tape is written, and Speed its speed.
	Slowest Part
	Speed   int64
	// Full is a full tape with the spool of the Way.
	Full Estimate
	// Size is a spool with which a full tape stops MostStops times at most, and With what it
	// changes. It is 0 if the spool is large enough, or if no spool helps.
	Size int64
	With Estimate
	// Useless means that the disk of the spool is slower than the drive can write even with
	// nothing else to do. Then the tape stops all the time, and only another disk helps.
	Useless bool
	// From and To are the speeds between which the drive writes such a tape, from the data sheets.
	From, To int64
}

// closeEnough is how much faster than the files the network has to be to say that the NAS is the
// slower one: both measurements have their gaps.
const closeEnough = 1.1

// Advise says which part of the way is the slowest, what a full tape of the generation takes with it
// in hours and stops, and which size of the spool would help. It uses measured numbers only: ok is
// false if one that it needs is not measured yet, and then nothing should be said.
func (w Way) Advise() (a SpoolAdvice, ok bool) {
	disk := w.Both
	if w.Turns || disk == 0 {
		disk = w.Alone
	}
	m := ModelOf(TapeFor(w.Generation), w.Arrive)
	a.From, a.To = m.Slowest, m.Fastest
	if w.Arrive <= 0 || w.Network <= 0 || disk <= 0 || w.Spool <= 0 || m.Capacity <= 0 || m.Fastest <= 0 {
		return SpoolAdvice{}, false
	}
	// The files cannot come faster than the network brings them, so a network that is about as fast
	// as they came is what holds them back.
	a.Slowest, a.Speed = PartSource, w.Arrive
	if float64(w.Network) <= closeEnough*float64(w.Arrive) {
		a.Slowest = PartNetwork
	}
	if disk < a.Speed {
		a.Slowest, a.Speed = PartDisk, disk
	}
	if m.Fastest <= a.Speed {
		a.Slowest, a.Speed = PartDrive, m.Fastest
	}
	if w.Alone > 0 && w.Alone < m.Slowest {
		// The drive gets the files no faster than the disk gives them, so it stops as for a source
		// that slow without a spool.
		a.Useless = true
		m.Source = min(w.Arrive, w.Alone)
		a.Full = m.Direct()
		return a, true
	}
	a.Full = w.estimate(m, w.Spool, disk)
	if a.Full.Stops <= MostStops {
		return a, true
	}
	// The smallest size in steps of the buffer with which a full tape stops MostStops times at most.
	size := float64(m.Capacity) / float64(MostStops+1)
	if !w.Turns {
		drive := min(disk, m.Fastest)
		size *= float64(drive-min(m.Source, drive)) / float64(drive)
	}
	a.Size = max(int64(math.Ceil(size/sizeStep))*sizeStep, sizeStep)
	if a.Size <= w.Spool {
		a.Size += sizeStep
	}
	a.With = w.estimate(m, a.Size, disk)
	return a, true
}

// estimate is a full tape with a spool of a size. A disk that takes turns is filled while the tape
// waits, and then emptied, so the tape runs for the size of the spool, and both times add up.
func (w Way) estimate(m Model, size, disk int64) Estimate {
	if !w.Turns {
		return m.Through(size, disk)
	}
	drive := min(disk, m.Fastest)
	e := Estimate{Stops: int(math.Ceil(float64(m.Capacity)/float64(size))) - 1}
	e.Time = m.at(m.Source) + time.Duration(float64(m.Capacity)/float64(drive)*float64(time.Second)).Round(time.Second)
	return e
}
