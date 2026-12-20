package pipeline

import (
	"errors"
	"maps"
	"sync"
	"time"
)

// Flow says how the files of one source have reached the tape in calls of Write. All of it
// adds up, so the Flows of several calls can be added to each other.
type Flow struct {
	// Bytes are those of the files that are on the tape. Staged went through the staging folder,
	// and Refused should have, because the source is slow. Obstacle says why it did not.
	Bytes, Staged, Refused int64
	Obstacle               Obstacle
	// Took is how long the tape took for these files, with every wait for them, but without the
	// time before the first file and without the function done.
	Took time.Duration

	// Stops is how often the tape had to stop because there was no data for it: none for longer
	// than a second, or so little for so long that the memory of the drive ran empty. The second
	// kind is calculated from Options.Slowest and Options.DriveMemory, because the drive does not
	// tell. Idle is how long the tape stood still then.
	//
	// What does not count: the time before the first file, the function done and with it every
	// sync, a share that is gone, what comes after the last file, and Refills.
	Stops int
	Idle  time.Duration
	// Refills is how often the tape has waited until the staging folder was filled, once for each
	// time that it was, and Filling is how long that took. Cramped is how often the folder was
	// emptied before StagingLimit was reached, because its disk had no room for the next file.
	Refills, Cramped int
	Filling          time.Duration

	// Read was read from the source, and ReadTime is how long that took. One read counts for a
	// second at most, so a source with gaps is fast, and slow only if it always is. Spooled and
	// SpoolTime are the same for reading from the staging folder.
	Read, Spooled       int64
	ReadTime, SpoolTime time.Duration
}

// Add adds what came later.
func (f *Flow) Add(g Flow) {
	f.Bytes, f.Staged, f.Refused = f.Bytes+g.Bytes, f.Staged+g.Staged, f.Refused+g.Refused
	if g.Obstacle != "" {
		f.Obstacle = g.Obstacle
	}
	f.Took, f.Stops, f.Idle = f.Took+g.Took, f.Stops+g.Stops, f.Idle+g.Idle
	f.Refills, f.Cramped, f.Filling = f.Refills+g.Refills, f.Cramped+g.Cramped, f.Filling+g.Filling
	f.Read, f.ReadTime = f.Read+g.Read, f.ReadTime+g.ReadTime
	f.Spooled, f.SpoolTime = f.Spooled+g.Spooled, f.SpoolTime+g.SpoolTime
}

// Obstacle is why a file from a slow source did not go through the staging folder.
type Obstacle string

const (
	// NoFolder means that the folder does not exist.
	NoFolder Obstacle = "no_folder"
	// NoRoom means that its disk has no room for the file.
	NoRoom Obstacle = "no_room"
	// SameDisk means that the source is on the same disk.
	SameDisk Obstacle = "same_disk"
	// SlowDisk means that its disk is too slow for the drive itself.
	SlowDisk Obstacle = "slow_disk"
	// Unusable means that nothing can be written there, or not read again.
	Unusable Obstacle = "unusable"
)

// obstacle is an Obstacle as the error in Result.NotStaged.
type obstacle struct {
	what Obstacle
	error
}

func (o obstacle) Unwrap() error { return o.error }

func obstacleOf(err error) Obstacle {
	if o, ok := errors.AsType[obstacle](err); ok {
		return o.what
	}
	return Unusable
}

// Meter adds up the Flow of every source, by File.From. The zero value is ready. One Meter can
// be used for several calls of Write, one after the other, and Take can be called at any time.
type Meter struct {
	mu    sync.Mutex
	flows map[string]Flow
}

// Take returns what came together since the last call.
func (m *Meter) Take() map[string]Flow {
	m.mu.Lock()
	defer m.mu.Unlock()
	taken := maps.Clone(m.flows)
	clear(m.flows)
	return taken
}

func (m *Meter) add(from string, f Flow) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.flows == nil {
		m.flows = map[string]Flow{}
	}
	sum := m.flows[from]
	sum.Add(f)
	m.flows[from] = sum
}
