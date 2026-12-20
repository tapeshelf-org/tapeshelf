package fixture

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// NotQueued returns the collections with something that no tape has and no job writes, for
// the reasons that a household of the mockups can have.
func (a *App) NotQueued(context.Context) ([]collection.NotQueued, error) {
	h := a.home
	var all []collection.NotQueued
	for _, c := range h.collections {
		written := slices.ContainsFunc(h.jobs, func(j job.Job) bool {
			return j.Collection == c.ID && j.Kind == "write" && !j.State.Finished()
		})
		if c.Kind == collection.Snapshot || written || c.waiting.items+c.later.items == 0 {
			continue
		}
		n := collection.NotQueued{
			Collection: c.ID, Name: c.Name, Waiting: c.waiting.bytes, Later: catalog.ItemAmount{Items: c.later.items, Bytes: c.later.bytes},
		}
		start := c.Settings.Archive.StartVolumeAt
		switch {
		case c.State == collection.Stopped:
			n.Reason = collection.NotStopped
		case c.State == collection.Later || n.Waiting == 0:
			n.Reason = collection.NotLater
		case n.Waiting < start:
			n.Reason, n.Missing = collection.NotEnough, start-n.Waiting
		case h.blank <= len(h.promised):
			n.Reason = collection.NotBlank
		default:
			n.Reason = collection.NotYet
		}
		all = append(all, n)
	}
	return all, nil
}

// NotQueuedYet returns that, and the tapes to check.
func (a *App) NotQueuedYet(ctx context.Context) (app.NotQueuedYet, error) {
	all, err := a.NotQueued(ctx)
	return app.NotQueuedYet{Collections: all, Checks: a.home.checksDue()}, err
}

// The actions.

func (a *App) ArchiveCollection(context.Context, string, bool) (*job.Job, error) {
	return nil, Refused()
}
