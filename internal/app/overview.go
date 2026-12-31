package app

import (
	"context"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Overview is what the first page says about the library as a whole. What it shows of a
// single collection, job or drive comes from Collections, Jobs and Drives.
//
// It has facts and no sentences, so that the page and a script can each say it in their
// own way.
type Overview struct {
	Totals
	// FirstDay is nil, except from the end of the setup until something counts as on tape for the first time.
	FirstDay *FirstDay
	// Collections is how many there are.
	Collections int
	// CopyPlaces are the names of the places with a second or third copy.
	CopyPlaces []string
	// TapeChanges are the moments when somebody has to insert a tape for a job that
	// waits or is in the queue, the next one first. Scheduled jobs are not among them.
	TapeChanges []TapeChange
	// MissingCopies are those of active collections that no job makes yet.
	MissingCopies []MissingCopy
	// Unfinished are the copies that a job of theirs has begun and that no job goes on with. They do not
	// count either, but need no blank tape, so they are not among MissingCopies.
	Unfinished []MissingCopy
	// ChecksDue are the tapes that have to be read back; see App.ChecksDue.
	ChecksDue []CheckDue
	// Undecided are the folders that belong to no collection and are not left out either.
	Undecided collection.Unassigned
	// Notifies means that somebody gets a message when a job needs a tape.
	Notifies bool
	// Ejects means that a tape comes out by itself when no job needs it any more.
	Ejects bool
	// MakesCopies means that there are jobs that make a copy, so the page leads to them.
	MakesCopies bool
	// NewDrives are those about which the user has not decided, and has not said "Later".
	NewDrives []NewDrive
}

// Totals are the numbers that several screens show.
type Totals struct {
	Volumes, Copies int   // tapes with the first copy of a volume, and with another one
	Begun           int   // tapes on which nothing counts yet, and which are in none of the others
	OnTape          int64 // bytes, every content once
	// NoneLeft means that something was on tape, and that none of the tapes from then counts any more.
	NoneLeft bool
	// Waiting are the bytes that are going on tape, also what a job is writing now, and
	// WaitingIn how many collections have them. Later are those that are not: what is kept
	// for later, and everything in a collection that is stopped or for later.
	Waiting    int64
	WaitingIn  int
	Later      int64
	NewVolumes int // that are in the queue
	// Unscanned is how many collections, without those that are stopped, have a folder that no scan has gone
	// through. Nobody knows what is in it, so Waiting and Later can be more, also if they are 0.
	Unscanned int
	// OneCopy are the volumes with a single tape, and ShouldHaveMore those of them
	// whose collection keeps more copies.
	// A copy that was not read back completely is none; see library.Volume.GoodCopies.
	OneCopy, ShouldHaveMore int
	// OnlyAtHome are the bytes of the volumes that have every copy in one place, and
	// OnlyAtHomeVolumes how many these are.
	OnlyAtHome        int64
	OnlyAtHomeVolumes int
	BlankTapes
}

// BlankTapes says whether there are enough of them.
type BlankTapes struct {
	// Blank are those on the shelf. If nobody has counted them, NotCounted is true. Then
	// Blank and ToBuy are 0, because nobody can say what is missing.
	Blank      int
	NotCounted bool
	// InDrives are the blank tapes that are in a drive. They are there for certain, and can
	// be more than somebody has counted.
	InDrives int
	// Planned is how many the jobs in the queue were promised, ForWaiting how many more it
	// takes to write everything that waits, and ForCopies how many copies are missing that no
	// job makes yet.
	Planned, ForWaiting, ForCopies int
	// ToBuy is how many are missing for all of these, and Spare how many of them are only to
	// have one left over for what is new later.
	ToBuy, Spare int
}

// Needed returns how many tapes are going to be written.
func (b BlankTapes) Needed() int { return b.Planned + b.ForWaiting + b.ForCopies }

// With returns the same if there were some more copies to make.
func (b BlankTapes) With(copies int) BlankTapes {
	b.ForCopies += copies
	b.advise()
	return b
}

// advise fills in what to buy.
func (b *BlankTapes) advise() {
	if b.NotCounted {
		return
	}
	have := max(b.Blank, b.InDrives)
	b.ToBuy = TapesToBuy(b.Needed(), have, spareTapes)
	b.Spare = b.ToBuy - TapesToBuy(b.Needed(), have, 0)
}

// TapeChange is one time that somebody has to go to the drive.
type TapeChange struct {
	Job int64
	Due bool // the job waits for the tape now
	// Asks means that the job waits for an answer about the tape in the drive, and for a blank one
	// only if the user does not want to erase that.
	Asks bool
	// In is an estimate of the time from now on, and 0 if nothing can be said.
	In time.Duration
	// Tape is written. It is a blank one that gets this number if Blank is true.
	// Tape is "" if the job needs a blank one for itself, such as a drive test. Then Name is
	// the title of the job.
	Tape  string
	Blank bool
	// From is the tape that a copy is made from, or "". The job needs it first, or at the same time
	// in another drive if Both is true.
	From string
	Both bool
	Name string // of the volume, such as "PS5 Vol. 2"
	Copy int
	// Trip is the day on which a trip is going to take the tape with it, or nil.
	Trip *time.Time
}

// MissingCopy is a copy that a collection wants and nobody makes.
type MissingCopy struct {
	Name string // of the volume
	Copy int
	From string // a tape with the same volume
}

// NewDrive is a drive that was connected for the first time.
type NewDrive struct {
	drives.Drive
	// Others are the generations of the drives that get jobs.
	Others []tape.Generation
	// Tapes says for each generation of tapes in the library what the drive can do.
	Tapes []DriveUse
	// HasPlan means that MigrationPlan says what changes with the drive. There is none for a drive that
	// is as old as the oldest tapes.
	HasPlan bool
}

// DriveUse is what a drive can do with the tapes of one generation.
type DriveUse struct {
	Generation    tape.Generation
	Reads, Writes bool
}

// HasPlan says whether a drive of a generation is a step to newer tapes, so that MigrationPlan has something to say.
func HasPlan(g tape.Generation, all []drives.Drive, tapes []library.Tape) bool {
	oldest, _ := oldestInUse(tapes, all)
	return g > oldest
}

// NewDrivesOf returns the connected drives about which nobody has decided anything. One that got jobs
// before another one took its place is none of them.
func NewDrivesOf(all []drives.Drive, tapes []library.Tape) (found []NewDrive) {
	for _, d := range all {
		if !d.Undecided() {
			continue
		}
		one := NewDrive{Drive: d, HasPlan: HasPlan(d.Generation, all, tapes)}
		for _, other := range drives.ChosenOf(all) {
			one.Others = append(one.Others, other.Generation)
		}
		for _, g := range tape.Generations {
			if slices.ContainsFunc(tapes, func(t library.Tape) bool { return t.Generation == g && t.Condition == library.OK }) {
				one.Tapes = append(one.Tapes, DriveUse{Generation: g, Reads: d.Generation.Reads(g), Writes: d.Generation.Writes(g)})
			}
		}
		found = append(found, one)
	}
	return found
}

func (a *App) newDrives(ctx context.Context) ([]NewDrive, error) {
	all := a.drives.List()
	if len(NewDrivesOf(all, nil)) == 0 {
		return nil, nil
	}
	tapes, err := a.library.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	return NewDrivesOf(all, tapes), nil
}

// Overview returns the facts of the first page. Each number comes from the domain that has it,
// so it is the same on every other page.
//
// The page asks every second while a job runs. So nothing here reads the files or the items,
// except to make a plan that is kept until something changes. See
// collection.Collections.TapesForWaiting.
func (a *App) Overview(ctx context.Context) (Overview, error) {
	all, err := a.collections.List(ctx)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Collections: len(all), Totals: totalsOf(all), MakesCopies: a.copies != nil}
	if o.OnTape == 0 && !anyComplete(all) {
		if o.NoneLeft, err = a.library.HadTapes(ctx); err != nil {
			return Overview{}, err
		}
	}
	chains, err := a.ChainsNotQueued(ctx)
	if err != nil {
		return Overview{}, err
	}
	o.MissingCopies = append(missingCopies(all), newChains(chains, all)...)
	o.Unfinished = unfinishedCopies(all)
	if o.BlankTapes, err = a.blankTapes(ctx, len(o.MissingCopies)); err != nil {
		return Overview{}, err
	}

	exposure, err := a.library.Exposure(ctx)
	if err != nil {
		return Overview{}, err
	}
	o.OnlyAtHome, o.OnlyAtHomeVolumes = exposure.Bytes, exposure.Volumes
	places, err := a.library.Places(ctx)
	if err != nil {
		return Overview{}, err
	}
	o.CopyPlaces = copyPlaces(all, places)
	if o.Undecided, err = a.collections.Unassigned(ctx); err != nil {
		return Overview{}, err
	}
	if o.ChecksDue, err = a.ChecksDue(ctx); err != nil {
		return Overview{}, err
	}
	if o.FirstDay, err = a.FirstDay(ctx); err != nil {
		return Overview{}, err
	}
	if o.NewDrives, err = a.newDrives(ctx); err != nil {
		return Overview{}, err
	}
	if o.Notifies, err = a.tellsAboutTapes(ctx); err != nil {
		return Overview{}, err
	}
	if a.settings != nil {
		s, err := a.settings.Get(ctx)
		if err != nil {
			return Overview{}, err
		}
		o.Ejects = s.Drives.EjectAfter() > 0
	}

	trips, err := a.library.Trips(ctx)
	if err != nil {
		return Overview{}, err
	}
	o.TapeChanges, err = a.tapeChanges(ctx, all, trips)
	return o, err
}

