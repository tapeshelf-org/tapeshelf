package app

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// Places returns all places where tapes are kept. The oldest comes first.
func (a *App) Places(ctx context.Context) ([]library.Place, error) { return a.library.Places(ctx) }

// AddPlace adds a place.
func (a *App) AddPlace(ctx context.Context, set library.PlaceChanges) (library.Place, error) {
	return a.library.AddPlace(ctx, set)
}

// EditPlace changes a place. version is the one that the user has seen.
func (a *App) EditPlace(ctx context.Context, id string, version int64, set library.PlaceChanges) (library.Place, error) {
	return a.library.EditPlace(ctx, id, version, set)
}

// DeletePlace removes a place where nothing is.
func (a *App) DeletePlace(ctx context.Context, id string) error {
	return a.library.DeletePlace(ctx, id)
}

// Trips returns all trips that somebody has planned or packed. The newest comes first.
func (a *App) Trips(ctx context.Context) ([]library.Trip, error) { return a.library.Trips(ctx) }

// NextTrip returns the trip that nobody has packed, or a proposal for it.
func (a *App) NextTrip(ctx context.Context) (library.Trip, error) { return a.library.NextTrip(ctx) }

// Trip returns one trip.
func (a *App) Trip(ctx context.Context, id int64) (library.Trip, error) {
	return a.library.Trip(ctx, id)
}

// EditTrip changes a trip. version is the one that the user has seen.
func (a *App) EditTrip(ctx context.Context, id, version int64, set library.TripChanges) (library.Trip, error) {
	return a.library.EditTrip(ctx, id, version, set)
}

// PackTrip records that tapes have left: the named ones, or with nil all that are
// ready. version is the one that the user has seen, or 0.
func (a *App) PackTrip(ctx context.Context, id, version int64, tapes *[]string) (library.Trip, error) {
	return a.library.Pack(ctx, id, version, tapes)
}

// ArriveTrip records that tapes of a trip have arrived: the named ones, or with nil all
// for which somebody waits.
func (a *App) ArriveTrip(ctx context.Context, id int64, tapes *[]string) (library.Trip, error) {
	return a.library.ArriveTrip(ctx, id, tapes)
}

// ArriveTape records that somebody has a tape in the hand at a place. An empty place is
// where the tape is expected.
func (a *App) ArriveTape(ctx context.Context, tape, place string) (library.Tape, error) {
	return a.library.Arrive(ctx, tape, place)
}

// Exposure says how much has every copy in one place.
func (a *App) Exposure(ctx context.Context) (library.Exposure, error) {
	return a.library.Exposure(ctx)
}

// TapeCase returns what somebody wants to know who has scanned the code on a case. A
// number that nobody knows is not an error.
func (a *App) TapeCase(ctx context.Context, number string) (library.Case, error) {
	return a.library.Case(ctx, number)
}
