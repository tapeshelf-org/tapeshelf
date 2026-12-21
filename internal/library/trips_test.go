package library_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// newShelfWithPlaces has the places home, family-house and office. Copy 2 of ps5
// belongs to family-house and copy 3 to office. Those of docs have no place.
func newShelfWithPlaces(t *testing.T) *shelf {
	s := newShelf(t)
	s.do(func(tx *library.Tx) error {
		_, err1 := tx.AddPlace(library.PlaceChanges{Name: new("Family house"), Distance: new(new(102))})
		_, err2 := tx.AddPlace(library.PlaceChanges{Name: new("Office")})
		return errors.Join(err1, err2)
	})
	s.copiesBelong("family-house", "office")
	s.published()
	return s
}

func (s *shelf) copiesBelong(places ...string) {
	s.Helper()
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		_, err := library.SetCopyPlaces(s.Context(), q, s.ps5, places)
		return err
	}))
}

// full makes a full tape with 400 bytes on it.
func (s *shelf) full(target library.Target) string {
	s.Helper()
	id := s.write(target)
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written(id, tape.Usage{Capacity: 1000, Free: 600}), t.Fill(id))
	})
	return id
}

// pairs makes the full volumes 1 to n, each with copy 2. The second ones are T101, T102
// and so on.
func (s *shelf) pairs(n int) {
	s.Helper()
	for i := range n {
		s.full(ps5(0, 1))
		s.full(ps5(i+1, 2))
	}
	s.published()
}

// job adds a job that needs tapes.
func (s *shelf) job(state string, tapes ...string) {
	s.Helper()
	s.jobs++
	j := gen.AddJobParams{Kind: "x", Tapes: `["` + strings.Join(tapes, `","`) + `"]`, Params: "{}", State: state, Rank: s.jobs, Access: "read"}
	if state == "scheduled" {
		j.ScheduledAt = new(time.Now().Add(time.Hour).Unix())
	}
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		_, err := q.AddJob(s.Context(), j)
		return err
	}))
}

// describe writes a trip as "1 proposed home>family-house T101 T106(not ready)", with
// what is suggested after "+" and what should come back after "<".
func describe(t library.Trip) string {
	text := fmt.Sprintf("%d %s %s>%s", t.ID, t.State, t.From, t.To)
	if t.Proposed {
		text = strings.Replace(text, "planned", "proposed", 1)
	}
	if !t.Date.IsZero() {
		text += " " + t.Date.Format(time.DateOnly)
	}
	for _, one := range t.Tapes {
		text += " " + one.Tape
		switch {
		case !one.Ready:
			text += "(not ready)"
		case one.ArrivedAt != nil:
			text += "(arrived)"
		}
	}
	for _, id := range t.Suggested {
		text += " +" + id
	}
	for _, id := range t.BringBack {
		text += " <" + id
	}
	return text
}

func (s *shelf) next(want string) library.Trip {
	s.Helper()
	t, err := s.NextTrip(s.Context())
	s.must(err)
	s.want("the next trip", describe(t), want)
	return t
}

// trips compares all stored trips, the newest first.
func (s *shelf) trips(want ...string) {
	s.Helper()
	all, err := s.Trips(s.Context())
	s.must(err)
	var got []string
	for _, t := range all {
		got = append(got, describe(t))
	}
	s.want("the trips", strings.Join(got, "\n"), strings.Join(want, "\n"))
}

// at compares where tapes are, such as "T101 home on 1, T102 family-house".
func (s *shelf) at(want string) {
	s.Helper()
	var got []string
	for one := range strings.SplitSeq(want, ", ") {
		t := s.tape(strings.Fields(one)[0])
		text := t.ID + " " + t.Place
		if t.Trip != 0 {
			text += fmt.Sprint(" on ", t.Trip)
		}
		got = append(got, text)
	}
	s.want("the tapes", strings.Join(got, ", "), want)
}

func (s *shelf) edit(t library.Trip, set library.TripChanges) library.Trip {
	s.Helper()
	after, err := s.EditTrip(s.Context(), t.ID, t.Version, set)
	s.must(err)
	return after
}

func (s *shelf) pack(id int64, tapes ...string) library.Trip {
	s.Helper()
	list := &tapes
	if tapes == nil {
		list = nil
	}
	t, err := s.Pack(s.Context(), id, 0, list)
	s.must(err)
	return t
}