// tapeChanges returns when somebody has to insert a tape, as far as the queue goes.
func (a *App) tapeChanges(ctx context.Context, all []collection.Collection, trips []library.Trip) ([]TapeChange, error) {
	q, jobs, err := a.tapeQueue(ctx, all, trips)
	return q.changes(jobs), err
}

// tapeQueue returns the jobs that have not ended, and what knows when they need a tape.
func (a *App) tapeQueue(ctx context.Context, all []collection.Collection, trips []library.Trip) (q tapeQueue, jobs []job.Job, err error) {
	// They are few, so one page has them all.
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return q, nil, err
	}
	connected := a.drives.List()
	q = tapeQueue{volumes: all, drives: drives.ChosenOf(connected), trips: trips}
	q.speeds, err = a.speeds(ctx, connected)
	q.calibration = calibrating(collection.TapesFor(connected).New, 1)
	return q, page.Items, err
}

// TapesReady returns in how much time at the earliest the jobs in the queue are done with their
// tapes, by the numbers of the tapes. Those about which nobody can say anything are missing.
func (a *App) TapesReady(ctx context.Context) (map[string]time.Duration, error) {
	all, err := a.collections.List(ctx)
	if err != nil {
		return nil, err
	}
	q, jobs, err := a.tapeQueue(ctx, all, nil)
	if err != nil {
		return nil, err
	}
	_, done := q.times(jobs)
	ready := map[string]time.Duration{}
	for _, j := range jobs {
		if in, known := done[j.ID]; known {
			for _, tape := range j.Tapes {
				ready[tape] = max(in, ready[tape]) // a tape can be in several jobs
			}
		}
	}
	return ready, nil
}

