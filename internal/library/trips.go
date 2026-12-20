package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Trip takes tapes from one place to another.
//
// The next trip begins as a proposal: which tapes belong somewhere else follows from
// the tapes, so the proposal changes with them. It is stored when somebody changes or
// packs it. From then on only the user changes it, so that the list does not change
// while somebody is packing. Tapes that should go the same way since then are in
// Suggested.
type Trip struct {
	ID   int64
	From string // id of a place, like To
	To   string // "" if there is only one place
	// Date is the day at midnight in the time zone of the process: the planned one, and
	// after packing the one on which the trip was packed. The zero time means that nobody
	// has chosen one.
	Date  time.Time
	State TripState
	Tapes []TripTape
	// Proposed is true until somebody changes or packs the trip.
	Proposed bool
	// Suggested are tapes that should go the same way and are not in Tapes. Only a
	// planned trip has some.
	Suggested []string
	// BringBack are the tapes at To that belong to From. They are for another trip,
	// because a trip goes one way. Only a planned trip has some.
	BringBack []string
	Version   int64
}

// TripState says how far a trip is. It follows from the tapes.
type TripState string

const (
	TripPlanned TripState = "planned"
	TripPacked  TripState = "packed"  // some tape is on the way
	TripArrived TripState = "arrived" // nobody waits for a tape
)

// TripTape is a tape on a trip.
type TripTape struct {
	Tape string
	// Ready means that it can be packed. A tape that a job is still going to write is
	// on the planned trip too.
	Ready     bool
	ArrivedAt *time.Time
}

// TripChanges are what the user can change in a trip. A nil field stays as it is.
type TripChanges struct {
	From, To *string
	Date     *string   // such as "2026-12-24", or "" for none
	Tapes    *[]string // all tapes of the trip
}

// trip is a row with its tapes.
type trip struct {
	gen.Trip
	tapes []tripTape
}

type tripTape struct {
	row       *gen.Tape
	ArrivedAt *int64
}

func (p *trip) index(row *gen.Tape) int {
	return slices.IndexFunc(p.tapes, func(one tripTape) bool { return one.row == row })
}

// awaited says whether somebody still has to confirm that a tape has arrived.
func (p *trip) awaited(one tripTape) bool {
	return p.PackedAt != nil && one.ArrivedAt == nil && !gone(one.row)
}

func (p *trip) state() TripState {
	switch {
	case p.PackedAt == nil:
		return TripPlanned
	case slices.ContainsFunc(p.tapes, p.awaited):
		return TripPacked
	}
	return TripArrived
}

func (t *Tx) loadTrips() error {
	rows, err := t.q.ListTrips(t.ctx)
	if err != nil {
		return err
	}
	tapes, err := t.q.ListTripTapes(t.ctx)
	for _, r := range rows {
		one := &trip{Trip: r}
		for _, tape := range tapes {
			// A number whose format has failed is not a tape any more.
			if row := t.row(&tape.TapeID); tape.TripID == r.ID && row.VolumeID != nil {
				one.tapes = append(one.tapes, tripTape{row, tape.ArrivedAt})
			}
		}
		t.trips = append(t.trips, one)
	}
	return err
}

// travelling returns the trip on which a tape is now, or nil.
func (t *Tx) travelling(row *gen.Tape) *trip {
	for _, p := range t.trips {
		if i := p.index(row); i >= 0 && p.awaited(p.tapes[i]) {
			return p
		}
	}
	return nil
}

// planned returns the stored trip that nobody has packed, or nil.
func (t *Tx) planned() *trip {
	for _, p := range t.trips {
		if p.PackedAt == nil {
			return p
		}
	}
	return nil
}

// next returns the next trip: the stored one, or else the proposal. Call prepare first.
func (t *Tx) next() (p *trip, proposed bool) {
	if p := t.planned(); p != nil {
		return p, false
	}
	p = &trip{Trip: gen.Trip{ID: 1, Version: 1}}
	for _, other := range t.trips {
		p.ID = max(p.ID, other.ID+1)
	}
	p.FromPlace, p.ToPlace, p.tapes = t.propose()
	return p, true
}