func TestATripFromProposalToArrival(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 18, 12, 0, 0, 0, time.Local)))
		s := newShelfWithPlaces(t)
		defer s.events.Close()
		s.next("1 proposed home>family-house")
		s.pairs(2)
		// The first copies stay where they are, because nobody has said where they belong.
		s.next("1 proposed home>family-house T101 T102")
		s.trips()

		s.pack(1)
		s.want("events", s.published(), "T101 T102 ps5 trip 1")
		s.trips("1 packed home>family-house 2026-12-18 T101 T102")
		s.at("T001 home, T101 home on 1, T102 home on 1")
		s.next("2 proposed home>family-house")

		// It stays on the way, however long nobody says anything.
		time.Sleep(40 * 24 * time.Hour)
		s.trips("1 packed home>family-house 2026-12-18 T101 T102")
		s.at("T101 home on 1, T102 home on 1")
		s.places("home=2 family-house=0 office=0")

		got, err := s.ArriveTrip(t.Context(), 1, &[]string{"T102"})
		s.must(err)
		s.want("after one arrived", describe(got), "1 packed home>family-house 2026-12-18 T101 T102(arrived)")
		s.want("events", s.published(), "T102 ps5 trip 1")
		s.at("T101 home on 1, T102 family-house")
		if at := s.tape("T102").PlacedAt; at == nil || !at.Equal(time.Now()) {
			t.Errorf("its place was confirmed at %v", at)
		}
		got, err = s.ArriveTrip(t.Context(), 1, nil)
		s.must(err)
		s.want("after both arrived", describe(got), "1 arrived home>family-house 2026-12-18 T101(arrived) T102(arrived)")
		s.at("T101 family-house, T102 family-house")
		s.places("home=2 family-house=2 office=0")
		s.published()
		again, err := s.ArriveTrip(t.Context(), 1, nil)
		if err != nil || again.Version != got.Version || s.published() != "" {
			t.Errorf("to say it again changes %+v, %v", again, err)
		}
	})
}

// TestATripKeepsTheDayOfPacking: with the planned day, the pages would say that the tapes have
// left on a day that is still to come.
func TestATripKeepsTheDayOfPacking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 12, 20, 23, 30, 0, 0, time.Local)))
		s := newShelfWithPlaces(t)
		defer s.events.Close()
		s.pairs(3)
		plan := func(id int64, day string) {
			t.Helper()
			trip, err := s.Trip(t.Context(), id)
			s.must(err)
			s.edit(trip, library.TripChanges{Date: &day})
		}
		plan(1, "2026-12-24")
		s.trips("1 planned home>family-house 2026-12-24 T101 T102 T103")
		s.want("packed too early", describe(s.pack(1, "T101")), "1 packed home>family-house 2026-12-20 T101")
		if c, err := s.Case(t.Context(), "T101"); err != nil || c.Trip.Date.Format(time.DateOnly) != "2026-12-20" {
			t.Errorf("the page behind the code on the case has %+v, %v", c.Trip, err)
		}

		plan(2, "2026-12-21")
		time.Sleep(4 * 24 * time.Hour)
		s.pack(2, "T102")
		s.trips("2 packed home>family-house 2026-12-24 T102", "1 packed home>family-house 2026-12-20 T101")
		_, err := s.ArriveTrip(t.Context(), 1, nil)
		s.must(err)
		s.trips("2 packed home>family-house 2026-12-24 T102", "1 arrived home>family-house 2026-12-20 T101(arrived)")
	})
}

// places compares how many tapes are at each place.
func (s *shelf) places(want string) {
	s.Helper()
	all, err := s.Places(s.Context())
	s.must(err)
	var got []string
	for _, p := range all {
		got = append(got, fmt.Sprintf("%s=%d", p.ID, p.Tapes))
	}
	s.want("the places", strings.Join(got, " "), want)
}

