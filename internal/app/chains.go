package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/archiving"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// ChainDue is copy 2 or 3 of the newest snapshot of a collection, which does not exist and which no
// job is going to write.
type ChainDue struct {
	collection.ChainDue
	// Tape is the number of the tape that gets it. A new one can still get another number.
	Tape string
	// At is the name of the place where the tape belongs, or "". Now is where it is now, for
	// collection.NotHere; with Travels it is on a trip to there.
	At, Now string
	Travels bool
}

// WriteSnapshotCopy adds a job that writes the newest snapshot of a collection to copy 2 or 3.
func (a *App) WriteSnapshotCopy(ctx context.Context, id string, copy int) (*job.Job, error) {
	if _, err := a.collections.Get(ctx, id); err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, archiving.SnapshotCopySpec(id, copy))
}

// ChainsNotQueued returns the copies of snapshots that are missing and that no job writes, and why.
func (a *App) ChainsNotQueued(ctx context.Context) ([]ChainDue, error) {
	if a.drives == nil || a.collections == nil { // as in a test
		return nil, nil
	}
	all, err := a.collections.ChainsDue(ctx, collection.TapesFor(a.drives.List()))
	if err != nil || len(all) == 0 {
		return nil, err
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return nil, err
	}
	trips, err := a.library.Trips(ctx)
	if err != nil {
		return nil, err
	}
	name := func(id string) string {
		i := slices.IndexFunc(places, func(p library.Place) bool { return p.ID == id })
		if i < 0 {
			return ""
		}
		return places[i].Name
	}
	due := make([]ChainDue, len(all))
	for i, d := range all {
		due[i] = ChainDue{ChainDue: d, At: name(d.Place)}
		if d.To != nil {
			due[i].Tape, due[i].Now = d.To.ID, name(d.To.Place)
			if at := slices.IndexFunc(trips, func(t library.Trip) bool { return t.ID == d.To.Trip }); d.To.Trip != 0 && at >= 0 {
				due[i].Now, due[i].Travels = name(trips[at].To), true
			}
			continue
		}
		if d.Volume == 0 {
			continue // the plan has no tape for it, and the reason says why
		}
		if due[i].Tape, err = a.library.Preview(ctx, library.Target{Collection: d.Collection, Volume: d.Volume, Copy: d.Copy}); err != nil {
			return nil, fmt.Errorf("find the number of the next tape: %w", err)
		}
	}
	return due, nil
}

// newChains returns those that need a blank tape.
func newChains(due []ChainDue, all []collection.Collection) (missing []MissingCopy) {
	for _, d := range due {
		i := slices.IndexFunc(all, func(c collection.Collection) bool { return c.ID == d.Collection })
		if d.To != nil || i < 0 || all[i].State != collection.Active {
			continue
		}
		missing = append(missing, MissingCopy{Name: d.From.Name, Copy: d.Copy, From: d.From.ID})
	}
	return missing
}
