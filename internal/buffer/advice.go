package buffer

import (
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The limits are shares of a tape, because the same number of stops wears a short tape and a
// long one alike, and no number of bytes is right for every generation.
const (
	// MostStops is how often the tape may stop on its way from the beginning to the end until
	// that is too often. A buffer of FirstSize gives 14 stops with LTO-5.
	MostStops = 100
	// fewestStops are necessary whatever was written, and leastShare is the part of a tape that
	// a job must have written from a source to say anything: 50 GB with LTO-5, 600 with LTO-9.
	fewestStops = 10
	leastShare  = 30
	// worthIt is how many times fewer stops a buffer has to bring.
	worthIt = 2
	// LookBack is how old a record can be that still counts.
	LookBack = 180 * 24 * time.Hour
	// NewsFor is how long it is worth telling that a buffer works.
	NewsFor = 3 * 24 * time.Hour
)

// State is what is known about the way from a source to the tape.
type State string

const (
	// Unknown means that no job has written enough from the source, and that its speed was not
	// measured.
	Unknown State = "unknown"
	// Steady means that the source keeps the tape running.
	Steady State = "steady"
	// Buffered means that its files go through the staging folder, and that this works, as far as
	// is known.
	Buffered State = "buffered"
	// Stops means that the tape has stopped too often in the last job.
	Stops State = "stops"
	// Expected means that no job has written from the source yet, but that it is slower than the
	// drive and the staging folder cannot be used. The tape would stop too often.
	Expected State = "expected"
)

// Reason is why the tape stops too often, or would.
type Reason string

const (
	NoFolder Reason = "no_folder" // the staging folder does not exist
	Unusable Reason = "unusable"  // nothing can be written there
	// TooSmall means that the folder has no room for the files, or that so little fits, or was
	// allowed, that the tape has to wait for it all the time.
	TooSmall Reason = "too_small"
	SameDisk Reason = "same_disk" // the folder and the source are on one disk
	SlowDisk Reason = "slow_disk" // the disk of the folder is slower than the drive needs
	// SwitchedOff means that the setting stage_below_mb_s lets the files go to the tape directly.
	SwitchedOff Reason = "switched_off"
	// Gaps means that the source is fast enough on average, but stops giving data now and then.
	Gaps Reason = "gaps"
	// FoundLate means that a file was on the tape already when the speed of its source was known.
	FoundLate Reason = "found_late"
)

// Remedy is something that the user can do. The order is the one in which to do them.
type Remedy string

const (
	MountFolder  Remedy = "mount_folder"  // mount a folder of another disk at the path
	RepairFolder Remedy = "repair_folder" // tapeshelf must be able to write to it
	OtherDisk    Remedy = "other_disk"    // put the folder on another disk
	MakeRoom     Remedy = "make_room"     // free Proposal.Room there, or take another disk
	RaiseSize    Remedy = "raise_size"    // set writing.staging_gb to Proposal.Size
	StageBelow   Remedy = "stage_below"   // set writing.stage_below_mb_s to -1
	StageSource  Remedy = "stage_source"  // add the source to writing.stage_always
)

// Source is the advice for one source.
type Source struct {
	Path string
	// Speed is how fast it can be read, as far as is known, in bytes per second.
	Speed  int64
	State  State
	Reason Reason // for Stops and Expected
	// Remedies are what is still to do. If there are none although the State is Stops, the user
	// has done everything, and the next job shows whether it helps.
	Remedies []Remedy
	// Proposal is for Stops and Expected, also if it is not Worth it.
	Proposal *Proposal
	// Ask means that the user should be asked: there is something to do, it is worth it, and the
	// user has not said no.
	Ask   bool
	Given Given
	// Last is what the last job has counted that has written enough, or nil. Before is the last one
	// in which the tape stopped too often, if Last is better, which began with the job of BetterAt.
	Last, Before *Record
	BetterAt     time.Time
}

// News returns the sources that are worth a word without being asked: the tape has stopped, and
// there is something to do, or it does not stop any more. One that would only stop the tape can
// wait until somebody writes from it.
func News(all []Source, now time.Time) []Source {
	return slices.DeleteFunc(slices.Clone(all), func(s Source) bool {
		return !(s.Ask && s.State == Stops) && !s.Improved(now)
	})
}

// NeedsBuffer says whether nothing is a buffer for the source yet. Otherwise there is one that
// has to change, such as its disk.
func (s *Source) NeedsBuffer() bool {
	return len(s.Remedies) > 0 && slices.Contains([]Remedy{MountFolder, StageBelow, StageSource}, s.Remedies[0])
}

// Improved says whether it is news that the tape does not stop any more.
func (s *Source) Improved(now time.Time) bool {
	return s.Before != nil && now.Sub(s.BetterAt) < NewsFor
}

// Proposal is a buffer for a source.
type Proposal struct {
	Tape Tape
	// Size is that of the buffer, and Room how much the disk must have free for it.
	Size, Room int64
	// DiskSpeed is how fast the disk must be read at least.
	DiskSpeed int64
	// Without and With are for a full tape. Measured means that Without has the stops of the last
	// job, and not those of the Model.
	Without, With Estimate
	Measured      bool
	// Worth says whether the buffer changes enough.
	Worth bool
}

// Now is what is so at the moment.
type Now struct {
	At time.Time
	// Folder is the staging folder.
	Folder storage.OwnFolder
	Mounts []storage.Mount
	// Generation is that of the drive that gets the jobs, or 0 without one.
	Generation tape.Generation
	// The settings: the size of the buffer, below which speed a source goes through it, and
	// which do always.
	Size, StageBelow int64
	Always           []string
	Answers          map[string]Given
}

// Advise returns the advice for every mount and for every other source in the records, which
// are the newest first. A mount with nothing known about it is in the list as well.
func Advise(records []Record, now Now) []Source {
	bySource := map[string][]Record{}
	for _, r := range records {
		// What another drive has needed says nothing about this one.
		if r.saysEnough() && (now.Generation == 0 || now.Generation.Writes(r.Tape.Generation)) {
			bySource[r.Source] = append(bySource[r.Source], r)
		}
	}
	var list []Source
	for _, m := range now.Mounts {
		list = append(list, now.advise(m.Path, &m, bySource[m.Path]))
		delete(bySource, m.Path)
	}
	for source, known := range bySource { // one that is not mounted now, or the staging folder
		list = append(list, now.advise(source, nil, known))
	}
	slices.SortFunc(list, func(a, b Source) int { return strings.Compare(a.Path, b.Path) })
	return list
}

// Needed says whether a job has written so much from a source that did not keep the tape running,
// with or without a buffer, that a buffer matters.
func Needed(records []Record) bool {
	return slices.ContainsFunc(records, func(r Record) bool { return r.saysEnough() && (r.many(r.Stops+r.Refills) || r.Staged > 0) })
}

func (r *Record) saysEnough() bool {
	return r.Tape.Capacity > 0 && r.Bytes >= r.Tape.Capacity/leastShare
}

// many says whether something has happened so often that it matters.
func (r *Record) many(n int) bool { return n >= fewestStops && r.forTape(n) > MostStops }

// ForTape returns how often the tape would stop on its way from the beginning to the end, with the
// stops that are meant.
func (r *Record) ForTape() int { return r.forTape(r.Stops + r.Refills) }

// forTape returns how often something would happen on a full tape that has happened n times.
func (r *Record) forTape(n int) int {
	return int(float64(n) * float64(r.Tape.Capacity) / float64(max(r.Bytes, 1)))
}

func (now Now) advise(source string, m *storage.Mount, known []Record) Source {
	s := Source{Path: source, State: Unknown, Given: now.Answers[source]}
	if m != nil {
		s.Speed = m.Speed.BytesPerSecond
	}
	if len(known) > 0 {
		now.judge(&s, known)
	} else if s.Speed > 0 && now.Generation != 0 {
		now.expect(&s, m)
	}
	if s.State != Stops && s.State != Expected {
		return s
	}
	s.Proposal = now.propose(&s)
	s.Remedies = now.remedies(&s, m)
	refused := s.Given.Answer == Never || s.Given.Answer == NotNow && now.At.Sub(s.Given.At) < NotNowFor
	s.Ask = len(s.Remedies) > 0 && s.Proposal.Worth && !refused
	return s
}

// judge says what the last job has shown.
func (now Now) judge(s *Source, known []Record) {
	s.Last = &known[0]
	if speed := s.Last.Speed(); speed > 0 {
		s.Speed = speed
	}
	if s.Reason = s.Last.reason(now); s.Reason != "" {
		s.State = Stops
		return
	}
	s.State = Steady
	if 2*s.Last.Staged > s.Last.Bytes {
		s.State = Buffered
	}
	if i := slices.IndexFunc(known, func(r Record) bool { return r.reason(now) != "" }); i > 0 {
		s.Before, s.BetterAt = &known[i], known[i-1].At
	}
}

// expect says what a source is going to do of which only the speed is known.
func (now Now) expect(s *Source, m *storage.Mount) {
	t := TapeFor(now.Generation)
	through := s.Speed < now.StageBelow || now.always(s.Path)
	fault := now.folderFault(m, t, 0)
	switch {
	case through && fault == "":
		s.State = Buffered
	case ModelOf(t, s.Speed).Direct().Stops <= MostStops:
		s.State = Steady
	case through:
		s.State, s.Reason = Expected, fault
	default:
		s.State, s.Reason = Expected, SwitchedOff
	}
}

// always says whether a source goes through the staging folder whatever its speed is.
func (now Now) always(source string) bool {
	return slices.ContainsFunc(now.Always, func(folder string) bool { return Within(source, folder) })
}

// Within says whether a path is a folder or something in it. Both are clean and absolute.
func Within(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

// reason says why the tape has waited too often in a job, or "" if it did not.
func (r *Record) reason(now Now) Reason {
	direct := r.Bytes - r.Staged
	switch {
	case !r.saysEnough():
		return ""
	case !r.many(r.Stops):
		if r.many(r.Cramped) || r.many(r.Refills) && now.Size < SizeFor(r.Tape) {
			return TooSmall
		}
		return "" // a stop for each buffer of the right size is meant
	case r.Obstacle == pipeline.FoundLate && 2*r.Refused > direct && r.Stops <= MostStops:
		return "" // it happens with the first large file of a job, and not again on the same tape
	case r.Source == now.Folder.Path, r.Staged > 0 && r.DiskSpeed() > 0 && r.DiskSpeed() < r.Tape.Generation.Slowest():
		return SlowDisk
	case 2*r.Refused > direct:
		return reasons[r.Obstacle]
	case r.Staged > direct:
		return SlowDisk // it came from there, and not steadily
	case r.Speed() > 0 && r.Speed() < r.Tape.Generation.Slowest():
		return SwitchedOff
	}
	return Gaps
}

var reasons = map[pipeline.Obstacle]Reason{
	pipeline.NoFolder: NoFolder, pipeline.NoRoom: TooSmall, pipeline.SameDisk: SameDisk, pipeline.SlowDisk: SlowDisk,
	pipeline.Unusable: Unusable, pipeline.FoundLate: FoundLate,
}

// folderFault says why the staging folder cannot be used for a source now, or "".
func (now Now) folderFault(m *storage.Mount, t Tape, largest int64) Reason {
	switch f := now.Folder; {
	case f.State == storage.Missing:
		return NoFolder
	case f.State != storage.Available:
		return Unusable
	case m != nil && m.Disk == f.Disk && f.Disk != "" && m.Kind == storage.Local:
		return SameDisk
	}
	if _, fits := now.size(t, largest); !fits {
		return TooSmall
	}
	return ""
}

// size returns how large the buffer should be, and whether the disk has that room now. If it has
// less, but enough, the buffer is smaller.
func (now Now) size(t Tape, largest int64) (size int64, fits bool) {
	const step = 10e9
	size = SizeFor(t)
	room := now.Folder.FreeBytes - pipeline.StagingReserve
	if now.Folder.State != storage.Available || room >= max(size, largest) {
		return size, now.Folder.State == storage.Available
	}
	if less := room / step * step; less >= largest && less > 0 && t.Capacity/less <= MostStops {
		return less, true
	}
	return size, false
}

// propose makes the proposal for a source that stops the tape.
func (now Now) propose(s *Source) *Proposal {
	p := &Proposal{Tape: TapeFor(now.Generation)}
	var largest int64
	if s.Last != nil {
		p.Tape, largest = s.Last.Tape, s.Last.Largest
	}
	m := ModelOf(p.Tape, s.Speed)
	p.DiskSpeed = m.Slowest
	p.Size, _ = now.size(p.Tape, largest)
	p.Room = RoomFor(p.Size, largest)
	p.Without, p.With = m.Direct(), m.Through(p.Size, 0)
	if r := s.Last; r != nil {
		p.Measured = true
		p.Without.Stops = r.ForTape()
		if r.Took > 0 {
			p.Without.Time = time.Duration(float64(r.Took) * float64(p.Tape.Capacity) / float64(r.Bytes)).Round(time.Second)
			// The source takes as long as before, and the buffer has to be emptied too.
			p.With.Time = p.Without.Time
			if r.Staged < r.Bytes-r.Staged && s.Path != now.Folder.Path {
				p.With.Time += m.at(m.Fastest)
			}
		}
	}
	if s.Path == now.Folder.Path {
		// A job that copies from the folder needs a faster disk, and no buffer in front of it.
		p.Size, p.Room, p.With.Stops = 0, 0, 0
	}
	p.Worth = p.Without.Stops >= worthIt*max(p.With.Stops, 1)
	return p
}

// remedies returns what the user can still do for a source.
func (now Now) remedies(s *Source, m *storage.Mount) (todo []Remedy) {
	var largest int64
	if s.Last != nil {
		largest = s.Last.Largest
	}
	if s.Path == now.Folder.Path {
		if s.Last.Disk == now.Folder.Disk {
			return []Remedy{OtherDisk}
		}
		return nil
	}
	switch fault := now.folderFault(m, s.Proposal.Tape, largest); {
	case fault == NoFolder:
		todo = append(todo, MountFolder)
	case fault == Unusable:
		todo = append(todo, RepairFolder)
	case fault == SameDisk, s.Reason == SlowDisk && s.Last.Disk == now.Folder.Disk:
		todo = append(todo, OtherDisk)
	case fault == TooSmall:
		todo = append(todo, MakeRoom)
	}
	if now.Size < s.Proposal.Size && s.Proposal.Tape.Capacity/max(now.Size, 1) > MostStops {
		todo = append(todo, RaiseSize)
	}
	if now.always(s.Path) {
		return todo
	}
	switch slowest := s.Proposal.Tape.Generation.Slowest(); {
	case s.Reason == Gaps, s.Reason == FoundLate:
		todo = append(todo, StageSource)
	case s.Speed < slowest && now.StageBelow < slowest && s.Speed >= now.StageBelow:
		todo = append(todo, StageBelow)
	}
	return todo
}