// missingCopies returns the copies that active collections want and that no job makes yet.
func missingCopies(all []collection.Collection) (missing []MissingCopy) {
	for _, c := range all {
		if c.State != collection.Active {
			continue // no tape is planned for it
		}
		for _, v := range c.Volumes {
			for _, one := range v.MissingCopies() {
				missing = append(missing, MissingCopy{Name: library.VolumeNameOf(c.LabelName, v), Copy: one.Number, From: tapeWith(v)})
			}
		}
	}
	return missing
}

// unfinishedCopies returns those of the copies that active collections want.
func unfinishedCopies(all []collection.Collection) (begun []MissingCopy) {
	for _, c := range all {
		if c.State != collection.Active {
			continue
		}
		for _, v := range c.Volumes {
			for _, one := range v.Unfinished() {
				if one.Number <= c.Copies {
					begun = append(begun, MissingCopy{Name: library.VolumeNameOf(c.LabelName, v), Copy: one.Number, From: tapeWith(v)})
				}
			}
		}
	}
	return begun
}

// blankTapes says whether there are enough for everything that waits and for some copies that no
// job makes yet.
func (a *App) blankTapes(ctx context.Context, forCopies int) (b BlankTapes, err error) {
	tapes := collection.TapesFor(a.drives.List())
	var blank library.Blank
	if b.ForWaiting, blank, err = a.collections.TapesForWaiting(ctx, tapes); err != nil {
		return b, err
	}
	b.Blank, b.NotCounted, b.InDrives, b.Planned = orZero(blank.Count), blank.Count == nil, tapes.Blank, blank.Promised
	return b.With(forCopies), nil
}

