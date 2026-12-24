package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// TapeContents is what the catalog and the chip of the cartridge know about a tape,
// besides what is in library.Tape.
//
// app.App only knows what the catalog has added up already, because the page Tapes asks for
// all tapes after every event: see catalog.Contents. Items, Packs, Packed and Loads are 0 there,
// and only tapes with photos have dates. The sample data has everything.
type TapeContents struct {
	// Items is 0 if nobody has counted them. Files are those that can be read from the tape,
	// so a tape that does not count any more has none.
	Items, Files int64
	// Packs are the tar files with small files, and Packed the files in them.
	Packs, Packed int64
	// Snapshots is only for a tape of a snapshot collection.
	Snapshots int
	// Needs are the earlier tapes of the chain that have files of these snapshots, and NeededBy the later ones
	// whose snapshots have files on this tape, the first one first.
	Needs, NeededBy []string
	// Oldest and Newest are the dates of the files themselves, as they were on the NAS.
	// They are nil if nobody knows them.
	Oldest, Newest *time.Time
	// Loads is how often the tape was in a drive, or 0 if nobody knows.
	Loads int
	// CatalogAt is when the copy of the catalog in /_tapeshelf/ was written, and
	// CatalogTapes how many tapes it has. nil means that there is none yet.
	CatalogAt    *time.Time
	CatalogTapes int
}

// TapeContents returns what is on the tapes, by their numbers. Every tape is in it.
func (a *App) TapeContents(ctx context.Context) (map[string]TapeContents, error) {
	tapes, err := a.library.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	on, err := a.catalog.catalog.OnTapes(ctx)
	if err != nil {
		return nil, err
	}
	all := make(map[string]TapeContents, len(tapes))
	for _, t := range tapes {
		sum := on[t.Row]
		c := TapeContents{Files: sum.Files, Snapshots: sum.Snapshots, Oldest: sum.Oldest, Newest: sum.Newest}
		// A job writes both at its end: this time, and the folder with the copy of the catalog.
		if c.CatalogAt = t.WrittenAt; t.WrittenAt != nil {
			for _, other := range tapes {
				if !other.FormattedAt.After(*t.WrittenAt) {
					c.CatalogTapes++
				}
			}
		}
		all[t.ID] = c
	}
	return all, a.addNeeds(ctx, tapes, all)
}

// addNeeds fills in Needs and NeededBy. It reads the snapshots only of collections with a chain on several tapes.
func (a *App) addNeeds(ctx context.Context, tapes []library.Tape, all map[string]TapeContents) error {
	needs, seen := map[string][]string{}, map[string]bool{}
	for _, t := range tapes {
		if t.Chain == "" || t.Chain == t.ID || seen[t.Collection] {
			continue
		}
		seen[t.Collection] = true
		taken, err := a.collections.Snapshots(ctx, t.Collection)
		if err != nil {
			return err
		}
		for _, s := range taken {
			for _, on := range s.Tapes {
				if i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.Row == on.Tape }); i >= 0 {
					id := tapes[i].ID
					needs[id] = append(needs[id], inChain(s, id, tapes).Needs...)
				}
			}
		}
	}
	AddNeeds(all, tapes, needs)
	return nil
}

// AddNeeds fills in Needs and NeededBy from what the snapshots on each tape need. The same tape can be there several times.
func AddNeeds(all map[string]TapeContents, tapes []library.Tape, needs map[string][]string) {
	inOrder := slices.Clone(tapes)
	slices.SortStableFunc(inOrder, func(a, b library.Tape) int { return a.Volume - b.Volume })
	for _, t := range tapes {
		c := all[t.ID]
		for _, other := range inOrder {
			if slices.Contains(needs[t.ID], other.ID) {
				c.Needs = append(c.Needs, other.ID)
			}
			if slices.Contains(needs[other.ID], t.ID) {
				c.NeededBy = append(c.NeededBy, other.ID)
			}
		}
		all[t.ID] = c
	}
}

// TapeCopyPlan is what copying a tape to a blank one would do, or what a job in the
// queue is going to do. Nothing is ever written to the tape that is copied.
type TapeCopyPlan struct {
	From  library.Tape
	Items int64 // on it
	// Block says why this tape cannot be copied at all. If it is set, only the fields above
	// count, with Keeps and Has.
	Block TapeCopyBlock
	// Refused is the message for the user if there is another reason, such as a tape that is
	// too large for the drive. It is "" if a job makes the copy already.
	Refused string

	Copy int // the number of the new copy
	// To is the number that the blank tape gets, and Place where the tape goes. If nobody
	// has said where, it is a proposal, and with a Job it is "".
	To    string
	Place string
	// GoesOn means that To is no blank tape: a job has begun it and did not complete it.
	// Leaves is a tape that was begun and that this drive cannot write, or "". It is retired.
	GoesOn bool
	Leaves string
	// Keeps is how many copies the collection wants of each volume, and Has how many
	// this one has. If Wanted is false, the copy is one more than the collection asks for.
	Keeps, Has int
	Wanted     bool
	// PlaceIsSet means that Place comes from the settings of the collection.
	PlaceIsSet bool
	Trip       *time.Time // the day of the trip that is going to take it along, or nil

	Job *job.Job // that makes this copy, or nil
	// In is an estimate of the time until the job begins, and 0 if nobody can say. After is
	// the name of the volume for which somebody inserts a tape right before, or "".
	In    time.Duration
	After string
	// Notifies means that somebody gets a message when the job needs a tape.
	Notifies bool

	// Blank are the tapes on the shelf, and BlankPlanned how many of them the jobs in
	// the queue need, with this one if it is there. If nobody has counted them, Blank is 0.
	Blank, BlankPlanned int
	NotCounted          bool
	// Direct means that there are two drives for it, so the files do not go through the
	// staging folder. Staging is only set without it.
	Direct  bool
	Staging Staging
	// Estimates, and 0 if nobody can say. With Direct, Read is a part of Write and is 0.
	Read, Write, Check time.Duration
}

