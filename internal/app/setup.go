package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/setup"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

// TestedDrive is a drive with the last test that somebody has made of it.
type TestedDrive struct {
	drives.Drive
	// Test may still wait or run. It is nil if there was none.
	Test *job.Job
}

// DriveTests returns all drives that were ever connected, the oldest first, with their
// tests. A test that is older than the last thousand jobs is forgotten.
func (a *App) DriveTests(ctx context.Context) ([]TestedDrive, error) {
	list := a.drives.List()
	if len(list) == 0 {
		return nil, nil
	}
	// What is not finished comes first, and then the newest. There is one test for each
	// drive at a time, so the first one that is found is the last one that was made.
	jobs, err := a.jobs.List(ctx, nil, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	all := make([]TestedDrive, len(list))
	for i, d := range list {
		all[i].Drive = d
		for _, j := range jobs.Items {
			if j.Kind == selftest.Name && j.OnlyDrive == d.Serial {
				all[i].Test = &j
				break
			}
		}
	}
	return all, nil
}

// SetupState is how far the setup is, and what is left to do on the first day.
type SetupState struct {
	// Step is where the setup goes on, or "" when it has ended. It follows from what the user
	// has done; see setup.StepOf.
	Step setup.Step
	// Done means that the setup has ended. It never begins again.
	Done bool
	// Checklist is nil before and after the first day; see FirstDay.
	Checklist *Checklist
}

// Checklist is the list on Overview of what is left to do after the setup.
type Checklist struct {
	Hidden bool // the user has closed it, for good
	Items  []Check
}

// Check is a line of the Checklist. Whether it is Done follows from the facts, so nobody ticks
// it.
type Check struct {
	ID   CheckID
	Done bool
}

// CheckID is one of the lines.
type CheckID string

const (
	CheckNotifications CheckID = "notifications" // a test message got through
	CheckLabels        CheckID = "labels"        // the tapes that are there have labels. Only with such tapes
	CheckBlankTapes    CheckID = "blank_tapes"   // there are enough for the plan. Only with such a plan
)

// SetupState returns how far the setup is.
func (a *App) SetupState(ctx context.Context) (SetupState, error) {
	done, err := a.setup.Done(ctx)
	if err != nil {
		return SetupState{}, err
	}
	if !done {
		step, err := a.setupStep(ctx)
		return SetupState{Step: step}, err
	}
	s := SetupState{Done: true}
	day, err := a.firstDay(ctx)
	if day != nil {
		s.Checklist = &Checklist{Hidden: day.Hidden, Items: day.Checklist()}
	}
	return s, err
}

// setupStep returns the step with which the setup goes on.
func (a *App) setupStep(ctx context.Context) (setup.Step, error) {
	if needed, err := a.RecoveryNeeded(ctx); needed || err != nil {
		return setup.StepRecovery, err
	}
	var f setup.Facts
	tests, err := a.DriveTests(ctx)
	if err != nil {
		return "", err
	}
	f.DriveTested = slices.ContainsFunc(tests, func(d TestedDrive) bool { return d.Test != nil })
	out, err := a.collections.Exclusions(ctx)
	if err != nil {
		return "", err
	}
	f.LeftOut = len(out) > 0
	all, err := a.collections.List(ctx)
	if err != nil {
		return "", err
	}
	f.Collections = len(all) > 0
	if f.Planned, err = a.collections.FirstChosen(ctx); err != nil {
		return "", err
	}
	blank, err := a.library.BlankTapes(ctx)
	f.Planned = f.Planned || blank.Count != nil
	return setup.StepOf(f), err
}

// WatchSetup publishes events.SetupUpdated whenever SetupState has changed, until ctx ends.
func (a *App) WatchSetup(ctx context.Context, log *slog.Logger) {
	a.setup.Watch(ctx, log, func(ctx context.Context) (any, error) { return a.SetupState(ctx) })
}

// CompleteSetup ends the setup. With start, it also adds the job for the first tape, or
// nothing happens at all: the setup ends only together with the job, and only if the plan still
// begins with the same collection and a drive has a blank tape, or one with data about which the
// job asks. The job is what asks, because only a job that has the drive can look at what is on the
// tape, and because the answer counts for the tape that is in the drive then. Without start, the
// setup always ends, so nobody is stuck without a drive, a tape or a collection.
//
// collection is the one that the caller has seen in FirstTape.Next. If it is "", the first one
// of the plan is taken as it is now.
//
// start also works after the setup has ended without it, as long as the library has no tape.
// Doing it twice returns the same job.
func (a *App) CompleteSetup(ctx context.Context, start bool, collection string) (*job.Job, error) {
	if a.recovery != nil {
		if err := a.recovery.MayEnd(ctx); err != nil {
			return nil, err
		}
	}
	if !start {
		return nil, a.setup.End(ctx)
	}
	for retried := false; ; retried = true {
		first, err := a.FirstTape(ctx)
		if err != nil {
			return nil, err
		}
		if first.Job != nil && (collection == "" || first.Job.Collection == collection) {
			return first.Job, a.setup.End(ctx)
		}
		j, err := a.startFirstTape(ctx, first, collection)
		if err == nil || retried || Explain(err).Code != fault.Conflict {
			return j, err
		}
		// Perhaps the same request came twice at once, and the other one was faster.
	}
}

// startFirstTape adds the job and ends the setup in one transaction.
func (a *App) startFirstTape(ctx context.Context, first FirstTape, seen string) (*job.Job, error) {
	switch next := first.Next; {
	case first.Job != nil || first.Begun:
		return nil, fault.New(fault.Conflict, "The first tape has begun already.")
	case next == nil:
		return nil, fault.New(fault.Conflict, "Nothing is planned for the first tape. Choose a collection first, or end the setup without a tape.")
	case seen != "" && seen != next.Collection.ID:
		return nil, collection.ErrPlanChanged()
	}
	haveTape := func() error { return a.haveFirstTape(ctx) }
	if err := haveTape(); err != nil {
		return nil, err
	}
	still, ended := a.setup.EndWith(a.collections.StillFirst(first.Next.order, haveTape))
	spec := archiving.Spec(first.Next.Collection.ID, first.Next.force)
	if first.Next.Collection.Kind == collection.Snapshot {
		spec = archiving.SnapshotSpec(first.Next.Collection.ID)
	}
	spec.Still = still
	j, err := a.queueJob(ctx, spec)
	if err != nil {
		return nil, err
	}
	ended()
	return j, nil
}

// haveFirstTape returns an error unless a job can begin a new tape at once, or ask about the one
// that is in a drive. The job looks at the tape again before it writes.
func (a *App) haveFirstTape(ctx context.Context) error {
	writers := a.firstDrives()
	if len(writers) == 0 {
		return fault.New(fault.NoDrive, "There is no drive that writes new tapes. Connect one, or end the setup without a tape.")
	}
	why := "Insert a blank tape, or end the setup without one."
	for _, d := range writers {
		switch {
		case d.State == drives.StateGone:
		case d.Job != 0:
			why = fmt.Sprintf("Job %d is using the drive. Wait until it is done.", d.Job)
		case !d.Calibrating.IsZero():
			why = drives.Calibration(d.Generation)
		case d.Loaded != nil:
			unfit := tape.Unfit(&d.Loaded.Cartridge, d.DriveInfo)
			if unfit == "" {
				return nil
			}
			asks, err := a.asksAbout(ctx, d)
			if asks || err != nil {
				return err
			}
			why = unfit + " " + why
		}
	}
	return fault.New(fault.Conflict, "No blank tape is ready. %s", why)
}

// asksAbout reports whether the job for the first tape would ask about the tape in a drive.
func (a *App) asksAbout(ctx context.Context, d drives.Drive) (bool, error) {
	if a.blank == nil || d.Loaded == nil || d.State == drives.StateGone || d.Job != 0 || !d.Calibrating.IsZero() {
		return false, nil
	}
	return a.blank.Asks(ctx, d.Loaded.Cartridge, d.DriveInfo)
}

// firstDrives returns the drives that write new tapes.
func (a *App) firstDrives() (writers []drives.Drive) {
	for _, d := range a.drives.List() {
		if d.Role == drives.RoleAll || d.Role == drives.RoleNewVolumes {
			writers = append(writers, d)
		}
	}
	return writers
}

// FirstTape is the last step of the setup: what goes on tape 1, and the drives that can
// write it.
type FirstTape struct {
	// Job writes tape 1, or is going to. It is nil if there is none, or if it has ended.
	Job *job.Job
	// Begun means that the library has a tape already, so this is not about the first one any
	// more. Done means that the setup has ended.
	Begun, Done bool
	// Drives are those that write new tapes, the oldest first, with the tape that is in
	// each. There may be none.
	Drives []drives.Drive
	// Asks has the serial numbers of the Drives with a tape that has data and about which the job
	// would ask. CompleteSetup starts the job for such a tape too.
	Asks []string
	// Next is what goes on the next blank tape, or nil if nothing is planned.
	Next *NextTape
	// Later is how many collections are kept for later. Without a Next it says why.
	Later int
}

// NextTape is the first tape of the plan. Nobody has begun it yet, so the estimates are
// those of FirstPlan.
type NextTape struct {
	// Tape is the number that the blank tape gets, and Barcode what a label has for it.
	Tape, Barcode string
	Generation    tape.Generation // 0 without a drive that writes new tapes
	Collection    collection.Collection
	Volume        int
	Name          string // of the volume, such as "Projects & docs Vol. 1"
	// Bytes is what goes on this tape, and Total what the whole collection has to write.
	Bytes, Total int64
	// Format, Write, Read and Finish are how long each step takes. Without a drive that writes
	// new tapes, nobody knows, and they are 0. Then Barcode is "" too.
	Format, Write, Read, Finish time.Duration
	// Calibrate is how long the drive measures the tape before all that, or 0 if it does not
	// need that or has done it.
	Calibrate time.Duration
	// Blocked says why no job can write it, or is "".
	Blocked Blocked

	// force is needed if not enough waits for the job to begin by itself.
	force bool
	// order has the collections of the plan up to this one.
	order []string
}

// Blocked is what no job can write.
type Blocked string

const BlockedTooLarge Blocked = "too_large" // for any tape

// moment is about how long a step takes that moves no data of the user.
const moment = time.Minute

// FirstTape returns what CompleteSetup would start.
//
// That is the first collection of the plan that gets a tape. If none has enough for that, the
// first one that has anything is taken all the same, because the user asks for it.
func (a *App) FirstTape(ctx context.Context) (FirstTape, error) {
	f := FirstTape{Drives: a.firstDrives()}
	var err error
	if f.Done, err = a.setup.Done(ctx); err != nil {
		return FirstTape{}, err
	}
	for _, d := range f.Drives {
		asks, err := a.asksAbout(ctx, d)
		if err != nil {
			return FirstTape{}, err
		}
		if asks {
			f.Asks = append(f.Asks, d.Serial)
		}
	}
	all, err := a.collections.List(ctx)
	if err != nil {
		return FirstTape{}, err
	}
	var begun []string
	for _, c := range all {
		for _, v := range c.Volumes {
			if v.State != library.VolumePlanned {
				begun = append(begun, v.Copies[0].Tape)
			}
		}
	}
	f.Begun = len(begun) > 0
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return FirstTape{}, err
	}
	if i := slices.IndexFunc(page.Items, func(j job.Job) bool {
		if j.State == job.Scheduled { // the second snapshot, months away
			return false
		}
		return (j.Kind == archiving.Name || j.Kind == archiving.SnapshotName) && (!f.Begun || slices.Equal(begun, j.Tapes))
	}); i >= 0 {
		f.Job = &page.Items[i]
	}
	tapes := collection.TapesFor(f.Drives)
	p, err := a.collections.FirstArchive(ctx, tapes)
	if err != nil {
		return FirstTape{}, err
	}
	f.Later = len(p.Later)
	at := topOf(p.Order)
	if at < 0 {
		return f, nil
	}
	row := p.Order[at]
	i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == row.Collection })
	if i < 0 {
		return f, nil // it was created a moment ago
	}
	c := all[i]
	next := &NextTape{Generation: tapes.New, Collection: c, Volume: max(row.First.Number, 1), Bytes: row.Bytes, Total: row.Bytes, force: row.Tapes == 0}
	next.Name = library.VolumeName(c.LabelName, next.Volume)
	if next.Tape, next.Barcode, err = a.library.PreviewLabel(ctx, library.Target{Collection: c.ID, Copy: 1}, tapes.New); err != nil {
		return FirstTape{}, err
	}
	for _, r := range p.Order[:at+1] {
		next.order = append(next.order, r.Collection)
	}
	if tapes.New != 0 {
		_, speed := tapes.New.Native()
		pass := atSpeed(row.First.Size, speed)
		next.Bytes, next.Format, next.Write, next.Read, next.Finish = row.First.Bytes, moment, pass, pass, moment
		if tapes.Blank == 0 {
			next.Calibrate = calibrating(tapes.New, 1)
		}
		if row.First.Number == 0 {
			next.Blocked = BlockedTooLarge
		}
	}
	f.Next = next
	return f, nil
}

// topOf returns which collection of the plan goes on the first tape, or -1.
func topOf(order []collection.FirstRow) int {
	for _, gets := range []func(collection.FirstRow) bool{
		func(r collection.FirstRow) bool { return r.Tapes > 0 },
		func(r collection.FirstRow) bool { return r.First.Number > 0 },
		func(r collection.FirstRow) bool { return r.Bytes > 0 },
	} {
		if i := slices.IndexFunc(order, gets); i >= 0 {
			return i
		}
	}
	return -1
}

// Time returns how long the drive works on the tape.
func (n NextTape) Time() time.Duration { return n.Calibrate + n.Format + n.Write + n.Read + n.Finish }