func TestWhatCanTravel(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(3)
	s.full(ps5(0, 1))
	unverified := s.write(ps5(4, 2))
	s.recordUnverified(unverified) // something on this one was not read back
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Written(unverified, empty), tx.Fill(unverified)) })
	s.full(ps5(0, 1))
	s.full(ps5(5, 2))
	inDrive := []string{"uuid of T00101L5"}
	s.WatchDrives(func() []string { return inDrive })
	s.job("queued", "T102", "T001")
	s.job("scheduled", "T103")
	s.do(func(tx *library.Tx) error { return tx.Damage("T105") })
	// A number for a copy that a job is going to write.
	s.full(ps5(0, 1))
	_, id := s.reserve(ps5(6, 2))
	s.want("the reserved number", id, "T106")
	// A volume that is still open, and its copy grows with it.
	s.write(ps5(0, 1))
	s.write(ps5(7, 2))
	// T102 stays, because a job needs it here. T105 does not count.
	s.next("1 proposed home>family-house T101(not ready) T103 T104(not ready) T106(not ready)")
	for id, message := range map[string]string{
		"T101": "T101 is in the drive", "T102": "T102 is needed by job #", "T104": "T104 is not complete", "T106": "T106 has not been written yet",
	} {
		_, err := s.Pack(t.Context(), 1, 0, &[]string{"T103", id})
		wantFault(t, err, fault.Conflict, message)
	}
	_, err := s.Pack(t.Context(), 1, 0, &[]string{"T999"})
	wantFault(t, err, fault.BadRequest, `"T999", which is not a tape`)
	_, err = s.Pack(t.Context(), 7, 0, nil)
	wantFault(t, err, fault.NotFound, "no trip 7")
	s.trips()

	s.want("without a list", describe(s.pack(1)), "1 packed home>family-house "+time.Now().Format(time.DateOnly)+" T103")
	_, err = s.Pack(t.Context(), 1, 0, nil)
	wantFault(t, err, fault.Conflict, "was packed already")
	s.next("2 proposed home>family-house T101(not ready) T104(not ready) T106(not ready)")
	_, err = s.Pack(t.Context(), 2, 0, nil)
	wantFault(t, err, fault.Conflict, "no tape on trip 2")

	// The user may also take tapes that belong nowhere else.
	s.want("with other tapes", describe(s.pack(2, "T002", "T105")), "2 packed home>family-house "+time.Now().Format(time.DateOnly)+" T002 T105")
}

// recordUnverified writes a file to a tape without reading it back, and returns what
// to pass to Verified.
func (s *shelf) recordUnverified(id string) []int64 {
	s.Helper()
	ctx := s.Context()
	scan, err := s.catalog.StartScan(ctx, catalogtest.Now)
	s.must(err)
	hash := catalogtest.Hash("a")
	_, err = s.catalog.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: s.ps5, Found: []catalog.Found{{Path: "games/a", Size: 5, ModTime: catalogtest.Now, SHA256: hash}}})
	s.must(err)
	written, err := s.catalog.RecordWritten(ctx, s.tape(id).Row, 1, catalogtest.Now, []catalog.Written{{Size: 5, Content: &catalog.WrittenContent{
		File: 1, Size: 5, ModTime: catalogtest.Now, SHA256: *hash,
	}}})
	s.must(err)
	return written
}

// A list that somebody has looked at does not change while the tapes are packed.
func TestAStoredTripChangesOnlyByHand(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(2)
	// Not years ahead, because by then all tapes have to come back for their check.
	date := time.Now().AddDate(0, 0, 10).Format(time.DateOnly)
	p := s.next("1 proposed home>family-house T101 T102")
	p = s.edit(p, library.TripChanges{Date: &date})
	s.want("with a date", describe(p), "1 planned home>family-house "+date+" T101 T102")
	s.want("events", s.published(), "trip 1")
	s.trips("1 planned home>family-house " + date + " T101 T102")
	s.full(ps5(0, 1))
	s.full(ps5(3, 2))
	s.next("1 planned home>family-house " + date + " T101 T102 +T103")
	_, err := s.EditTrip(t.Context(), 1, 1, library.TripChanges{})
	wantFault(t, err, fault.Conflict, "changed in the meantime")

	p = s.edit(p, library.TripChanges{Tapes: &[]string{"T103", "T101", "T103"}})
	s.want("with other tapes", describe(p), "1 planned home>family-house "+date+" T101 T103 +T102")
	s.must(s.Change(t.Context(), func(tx *library.Tx) error { _, err := tx.Arrive("T103", "office"); return err }))
	s.next("1 planned home>family-house " + date + " T101 +T102")
	p = s.edit(s.next("1 planned home>family-house "+date+" T101 +T102"), library.TripChanges{From: new("office"), Date: new("")})
	s.want("on another way", describe(p), "1 planned office>family-house T103")

	for _, wrong := range []library.TripChanges{
		{Date: new("24.12.2026")}, {Date: new("2026-02-30")}, {From: new("office"), To: new("office")}, {To: new("nowhere")}, {To: new("")}, {Tapes: &[]string{"T1"}},
	} {
		_, err := s.EditTrip(t.Context(), 1, p.Version, wrong)
		wantFault(t, err, fault.BadRequest, "")
	}
	_, err = s.EditTrip(t.Context(), 1, p.Version, library.TripChanges{Tapes: &[]string{"T101"}})
	wantFault(t, err, fault.Conflict, "T101 is at Home and not at Office")
	s.next("1 planned office>family-house T103")
	// Nobody has to empty a trip to get rid of it.
	p = s.edit(p, library.TripChanges{Tapes: &[]string{}})
	s.want("without tapes", describe(p), "1 planned office>family-house +T103")
}

