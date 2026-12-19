package app

import "time"

// Place is where tapes are kept. It has no address: only a name that the household
// understands.
type Place struct {
	ID         string // such as "family-house"
	Name       string
	HasDrive   bool
	DistanceKm *int // nil if the user has not said it
	Tapes      int  // how many are there now
}

// Trip takes tapes from one place to another.
type Trip struct {
	ID       int64
	From, To string    // ids of places
	Date     time.Time // only the day counts
	State    TripState
	Tapes    []TripTape
}

// TripState says how far a trip is.
type TripState string

const (
	TripPlanned TripState = "planned"
	TripPacked  TripState = "packed"
	TripArrived TripState = "arrived"
)

// TripTape is a tape on a trip.
type TripTape struct {
	Tape      string
	Ready     bool       // false while a job still has to write it
	ArrivedAt *time.Time // nil until somebody has confirmed it
}