// totalsOf adds up what the collections know.
func totalsOf(all []collection.Collection) (t Totals) {
	for _, c := range all {
		s := c.Statistics
		t.OnTape += s.OnTapeBytes
		t.Later += s.LaterBytes
		if c.State != collection.Stopped && c.Unscanned() {
			t.Unscanned++
		}
		switch {
		case c.State != collection.Active:
			t.Later += s.WaitingBytes
		case s.WaitingBytes > 0:
			t.Waiting += s.WaitingBytes
			t.WaitingIn++
		}
		for _, v := range c.Volumes {
			good := v.GoodCopies()
			if v.OnlyOlder {
				good = 1 // nobody knows whether two old tapes have the same
			}
			switch {
			case v.State == library.VolumePlanned:
				t.NewVolumes++
				continue
			case v.Empty() != nil:
				t.Begun++
				continue
			case v.State == library.VolumeReplaced || good == 0:
				continue // its files are in another volume, or wait again
			}
			if v.Chains { // every tape has a chain of its own, and some volumes have no copy 1
				for _, one := range v.Copies {
					switch {
					case one.State != library.CopyWritten:
					case one.Number == 1:
						t.Volumes++
					case one.Complete():
						t.Copies++
					}
				}
			} else {
				t.Volumes++
				t.Copies += good - 1
			}
			if good == 1 {
				t.OneCopy++
				// What an old chain has goes to no other tape any more.
				if c.Copies > 1 && !v.Chains {
					t.ShouldHaveMore++
				}
			}
		}
	}
	return t
}

// anyComplete says whether there is a tape with everything that it should have, all of it read back. The bytes on
// tape can be 0 all the same, if the tape has only a part of a large file.
func anyComplete(all []collection.Collection) bool {
	return slices.ContainsFunc(all, func(c collection.Collection) bool {
		return slices.ContainsFunc(c.Volumes, func(v library.Volume) bool { return slices.ContainsFunc(v.Good(), library.Copy.Complete) })
	})
}

// tapeWith returns the tape of the first copy of a volume that counts, or "".
func tapeWith(v library.Volume) string {
	for _, c := range v.Copies {
		if c.State == library.CopyWritten {
			return c.Tape
		}
	}
	return ""
}

// copyPlaces returns the names of the places with a second or third copy.
func copyPlaces(all []collection.Collection, places []library.Place) (names []string) {
	has := map[string]bool{}
	for _, c := range all {
		for _, v := range c.Volumes {
			for _, one := range v.Copies {
				if one.Number > 1 && one.Complete() {
					has[one.Place] = true
				}
			}
			for _, one := range v.Older {
				has[one.Place] = has[one.Place] || !one.Incomplete
			}
		}
	}
	for _, p := range places {
		if has[p.ID] {
			names = append(names, p.Name)
		}
	}
	return names
}

// tapeQueue finds out when somebody has to insert a tape.
type tapeQueue struct {
	volumes []collection.Collection
	drives  []drives.Drive
	trips   []library.Trip
	speeds  speeds
	// calibration is how long it measures a new tape before it writes to it, or 0.
	calibration time.Duration
}

// changes returns the changes for the unfinished jobs, which are in the order of List.
//
// The times are those of one drive that is as fast as it was lately, or else at its best, and
// that gets each tape at once, so they are about the earliest ones. With several drives, nobody knows which one takes a job, and
// with a job that does not go on by itself, nobody knows when the next one begins. Then
// there are no times.
func (q tapeQueue) changes(jobs []job.Job) []TapeChange {
	all, _ := q.times(jobs)
	return all
}