// With two places, every other trip is the way back.
func TestTurnATripAround(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(2)
	s.must(func() error { _, err := s.Arrive(t.Context(), "T102", "family-house"); return err }())
	p := s.next("1 proposed home>family-house T101")
	p = s.edit(p, library.TripChanges{Tapes: &[]string{"T001"}})
	p = s.edit(p, library.TripChanges{From: new("home"), To: new("family-house")})
	s.want("the same way", describe(p), "1 planned home>family-house T001 +T101")
	p = s.edit(p, library.TripChanges{From: new("family-house")})
	s.want("from where it went", describe(p), "1 planned family-house>home <T101")
	p = s.edit(p, library.TripChanges{To: new("family-house")})
	s.want("to where it began", describe(p), "1 planned home>family-house T101")
}

// Somebody has changed the trip while another one looked at the old list.
func TestPackWhatSomebodyHasSeen(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(2)
	p := s.next("1 proposed home>family-house T101 T102")
	s.edit(p, library.TripChanges{To: new("office"), Tapes: &[]string{"T101"}})
	_, err := s.Pack(t.Context(), 1, p.Version, &[]string{"T101", "T102"})
	wantFault(t, err, fault.Conflict, "changed in the meantime")
	s.next("1 planned home>office T101")
	got, err := s.Pack(t.Context(), 1, p.Version+1, &[]string{"T101"})
	s.must(err)
	s.want("with the right version", describe(got), "1 packed home>office "+time.Now().Format(time.DateOnly)+" T101")
}

func TestThreePlaces(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.full(ps5(0, 1))
	s.full(ps5(1, 2))
	s.full(ps5(1, 3))
	s.full(ps5(0, 1))
	s.full(ps5(2, 3))
	// Two belong to the office and one to the family house, and a trip has one end.
	s.next("1 proposed home>office T201 T202")
	s.pack(1, "T201", "T202")
	s.next("2 proposed home>family-house T101")
	// T202 turns up in the wrong place.
	one, err := s.Arrive(t.Context(), "T202", "family-house")
	s.must(err)
	s.want("the place", one.Place, "family-house")
	s.trips("1 packed home>office " + time.Now().Format(time.DateOnly) + " T201")
	s.next("2 proposed home>family-house T101")
	s.pack(2)
	s.must(s.arrived(2))
	s.must(s.arrived(1))
	s.next("3 proposed family-house>office T202")
	s.at("T101 family-house, T201 office, T202 family-house")
}

func (s *shelf) arrived(trip int64) error {
	_, err := s.ArriveTrip(s.Context(), trip, nil)
	return err
}

func TestTapesComeBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelfWithPlaces(t)
		defer s.events.Close()
		s.pairs(3)
		s.pack(1)
		s.must(s.arrived(1))
		s.next("2 proposed home>family-house")
		s.job("queued", "T102")
		s.next("2 proposed family-house>home T102")
		s.full(ps5(0, 1))
		s.full(ps5(4, 2))
		p := s.next("2 proposed home>family-house T104 <T102")
		s.want("it belongs", s.belongs("T102"), "home job")

		// All tapes were formatted today, so in eleven months all have to be checked.
		s.want("a tape in its place", s.belongs("T101"), "family-house copy")
		p = s.edit(p, library.TripChanges{Date: new(time.Now().AddDate(0, 11, 10).Format(time.DateOnly))})
		s.want("a late trip", strings.Join(p.BringBack, " "), "T101 T102 T103")
		time.Sleep(340 * 24 * time.Hour)
		s.want("a tape to check", s.belongs("T101"), "home check")
		s.do(func(tx *library.Tx) error { return tx.Checked("T101") })
		s.want("after its check", s.belongs("T101"), "family-house copy")
	})
}

