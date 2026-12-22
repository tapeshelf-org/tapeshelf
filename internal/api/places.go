package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// Place is a place in JSON.
type Place struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	HasDrive   bool   `json:"has_drive"`
	DistanceKm *int   `json:"distance_km"`
	Tapes      int    `json:"tapes"`
	Version    int64  `json:"version"`
}

// Trip is a trip in JSON.
type Trip struct {
	ID        int64             `json:"id"`
	From      string            `json:"from"`
	To        string            `json:"to"`
	Date      string            `json:"date"`
	State     library.TripState `json:"state"`
	Tapes     []TripTape        `json:"tapes"`
	Proposed  bool              `json:"proposed"`
	Suggested []string          `json:"suggested"`
	BringBack []string          `json:"bring_back"`
	Version   int64             `json:"version"`
}

// TripTape is a tape on a trip in JSON.
type TripTape struct {
	Tape      string     `json:"tape"`
	Ready     bool       `json:"ready"`
	ArrivedAt *time.Time `json:"arrived_at"`
}

// Exposure is what has every copy in one place, in JSON.
type Exposure struct {
	Volumes       int             `json:"volumes"`
	OfVolumes     int             `json:"of_volumes"`
	Bytes         int64           `json:"bytes"`
	OfBytes       int64           `json:"of_bytes"`
	Places        []PlaceExposure `json:"places"`
	AfterNextTrip Amount          `json:"after_next_trip"`
}

// PlaceExposure is the part of an Exposure that is in one place.
type PlaceExposure struct {
	Place   string `json:"place"`
	Volumes int    `json:"volumes"`
	Bytes   int64  `json:"bytes"`
}

// Amount is a number of volumes with their bytes.
type Amount struct {
	Volumes int   `json:"volumes"`
	Bytes   int64 `json:"bytes"`
}

func toPlace(p library.Place) Place {
	return Place{ID: p.ID, Name: p.Name, HasDrive: p.HasDrive, DistanceKm: p.DistanceKm, Tapes: p.Tapes, Version: p.Version}
}

func toTrip(t library.Trip) Trip {
	result := Trip{
		ID: t.ID, From: t.From, To: t.To, State: t.State, Proposed: t.Proposed, Version: t.Version,
		Tapes:     each(t.Tapes, func(one library.TripTape) TripTape { return TripTape{one.Tape, one.Ready, utc(one.ArrivedAt)} }),
		Suggested: each(t.Suggested, same[string]), BringBack: each(t.BringBack, same[string]),
	}
	if !t.Date.IsZero() {
		result.Date = t.Date.Format(time.DateOnly)
	}
	return result
}

func toExposure(e library.Exposure) Exposure {
	return Exposure{
		Volumes: e.Volumes, OfVolumes: e.Of.Volumes, Bytes: e.Bytes, OfBytes: e.Of.Bytes,
		Places:        each(e.Places, func(p library.PlaceExposure) PlaceExposure { return PlaceExposure{p.Place, p.Volumes, p.Bytes} }),
		AfterNextTrip: Amount(e.AfterNextTrip),
	}
}

// distanceChange is the field distance_km of a request, for which null means something else
// than no field.
type distanceChange struct {
	set bool
	km  *int
}

func (d *distanceChange) UnmarshalJSON(data []byte) error {
	d.set = true
	return inField("distance_km", json.Unmarshal(data, &d.km))
}

// change returns what library.PlaceChanges wants.
func (d distanceChange) change() **int {
	if !d.set {
		return nil
	}
	return &d.km
}

func (a *API) listPlaces(r *http.Request) (*response, error) {
	places, err := a.app.Places(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(places, toPlace))
}

func (a *API) createPlace(r *http.Request) (*response, error) {
	var body struct {
		Name       *string        `json:"name"`
		DistanceKm distanceChange `json:"distance_km"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	p, err := a.app.AddPlace(r.Context(), library.PlaceChanges{Name: body.Name, Distance: body.DistanceKm.change()})
	if err != nil {
		return nil, err
	}
	return created(toPlace(p))
}

func (a *API) updatePlace(r *http.Request) (*response, error) {
	var body struct {
		Version    int64          `json:"version"`
		Name       *string        `json:"name"`
		DistanceKm distanceChange `json:"distance_km"`
		HasDrive   *bool          `json:"has_drive"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	set := library.PlaceChanges{Name: body.Name, Distance: body.DistanceKm.change(), HasDrive: body.HasDrive}
	p, err := a.app.EditPlace(r.Context(), r.PathValue("id"), body.Version, set)
	if err != nil {
		return nil, err
	}
	return ok(toPlace(p))
}

func (a *API) deletePlace(r *http.Request) (*response, error) {
	if err := a.app.DeletePlace(r.Context(), r.PathValue("id")); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) listTrips(r *http.Request) (*response, error) {
	trips, err := a.app.Trips(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(each(trips, toTrip))
}

func (a *API) nextTrip(r *http.Request) (*response, error) {
	return trip(a.app.NextTrip(r.Context()))
}

func trip(t library.Trip, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	return ok(toTrip(t))
}

func (a *API) updateTrip(r *http.Request) (*response, error) {
	var body struct {
		Version int64     `json:"version"`
		From    *string   `json:"from"`
		To      *string   `json:"to"`
		Date    *string   `json:"date"`
		Tapes   *[]string `json:"tapes"`
	}
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	set := library.TripChanges{From: body.From, To: body.To, Date: body.Date, Tapes: body.Tapes}
	return trip(a.app.EditTrip(r.Context(), id, body.Version, set))
}

// someTapes is the body of a request about some or all tapes of a trip.
type someTapes struct {
	Tapes *[]string `json:"tapes"`
}

func (a *API) packTrip(r *http.Request) (*response, error) {
	var body struct {
		Tapes   *[]string `json:"tapes"`
		Version int64     `json:"version"`
	}
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return trip(a.app.PackTrip(r.Context(), id, body.Version, body.Tapes))
}

func (a *API) arriveTrip(r *http.Request) (*response, error) {
	var body someTapes
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return trip(a.app.ArriveTrip(r.Context(), id, body.Tapes))
}

func (a *API) arriveTape(r *http.Request) (*response, error) {
	var body struct {
		Place string `json:"place"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.ArriveTape(r.Context(), r.PathValue("id"), body.Place)
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) exposure(r *http.Request) (*response, error) {
	e, err := a.app.Exposure(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toExposure(e))
}