// propose chooses the next trip: one that can start now before one that cannot, then
// one that starts at the drive, because the copies are made there, then the one with
// the most tapes.
func (t *Tx) propose() (from, to string, tapes []tripTape) {
	from = t.home()
	for _, p := range t.places {
		if p.Slug != from && (to == "" || t.isForCopies(p.Slug) && !t.isForCopies(to)) {
			to = p.Slug
		}
	}
	type rank struct{ ready, home, tapes int }
	var best rank
	for _, a := range t.places {
		for _, b := range t.places {
			wanted := t.wanted(a.Slug, b.Slug, t.now)
			r := rank{tapes: len(wanted), home: int(a.HasDrive)}
			if slices.ContainsFunc(wanted, func(one tripTape) bool { return t.mayLeave(one.row, a.Slug) == nil }) {
				r.ready = 1
			}
			better := cmp.Or(cmp.Compare(r.ready, best.ready), cmp.Compare(r.home, best.home), cmp.Compare(r.tapes, best.tapes)) > 0
			if len(wanted) > 0 && better {
				best, from, to, tapes = r, a.Slug, b.Slug, wanted
			}
		}
	}
	return from, to, tapes
}

func (t *Tx) isForCopies(place string) bool {
	for _, places := range t.copyPlaces {
		if slices.Contains(places, place) {
			return true
		}
	}
	return false
}

// wanted returns the tapes at one place that belong to another one on a day.
func (t *Tx) wanted(from, to string, day time.Time) []tripTape {
	if from == to || to == "" { // "" is also what goesTo returns for no opinion
		return nil
	}
	var tapes []tripTape
	for _, row := range t.tapes {
		if row.VolumeID != nil && !gone(row) && t.at(row) == from && t.travelling(row) == nil && t.goesTo(row, day) == to {
			tapes = append(tapes, tripTape{row: row})
		}
	}
	return tapes
}

// goesTo is like belongs, but a copy that is still being made already goes where it
// will belong. It is not ready before it is complete.
func (t *Tx) goesTo(row *gen.Tape, day time.Time) string {
	if Condition(row.Condition) == OK && !t.complete(row) && t.at(row) == t.home() {
		// The copy of a volume that still gets files grows with it, except for a chain of snapshots.
		if first := t.current(*row.VolumeID, 1); first != nil && first.FullAt == nil && !t.isChain(t.volume(row.VolumeID)) {
			return ""
		}
		return t.keptAt(row)
	}
	place, _ := t.belongs(row, day)
	return place
}

const day = "2006-01-02"

// date is Trip.Date. The row keeps the planned day of a trip that was packed.
func (p *trip) date() time.Time {
	if p.PackedAt != nil {
		y, m, d := time.Unix(*p.PackedAt, 0).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	}
	d, err := time.ParseInLocation(day, p.Day, time.Local)
	if err != nil { // it is empty
		return time.Time{}
	}
	return d
}

func (t *Tx) viewTrip(p *trip, proposed bool) Trip {
	result := Trip{
		ID: p.ID, From: p.FromPlace, To: p.ToPlace, Date: p.date(), State: p.state(), Proposed: proposed, Version: p.Version,
	}
	for _, one := range p.tapes {
		ready := p.PackedAt != nil || t.mayLeave(one.row, p.FromPlace) == nil
		result.Tapes = append(result.Tapes, TripTape{Tape: number(one.row), Ready: ready, ArrivedAt: moment(one.ArrivedAt)})
	}
	slices.SortFunc(result.Tapes, func(a, b TripTape) int { return cmp.Compare(a.Tape, b.Tape) })
	if p.PackedAt != nil {
		return result
	}
	on := p.date()
	if on.Before(t.now) {
		on = t.now
	}
	for _, one := range t.wanted(p.FromPlace, p.ToPlace, on) {
		if p.index(one.row) < 0 {
			result.Suggested = append(result.Suggested, number(one.row))
		}
	}
	for _, one := range t.wanted(p.ToPlace, p.FromPlace, on) {
		result.BringBack = append(result.BringBack, number(one.row))
	}
	return result
}