// Frequent checks shorten the return window, so a copy can stay away between checks.
func TestFrequentChecksShortenTheReturnWindow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newShelfWithPlaces(t)
		defer s.events.Close()
		s.set("checks.every_months", 2)
		s.pairs(1)
		s.pack(1)
		s.must(s.arrived(1))
		s.at("T101 family-house")
		due := s.tape("T101").NextCheckAt
		if due == nil {
			t.Fatal("the copy has no next check")
		}
		for _, tt := range []struct {
			before time.Duration
			want   string
		}{
			{16 * 24 * time.Hour, "family-house copy"},
			{15*24*time.Hour + time.Second, "family-house copy"},
			{15*24*time.Hour - time.Second, "home check"},
			{0, "home check"},
		} {
			time.Sleep(time.Until(due.Add(-tt.before)))
			s.want(fmt.Sprintf("%s before the check", tt.before), s.belongs("T101"), tt.want)
			s.at("T101 family-house") // a return recommendation does not move it
		}
		s.do(func(tx *library.Tx) error { return tx.Checked("T101") })
		s.want("after the check", s.belongs("T101"), "family-house copy")
	})
}

// belongs returns where a tape should be and why.
func (s *shelf) belongs(id string) string {
	s.Helper()
	c, err := s.Case(s.Context(), id)
	s.must(err)
	return strings.TrimSpace(c.Belongs + " " + string(c.Reason))
}

func TestWhereTapesBelong(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(1)
	s.want("a full first copy", s.belongs("T001"), "")
	s.want("a copy", s.belongs("T101"), "family-house copy")
	open := s.write(ps5(0, 1))
	s.want("a tape without files", s.belongs(open), "home more")
	s.do(func(tx *library.Tx) error { return tx.Written(open, empty) })
	s.want("an open tape", s.belongs(open), "home more")

	s.do(func(tx *library.Tx) error { return errors.Join(tx.Fill(open), tx.Lose("T101")) })
	s.want("a lost tape", s.belongs("T101"), "")
	// The new tape is the same copy, so it goes to the same place when it is complete.
	job, _ := s.reserve(ps5(1, 2))
	again := s.formatted(job, s.begin(job, "new").Barcode).ID
	s.want("while it is written", s.belongs(again), "home more")
	s.next("1 proposed home>family-house " + again + "(not ready)")
	s.do(func(tx *library.Tx) error {
		return errors.Join(tx.Written(again, empty), tx.Fill(again), tx.Complete(again))
	})
	s.want("when it is complete", s.belongs(again), "family-house copy")
	s.next("1 proposed home>family-house " + again)

	// Copies without a place in the settings stay where the user has put them.
	s.copiesBelong("", "office")
	s.want("without a place", s.belongs(again), "")
	s.next("1 proposed home>office")
	s.copiesBelong("home")
	s.want("at the drive", s.belongs(again), "home copy")
}

// A tape can be lost, destroyed or moved by hand while it is on the way.
func TestAccidentsOnTheWay(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(5)
	s.pack(1)
	today := " " + time.Now().Format(time.DateOnly)
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Lose("T101"), tx.Destroy("T102"), tx.Damage("T103")) })
	s.at("T101 home, T102 home, T103 home on 1, T104 home on 1")
	_, err := s.ArriveTrip(t.Context(), 1, &[]string{"T101"})
	wantFault(t, err, fault.Conflict, "T101 is marked as lost")
	_, err = s.Edit(t.Context(), "T101", s.tape("T101").Version, library.Changes{Place: new("office")})
	wantFault(t, err, fault.Conflict, "T101 is marked as lost")
	_, err = s.Arrive(t.Context(), "T102", "office")
	wantFault(t, err, fault.Conflict, "T102 is destroyed")

	// The same place says nothing new, the end of the trip is an arrival, and any other
	// place ends the trip for this tape.
	edit := func(id, place string) {
		t.Helper()
		_, err := s.Edit(t.Context(), id, s.tape(id).Version, library.Changes{Place: &place})
		s.must(err)
	}
	edit("T103", "home")
	edit("T104", "family-house")
	edit("T105", "office")
	s.at("T103 home on 1, T104 family-house, T105 office")
	s.trips("1 packed home>family-house" + today + " T101 T102 T103 T104(arrived)")

	s.must(s.arrived(1))
	s.trips("1 arrived home>family-house" + today + " T101 T102 T103(arrived) T104(arrived)")
	s.do(func(tx *library.Tx) error { return tx.Find("T101") })
	s.at("T101 home on 1")
	s.trips("1 packed home>family-house" + today + " T101 T102 T103(arrived) T104(arrived)")
	_, err = s.Arrive(t.Context(), "T101", "")
	s.must(err)
	s.at("T101 family-house")
}