// times also returns when each job is done at the earliest, as far as anybody can say.
func (q tapeQueue) times(jobs []job.Job) (all []TapeChange, done map[int64]time.Duration) {
	done = map[int64]time.Duration{}
	var in time.Duration
	known := q.speeds.best > 0 && len(q.drives) == 1
	begun := false // a job that has begun comes first
	sure := true   // how long every job so far takes is known
	takes := func(j job.Job, left time.Duration) {
		in += left
		if sure = sure && left > 0; sure && known {
			done[j.ID] = in
		}
	}
	for _, j := range jobs {
		c := TapeChange{Job: j.ID}
		switch {
		case j.State == job.Scheduled:
			continue
		case waitsForTape(j) || asksToErase(j):
			c.Due, c.Asks, begun = true, asksToErase(j), true
		case j.State == job.Running:
			left := q.speeds.left(j).Sum()
			known = known && left > 0 && (j.TapeCount < 2 || j.TapeIndex == j.TapeCount) // nobody knows about the next tapes
			takes(j, left)
			begun = true
			continue
		case j.State != job.Queued:
			known, begun = known && !j.HoldsDrive, true
			continue
		}
		q.describe(&c, j)
		if !c.Due && (c.Tape == "" || !begun && q.loaded(c.Tape)) {
			// It needs a tape only for itself, or begins at once with the one that is there.
			takes(j, q.speeds.left(j).Sum())
			begun = true
			continue
		}
		if known {
			c.In = in
		}
		if c.Blank {
			in += q.calibration
		}
		takes(j, q.speeds.left(j).Sum())
		begun = true
		all = append(all, c)
	}
	return all, done
}

// describe says which tape a job needs, and what for.
func (q tapeQueue) describe(c *TapeChange, j job.Job) {
	numbers := j.Tapes
	if j.TapeIndex > 0 {
		// It begins with the tape in the drive if that is one of them.
		numbers = j.PresentTapes()
		if i := slices.IndexFunc(j.TapesLeft(), q.loaded); i >= 0 {
			numbers = j.TapesLeft()[i : i+1]
		}
	}
	if j.Wait != nil {
		c.Blank = j.Wait.Reason == job.ReasonBlankTape || j.Wait.Otherwise == job.ReasonBlankTape
		if j.Wait.Tape != "" {
			numbers = []string{j.Wait.Tape}
		}
	} else if j.Kind == collection.MoveJob && j.StartedAt == nil && len(j.Tapes) > 0 {
		numbers = j.Tapes[:1] // it begins with the first of the old tapes
	}
	c.Name = j.Title
	for _, number := range slices.Backward(numbers) { // a copy has the original first
		for _, of := range q.volumes {
			for _, v := range of.Volumes {
				if i := slices.IndexFunc(v.Older, func(one library.OlderCopy) bool { return one.Tape == number }); i >= 0 && !c.Blank {
					c.Tape, c.Copy, c.Name = number, v.Older[i].Number, v.Older[i].Name
				}
				i := slices.IndexFunc(v.Copies, func(one library.Copy) bool { return one.Tape == number })
				if i < 0 || c.Blank && v.Copies[i].State != library.CopyQueued {
					continue
				}
				c.Tape, c.Copy, c.Name = number, v.Copies[i].Number, library.VolumeNameOf(of.LabelName, v)
				c.Blank = c.Blank || j.StartedAt == nil && v.Copies[i].State == library.CopyQueued
				if j.Kind == copying.Name && j.StartedAt == nil && number != j.Tapes[0] {
					c.From, c.Both = j.Tapes[0], j.Pair != nil
				}
				if j.Wait != nil && j.Wait.Also != nil {
					c.From, c.Both = j.Wait.Also.Tape, true
				}
				c.Trip = tripWith(q.trips, number)
				return
			}
		}
	}
}

// tripWith returns the day of the trip that takes a tape along, or nil.
func tripWith(all []library.Trip, number string) (day *time.Time) {
	for _, t := range all {
		if t.State != library.TripArrived && !t.Date.IsZero() && slices.ContainsFunc(t.Tapes, func(one library.TripTape) bool { return one.Tape == number && one.ArrivedAt == nil }) {
			day = &t.Date
		}
	}
	return day
}

// loaded reports whether a tape is in a drive.
func (q tapeQueue) loaded(number string) bool {
	return slices.ContainsFunc(q.drives, func(d drives.Drive) bool { return d.Loaded != nil && d.Loaded.Tape == number })
}
