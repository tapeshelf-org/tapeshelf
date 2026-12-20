package fixture

import (
	"context"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// TapeCase returns what is known about the number on a case. The rules for where a tape
// belongs are those of the package library.
func (a *App) TapeCase(_ context.Context, number string) (library.Case, error) {
	h := a.home
	result := library.Case{Number: number, Kind: library.CaseUnknown}
	keep := func(t library.Tape) {
		if places := h.collection(t.Collection).CopyPlaces; t.Copy > 1 && t.Copy-2 < len(places) {
			result.Keep = places[t.Copy-2]
		}
	}
	for _, p := range h.promised {
		if p.tape == number {
			result.Kind = library.CaseReserved
			result.Tape = library.Tape{ID: number, Collection: p.collection, Volume: p.volume, Copy: p.copy, Name: h.volumeName(p.collection, p.volume)}
			result.Places = slices.Clone(h.places)
			keep(result.Tape)
			return result, nil
		}
	}
	i := slices.IndexFunc(h.tapes, func(t library.Tape) bool { return t.ID == number })
	if i < 0 {
		return result, nil
	}
	t := h.tapes[i]
	result.Kind, result.Tape, result.Places = library.CaseTape, t, slices.Clone(h.places)
	keep(t)
	first := number
	if t.Copy > 1 {
		first = h.copyOf(t.Collection, t.Volume, 1).Tape
		result.Original = first
	}
	result.Files = h.contents[first].files
	for _, d := range h.drives {
		result.InDrive = result.InDrive || d.Loaded != nil && d.Loaded.Tape == number
	}
	for _, j := range h.jobs {
		if j.Position > 0 && j.ScheduledAt == nil && slices.Contains(j.Tapes, number) && result.Job == 0 || j.HoldsDrive && slices.Contains(j.Tapes, number) {
			result.Job = j.ID
		}
	}
	places := h.collection(t.Collection).CopyPlaces
	switch {
	case result.Job != 0:
		result.Belongs, result.Reason = home, library.ForJob
	case !t.Full && t.Place == home:
		result.Belongs, result.Reason = home, library.ForMore
	case t.NextCheckAt.Before(Now.AddDate(0, 0, 30)):
		result.Belongs, result.Reason = home, library.ForCheck
	case t.Copy > 1 && t.Copy-2 < len(places):
		result.Belongs, result.Reason = places[t.Copy-2], library.ForCopy
	}
	return result, nil
}

// ArriveTape is refused, as every other action.
func (a *App) ArriveTape(context.Context, string, string) (library.Tape, error) {
	return library.Tape{}, Refused()
}