func TestUndoPacking(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(3)
	p := s.pack(1, "T101")
	s.published()
	_, err := s.EditTrip(t.Context(), 1, p.Version, library.TripChanges{To: new("office")})
	wantFault(t, err, fault.Conflict, "was packed")
	// T102 was in the bag too, and T101 was not.
	p = s.edit(p, library.TripChanges{Tapes: &[]string{"T102"}})
	s.want("events", s.published(), "T101 T102 ps5 trip 1")
	s.at("T101 home, T102 home on 1")
	p = s.edit(p, library.TripChanges{Tapes: &[]string{}})
	s.want("after the last one is taken off", describe(p), "1 proposed home>family-house T101 T102 T103")
	s.trips()
	s.at("T102 home")
	_, err = s.ArriveTrip(t.Context(), 1, nil)
	wantFault(t, err, fault.Conflict, "was not packed")
	s.pack(1)
	_, err = s.ArriveTrip(t.Context(), 1, &[]string{"T001"})
	wantFault(t, err, fault.BadRequest, `"T001", which is not on this trip`)
}

func TestArriveWithoutATrip(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(1)
	inDrive := []string{}
	s.WatchDrives(func() []string { return inDrive })
	arrive := func(id, place, want string) {
		t.Helper()
		one, err := s.Arrive(t.Context(), id, place)
		s.must(err)
		s.want(id, one.Place, want)
	}
	arrive("T101", "", "family-house")
	if s.tape("T101").Version != 2 {
		t.Errorf("the version is %d", s.tape("T101").Version)
	}
	s.published()
	arrive("T101", "", "family-house")
	if s.tape("T101").Version != 2 {
		t.Error("to confirm the same place makes a new version")
	}
	arrive("T001", "", "home")
	arrive("T001", "office", "office")
	_, err := s.Arrive(t.Context(), "T001", "nowhere")
	wantFault(t, err, fault.BadRequest, "place must be the id of a place")
	_, err = s.Arrive(t.Context(), "T077", "")
	wantFault(t, err, fault.NotFound, "T077")
	arrive("T101", "home", "home")
	inDrive = []string{"uuid of T00101L5"}
	_, err = s.Arrive(t.Context(), "T101", "")
	wantFault(t, err, fault.Conflict, "T101 is in the drive, which is at Home")
	arrive("T101", "home", "home")
}

func TestCase(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(1)
	s.pack(1)
	s.do(func(tx *library.Tx) error {
		return errors.Join(tx.SetPrinted("T009", "cartridge"), tx.SetPrinted("T101", "case"))
	})
	failed, _ := s.reserve(ps5(0, 1))
	s.begin(failed, "bad")
	s.release(failed)
	s.reserve(ps5(0, 1))
	for id, kind := range map[string]library.CaseKind{
		"T101": library.CaseTape, "T002": library.CaseUnused, "T003": library.CaseReserved, "T009": library.CasePrinted, "T010": library.CaseUnknown, "x": library.CaseUnknown,
	} {
		c, err := s.Case(t.Context(), id)
		s.must(err)
		if c.Kind != kind || c.Number != id {
			t.Errorf("%s is %+v, want %s", id, c, kind)
		}
	}
	c, err := s.Case(t.Context(), "T101")
	s.must(err)
	if c.Trip == nil || c.Trip.To != "family-house" || c.Tape.ID != "T101" || len(c.Places) != 3 || c.Belongs != "family-house" || c.InDrive {
		t.Errorf("the case of T101 is %+v", c)
	}
}
