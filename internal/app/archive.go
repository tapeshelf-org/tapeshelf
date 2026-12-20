package app

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/plan"
)

// ArchiveCollection adds a job that writes what waits of a collection: "Start now anyway"
// and "Add to queue". Without force, enough has to wait for it. A collection that was kept
// for later needs force, and has started then.
func (a *App) ArchiveCollection(ctx context.Context, id string, force bool) (*job.Job, error) {
	if _, err := a.collections.Get(ctx, id); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, archiving.Spec(id, force))
}

// ArchivePlan is what ArchiveCollection would do at this moment.
type ArchivePlan struct {
	Collection string
	// Title is that of the job.
	Title string
	// Volume is what the job writes first. Next are the other volumes that start then, and that
	// the same job writes one after the other. Waiting are those for which not enough waits.
	Volume        ArchiveVolume
	Next, Waiting []ArchiveVolume
	// Later is what is kept for later, and TooLarge what no tape has room for.
	Later    catalog.ItemAmount
	TooLarge []collection.TooLargeItem
	// MoreTooLarge is how many items are missing in TooLarge, because there are so many.
	MoreTooLarge int
	// Blank are the blank tapes as somebody has counted them, or nil. NewTapes is how many
	// Volume and Next take.
	Blank    *int
	NewTapes int
}

// ArchiveVolume is a volume in an ArchivePlan.
type ArchiveVolume struct {
	Number int
	// First is that of library.Volume.
	First int
	// Tape is the number of its tape. A new one gets the next number, if no other job takes
	// that first. It is "" for the new volumes after the first one.
	Tape  string
	New   bool
	Items int
	// Bytes is the content, and Size what it takes on the tape.
	Bytes, Size int64
	// Missing is how much more has to wait, or 0.
	Missing int64
	// Write and Read are how long it takes at best to write it and to compare it afterwards,
	// or 0 if nobody knows. A tape has to be wound and formatted besides.
	Write, Read time.Duration
	Closes      bool // for good
}

// PlanArchive says what ArchiveCollection would do. It returns the same errors, and changes
// nothing.
func (a *App) PlanArchive(ctx context.Context, id string, force bool) (*ArchivePlan, error) {
	c, err := a.collections.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	d, err := a.jobs.DryRun(ctx, archiving.Spec(id, force))
	if err != nil {
		return nil, err
	}
	planned := d.Details.(*archiving.Details)
	generation := collection.TapesFor(a.drives.List()).New
	show := func(v plan.Volume) ArchiveVolume {
		one := ArchiveVolume{Number: v.Number, First: v.First, New: v.New, Items: len(v.Items), Bytes: v.Bytes, Size: v.Size, Missing: v.Missing, Closes: v.Closes}
		if v.Part != nil {
			one.Items++
		}
		written := generation
		if i := slices.IndexFunc(c.Volumes, func(known library.Volume) bool { return known.Number == v.Number }); i >= 0 && !v.New {
			written, one.Tape = c.Volumes[i].Generation, c.Volumes[i].Copies[0].Tape
		}
		_, speed := written.Native()
		one.Write, one.Read = v.Times(speed, speed)
		return one
	}
	p := &ArchivePlan{
		Collection: id, Title: d.Title, Volume: show(*planned.Volume),
		Later:    catalog.ItemAmount{Items: planned.Collection.Statistics.LaterItems, Bytes: planned.Collection.Statistics.LaterBytes},
		TooLarge: planned.TooLarge, MoreTooLarge: len(planned.Plan.TooLarge) - len(planned.TooLarge),
	}
	p.NewTapes, _ = planned.Plan.NewTapes()
	for _, v := range planned.Plan.Volumes {
		switch {
		case v.Number == planned.Volume.Number || !v.Used():
		case v.Starts:
			p.Next = append(p.Next, show(v))
		default:
			p.Waiting = append(p.Waiting, show(v))
		}
	}
	if p.Volume.New {
		if p.Volume.Tape, err = a.library.Preview(ctx, library.Target{Collection: id, Copy: 1}); err != nil {
			return nil, err
		}
	}
	blank, err := a.library.BlankTapes(ctx)
	p.Blank = blank.Count
	return p, err
}

// NotQueuedYet is everything that waits without a job.
type NotQueuedYet struct {
	Collections []collection.NotQueued
	Chains      []ChainDue
	Copies      []CopyDue
	Checks      []CheckDue
}

// NotQueuedYet returns what waits without a job: what is not going on tape by itself, which
// copies are missing, and which tapes somebody should check.
func (a *App) NotQueuedYet(ctx context.Context) (all NotQueuedYet, err error) {
	if all.Collections, err = a.NotQueued(ctx); err != nil {
		return all, err
	}
	if all.Chains, err = a.ChainsNotQueued(ctx); err != nil {
		return all, err
	}
	if all.Copies, err = a.CopiesNotQueued(ctx); err != nil {
		return all, err
	}
	all.Checks, err = a.ChecksDue(ctx)
	return all, err
}

// NotQueued returns what is not going on tape by itself, and why.
func (a *App) NotQueued(ctx context.Context) ([]collection.NotQueued, error) {
	return a.collections.NotQueued(ctx, collection.TapesFor(a.drives.List()))
}
