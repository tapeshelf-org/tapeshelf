package library_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// risk compares the exposure with its bytes, such as "1/105 of 1/105, home 1/105, after 1/5".
func (s *shelf) risk(when, want string) {
	s.Helper()
	e, err := s.Exposure(s.Context())
	s.must(err)
	amount := func(a library.Amount) string { return fmt.Sprintf("%d/%d", a.Volumes, a.Bytes) }
	got := amount(e.Amount) + " of " + amount(e.Of)
	for _, p := range e.Places {
		got += ", " + p.Place + " " + amount(p.Amount)
	}
	s.want(when, got+", after "+amount(e.AfterNextTrip), want)
}

// A recovery has kept T001, because T003 lacks a file that is on it. So that file has a single copy, whatever
// copies T003 has. A tape has 100 bytes here, and a file 5.
func TestExposureOfAKeptTape(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	arrive := func(id, place string) {
		t.Helper()
		_, err := s.Arrive(t.Context(), id, place)
		s.must(err)
	}
	s.readsTape(says("T001", "1-1/1", 1, "games/both"))
	s.readsTape(says("T003", "1-1/1", 5, "games/both").without("games/1"))
	s.readsTape(says("T103", "1-1/2", 6, "games/both").without("games/1"))
	s.want("the tapes", s.roles("T001", "T003", "T103"), "T001 copy 1 of T003, T003 copy 1, T103 copy 2")
	s.risk("with all of them at home", "1/105 of 1/105, home 1/105, after 1/5")
	arrive("T103", "family-house")
	s.risk("with copy 2 somewhere else", "1/5 of 1/105, home 1/5, after 1/5")
	arrive("T001", "family-house")
	s.risk("with the kept tape there", "1/5 of 1/105, family-house 1/5, after 1/5")

	// Without copy 2, the kept tape still has everything but its own file as a second copy.
	s.mark("T103", library.Lost)
	s.risk("without copy 2", "1/10 of 1/105, home 1/5, family-house 1/5, after 1/10")
	s.mark("T001", library.Lost)
	s.risk("without the kept tape", "1/100 of 1/100, home 1/100, after 1/100")
	s.mark("T001", library.OK)

	// On the way to the first copy, it can be in both places.
	trip := s.edit(s.next("1 proposed home>family-house"), library.TripChanges{From: new("family-house"), To: new("home"), Tapes: &[]string{"T001"}})
	s.pack(trip.ID)
	s.risk("on the way", "1/105 of 1/105, home 1/100, family-house 1/5, after 1/105")
}

// Two kept tapes in two places are two copies of what the new tape lacks.
func TestExposureOfTwoKeptTapes(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.readsTape(says("T001", "1-1/1", 1))
	s.readsTape(says("T101", "1-1/2", 2, "games/more"))
	s.readsTape(says("T003", "1-2/1", 5).without("games/1"))
	s.want("the tapes", s.roles("T001", "T101", "T003"), "T001 copy 1 of T003, T101 copy 2 of T003, T003 copy 1")
	s.risk("at home", "1/110 of 1/110, home 1/110, after 1/15")
	_, err := s.Arrive(t.Context(), "T101", "family-house")
	s.must(err)
	s.risk("in two places", "1/15 of 1/110, home 1/10, family-house 1/5, after 1/15")

	// Another volume has both files too, so they are counted there.
	s.readsTape(says("T004", "3-3/1", 6, "games/1", "games/more"))
	s.risk("with another volume", "2/110 of 2/200, home 2/110, after 2/110")
}

// Old tapes of two volumes have the same file, which counts once.
func TestExposureOfAFileOnTwoKeptTapes(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	for _, one := range []said{says("T001", "1-1/1", 1, "games/same"), says("T002", "2-2/1", 2, "games/same"), says("T003", "1-1/1", 3), says("T004", "2-2/1", 4)} {
		s.readsTape(one)
	}
	s.want("the tapes", s.roles("T001", "T002"), "T001 copy 1 of T003, T002 copy 1 of T004")
	s.risk("at home", "2/205 of 2/205, home 2/205, after 2/205")
}

// Somebody accepts that the new tape lacks a file, and keeps the old one.
func TestExposureAfterKeepIt(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	first := s.write(ps5(0, 1))
	s.onTape(first, "games/both")
	s.onTape(first, "games/only")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(first, empty), t.Fill(first)) })
	s.mark(first, library.Damaged)
	next := s.write(ps5(1, 1))
	s.onTape(next, "games/both")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(next, empty), t.Fill(next), t.Complete(next)) })
	old, made := s.tape(first).Row, s.tape(next).Row
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error { // as the rebuild does
		files := catalog.In(t.Context(), q)
		return errors.Join(files.MissUnlessOn(old, made), files.MoveMissing(old, made))
	}))
	s.risk("before", "1/100 of 1/100, home 1/100, after 1/100")
	_, err := s.KeepReplaced(t.Context(), first, 0)
	s.must(err)
	s.want("the kept tape", s.roles(first), first+" copy 2")
	_, err = s.Arrive(t.Context(), first, "family-house")
	s.must(err)
	// The next trip brings it home, because its check is due.
	s.risk("after", "1/5 of 1/105, family-house 1/5, after 1/105")
}
