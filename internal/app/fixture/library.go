package fixture

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/backup"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
)

// Collections returns all of them in the order in which they were added.
func (a *App) Collections(context.Context) ([]collection.Collection, error) {
	var all []collection.Collection
	for _, c := range a.home.collections {
		c.Collection.Volumes = a.home.volumes(c.ID)
		all = append(all, c.Collection)
	}
	return all, nil
}

// Collection returns one collection.
func (a *App) Collection(_ context.Context, id string) (*collection.Collection, error) {
	for _, c := range a.home.collections {
		if c.ID == id {
			c.Collection.Volumes = a.home.volumes(id)
			return &c.Collection, nil
		}
	}
	return nil, noCollection(id)
}

func noCollection(id string) error {
	return fault.New(fault.NotFound, "There is no collection %s.", id)
}

// Volumes returns the volumes of a collection with their copies, also those that a job
// in the queue is going to write.
func (a *App) Volumes(ctx context.Context, id string) ([]library.Volume, error) {
	if _, err := a.Collection(ctx, id); err != nil {
		return nil, err
	}
	return a.home.volumes(id), nil
}

// Tapes returns all tapes that were ever formatted, by number.
func (a *App) Tapes(context.Context) ([]library.Tape, error) { return slices.Clone(a.home.tapes), nil }

// Tape returns one tape.
func (a *App) Tape(_ context.Context, id string) (library.Tape, error) {
	for _, t := range a.home.tapes {
		if t.ID == id {
			return t, nil
		}
	}
	return library.Tape{}, fault.New(fault.NotFound, "There is no tape %s.", id)
}

// Places returns where tapes are kept. The first one has the drive.
func (a *App) Places(context.Context) ([]library.Place, error) {
	return slices.Clone(a.home.places), nil
}

// Trips returns all trips, the newest first.
func (a *App) Trips(context.Context) ([]library.Trip, error) { return slices.Clone(a.home.trips), nil }

// Scan returns when the storage folder was read, and what was found.
func (a *App) Scan(context.Context) (scan.Status, error) { return a.home.scan, nil }

// Catalog returns the size of the catalog and the state of its backups.
func (a *App) Catalog(context.Context) (app.CatalogStatus, error) {
	s := app.CatalogStatus{Overview: catalog.Overview{Collections: int64(len(a.home.collections))}}
	for _, c := range a.home.collections {
		s.Items += c.Statistics.Items
		s.Files += c.Statistics.Files
		s.Gone += c.Statistics.Gone
	}
	s.Bytes = 353 * s.Files // the mockup says 180 MB for its half a million files
	s.Backup = backup.Status{Dir: "/storage/backup/tapeshelf", Keep: 30, NextAt: at(2026, 12, 19, 4, 0), LastAt: a.home.backupAt}
	return s, nil
}

// EditTape is refused, as every other action.
func (a *App) EditTape(context.Context, string, int64, library.Changes) (library.Tape, error) {
	return library.Tape{}, Refused()
}
