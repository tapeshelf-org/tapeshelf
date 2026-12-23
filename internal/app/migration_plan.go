package app

import (
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// MigrationState is everything on which a plan depends besides the choices.
type MigrationState struct {
	Drives      []drives.Drive
	Tapes       []library.Tape // that were ever formatted
	Collections []collection.Collection
	// Writing is how much of what waits a job writes to an open volume now, and Snapshots when the
	// next one is scheduled. Both are by collection.
	Writing   map[string]int64
	Snapshots map[string]time.Time
	// StartNow are collections whose next volume begins however little waits, on a generation.
	StartNow map[string]tape.Generation
	Applied  *library.GenerationPlan
	Version  string

	Blank   *int // as somebody has counted them, or nil
	Source  int64
	Staging Staging
	// Numbers are free numbers for new tapes. There must be one for each tape and one more.
	Numbers []string
	Files   int64 // in the catalog, of which every tape gets a copy
	// GoneOnTape is how many files of a collection are gone from the NAS while a tape that counts
	// has them, by collection: those that a move keeps. See collection.Collections.GoneOnTape.
	GoneOnTape map[string]int64
	// OnOlder is what comes along with a tape in a move because only older copies have it, in bytes by
	// its number. See library.Library.OnOlder.
	OnOlder map[string]int64
}

// PlanMigration says what another generation of tapes changes. It is a function of what it gets, and
// it needs no such drive. The capacities are those that the plans of the collections use, so that a
// tape of 6 TB has room for 5.7.
func PlanMigration(s MigrationState, r MigrationRequest) MigrationPlan {
	m := migrator{MigrationState: s}
	p := &m.plan
	oldest, tapes := oldestInUse(s.Tapes, s.Drives)
	for _, g := range tape.Generations {
		// Without a tape, a plan for the only drive that is left has been applied, and can be changed.
		if g > oldest || !tapes && s.Applied != nil && g == s.Applied.Generation && g == oldest {
			p.Generations = append(p.Generations, g)
		}
	}
	p.Version = s.Version
	if len(p.Generations) == 0 {
		return *p
	}
	p.Suggested = m.likeliest(oldest)
	if !slices.Contains(p.Generations, r.Generation) {
		r.Generation = p.Suggested
	}
	p.Request, m.to = r, r.Generation
	m.before = collection.TapesFor(s.Drives).New
	m.findDrives()
	if s.Applied != nil && s.Applied.Generation == m.to {
		p.AppliedAt = &s.Applied.AppliedAt
	}
	p.PerTape = plan.Capacity(m.to)
	m.room = (&plan.Input{Capacity: p.PerTape, CatalogFiles: s.Files}).Room()
	p.Direct = m.keepsOld()
	p.Request.Staged = r.Staged || !p.Direct
	m.lookAtTapes()
	p.Source, p.Staging = s.Source, s.Staging
	p.ThroughStaging = p.Source > 0 && p.Source < m.to.Slowest()

	p.NextBarcode = library.BarcodeOf(s.Numbers[0], m.to)
	p.Moves = m.moves()
	before, after := 0, 0
	for _, move := range p.Moves {
		if move.Usual {
			before, after = before+len(move.Old), after+len(move.New)
		}
		for _, t := range move.Old {
			p.Staging.Needed = max(p.Staging.Needed, t.Usage.Used())
		}
	}
	p.CanMerge = after < before && (p.Direct || p.Reads())
	if !p.CanMerge {
		p.Request.OldTapes = KeepOldTapes
	}
	chosen := p.Request.OldTapes
	p.Request.OldTapes = MergeTapes
	p.IfMerged = m.count(m.collections())
	p.Request.OldTapes = chosen
	p.Collections = m.collections()
	if buy := m.count(p.Collections); !p.CanMerge {
		p.IfMerged = buy
	}
	p.Request.Choices = map[string]MigrationChoice{}
	for _, c := range p.Collections {
		if len(c.Options) > 0 {
			p.Request.Choices[c.Collection] = c.Choice
		}
	}
	return *p
}

type migrator struct {
	MigrationState
	plan       MigrationPlan
	to, before tape.Generation // of the new drive, and of the new tapes until now, or 0
	room       int64           // of a new tape for content
	old        []drives.Drive  // that get jobs, and are older
}

// oldestInUse is the generation from which somebody moves to another one: that of the oldest tapes that
// count, or without any, of the oldest drive that gets jobs. If no drive does, it is the newest.
func oldestInUse(tapes []library.Tape, all []drives.Drive) (g tape.Generation, fromTape bool) {
	for _, t := range tapes {
		if t.Condition == library.OK && !library.IsPart(tapes, t) && (g == 0 || t.Generation < g) {
			g, fromTape = t.Generation, true
		}
	}
	if g > 0 {
		return g, fromTape
	}
	for _, d := range drives.ChosenOf(all) {
		if g == 0 || d.Generation < g {
			g = d.Generation
		}
	}
	if g > 0 {
		return g, false
	}
	for _, d := range all {
		g = max(g, d.Generation)
	}
	return g, false
}

// likeliest is the generation of a new drive, or of the newest one, or the newest that
// reads the tapes.
func (m *migrator) likeliest(oldest tape.Generation) (g tape.Generation) {
	possible := m.plan.Generations
	for _, d := range m.Drives {
		if d.State == drives.StateGone || !slices.Contains(possible, d.Generation) {
			continue
		}
		if d.State == drives.StateNew && !d.Replaced() {
			return d.Generation
		}
		g = max(g, d.Generation)
	}
	if g > 0 {
		return g
	}
	for _, one := range possible {
		if one.Reads(oldest) || g == 0 {
			g = one
		}
	}
	return g
}

func (m *migrator) findDrives() {
	p := &m.plan
	for i, d := range m.Drives {
		if d.State != drives.StateGone && slices.Contains(p.Generations, d.Generation) {
			p.Connected = append(p.Connected, d.Generation)
		}
		switch {
		case d.Generation == m.to && d.State != drives.StateGone && (p.Drive == nil || !p.Drive.Chosen() && d.Chosen()):
			p.Drive = &m.Drives[i]
		case d.Generation < m.to && d.Chosen():
			m.old = append(m.old, d)
			if p.OldDrive == nil || d.Generation > p.OldDrive.Generation {
				p.OldDrive = &m.Drives[i]
			}
		}
	}
}

// keepsOld says whether an old drive goes on.
func (m *migrator) keepsOld() bool { return len(m.old) > 0 && !m.plan.Request.Replace }

// oldCan says whether an old drive goes on and can do something with a tape of a generation.
func (m *migrator) oldCan(can func(d drives.Drive) bool) bool {
	return m.keepsOld() && slices.ContainsFunc(m.old, can)
}

// adds says whether a drive can still add to a tape of a generation. An old drive that has all jobs
// only finishes volumes from now on, and any other role stays; see drives.Registry.Add.
func (m *migrator) adds(g tape.Generation) bool {
	return m.to.Writes(g) || m.oldCan(func(d drives.Drive) bool { return d.Role.Allows(drives.OpenVolumes) && d.Generation.Writes(g) })
}

// closes says whether open tapes of a generation to which no drive adds are closed. That only happens
// when the new drive takes over and can read them; see library.Tx.TakeOver.
func (m *migrator) closes(g tape.Generation) bool { return !m.keepsOld() && m.to.Reads(g) }

// reads says whether a drive can still read a tape of a generation.
func (m *migrator) reads(g tape.Generation) bool {
	return m.to.Reads(g) || m.oldCan(func(d drives.Drive) bool { return d.Generation.Reads(g) })
}

// oldCopies says whether an old drive makes the copies of a volume on a tape of a generation. Such a
// copy stays on the old generation. Only a drive that finishes volumes comes before the new one; see
// relay.Base.ChooseDrive.
func (m *migrator) oldCopies(g tape.Generation) bool {
	added := m.plan.Drive == nil || !m.plan.Drive.Chosen()
	return m.oldCan(func(d drives.Drive) bool {
		return (d.Role == drives.RoleFinishVolumes || added && d.Role == drives.RoleAll) && d.Generation.Reads(g)
	})
}

func (m *migrator) lookAtTapes() {
	p := &m.plan
	for _, g := range tape.Generations {
		old := OldGeneration{Generation: g, Reads: m.to.Reads(g), Writes: m.to.Writes(g)}
		for _, t := range m.Tapes {
			if t.Generation != g || t.Condition != library.OK || g >= m.to {
				continue
			}
			if !old.Reads {
				p.OnlyOldDrive = append(p.OnlyOldDrive, t.ID)
			}
			if !library.IsPart(m.Tapes, t) { // what is on an older copy is on another tape, or comes along with that one
				old.Tapes++
			}
		}
		if old.Tapes > 0 {
			p.Old = append(p.Old, old)
		}
	}
}

// moves designs the new tapes as the job does; see library.Merge. What waits comes last, after the
// replacement, and is not copied.
func (m *migrator) moves() (all []Move) {
	capacity := m.plan.PerTape
	_, speed := m.to.Native()
	made := 0
	for _, c := range m.Collections {
		move := Move{Collection: c.ID, Gone: m.GoneOnTape[c.ID], Usual: c.Kind != collection.Snapshot}
		for _, one := range library.Merge(library.Sources(m.Tapes, c.ID, m.to), c.LabelName, m.room, m.OnOlder) {
			to := NewTape{Name: one.Name, Capacity: capacity}
			for _, t := range one.Tapes {
				bytes := t.Usage.Used() + m.OnOlder[t.ID]
				move.Old, move.Copy = append(move.Old, t), move.Copy+takes(bytes, t.Generation)
				move.Unlisted = append(move.Unlisted, library.UnlistedAt(m.Tapes, t)...)
				to.Parts = append(to.Parts, TapePart{Tape: t.ID, Volume: t.Volume, Bytes: bytes})
			}
			move.New = append(move.New, to)
		}
		// The job refuses to move snapshots: the next one begins a chain of its own anyway.
		move.Usual = move.Usual && len(move.Old) > 0
		move.Chosen = move.Usual
		if chosen := m.plan.Request.Move; chosen != nil {
			move.Chosen = move.Usual && slices.Contains(chosen, c.ID)
		}
		// The next snapshot begins a chain of its own.
		waiting := waitingIn(c)
		if last := len(move.New) - 1; last >= 0 && c.Kind != collection.Snapshot && waiting > 0 && move.New[last].Bytes()+waiting <= m.room {
			move.Added = waiting
			move.New[last].Parts = append(move.New[last].Parts, TapePart{Bytes: waiting})
		}
		// Only what is copied gets a number.
		for i := range move.New {
			if move.Chosen && made < len(m.Numbers) {
				move.New[i].ID, move.New[i].Barcode = m.Numbers[made], library.BarcodeOf(m.Numbers[made], m.to)
				made++
			}
		}
		move.Check = atSpeed(move.Bytes(), speed)
		if m.plan.Request.Staged {
			move.Copy += move.Check // written after it was read
		}
		all = append(all, move)
	}
	return all
}

// takes is how long a tape of a generation is read. A newer drive reads it no faster.
func takes(bytes int64, g tape.Generation) time.Duration {
	_, speed := g.Native()
	return atSpeed(bytes, speed)
}

// waitingIn is what waits in a collection and is going to be written.
func waitingIn(c collection.Collection) int64 {
	if c.State != collection.Active {
		return 0
	}
	return c.Statistics.WaitingBytes
}

func (m *migrator) collections() (all []MigratingCollection) {
	for _, c := range m.Collections {
		all = append(all, m.collection(c))
	}
	return all
}

// collection says what changes for a collection.
func (m *migrator) collection(c collection.Collection) MigratingCollection {
	one := MigratingCollection{Collection: c.ID, Waiting: max(waitingIn(c)-m.Writing[c.ID], 0), Next: 1}
	if at, ok := m.Snapshots[c.ID]; ok {
		one.Snapshot = &at
	}
	for _, t := range m.Tapes {
		if t.Collection != c.ID || t.Copy != 1 {
			continue
		}
		one.Next = max(one.Next, t.Volume+1)
		switch {
		case t.Condition != library.OK:
		case t.Full:
			one.Full++
		case one.Open == nil || t.Volume > one.Open.Volume:
			one.Open, one.Free = &t, max(t.Usage.Free-m.Writing[c.ID], 0)
		}
	}
	if c.Settings.Archive != nil {
		one.StartAt = c.Settings.Archive.StartVolumeAt
	}
	snapshot := c.Kind == collection.Snapshot
	applied := m.plan.AppliedAt != nil
	// Nothing has to be decided about a volume on one of the new tapes.
	old := one.Open != nil && one.Open.Generation < m.to
	stays := old && m.adds(one.Open.Generation)
	switch {
	case m.plan.Merged(c.ID) != nil:
	case old && snapshot:
		one.Choice = NewChain
		if stays {
			one.Options = []MigrationChoice{NewChain, KeepChain}
			if applied && !one.Open.Leaving {
				one.Choice = KeepChain
			}
		}
	case old:
		one.Choice = CloseOpen
		if stays {
			one.Options = []MigrationChoice{FinishOpen, CloseOpen}
			if !one.Open.Leaving {
				one.Choice = FinishOpen
			}
		}
	case !snapshot && one.Open == nil && one.Waiting > 0 && one.Waiting < one.StartAt:
		one.Choice, one.Options = StartAtAmount, []MigrationChoice{StartAtAmount, StartNow}
		if m.StartNow[c.ID] == m.to {
			one.Choice = StartNow
		}
	}
	one.Stuck = old && !stays && !m.closes(one.Open.Generation)
	one.Suggested = one.Choice
	if wanted := m.plan.Request.Choices[c.ID]; slices.Contains(one.Options, wanted) {
		one.Choice = wanted
	}
	m.begins(c, &one)
	return one
}

// begins counts the new tapes for new volumes. That is by the size alone, so an item that does not fit
// into what is left of a tape can make it one more.
func (m *migrator) begins(c collection.Collection, one *MigratingCollection) {
	if c.State != collection.Active || m.plan.Merged(c.ID) != nil {
		return
	}
	if c.Kind == collection.Snapshot {
		// Each copy is a chain of its own. One that has room for the next snapshot goes on.
		for n := 1; n <= max(c.Copies, 1); n++ {
			goesOn := slices.ContainsFunc(m.Tapes, func(t library.Tape) bool {
				return t.Collection == c.ID && t.Copy == n && t.CanGetMore() && one.Waiting <= t.Usage.Free &&
					(t.Generation >= m.to || one.Choice == KeepChain && m.adds(t.Generation))
			})
			switch {
			case goesOn:
			case n == 1:
				one.Begins = 1
			default:
				one.Copies++
			}
		}
		if one.Open == nil && one.Full == 0 && c.Statistics.Bytes == 0 {
			one.Begins, one.Copies = 0, 0 // there is nothing to take a snapshot of
		}
		return
	}
	waiting := one.Waiting
	if one.Open != nil && one.Choice != CloseOpen {
		waiting = max(waiting-one.Free, 0)
	}
	// Somebody can have asked for a job with less than enough.
	if waiting > 0 && m.room > 0 && (waiting >= one.StartAt || one.Choice == StartNow || len(promisedVolumes(c)) > 0) {
		one.Begins = int((waiting + m.room - 1) / m.room)
	}
	one.Copies = max(one.Begins-1, 0) * max(c.Copies-1, 0) // the last one is not full yet
}

// promisedVolumes returns the volumes that jobs in the queue are going to begin.
func promisedVolumes(c collection.Collection) (all []library.Volume) {
	for _, v := range c.Volumes {
		if v.State == library.VolumePlanned && slices.ContainsFunc(v.Copies, func(one library.Copy) bool { return one.State == library.CopyQueued }) {
			all = append(all, v)
		}
	}
	return all
}

// count adds up the tapes and stores them in the plan. It returns how many to buy.
func (m *migrator) count(all []MigratingCollection) int {
	p := &m.plan
	needed, old, uncopied := 0, 0, 0
	freed, later := 0, 0 // tapes of the queue that go on the new ones, and copies of what is still open
	for i, one := range all {
		c := m.Collections[i]
		merged := p.Merged(c.ID)
		if merged != nil {
			needed += len(merged.New)
		}
		needed += one.Begins + one.Copies
		freed += len(promisedVolumes(c))
		if c.Kind == collection.Snapshot || c.State != collection.Active {
			continue
		}
		for _, v := range c.Volumes {
			missing, queued := m.copiesOf(c, v)
			if missing+queued == 0 && v.State == library.VolumeOpen && m.oldCopies(v.Generation) {
				later += max(c.Copies-1, 0)
			}
			switch {
			case merged != nil: // the old tapes are there for a second copy
			case m.oldCopies(v.Generation):
				old += missing + queued
				continue
			case !m.reads(v.Generation):
				uncopied += missing + queued
			default:
				needed += missing + queued
			}
			freed += queued
		}
	}
	p.Needed, p.OldNeeded, p.Uncopied = needed, old, uncopied
	p.Blank, p.BlankOf, p.NotCounted = orZero(m.Blank), m.before, m.Blank == nil
	p.Freed, p.Useless, p.BuyOld = 0, 0, 0
	p.Buy = needed
	switch {
	case m.before >= m.to: // the blank tapes are those of the new generation already
		p.Buy = TapesToBuy(needed, p.Blank, 0)
		p.BuyOld = old
	case m.to.Writes(m.before):
		p.BuyOld = TapesToBuy(old, p.Blank, 0)
	default:
		p.Freed, p.Useless, p.BuyOld = min(p.Blank, freed), max(p.Blank-old-later, 0), TapesToBuy(old, p.Blank, 0)
	}
	if p.NotCounted {
		p.BuyOld = old
	}
	return p.Buy
}

// copiesOf returns how many second and third copies of a volume nobody makes yet, and how many wait in
// the queue. A volume that is closed with the plan needs them then.
func (m *migrator) copiesOf(c collection.Collection, v library.Volume) (missing, queued int) {
	if v.State == library.VolumePlanned {
		return 0, 0
	}
	if v.State == library.VolumeOpen && v.Generation < m.to && !m.adds(v.Generation) && m.closes(v.Generation) {
		v.State = library.VolumeClosed
	}
	for _, one := range v.Copies {
		if one.Number > 1 && one.State == library.CopyQueued {
			queued++
		}
	}
	return len(v.MissingCopies()), queued
}
