package app

import (
	"context"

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

// Volumes returns the volumes of a collection with their copies.
func (a *App) Volumes(ctx context.Context, collection string) ([]library.Volume, error) {
	return a.library.Volumes(ctx, collection)
}
