package library_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// exposed compares the exposure, such as "7/9 home=7 after 6". Every volume has 400
// bytes.
func (s *shelf) exposed(want string) {
	s.Helper()
	e, err := s.Exposure(s.Context())
	s.must(err)
	got := fmt.Sprintf("%d/%d", e.Volumes, e.Of.Volumes)
	for _, p := range e.Places {
		got += fmt.Sprintf(" %s=%d", p.Place, p.Volumes)
		if p.Bytes != int64(p.Volumes)*400 {
			s.Errorf("%s has %d bytes", p.Place, p.Bytes)
		}
	}
	s.want("exposed", fmt.Sprintf("%s after %d", got, e.AfterNextTrip.Volumes), want)
	if e.Bytes != int64(e.Volumes)*400 || e.Of.Bytes != int64(e.Of.Volumes)*400 || e.AfterNextTrip.Bytes != int64(e.AfterNextTrip.Volumes)*400 {
		s.Errorf("the bytes are %+v", e)
	}
}

// The everyday state of the mockups: nine volumes, of which two have a copy at the
// family house, and a job is going to make T106.
func TestExposureOfTheOverview(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.exposed("0/0 after 0")
	s.pairs(2)
	for range 7 {
		s.full(ps5(0, 1))
	}
	s.exposed("9/9 home=9 after 7")
	s.pack(1)
	s.must(s.arrived(1))
	s.exposed("7/9 home=7 after 7")
	_, id := s.reserve(ps5(6, 2))
	s.want("the queued copy", id, "T106")
	s.exposed("7/9 home=7 after 6")
}

func TestExposureFollowsThePlaces(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(1)
	s.exposed("1/1 home=1 after 0") // two copies, and one fire takes both
	s.pack(1)
	s.exposed("1/1 home=1 after 0") // nobody knows yet that it has arrived
	s.must(s.arrived(1))
	s.exposed("0/1 after 0")

	// The first copy goes there too. While it is on the way, it can already be there.
	s.pack(2, "T001")
	s.exposed("1/1 family-house=1 after 1")
	s.must(s.arrived(2))
	s.exposed("1/1 family-house=1 after 1")
	_, err := s.Arrive(t.Context(), "T001", "office")
	s.must(err)
	s.exposed("0/1 after 0")
	s.do(func(tx *library.Tx) error { return tx.Damage("T101") })
	s.exposed("1/1 office=1 after 1")
	s.do(func(tx *library.Tx) error { return tx.Lose("T001") })
	s.exposed("0/0 after 0") // nothing is left that a fire could take
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Find("T001"), tx.Repair("T101")) })
	s.exposed("0/1 after 0")
	// A lost tape on the way is nowhere.
	s.edit(s.next("3 proposed home>family-house"), library.TripChanges{From: new("office"), To: new("home"), Tapes: &[]string{"T001"}})
	s.pack(3)
	s.do(func(tx *library.Tx) error { return tx.Lose("T001") })
	s.exposed("1/1 family-house=1 after 1")
}

// A copy protects nothing before everything on it was read back.
func TestAnIncompleteCopyProtectsNothing(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.full(ps5(0, 1))
	half := s.write(ps5(1, 2))
	_, err := s.Arrive(t.Context(), half, "family-house")
	s.must(err)
	s.exposed("1/1 home=1 after 1")
	s.do(func(tx *library.Tx) error { return tx.Written(half, tape.Usage{Capacity: 1000, Free: 600}) })
	s.exposed("1/1 home=1 after 1") // its original is full, so something is missing
	written := s.recordUnverified(half)
	s.do(func(tx *library.Tx) error { return tx.Fill(half) })
	s.exposed("1/1 home=1 after 1")
	s.must(s.catalog.Verified(t.Context(), written, catalogtest.Now))
	s.exposed("0/1 after 0")
}
