package fixture

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// nextTrip returns the trip that nobody has packed. Without one it is the proposal of
// the package library for a household that has nothing to take anywhere: the next id, and
// the way from the drive to the other place.
func (h *household) nextTrip() library.Trip {
	next := library.Trip{ID: 1, From: home, State: library.TripPlanned, Proposed: true, Version: 1}
	for _, p := range h.places {
		if !p.HasDrive && next.To == "" {
			next.To = p.ID
		}
	}
	for _, trip := range h.trips {
		if trip.State == library.TripPlanned {
			return trip
		}
		next.ID = max(next.ID, trip.ID+1)
	}
	return next
}

// NextTrip returns the trip that nobody has packed, or a proposal for it.
func (a *App) NextTrip(context.Context) (library.Trip, error) { return a.home.nextTrip(), nil }

// Trip returns one trip.
func (a *App) Trip(_ context.Context, id int64) (library.Trip, error) {
	for _, trip := range append(slices.Clone(a.home.trips), a.home.nextTrip()) {
		if trip.ID == id {
			return trip, nil
		}
	}
	return library.Trip{}, fault.New(fault.NotFound, "There is no trip %d.", id)
}

// Exposure adds up the volumes that have every copy in one place, now and after the next
// trip, which also takes the copies that a job is still going to make.
func (a *App) Exposure(context.Context) (library.Exposure, error) {
	h := a.home
	next := h.nextTrip()
	var e library.Exposure
	add := func(to *library.Amount, bytes int64) {
		to.Volumes++
		to.Bytes += bytes
	}
	for _, p := range h.places {
		e.Places = append(e.Places, library.PlaceExposure{Place: p.ID})
	}
	for _, c := range h.collections {
		for _, v := range h.volumes(c.ID) {
			if v.Empty() != nil {
				continue // nothing on it counts yet
			}
			var now, after []string
			for _, one := range v.Copies {
				leaves := slices.ContainsFunc(next.Tapes, func(t library.TripTape) bool { return t.Tape == one.Tape })
				if one.State == library.CopyWritten {
					now = append(now, one.Place)
				}
				if leaves {
					after = append(after, next.To)
				} else if one.State == library.CopyWritten {
					after = append(after, one.Place)
				}
			}
			if len(now) == 0 {
				continue
			}
			bytes := v.Usage.Used()
			add(&e.Of, bytes)
			if len(slices.Compact(now)) == 1 {
				add(&e.Amount, bytes)
				for i := range e.Places {
					if e.Places[i].Place == now[0] {
						add(&e.Places[i].Amount, bytes)
					}
				}
			}
			if len(slices.Compact(after)) == 1 {
				add(&e.AfterNextTrip, bytes)
			}
		}
	}
	e.Places = slices.DeleteFunc(e.Places, func(p library.PlaceExposure) bool { return p.Volumes == 0 })
	return e, nil
}

// The actions.

func (a *App) AddPlace(context.Context, library.PlaceChanges) (library.Place, error) {
	return library.Place{}, Refused()
}
func (a *App) EditPlace(context.Context, string, int64, library.PlaceChanges) (library.Place, error) {
	return library.Place{}, Refused()
}
func (a *App) DeletePlace(context.Context, string) error { return Refused() }
func (a *App) EditTrip(context.Context, int64, int64, library.TripChanges) (library.Trip, error) {
	return library.Trip{}, Refused()
}
func (a *App) PackTrip(context.Context, int64, int64, *[]string) (library.Trip, error) {
	return library.Trip{}, Refused()
}
func (a *App) ArriveTrip(context.Context, int64, *[]string) (library.Trip, error) {
	return library.Trip{}, Refused()
}
