package library

import (
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Exposure says how much would be gone if one place burned down: the volumes whose
// every copy is in the same place.
//
// Only tapes that count are copies, and one that is not complete protects nothing. A
// tape on the way counts in both places, where it was and where it goes, because
// nobody knows in which one it is. So packing a tape never makes anything look safer,
// and only a confirmed arrival does. For snapshots, chains.go says what protects what.
//
// If the newer tape is lost and only old ones are left, they count with what they have, as copies of nothing
// else; see speakers.
//
// The copies of a volume have the same files, except that an older tape can have some that the newer ones
// lack; see alone.go. Such a file is at risk if the tapes that have it are in one place, wherever the copies
// of the newer tape are.
type Exposure struct {
	Amount        // what has every copy in one place, and the volumes with something like that
	Of     Amount // everything that is on tape
	// Partly is how many volumes of the first number have only some files at risk.
	Partly int
	// Places has the same amount by place, without the places where nothing is at risk. A volume can be
	// in two of them, if a file on an older tape is not where the others are.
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

// Exposure adds up the volumes. The size of a volume is what is on the tape that speaks for it, with what only
// others beside it have; see speakers. It reads no files, except for these; see alone.go.
func (t *Tx) Exposure() (Exposure, error) {
	if err := t.prepare(); err != nil {
		return Exposure{}, err
	}
	var result Exposure
	byPlace := map[string]*Amount{}
	next, _ := t.next()
	speakers := t.speakers()
	for _, first := range speakers {
		if first.WrittenAt == nil {
			continue // nothing was written yet
		}
		if p := t.protects(*first.VolumeID); p.elsewhere && !p.needs(first) {
			continue // it would count twice
		}
		beside, err := t.onlyBeside(first)
		if err != nil {
			return Exposure{}, err
		}
		size := first.UsedBytes
		for _, b := range beside {
			if t.countsBeside(first, b, speakers) {
				size += b.Bytes
			}
		}
		result.Of.add(size)
		risks, err := t.atRisk(first, beside, speakers, nil)
		if err != nil {
			return Exposure{}, err
		}
		if len(risks) > 0 {
			result.add(sum(risks))
			if sum(risks) < size {
				result.Partly++
			}
			for place, bytes := range risks {
				if byPlace[place] == nil {
					byPlace[place] = &Amount{}
				}
				byPlace[place].add(bytes)
			}
		}
		if risks, err = t.atRisk(first, beside, speakers, next); err != nil {
			return Exposure{}, err
		} else if len(risks) > 0 {
			result.AfterNextTrip.add(sum(risks))
		}
	}
	for _, p := range t.places {
		if amount := byPlace[p.Slug]; amount != nil {
			result.Places = append(result.Places, PlaceExposure{p.Slug, *amount})
		}
	}
	return result, nil
}

func sum(risks map[string]int64) (bytes int64) {
	for _, n := range risks {
		bytes += n
	}
	return bytes
}

// atRisk returns how much of a volume would be gone with each place. first is the tape that speaks for it, and
// beside what others have and it lacks. With after, it answers for the time when that trip and all others have
// arrived.
func (t *Tx) atRisk(first *gen.Tape, beside []catalog.Beside, speakers []*gen.Tape, after *trip) (map[string]int64, error) {
	risks, err := t.withFirst(first, beside, after)
	if err != nil {
		return nil, err
	}
	for _, b := range beside {
		if !t.countsBeside(first, b, speakers) {
			continue
		}
		if place := t.onlyPlace(t.those(b.Tapes), after); place != "" {
			risks[place] += b.Bytes
		}
	}
	return risks, nil
}

// withFirst returns how much of what is on the first tape would be gone with each place. That is nothing if
// there are copies of it at two places. Older copies at another place have a part of it, so only the rest is at
// risk.
func (t *Tx) withFirst(first *gen.Tape, beside []catalog.Beside, after *trip) (map[string]int64, error) {
	risks := map[string]int64{}
	var rows []*gen.Tape
	p := t.protects(*first.VolumeID)
	if len(p.holders) == 0 {
		rows = slices.DeleteFunc(slices.Clone(t.tapes), func(row *gen.Tape) bool {
			return row != first && (p.broken || first.PartOf != nil || row.PartOf != nil || row.VolumeID == nil || !equal(row, first))
		})
	}
	copies := append(p.holders, byThemselves(rows)...)
	place := t.onlyPlaceOf(copies, after)
	if place == "" {
		return risks, nil
	}
	older := slices.DeleteFunc(t.oldBeside(first), func(row *gen.Tape) bool {
		return !t.complete(row) || t.onlyPlaceOf(append(slices.Clone(copies), byThemselves([]*gen.Tape{row})...), after) != ""
	})
	// Without the newer tape, nobody knows whether two old ones have the same. So their files say it.
	if i := slices.IndexFunc(older, func(row *gen.Tape) bool {
		return equal(row, first) && (first.PartOf != nil || *row.PartOf != first.ID)
	}); i >= 0 {
		rest, err := t.compared(older[i], []int64{first.ID})
		if err != nil {
			return nil, err
		}
		for _, b := range rest {
			if place := t.onlyPlace(t.those(b.Tapes), after); place != "" {
				risks[place] += b.Bytes
			}
		}
		return risks, nil
	}
	from, to := t.span(first)
	bytes := first.UsedBytes
	everything := true
	var safe []*gen.Tape
	for n := from; n <= to; n++ {
		having := slices.DeleteFunc(slices.Clone(older), func(row *gen.Tape) bool { return !t.has(row, n) })
		everything = everything && slices.ContainsFunc(having, func(row *gen.Tape) bool {
			return *row.PartOf == first.ID && same(row, first) && t.lacks[row.ID] == 0
		})
		if len(having) > 0 && !slices.Contains(safe, having[0]) {
			safe = append(safe, having[0])
			bytes -= max(having[0].UsedBytes-besideOn(having[0], beside), 0)
		}
	}
	if !everything {
		risks[place] = max(bytes, 0)
	}
	return risks, nil
}

// those returns the tapes with some numbers in the table.
func (t *Tx) those(ids []int64) (rows []*gen.Tape) {
	for _, row := range t.tapes {
		if slices.Contains(ids, row.ID) {
			rows = append(rows, row)
		}
	}
	return rows
}

// onlyPlace returns the place where all of these tapes are that count, or "" if they are in two.
func (t *Tx) onlyPlace(rows []*gen.Tape, after *trip) string {
	return t.onlyPlaceOf(byThemselves(rows), after)
}

// byThemselves is for tapes that need no other ones.
func byThemselves(rows []*gen.Tape) (all []holder) {
	for _, row := range rows {
		all = append(all, holder{row, []*gen.Tape{row}})
	}
	return all
}

// onlyPlaceOf returns the place where each of these copies has one of its tapes, or "". A chain on several
// tapes is gone with any of them, so it is at risk at each of their places.
func (t *Tx) onlyPlaceOf(copies []holder, after *trip) string {
	var complete, rest [][]string
	for _, one := range copies {
		if Condition(one.row.Condition) != OK {
			continue
		}
		var places []string
		ready := true
		for _, row := range one.needs {
			switch on := t.travelling(row); {
			case after != nil && after.index(row) >= 0:
				places = append(places, after.ToPlace)
				continue // it is complete by then
			case on != nil && after != nil:
				places = append(places, on.ToPlace)
			case on != nil:
				places = append(places, t.at(row), on.ToPlace)
			default:
				places = append(places, t.at(row))
			}
			ready = ready && t.complete(row)
		}
		if ready {
			complete = append(complete, places)
		} else if one.row.VolumeUuid != nil {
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