// ToBuy returns how many blank tapes are missing for this copy and for what the jobs in the
// queue need.
func (p TapeCopyPlan) ToBuy() int {
	needed := p.BlankPlanned
	if p.Job == nil && !p.GoesOn {
		needed++
	}
	if p.NotCounted {
		return 0
	}
	return TapesToBuy(needed, p.Blank, 0)
}

// TapeCopyBlock is a reason why a tape cannot be copied.
type TapeCopyBlock string

const (
	// CopyWhenFull: more files go on the tape. It is copied when it is full.
	CopyWhenFull TapeCopyBlock = "open"
	// CopyOwnChain: every copy of a snapshot collection is written from the NAS.
	CopyOwnChain TapeCopyBlock = "snapshot"
	// CopyNotCounted: the tape is lost, damaged, destroyed, replaced or retired.
	CopyNotCounted TapeCopyBlock = "not_counted"
	// CopyEnough: there are as many copies as a volume can have.
	CopyEnough TapeCopyBlock = "enough"
	// CopyOlder: it is an older copy, and copies are made only of the newer tape, Tape.PartOf.
	CopyOlder TapeCopyBlock = "older"
	// CopySuspect: the tape has to be checked first.
	CopySuspect TapeCopyBlock = "suspect"
)

// TapeCopyPlan says what copying a tape would do, or what the job does that makes the copy. It
// is like PlanCopy, but a reason against a copy is in the plan and no error, so that a page can
// show both.
func (a *App) TapeCopyPlan(ctx context.Context, id string) (TapeCopyPlan, error) {
	found, err := a.copies.Plan(ctx, copying.Request{Tape: id})
	if err != nil {
		return TapeCopyPlan{}, err
	}
	p := TapeCopyPlan{
		From: found.From, Block: TapeCopyBlock(found.Block), Keeps: found.Keeps, Has: found.Has,
		Copy: found.Copy, Wanted: found.Wanted, To: found.To, GoesOn: found.GoesOn, Leaves: found.Leaves,
		Place: found.Place, PlaceIsSet: found.PlaceIsSet,
		Staging: Staging{Dir: a.copies.StagingDir, Needed: found.Needed, Free: found.Free},
	}
	if p.Block != "" {
		return p, nil
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return p, err
	}
	p.Blank, p.NotCounted, p.BlankPlanned = orZero(blank.Count), blank.Count == nil, blank.Promised
	if p.Notifies, err = a.tellsAboutTapes(ctx); err != nil {
		return p, err
	}
	if !found.NoDrive {
		if err := a.timeCopy(ctx, &p); err != nil {
			return p, err
		}
	}
	trips, err := a.library.Trips(ctx)
	if err != nil {
		return p, err
	}
	p.Trip = tripWith(trips, p.To)
	if found.Job != 0 {
		if err := a.copyQueued(ctx, &p, found.Job, trips); err != nil {
			return p, err
		}
		p.straight(!slices.ContainsFunc(p.Job.Steps, func(s job.Step) bool { return s.Name == job.StepRead }))
		return p, nil
	}
	p.straight(found.Pair != nil)

	if refused, ok := errors.AsType[*fault.Error](found.Refused()); ok {
		p.Refused = refused.Message
	}
	if p.Place == "" {
		places, err := a.library.Places(ctx)
		if err != nil {
			return p, err
		}
		p.Place = placeForCopies(places)
	}
	return p, nil
}

// straight is for a copy that goes from one drive to the other, if it does.
func (p *TapeCopyPlan) straight(does bool) {
	if does {
		p.Direct, p.Staging, p.Read = true, Staging{}, 0
	}
}

// timeCopy estimates the steps from how fast the drive was lately, or else at best.
func (a *App) timeCopy(ctx context.Context, p *TapeCopyPlan) error {
	s, err := a.speeds(ctx, a.drives.List())
	if err != nil {
		return err
	}
	_, s.best = p.From.Generation.Native()
	for step, takes := range map[string]*time.Duration{job.StepRead: &p.Read, job.StepWrite: &p.Write, job.StepVerify: &p.Check} {
		*takes = atSpeed(p.From.Usage.Used(), s.of(job.Pass{Kind: copying.Name, Step: step}))
	}
	return nil
}

// copyQueued adds the job that makes the copy, and when it begins.
func (a *App) copyQueued(ctx context.Context, p *TapeCopyPlan, id int64, trips []library.Trip) (err error) {
	if p.Job, err = a.jobs.Get(ctx, id); err != nil {
		return err
	}
	all, err := a.collections.List(ctx)
	if err != nil {
		return err
	}
	changes, err := a.tapeChanges(ctx, all, trips)
	if i := slices.IndexFunc(changes, func(c TapeChange) bool { return c.Job == id }); i >= 0 {
		if p.In = changes[i].In; i > 0 {
			p.After = changes[i-1].Name
		}
	}
	return err
}

// placeForCopies proposes a place for a copy for which nobody has chosen one: the first one
// without the drive, or else where everything is.
func placeForCopies(places []library.Place) string {
	for _, p := range places {
		if !p.HasDrive {
			return p.ID
		}
	}
	if len(places) == 0 {
		return ""
	}
	return places[0].ID
}

// Staging is the folder through which files go on their way from one tape to another.
type Staging struct {
	Dir          string
	Needed, Free int64
}
