package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// UseLibrary sets what the methods in this file use. Call it before anything else.
func (a *App) UseLibrary(l *library.Library) { a.library = l }

// Tapes returns all tapes that were ever formatted, by number.
func (a *App) Tapes(ctx context.Context) ([]library.Tape, error) { return a.library.Tapes(ctx) }

// Tape returns one tape.
func (a *App) Tape(ctx context.Context, id string) (library.Tape, error) {
	return a.library.Tape(ctx, id)
}

// EditTape changes the place or the note of a tape. version is the one that the
// user has seen.
func (a *App) EditTape(ctx context.Context, id string, version int64, set library.Changes) (library.Tape, error) {
	return a.library.Edit(ctx, id, version, set)
}

// Volumes returns the volumes of a collection with their copies, and those that are going
// to be written.
func (a *App) Volumes(ctx context.Context, id string) ([]collection.PlannedVolume, error) {
	planned, err := a.PlannedCollection(ctx, id)
	if err != nil {
		return nil, err
	}
	return planned.Volumes, nil
}

// UpcomingNumbers returns the numbers that the next tapes get with the settings as they
// are.
func (a *App) UpcomingNumbers(ctx context.Context) (library.Upcoming, error) {
	return a.library.Upcoming(ctx, collection.TapesFor(a.drives.List()).New)
}