// saveTrip stores a trip and its tapes. Its version grows once in a transaction.
func (t *Tx) saveTrip(p *trip) error {
	if !slices.Contains(t.changedTrips, p.ID) {
		p.Version++
		t.changedTrips = append(t.changedTrips, p.ID)
	}
	if !slices.Contains(t.trips, p) {
		t.trips = append(t.trips, p)
	}
	if err := t.q.SetTrip(t.ctx, gen.SetTripParams(p.Trip)); err != nil {
		return err
	}
	if err := t.q.DeleteTripTapes(t.ctx, p.ID); err != nil {
		return err
	}
	for _, one := range p.tapes {
		if err := t.q.AddTripTape(t.ctx, gen.AddTripTapeParams{TripID: p.ID, TapeID: one.row.ID, ArrivedAt: one.ArrivedAt}); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) deleteTrip(p *trip) error {
	t.trips = slices.DeleteFunc(t.trips, func(other *trip) bool { return other == p })
	if !slices.Contains(t.changedTrips, p.ID) {
		t.changedTrips = append(t.changedTrips, p.ID)
	}
	return t.q.DeleteTrip(t.ctx, p.ID)
}

// Trips returns all trips that somebody has planned or packed. The newest comes first.
func (t *Tx) Trips() ([]Trip, error) {
	if err := t.prepare(); err != nil {
		return nil, err
	}
	var all []Trip
	for _, p := range slices.Backward(t.trips) {
		all = append(all, t.viewTrip(p, false))
	}
	return all, nil
}

// NextTrip returns the trip that nobody has packed. There always is one, but it can be
// a proposal without tapes.
func (t *Tx) NextTrip() (Trip, error) {
	if err := t.prepare(); err != nil {
		return Trip{}, err
	}
	p, proposed := t.next()
	return t.viewTrip(p, proposed), nil
}

// Trip returns one trip, or a fault.NotFound.
func (t *Tx) Trip(id int64) (Trip, error) {
	p, proposed, err := t.trip(id)
	if err != nil {
		return Trip{}, err
	}
	return t.viewTrip(p, proposed), nil
}

func (t *Tx) trip(id int64) (p *trip, proposed bool, err error) {
	if err := t.prepare(); err != nil {
		return nil, false, err
	}
	for _, p := range t.trips {
		if p.ID == id {
			return p, false, nil
		}
	}
	if p, proposed := t.next(); p.ID == id {
		return p, proposed, nil
	}
	return nil, false, fault.New(fault.NotFound, "There is no trip %d.", id)
}

// EditTrip changes a trip. After it was packed, only its tapes can change: one that was
// forgotten is put on it, and one that stayed is taken off. Without any tape left, the
// trip was not packed after all, and it is gone.
func (t *Tx) EditTrip(id, version int64, set TripChanges) (Trip, error) {
	p, _, err := t.trip(id)
	if err != nil {
		return Trip{}, err
	}
	if err := fault.CheckVersion(p.Version, version); err != nil {
		return Trip{}, err
	}
	if p.PackedAt != nil && (set.From != nil || set.To != nil || set.Date != nil) {
		return Trip{}, fault.New(fault.Conflict, "Trip %d was packed, so only its tapes can change.", id)
	}
	if set.Date != nil {
		if _, err := time.Parse(day, *set.Date); err != nil && *set.Date != "" {
			return Trip{}, fault.Invalid("date", `must be a day such as "2026-12-24", or empty.`)
		}
		p.Day = *set.Date
	}
	if set.From != nil || set.To != nil {
		if err := t.route(p, set); err != nil {
			return Trip{}, err
		}
	}
	if set.Tapes != nil {
		if err := t.load(p, *set.Tapes); err != nil {
			return Trip{}, err
		}
	}
	if p.PackedAt != nil && len(p.tapes) == 0 {
		if err := t.deleteTrip(p); err != nil {
			return Trip{}, err
		}
		return t.NextTrip()
	}
	if err := t.saveTrip(p); err != nil {
		return Trip{}, err
	}
	return t.viewTrip(p, false), nil
}

// route changes where a trip goes. Other tapes go there, so it gets a new proposal.
//
// A new end that is the other end already turns the trip around, if the request does not
// say anything about the other one. With two places there is no other way to do it.
func (t *Tx) route(p *trip, set TripChanges) error {
	from, to := p.FromPlace, p.ToPlace
	if set.To == nil && set.From != nil && *set.From == to {
		set.To = &from
	}
	if set.From == nil && set.To != nil && *set.To == from {
		set.From = &to
	}
	for _, one := range []struct {
		field string
		place *string
		to    *string
	}{{"from", &p.FromPlace, set.From}, {"to", &p.ToPlace, set.To}} {
		if one.to == nil {
			continue
		}
		if _, err := t.place(*one.to); err != nil {
			return notAPlace(one.field, *one.to)
		}
		*one.place = *one.to
	}
	if p.FromPlace == p.ToPlace {
		return fault.Invalid("to", "must be another place than from.")
	}
	if p.FromPlace == from && p.ToPlace == to {
		return nil
	}
	on := p.date()
	if on.Before(t.now) {
		on = t.now
	}
	p.tapes = t.wanted(p.FromPlace, p.ToPlace, on)
	return nil
}

// load replaces the tapes of a trip. One that has arrived stays on it.
func (t *Tx) load(p *trip, numbers []string) error {
	var tapes []tripTape
	for _, one := range p.tapes {
		if one.ArrivedAt != nil {
			tapes = append(tapes, one)
		}
	}
	for _, n := range numbers {
		i := slices.IndexFunc(t.tapes, func(row *gen.Tape) bool { return row.VolumeID != nil && number(row) == n })
		if i < 0 {
			return fault.Invalid("tapes", fmt.Sprintf("has %q, which is not a tape.", n))
		}
		row := t.tapes[i]
		if slices.ContainsFunc(tapes, func(one tripTape) bool { return one.row == row }) {
			continue
		}
		// A lost tape that was on the trip may stay there.
		if at := p.index(row); at >= 0 && p.PackedAt != nil {
			tapes = append(tapes, p.tapes[at])
			continue
		}
		if p.PackedAt != nil {
			if err := t.mayLeave(row, p.FromPlace); err != nil {
				return err
			}
		} else if gone(row) || t.at(row) != p.FromPlace || t.travelling(row) != nil {
			// The reason is never that the tape is not ready yet.
			return t.mayLeave(row, p.FromPlace)
		}
		tapes = append(tapes, tripTape{row: row})
	}
	changed := slices.Clone(p.tapes)
	p.tapes = tapes
	if p.PackedAt != nil {
		for _, one := range append(changed, tapes...) {
			t.changed(one.row)
		}
	}
	return nil
}

// Pack records that the tapes of the next trip have left. numbers are those that
// somebody has really packed, and nil means all that are ready. The tapes keep their
// place until somebody confirms that they have arrived. version is the one that somebody
// has looked at; 0 compares nothing.
func (t *Tx) Pack(id, version int64, numbers *[]string) (Trip, error) {
	p, _, err := t.trip(id)
	if err != nil {
		return Trip{}, err
	}
	if p.PackedAt != nil {
		return Trip{}, fault.New(fault.Conflict, "Trip %d was packed already.", id)
	}
	if version != 0 {
		if err := fault.CheckVersion(p.Version, version); err != nil {
			return Trip{}, err
		}
	}
	if numbers != nil {
		if err := t.load(p, *numbers); err != nil {
			return Trip{}, err
		}
		for _, one := range p.tapes {
			if err := t.mayLeave(one.row, p.FromPlace); err != nil {
				return Trip{}, err
			}
		}
	} else {
		p.tapes = slices.DeleteFunc(p.tapes, func(one tripTape) bool { return t.mayLeave(one.row, p.FromPlace) != nil })
	}
	if len(p.tapes) == 0 {
		return Trip{}, fault.New(fault.Conflict, "There is no tape on trip %d that can be packed.", id)
	}
	p.PackedAt = new(t.now.Unix())
	if err := t.saveTrip(p); err != nil {
		return Trip{}, err
	}
	for _, one := range p.tapes {
		t.changed(one.row)
	}
	return t.viewTrip(p, false), nil
}

// ArriveTrip records that tapes of a packed trip have arrived: those with the numbers,
// or with nil all for which somebody still waits. To say it twice changes nothing.
func (t *Tx) ArriveTrip(id int64, numbers *[]string) (Trip, error) {
	p, _, err := t.trip(id)
	if err != nil {
		return Trip{}, err
	}
	if p.PackedAt == nil {
		return Trip{}, fault.New(fault.Conflict, "Trip %d was not packed yet.", id)
	}
	if numbers != nil {
		for _, n := range *numbers {
			if !slices.ContainsFunc(p.tapes, func(one tripTape) bool { return number(one.row) == n }) {
				return Trip{}, fault.Invalid("tapes", fmt.Sprintf("has %q, which is not on this trip.", n))
			}
		}
	}
	for _, one := range slices.Clone(p.tapes) {
		if one.ArrivedAt != nil || numbers == nil && !p.awaited(one) || numbers != nil && !slices.Contains(*numbers, number(one.row)) {
			continue
		}
		if err := t.moveTo(one.row, p.ToPlace); err != nil {
			return Trip{}, err
		}
	}
	return t.viewTrip(p, false), nil
}

// query runs f in a transaction that only reads, and change in one that writes.
func query[T any](ctx context.Context, l *Library, f func(*Tx) (T, error)) (result T, err error) {
	err = l.read(ctx, func(t *Tx) error {
		result, err = f(t)
		return err
	})
	return result, err
}

func change[T any](ctx context.Context, l *Library, f func(*Tx) (T, error)) (result T, err error) {
	err = l.Change(ctx, func(t *Tx) error {
		result, err = f(t)
		return err
	})
	return result, err
}

// The methods below run those of Tx in a transaction of their own.

// Places returns all places. The oldest comes first.
func (l *Library) Places(ctx context.Context) ([]Place, error) {
	return query(ctx, l, func(t *Tx) ([]Place, error) { return t.Places(), nil })
}

// AddPlace adds a place.
func (l *Library) AddPlace(ctx context.Context, set PlaceChanges) (Place, error) {
	return change(ctx, l, func(t *Tx) (Place, error) { return t.AddPlace(set) })
}

// EditPlace changes a place. version is the one on which the changes are based.
func (l *Library) EditPlace(ctx context.Context, id string, version int64, set PlaceChanges) (Place, error) {
	return change(ctx, l, func(t *Tx) (Place, error) { return t.EditPlace(id, version, set) })
}

// DeletePlace removes a place where nothing is.
func (l *Library) DeletePlace(ctx context.Context, id string) error {
	return l.Change(ctx, func(t *Tx) error { return t.DeletePlace(id) })
}

// Trips returns all trips that somebody has planned or packed. The newest comes first.
func (l *Library) Trips(ctx context.Context) ([]Trip, error) {
	return query(ctx, l, (*Tx).Trips)
}

// NextTrip returns the trip that nobody has packed, or a proposal for it.
func (l *Library) NextTrip(ctx context.Context) (Trip, error) {
	return query(ctx, l, (*Tx).NextTrip)
}

// Trip returns one trip, or a fault.NotFound.
func (l *Library) Trip(ctx context.Context, id int64) (Trip, error) {
	return query(ctx, l, func(t *Tx) (Trip, error) { return t.Trip(id) })
}

// EditTrip changes a trip. version is the one on which the changes are based.
func (l *Library) EditTrip(ctx context.Context, id, version int64, set TripChanges) (Trip, error) {
	return change(ctx, l, func(t *Tx) (Trip, error) { return t.EditTrip(id, version, set) })
}

// Pack records that the tapes of a trip have left. version is the one that the user has
// seen, or 0.
func (l *Library) Pack(ctx context.Context, id, version int64, tapes *[]string) (Trip, error) {
	return change(ctx, l, func(t *Tx) (Trip, error) { return t.Pack(id, version, tapes) })
}

// ArriveTrip records that tapes of a trip have arrived.
func (l *Library) ArriveTrip(ctx context.Context, id int64, tapes *[]string) (Trip, error) {
	return change(ctx, l, func(t *Tx) (Trip, error) { return t.ArriveTrip(id, tapes) })
}

// Arrive records that somebody has a tape in the hand at a place.
func (l *Library) Arrive(ctx context.Context, tape, place string) (Tape, error) {
	return change(ctx, l, func(t *Tx) (Tape, error) { return t.Arrive(tape, place) })
}

// Exposure says how much has every copy in one place.
func (l *Library) Exposure(ctx context.Context) (Exposure, error) {
	return query(ctx, l, (*Tx).Exposure)
}
