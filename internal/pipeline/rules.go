package pipeline

import "time"

// What is here are the rules for a buffer on a disk between slow files and the tape: when the tape
// starts, when the disk cannot be written and read at the same time, and when the tape has stopped.
// Two buffers have them. The one of pour.go is gone with its call. The one of internal/tape/spool
// belongs to a drive, keeps its files until an index of the tape has them, and survives the process.

// MostSpooled is how many files may wait in a buffer. See mostFiles.
const MostSpooled = mostFiles

// InTime says whether the rest of all files will come faster than the tape can take that and what
// waits already. Then the tape can start, and it would be a waste of time to fill the buffer.
// collected came in the time took, with all gaps, and that is the only hint at what is to come.
// fastest is the speed of the drive, or 0 if it is not known. A wrong guess costs a stop of the
// tape, so do not ask again and again after one.
func InTime(waiting, left, collected int64, took time.Duration, fastest int64) bool {
	if fastest == 0 || took < time.Minute {
		return false
	}
	return float64(left) <= mayBeLeft(waiting+left, collected, took, fastest)
}

// mayBeLeft is how much of all that the tape still has to get may be missing when it starts. That
// does not change while files arrive at the same speed.
func mayBeLeft(all, collected int64, took time.Duration, fastest int64) float64 {
	return float64(all) * float64(collected) / took.Seconds() / (safety * float64(fastest))
}

// Filling is such a buffer while files are collected in it and the tape waits.
type Filling struct {
	// Waiting is what the tape gets from it, Room how much of that it takes in all, and Left what is
	// still to come, or below 0 if nobody knows that.
	Waiting, Room, Left int64
	// Files wait, and with MostFiles the buffer is full too.
	Files, MostFiles int
	// Guess means that InTime can still let the tape start, with the numbers that it gets. Late is how
	// much of Waiting does not count for it.
	Guess              bool
	Late               int64
	Collected, Fastest int64
	Took               time.Duration
}

// StartsAt says how much waits in the buffer when the tape starts, if files go on to arrive as fast as
// they do. It has the rules by which it does start: the buffer is full, everything is there, or the rest
// comes in time. It is 0 as long as nobody can say, which is so in the first minute, because InTime
// has nothing to judge the source by.
func (f Filling) StartsAt() int64 {
	guess := f.Guess && f.Fastest > 0 && f.Left > 0
	if f.Left < 0 || guess && f.Took < time.Minute {
		return 0
	}
	more := min(f.Left, max(0, f.Room-f.Waiting))
	if f.Files > 0 && f.MostFiles > 0 {
		// The files to come may be larger or smaller, so this is only as good as the average.
		more = min(more, int64(float64(f.Waiting)/float64(f.Files)*float64(max(0, f.MostFiles-f.Files))))
	}
	if guess {
		enough := mayBeLeft(max(0, f.Waiting-f.Late)+f.Left, f.Collected, f.Took, f.Fastest)
		more = min(more, max(0, f.Left-int64(enough)))
	}
	return f.Waiting + more
}

// SpoolDisks remembers how fast the disks of such buffers are read for the tape: alone, and while
// files arrive on them.
type SpoolDisks struct{ alone, both *rates }

func NewSpoolDisks() SpoolDisks {
	return SpoolDisks{alone: newRates(enoughDisk), both: newRates(enoughBoth)}
}

// Read is told each read from the disk, which is any number but 0. alone says that nothing was
// written meanwhile. needs is what the drive needs at least, in bytes per second.
//
// The result says whether the disk is too slow to do both at once. From then on, filling and
// emptying should take turns.
func (d SpoolDisks) Read(disk uint64, n int, took time.Duration, alone bool, needs int64) (turns bool) {
	if alone {
		d.alone.add(disk, n, took)
		return false
	}
	d.both.add(disk, n, took)
	return d.Turns(disk, needs)
}

// Turns is what Read has said last, or false if that was long ago.
func (d SpoolDisks) Turns(disk uint64, needs int64) bool { return d.both.below(disk, needs) }

// Speeds returns both speeds in bytes per second, or 0 for one that is not known.
func (d SpoolDisks) Speeds(disk uint64) (alone, both int64) {
	return d.alone.speed(disk), d.both.speed(disk)
}

// Supply follows how much the tape gets while whoever writes it waits for data. It sees a stop that no
// single wait shows: a source that always gives a little less than the drive needs empties the
// memory of the drive, the tape stops until that is full again, and so on.
type Supply struct {
	slowest float64 // what the drive writes at least, in bytes per second, or 0 if unknown
	memory  float64 // of the drive, in bytes
	missing float64 // how far its memory is from being full
	filling float64 // what it still needs until the tape starts again, or 0 while it moves
}

// NewSupply is for a drive that writes at least slowest bytes per second and holds memory bytes
// itself. Without both, no such stop is seen.
func NewSupply(slowest, memory int64) Supply {
	return Supply{slowest: float64(slowest), memory: float64(memory)}
}

// Full begins again with a drive whose memory is full, as after a sync or a full buffer.
func (s *Supply) Full() { s.missing, s.filling = 0, 0 }

// Waited is told each wait for data that was too short to count by itself. It says whether the
// tape has stopped now, and whether it stood still during the wait.
func (s *Supply) Waited(d time.Duration) (stopped, still bool) {
	if s.slowest == 0 || s.memory == 0 {
		return false, false
	}
	if s.filling > 0 {
		return false, true
	}
	if s.missing += d.Seconds() * s.slowest; s.missing < s.memory {
		return false, false
	}
	s.missing, s.filling = 0, s.memory
	return true, false
}

// Got is told each write to the tape and how long it took. The drive empties its memory
// meanwhile, too. A write that takes longer than the drive needs at its lowest speed has waited
// for room in that memory, so nothing was missing then.
func (s *Supply) Got(n int, took time.Duration) {
	if s.filling > 0 {
		s.filling = max(0, s.filling-float64(n))
		return
	}
	s.missing = max(0, s.missing-max(0, float64(n)-took.Seconds()*s.slowest))
}
