package library

import (
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Exposure says how much would be gone if one place burned down: the volumes whose
// every copy is in the same place.
//
// Only tapes that count are copies, and one that is not complete protects nothing. A
// tape on the way counts in both places, where it was and where it goes, because
// nobody knows in which one it is. So packing a tape never makes anything look safer,
// and only a confirmed arrival does. For snapshots, chains.go says what protects what.
type Exposure struct {
	Amount        // what has every copy in one place
	Of     Amount // everything that is on tape
	// Places has the same amount by place, without the places where nothing is at risk.
	Places []PlaceExposure
	// AfterNextTrip is what stays when everything that is on the way or on the next
	// trip has arrived. A copy that a job still makes for the trip is complete then.
	AfterNextTrip Amount
}

// Amount is a number of volumes with the bytes on one copy of each.
type Amount struct {
	Volumes int
	Bytes   int64
}

func (a *Amount) add(bytes int64) {
	a.Volumes++
	a.Bytes += bytes
}

// PlaceExposure is the amount that has every copy in one place.
type PlaceExposure struct {
	Place string // id
	Amount
}

// Exposure adds up the volumes. It reads no files: the size of a volume is what its
// first copy uses.
func (t *Tx) Exposure() (Exposure, error) {
	if err := t.prepare(); err != nil {
		return Exposure{}, err
	}
	var result Exposure
	byPlace := map[string]*Amount{}
	next, _ := t.next()
	for _, v := range t.volumes {
		var first *gen.Tape
		for n := int64(1); n <= 3 && first == nil; n++ {
			first = t.current(v.ID, n)
		}
		if first == nil || first.WrittenAt == nil {
			continue // all of it is lost, or nothing was written yet
		}
		if _, elsewhere := t.protects(v.ID); elsewhere {
			continue // it would count twice
		}
		result.Of.add(first.UsedBytes)
		if place, bytes := t.atRisk(v.ID, first, nil); place != "" {
			result.add(bytes)
			if byPlace[place] == nil {
				byPlace[place] = &Amount{}
			}
			byPlace[place].add(bytes)
		}
		if place, bytes := t.atRisk(v.ID, first, next); place != "" {
			result.AfterNextTrip.add(bytes)
		}
	}
	for _, p := range t.places {
		if amount := byPlace[p.Slug]; amount != nil {
			result.Places = append(result.Places, PlaceExposure{p.Slug, *amount})
		}
	}
	return result, nil
}

// atRisk returns the place where every copy of a volume is, or "" if there are two, and how much
// would be gone with it. first is the first copy that counts. Older copies at another place have a
// part of it, so only the rest is at risk. With after, it answers for the time when that trip and all
// others have arrived.
func (t *Tx) atRisk(volume int64, first *gen.Tape, after *trip) (place string, bytes int64) {
	rows, _ := t.protects(volume)
	if rows == nil {
		rows = slices.DeleteFunc(slices.Clone(t.tapes), func(row *gen.Tape) bool {
			return row.VolumeID == nil || *row.VolumeID != volume || row.PartOf != nil
		})
	}
	if place = t.onlyPlace(rows, after); place == "" {
		return "", 0
	}
	from, to := t.span(first)
	bytes = first.UsedBytes
	everything := true
	var safe []*gen.Tape
	for n := from; n <= to; n++ {
		older := slices.DeleteFunc(t.older(first), func(row *gen.Tape) bool {
			return !t.has(row, n) || !t.complete(row) || t.onlyPlace(append(slices.Clone(rows), row), after) != ""
		})
		everything = everything && slices.ContainsFunc(older, func(row *gen.Tape) bool { return same(row, first) && t.lacks[row.ID] == 0 })
		if len(older) > 0 && !slices.Contains(safe, older[0]) {
			safe = append(safe, older[0])
			bytes -= older[0].UsedBytes
		}
	}
	if everything {
		return "", 0
	}
	return place, max(bytes, 0)
}

// onlyPlace returns the place where all of these tapes are that count, or "" if they are in two.
func (t *Tx) onlyPlace(rows []*gen.Tape, after *trip) string {
	var complete, rest [][]string
	for _, row := range rows {
		if Condition(row.Condition) != OK {
			continue
		}
		places := []string{t.at(row)}
		switch on := t.travelling(row); {
		case after != nil && after.index(row) >= 0:
			complete = append(complete, []string{after.ToPlace})
			continue
		case on != nil && after != nil:
			places = []string{on.ToPlace}
		case on != nil:
			places = append(places, on.ToPlace)
		}
		if t.complete(row) {
			complete = append(complete, places)
		} else if row.VolumeUuid != nil {
			rest = append(rest, places)
		}
	}
	if complete == nil {
		complete = rest
	}
	if complete == nil {
		return ""
	}
	// The first one is where a single tape on the way comes from.
	for _, place := range complete[0] {
		if !slices.ContainsFunc(complete, func(places []string) bool { return !slices.Contains(places, place) }) {
			return place
		}
	}
	return ""
}
