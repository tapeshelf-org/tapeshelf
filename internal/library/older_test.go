package library_test

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// moved writes full tapes of PS5, such as "1", or "1/2" for copy 2 of volume 1, each with a file, and
// a new tape with volumes from first to last. It returns the number of that one, which is on standby.
func (s *shelf) moved(first, last int, old ...string) string {
	s.Helper()
	for _, one := range old {
		volume, copy := 0, 1
		_, err := fmt.Sscanf(one, "%d/%d", &volume, &copy)
		if copy == 1 {
			_, err = fmt.Sscan(one, &volume)
			volume = 0 // the next one
		}
		s.must(err)
		id := s.write(ps5(volume, copy))
		s.onTape(id, "games/"+id)
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(id, empty), t.Fill(id)) })
	}
	number := s.write(to(first, last))
	s.onTape(number, "games/new")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(number, empty), t.Complete(number)) })
	return number
}

// roles says what has become of some tapes.
func (s *shelf) roles(ids ...string) string {
	s.Helper()
	var all []string
	for _, id := range ids {
		t := s.tape(id)
		text := fmt.Sprintf("%s %s", id, t.Condition)
		if t.Condition == library.OK {
			text = fmt.Sprintf("%s copy %d", id, t.Copy)
		}
		if t.PartOf != "" {
			text += " of " + t.PartOf
		}
		all = append(all, text)
	}
	return strings.Join(all, ", ")
}

// wants changes how many copies PS5 has.
func (s *shelf) wants(copies int) {
	s.Helper()
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		all, err := q.ListCollections(s.Context())
		for _, row := range all {
			if c := row.Collection; c.Slug == "ps5" {
				err = errors.Join(err, q.SetCollection(s.Context(), gen.SetCollectionParams{
					Name: c.Name, Kind: c.Kind, State: c.State, LabelName: c.LabelName, Copies: int64(copies), Color: c.Color, Settings: c.Settings, Version: c.Version, ID: c.ID,
				}))
			}
		}
		return err
	}))
}

// gone says that files are not on the NAS any more.
func (s *shelf) gone(files ...int64) {
	s.Helper()
	scan, err := s.catalog.StartScan(s.Context(), catalogtest.Now)
	s.must(err)
	_, err = s.catalog.RecordScan(s.Context(), catalog.Batch{Scan: scan, Collection: s.ps5, Gone: files})
	s.must(err)
}

// needs says whether a tape needs a sticker that says what has become of it.
func (s *shelf) needs(id string) (needs bool) {
	s.Helper()
	one := s.tape(id)
	s.do(func(t *library.Tx) error {
		needs = t.NeedsLabel(one, label.OldTape)
		return nil
	})
	return needs
}

// sets is how many whole copies the older copies of a volume are.
func (s *shelf) sets(volume int) (n int) {
	s.Helper()
	volumes, err := s.Volumes(s.Context(), "ps5")
	s.must(err)
	for _, v := range volumes {
		if v.Number == volume {
			n = v.OlderSets
		}
	}
	return n
}

// What becomes of old tapes when a new one takes their place. PS5 wants two copies.
func TestOldTapesAfterTheReplacement(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		old         []string
		first, last int
		copies      int
		full, none  bool // the new tape is full; nobody wants to keep anything
		change      func(s *shelf)
		want        string // of the old tapes
		volume      string // the last one
		sets        int
	}{
		{name: "the same volume on a full tape", old: []string{"1"}, first: 1, last: 1, full: true, want: "T001 copy 2", volume: "closed T002 written, T001 written"},
		{name: "one that is open", old: []string{"1"}, first: 1, last: 1, want: "T001 copy 2 of T002", volume: "open T002 written", sets: 1},
		{name: "merged", old: []string{"1", "2"}, first: 1, last: 2, full: true, want: "T001 copy 2 of T003, T002 copy 2 of T003", volume: "closed T003 written", sets: 1},
		{name: "merged, and not wanted", old: []string{"1", "2"}, first: 1, last: 2, full: true, none: true, want: "T001 replaced, T002 replaced", volume: "closed T003 written, planned"},
		{name: "one copy is enough", old: []string{"1", "2"}, first: 1, last: 2, copies: 1, full: true, want: "T001 replaced, T002 replaced", volume: "closed T003 written"},
		// Copies that are there already always stay, also if nobody wants more of them.
		{name: "copy 2 is there", old: []string{"1", "1/2", "2"}, first: 1, last: 2, full: true, want: "T001 replaced, T101 copy 2 of T003, T002 copy 2 of T003", volume: "closed T003 written", sets: 1},
		{name: "copy 2 is there, and one is enough", old: []string{"1", "1/2", "2"}, first: 1, last: 2, copies: 1, full: true, want: "T001 replaced, T101 copy 2 of T003, T002 replaced", volume: "closed T003 written"},
		{name: "copy 2 is lost", old: []string{"1", "1/2"}, first: 1, last: 1, full: true, change: func(s *shelf) { s.mark("T101", library.Lost) }, want: "T001 copy 3, T101 lost", volume: "closed T002 written, T101 lost, T001 written"},
		{name: "copy 2 is destroyed, merged", old: []string{"1", "1/2", "2"}, first: 1, last: 2, full: true, change: func(s *shelf) { s.mark("T101", library.Destroyed) }, want: "T001 copy 2 of T003, T101 destroyed, T002 copy 2 of T003", volume: "closed T003 written", sets: 1},
		{name: "a tape with errors", old: []string{"1", "2"}, first: 1, last: 2, full: true, change: func(s *shelf) {
			s.do(func(t *library.Tx) error { return t.Suspect("T002") })
		}, want: "T001 copy 2 of T003, T002 replaced", volume: "closed T003 written, planned"},
		{name: "a first copy that is destroyed", old: []string{"1", "1/2"}, first: 1, last: 1, full: true, change: func(s *shelf) { s.mark("T001", library.Destroyed) }, want: "T001 destroyed, T101 copy 2", volume: "closed T002 written, T101 written"},
		{name: "a tape that is damaged", old: []string{"1"}, first: 1, last: 1, full: true, change: func(s *shelf) { s.mark("T001", library.Damaged) }, want: "T001 replaced", volume: "closed T002 written, planned"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			if copies := cmp.Or(tt.copies, 2); copies != 2 {
				s.wants(copies)
			}
			number := s.moved(tt.first, tt.last, tt.old...)
			if tt.change != nil {
				tt.change(s)
			}
			if tt.full {
				s.do(func(t *library.Tx) error { return t.Fill(number) })
			}
			fates, err := s.Fates(t.Context(), !tt.none, number)
			if err != nil {
				t.Fatal(err)
			}
			if again, err := s.Fates(t.Context(), !tt.none, number); err != nil || !reflect.DeepEqual(timeless(again), timeless(fates)) {
				t.Errorf("the fates change: %+v, %v", again, err)
			}
			s.do(func(t *library.Tx) error { return t.TakePlace(number, !tt.none) })
			var ids []string
			for _, word := range strings.Split(tt.want, ", ") {
				ids = append(ids, word[:4])
			}
			s.want("the old tapes", s.roles(ids...), tt.want)
			// What the page shows before is what happens.
			var said, did []string
			for _, f := range fates {
				said = append(said, fmt.Sprint(f.Tape.ID, " ", f.Copy))
				now := s.tape(f.Tape.ID)
				if now.Condition != library.OK {
					now.Copy = 0
				}
				did = append(did, fmt.Sprint(f.Tape.ID, " ", now.Copy))
			}
			if len(fates) == 0 || !slices.Equal(said, did) {
				t.Errorf("the fates were %q, and they are %q", said, did)
			}
			if s.tape(number).InPlaceAt == nil || s.tape(number).MovedBy != 0 {
				t.Errorf("the new tape is %+v", s.tape(number))
			}
			s.want("the volume", s.volume(tt.last), tt.volume)
			if got := s.sets(tt.last); got != tt.sets {
				t.Errorf("the older copies are %d whole ones, want %d", got, tt.sets)
			}
			// Each first copy says what it is now, and no tape that was no first copy does.
			for _, id := range ids {
				one := s.tape(id)
				if one.Condition == library.Replaced && tt.name == "a tape that is damaged" && (!one.Suspect || !one.WasDamaged) {
					t.Errorf("nothing says that %s is bad", id)
				}
				if first := id < "T100" && one.Condition != library.Destroyed; (one.Mark != nil) != first || first && (one.Mark.State != library.MarkWaiting || one.Mark.Main != number) {
					t.Errorf("the note on %s is %+v", id, one.Mark)
				}
				if one.PartOf != "" && !one.Full {
					t.Errorf("%s can still get files", id)
				}
			}
		})
	}
}

// As soon as the new tape gets files that the older copies do not have, they are no whole copy any more,
// and a whole one is made when it is full.
func TestOlderCopiesAreNoWholeCopyForever(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t)
		number := s.moved(1, 2, "1", "2")
		s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
		s.want("the volume", s.volume(2), "open T003 written")
		time.Sleep(time.Hour)
		s.onTape(number, "games/later")
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(number, empty), t.Fill(number)) })
		if s.sets(2) != 0 {
			t.Error("the older copies count as a whole one")
		}
		s.want("the volume after more files", s.volume(2), "closed T003 written, planned")
		s.want("the old tapes", s.roles("T001", "T002"), "T001 copy 2 of T003, T002 copy 2 of T003")
		s.want("their names", s.tape("T001").Name+", "+s.tape("T002").Name, "PS5 Vol. 1, PS5 Vol. 2")
		// The ordinary copy does not need the numbers of the older ones.
		made := s.write(ps5(2, 2))
		s.onTape(made, "games/copy")
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(made, empty), t.Fill(made)) })
		s.want("the copy", s.roles(made)+" of "+s.tape(made).Name, made+" copy 2 of PS5 Vol. 1–2")
		s.want("the volume with it", s.volume(2), "closed T003 written, "+made+" written")

		// With the next move, the older copies go on as those of the tape that has everything then.
		next := s.write(library.Target{Collection: "ps5", Volume: 2, Copy: 1, Instead: true, Moves: true, From: 1})
		s.onTape(next, "games/next")
		s.do(func(t *library.Tx) error {
			return errors.Join(t.Written(next, empty), t.Complete(next), t.TakePlace(next, true))
		})
		s.want("after the next move", s.roles("T001", "T002", number, made), strings.ReplaceAll("T001 copy 2 of N, T002 copy 2 of N, T003 replaced, "+made+" copy 2 of N", "N", next))
		if s.sets(2) != 1 { // the other copy 2 has everything
			t.Errorf("%d whole copies", s.sets(2))
		}
	})
}

// Somebody decides about an old tape. Nothing on it is changed.
func TestDecideAboutAnOldTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.wants(1)
	number := s.moved(1, 2, "1", "2")
	s.gone(1, 2)
	decide := func(id string, d library.Disposition, nowhere int64) (library.Tape, error) {
		return s.Decide(t.Context(), id, d, "stay 1", library.Discarded{Nowhere: nowhere})
	}
	_, err := decide("T001", library.Discard, 0)
	wantFault(t, err, fault.Conflict, "No other tape has taken the place of T001")
	s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
	_, err = decide(number, library.Discard, 0)
	wantFault(t, err, fault.Conflict, "No other tape has taken the place of "+number)
	_, err = decide("T001", "burn", 0)
	wantFault(t, err, fault.BadRequest, "keep, later or discard")
	_, err = s.Decide(t.Context(), "T001", library.Keep, "", library.Discarded{Version: 99})
	wantFault(t, err, fault.Conflict, "")

	later, err := decide("T001", library.Later, 0)
	s.must(err)
	if later.Mark.State != library.MarkLater || later.Condition != library.Replaced {
		t.Errorf("later: %+v", later)
	}
	kept, err := decide("T001", library.Keep, 0)
	s.must(err)
	s.want("kept", s.roles("T001"), "T001 copy 2 of "+number)
	if kept.Mark.State != library.MarkWaiting { // the note would say something else now
		t.Errorf("the note is %+v", kept.Mark)
	}
	if again, err := decide("T001", library.Keep, 0); err != nil || again.Version != kept.Version {
		t.Errorf("kept once more: %+v, %v", again, err)
	}

	// The files of T002 are nowhere else, because this test has not moved them.
	_, err = decide("T002", library.Discard, 0)
	wantFault(t, err, fault.Conflict, "Files on T002 that are neither on the NAS nor on another tape that counts: 1.")
	if f, _ := errors.AsType[*fault.Error](err); f.Details["missing_files"] != int64(1) {
		t.Errorf("the details are %v", f.Details)
	}
	gone, err := decide("T002", library.Discard, 1)
	s.must(err)
	if gone.Condition != library.Retired || gone.ReplacedBy != number || gone.Role() != "retired" {
		t.Errorf("discarded: %+v", gone)
	}
	archived := s.archived()
	_, err = decide("T001", library.Discard, 1)
	s.must(err)
	if s.archived() != archived-5 || s.tape("T001").PartOf != "" || s.tape("T001").ReplacedBy != number {
		t.Errorf("%+v, and %d of %d bytes are archived", s.tape("T001"), s.archived(), archived)
	}
}

// A job that reads an old tape keeps it.
func TestATapeThatAJobNeedsIsNotDiscarded(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	number := s.moved(1, 1, "1")
	s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
	s.job("queued", "T001")
	_, err := s.Decide(t.Context(), "T001", library.Discard, "", library.Discarded{Nowhere: 1})
	wantFault(t, err, fault.Conflict, "T001 is needed by job")
	s.want("the tape", s.roles("T001"), "T001 copy 2 of "+number)
}

// Older copies that are somewhere else protect the new tape, and so does an old first copy when it has
// travelled.
func TestOlderCopiesAreSomewhereElse(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.pairs(1)
	s.full(ps5(0, 1)) // volume 2 has no copy yet
	s.pack(1)
	s.must(s.arrived(1))
	exposed := func(when, want string) {
		t.Helper()
		e, err := s.Exposure(t.Context())
		s.must(err)
		s.want(when, fmt.Sprintf("%d of %d, %d after the next trip", e.Bytes, e.Of.Bytes, e.AfterNextTrip.Bytes), want)
	}
	exposed("before", "400 of 800, 400 after the next trip")
	number := s.write(to(1, 2))
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written(number, tape.Usage{Capacity: 1000, Free: 200}), t.Fill(number))
	})
	exposed("with a new tape on which nobody relies", "400 of 800, 400 after the next trip")
	s.do(func(t *library.Tx) error { return errors.Join(t.Complete(number), t.TakePlace(number, true)) })
	s.want("the old tapes", s.roles("T001", "T101", "T002"), "T001 replaced, T101 copy 2 of T003, T002 copy 2 of T003")
	exposed("after the replacement", "400 of 800, 0 after the next trip")
	s.want("the old tape belongs", s.belongs("T002"), "family-house copy")
	_, err := s.Arrive(t.Context(), "T002", "family-house")
	s.must(err)
	exposed("with both old tapes there", "0 of 800, 0 after the next trip")
	s.mark("T101", library.Lost)
	exposed("without one of them", "400 of 800, 400 after the next trip")
}

// The note on an old tape, as it goes through a drive.
func TestMarksOfOldTapes(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	number := s.moved(1, 2, "1", "2")
	s.gone(1, 2)
	uuid := s.tape("T001").UUID
	wants := func(stay string, want bool) {
		t.Helper()
		one, err := s.WantsMark(t.Context(), uuid, stay)
		if s.must(err); (one != nil) != want {
			t.Errorf("in stay %q, the tape wants its note: %v, want %v", stay, one != nil, want)
		}
	}
	state := func() string {
		m := s.tape("T001").Mark
		return strings.TrimSpace(fmt.Sprint(m.State, " ", strings.Join(m.Missing, ",")))
	}
	wants("a", false)
	s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
	wants("a", true)
	s.want("the note", s.tape("T001").MarkText(), "PS5 Vol. 1 · copy 2 of "+number)

	_, err := s.Decide(t.Context(), "T001", library.Later, "a", library.Discarded{})
	s.must(err)
	wants("a", false)
	wants("b", true)

	begin := func(stay string) (one *library.Tape, again bool) {
		t.Helper()
		s.do(func(t *library.Tx) (err error) {
			one, again, err = t.BeginMark(uuid, stay)
			return err
		})
		return one, again
	}
	end := func(one *library.Tape, stay string, missing ...string) {
		t.Helper()
		s.do(func(t *library.Tx) error { return t.EndMark(*one, missing, stay) })
	}
	one, again := begin("b")
	if one == nil || again {
		t.Fatalf("it begins with %v, again %v", one, again)
	}
	// Tapeshelf was stopped before it changed anything on the tape, and that is no part that is missing.
	s.want("while it is written", state(), "writing")
	if one, again = begin("b"); one == nil || again {
		t.Fatalf("after an interruption of the first look, it begins with %v, again %v", one, again)
	}
	// Then in the middle, and once more during the next attempt.
	s.do(func(t *library.Tx) error { return t.MarkFileBegins(*one, "b") })
	for range 2 {
		if one, again = begin("c"); one == nil || !again {
			t.Fatalf("after an interruption, it begins with %v, again %v", one, again)
		}
	}
	end(one, "c", library.MarkFile)
	s.want("with the tab set", state(), "partly file")
	wants("c", false)
	wants("d", true)
	one, _ = begin("d")
	end(one, "d")
	s.want("at last", state(), "done")
	wants("e", false)
	if one, _ := begin("e"); one != nil {
		t.Error("it begins once more")
	}

	// A sticker was printed, and then the tape becomes something else.
	s.do(func(t *library.Tx) error { return t.SetPrinted("T001", label.OldTape) })
	if s.needs("T001") {
		t.Error("it needs a sticker that it has")
	}
	_, err = s.Decide(t.Context(), "T001", library.Discard, "", library.Discarded{Nowhere: 1})
	s.must(err)
	s.want("after that", state(), "waiting")
	s.want("the note", s.tape("T001").MarkText(), "PS5 Vol. 1 · retired")
	if !s.needs("T001") {
		t.Error("it keeps the sticker that is wrong now")
	}
	// While a note is written, somebody decides something else: the note that ends then is wrong.
	one, _ = begin("f")
	s.do(func(t *library.Tx) error { _, err := t.Discard("T002", library.Discarded{Nowhere: 1}); return err })
	two := s.tape("T002")
	if two.Mark.State != library.MarkWaiting {
		t.Errorf("T002 has %+v", two.Mark)
	}
	end(&two, "f") // nobody has begun it
	if got := s.tape("T002").Mark.State; got != library.MarkWaiting {
		t.Errorf("a note that was never begun is %s", got)
	}
	end(one, "f")
	s.want("the right one", state(), "done")
	s.mark("T001", library.Destroyed)
	if m := s.tape("T001").Mark; m != nil {
		t.Errorf("a destroyed tape has the note %+v", m)
	}
}

// Old tapes get a sticker, except a destroyed one, which is not on the shelf any more.
func TestWhichTapesAreOld(t *testing.T) {
	t.Parallel()
	mark := &library.Mark{State: library.MarkWaiting, Main: "T012", MainName: "PS5 Vol. 1–3"}
	for _, tt := range []struct {
		tape library.Tape
		want bool
	}{
		{library.Tape{ID: "T001", Condition: library.OK, Copy: 1}, false},
		{library.Tape{ID: "T001", Condition: library.Replaced, Copy: 1, Mark: mark}, true},
		{library.Tape{ID: "T002", Condition: library.Retired, Copy: 1, Mark: mark}, true},
		{library.Tape{ID: "T003", Condition: library.OK, Copy: 2, Mark: mark}, true},
		{library.Tape{ID: "T004", Condition: library.Destroyed, Copy: 2, Mark: mark}, false},
	} {
		if got := tt.tape.Old(); got != tt.want {
			t.Errorf("%s, %s, copy %d: Old is %t, want %t", tt.tape.ID, tt.tape.Condition, tt.tape.Copy, got, tt.want)
		}
	}
}

// timeless leaves out when the notes of the fates were made, which is the time of the call to the
// second, so that two calls can be compared.
func timeless(fates []library.Fate) []library.Fate {
	fates = slices.Clone(fates)
	for i, f := range fates {
		if f.Tape.Mark != nil {
			m := *f.Tape.Mark
			m.At = time.Time{}
			fates[i].Tape.Mark = &m
		}
	}
	return fates
}

// After a recovery of the catalog from the tapes, nobody knows whether the new tape has got files since
// its older copies were made. So they are no whole copy of it, in whatever order the tapes are read, and
// a copy is due as soon as the new tape is full. PS5 wants two copies. Its volumes 1 and 2 have moved to
// T003, and in some cases from there to T004.
func TestOlderCopiesAfterARecovery(t *testing.T) {
	t.Parallel()
	// after looks at the older copies of the last new tape, which is open, and fills it.
	after := func(s *shelf, first, second, last string) {
		s.Helper()
		s.want("the old tapes", s.roles(first, second), strings.ReplaceAll(first+" copy 2 of N, "+second+" copy 2 of N", "N", last))
		if got := s.sets(2); got != 0 {
			s.Errorf("the older copies are %d whole ones", got)
		}
		// The copy is wanted, and missing as soon as the tape is full.
		missing := func() (n int) {
			volumes, err := s.Volumes(s.Context(), "ps5")
			s.must(err)
			for _, v := range volumes {
				if v.Number == 2 {
					n = len(v.MissingCopies())
				}
			}
			return n
		}
		s.want("the open volume", fmt.Sprint(s.volume(2), ", missing ", missing()), "open "+last+" written, planned, missing 0")
		s.do(func(t *library.Tx) error { return t.Fill(last) })
		s.want("the full volume", fmt.Sprint(s.volume(2), ", missing ", missing()), "closed "+last+" written, planned, missing 1")
	}

	// Nothing is left of the catalog, and every tape is read. TestTheOrderOfRecoveredTapes has more orders.
	for _, last := range []string{"T003", "T004"} {
		for _, back := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the newest first: %t", last, back), func(t *testing.T) {
				t.Parallel()
				s := newShelf(t)
				all := []said{says("T001", "1-1/1", 1), says("T002", "2-2/1", 2), says("T101", "1-1/2", 3), says("T102", "2-2/2", 4), says("T003", "1-2/1", 5)}
				if last == "T004" {
					all = append(all, says("T004", "1-2/1", 6))
				}
				all[len(all)-1] = all[len(all)-1].open()
				if back {
					slices.Reverse(all)
				}
				for _, d := range all {
					s.readsTape(d)
				}
				after(s, "T101", "T102", last)
			})
		}
	}
	// The catalog comes from a copy on a tape that was made after the first move, when the old first
	// copies had become whole older copies of T003. Then the tape of the second move adds its files. The
	// fake clock begins in 2000, so the first move was long before.
	t.Run("from a copy of the catalog", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			s := newShelf(t)
			number := s.moved(1, 2, "1", "2")
			s.do(func(t *library.Tx) error { return errors.Join(t.Fill(number), t.TakePlace(number, true)) })
			if s.sets(2) != 1 {
				t.Fatalf("before the recovery, the older copies are %d whole ones", s.sets(2))
			}
			s.readsTape(says("T004", "1-2/1", 6, "games/new").open())
			s.want("the tape of the first move", s.roles(number), number+" replaced")
			after(s, "T001", "T002", "T004")
		})
	})
	// The same holds for a tape that was rebuilt after the copy of the catalog was made: its older copies
	// do not follow it as whole ones. Volume 1 has moved to T002 alone, and T003 is made from T002.
	t.Run("after a rebuild", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			s := newShelf(t)
			number := s.moved(1, 1, "1")
			s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
			if s.sets(1) != 1 {
				t.Fatalf("before the recovery, the older copies are %d whole ones", s.sets(1))
			}
			s.readsTape(says("T003", "1-1/1", 6, "games/new").open())
			s.want("the tapes", s.roles("T001", "T002", "T003"), "T001 copy 2 of T003, T002 replaced, T003 copy 1")
			if got := s.sets(1); got != 0 {
				t.Errorf("the older copies are %d whole ones", got)
			}
			s.do(func(t *library.Tx) error { return t.Fill("T003") })
			s.want("the full volume", s.volume(1), "closed T003 written, planned")
		})
	})
}

// A recovery has kept T001, because T003 lacks one of its files. When the next move brings that file, T001 is
// an old first copy like any other. As long as the new tape lacks it, T001 goes on counting, also if
// somebody knows that it is missing.
func TestAKeptTapeAfterTheNextMove(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		files []string // on the new tape
		keep  bool
		want  string
	}{
		{"with its file", []string{"games/1", "games/2"}, false, "T001 replaced, T003 replaced, T002 copy 1"},
		// T003 is copy 2 then, but the catalog does not know that file on it. So T001 has to stay with it.
		{"with its file, and PS5 wants two copies", []string{"games/1", "games/2"}, true, "T001 copy 2 of T002, T003 copy 2, T002 copy 1"},
		{"without it", []string{"games/2"}, false, "T001 copy 1 of T002, T003 replaced, T002 copy 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			s.readsTape(says("T001", "1-1/1", 1))
			s.readsTape(says("T003", "1-2/1", 5).without("games/1"))
			s.want("after the recovery", s.roles("T001", "T003"), "T001 copy 1 of T003, T003 copy 1")
			next := s.write(to(1, 2))
			for _, f := range tt.files {
				s.onTape(next, f)
			}
			s.do(func(t *library.Tx) error {
				return errors.Join(t.Written(next, empty), t.Fill(next), t.Complete(next), t.TakePlace(next, tt.keep))
			})
			s.want("after the move", s.roles("T001", "T003", next), tt.want)
		})
	}
}

// Nobody has finished copy 2, so it does not go on as a copy. But it has a file that is nowhere else.
func TestAnUnfinishedCopyWithTheOnlyCopyOfAFile(t *testing.T) {
	t.Parallel()
	for _, only := range []bool{false, true} {
		s := newShelf(t)
		first := s.write(ps5(0, 1))
		s.onTape(first, "games/a")
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(first, empty), t.Fill(first)) })
		second := s.write(ps5(1, 2))
		s.onTape(second, "games/a")
		if only {
			s.onTape(second, "games/only")
		}
		s.do(func(t *library.Tx) error { return t.Written(second, empty) })
		next := s.write(to(1, 1))
		s.onTape(next, "games/a")
		s.do(func(t *library.Tx) error {
			return errors.Join(t.Written(next, empty), t.Fill(next), t.Complete(next), t.TakePlace(next, false))
		})
		want := library.Replaced
		if only {
			want = library.OK
		}
		if got := s.tape(second).Condition; got != want {
			t.Errorf("with a file of its own: %t, the copy is %s, want %s", only, got, want)
		}
	}
}

// T003 has a file that T001 does not have, and T001 was kept for one that T003 lacks. The new tape has both
// files, so T001 is no whole copy of it.
func TestAKeptTapeIsNoWholeCopyOfTheNextOne(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.readsTape(says("T001", "1-1/1", 1))
	s.readsTape(says("T003", "1-1/1", 5, "games/later").without("games/1"))
	next := s.write(to(1, 1))
	s.onTape(next, "games/1")
	s.onTape(next, "games/later")
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written(next, empty), t.Fill(next), t.Complete(next), t.TakePlace(next, true))
	})
	s.want("after the move", s.roles("T001", "T003"), "T001 copy 3 of "+next+", T003 copy 2")
	if got := s.sets(1); got != 0 {
		t.Errorf("the older copies are %d whole ones", got)
	}
}

// The migration plan counts what comes along from older copies: not what is known to be missing for good,
// but what a job looks for right now. The answer is kept, and changes with the tapes.
func TestWhatOnlyOlderCopiesHave(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.readsTape(says("T001", "1-1/1", 1, "games/more"))
	s.readsTape(says("T101", "1-1/2", 2))
	s.readsTape(says("T003", "1-2/1", 5).without("games/1"))
	s.want("the tapes", s.roles("T001", "T101", "T003"), "T001 copy 1 of T003, T101 copy 2 of T003, T003 copy 1")
	older := func(when, want string) {
		t.Helper()
		for range 2 {
			sums, err := s.OnOlder(t.Context())
			s.must(err)
			s.want(when, fmt.Sprint(sums), want)
		}
	}
	older("after the recovery", "map[T003:10]") // T001 is no source, so it is not there
	files := func(f func(catalog.Tx) error) {
		t.Helper()
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error { return f(catalog.In(t.Context(), q)) }))
	}
	first, made := s.tape("T001").Row, s.tape("T003").Row
	files(func(c catalog.Tx) error { return c.MissOfOlder(made, first) })
	older("while a job looks for them", "map[T003:10]")
	files(func(c catalog.Tx) error {
		return errors.Join(c.ResetMissing(made, true), c.MissUnlessOn(first, made), c.MoveMissing(first, made))
	})
	older("when nobody has found them", "map[]")
	files(func(c catalog.Tx) error { return c.DropMissing(made) })
	older("when that is forgotten", "map[T003:10]")
	s.mark("T001", library.Lost)
	older("without T001", "map[T003:5]")
	s.mark("T003", library.Lost)
	older("without the new tape", "map[]")
}

// The newer tape of two volumes is lost, and an old one of each still counts. Both are volumes of their own
// again, and no page may say that another tape has replaced one of them, or that it is whole.
func TestVolumesWithOnlyOldTapes(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.wants(1)
	for _, one := range []said{says("T001", "1-1/1", 1), says("T101", "1-1/2", 2), says("T002", "2-2/1", 3), says("T005", "1-2/1", 5).without("games/1").without("games/2")} {
		s.readsTape(one)
	}
	volumes := func() (all string) {
		t.Helper()
		list, err := s.Volumes(t.Context(), "ps5")
		s.must(err)
		for _, v := range list {
			all += fmt.Sprintf("%s %s %s %d good, only older %t:", v.Numbers(), v.State, v.Copies[0].Tape+" "+string(v.Copies[0].State), v.GoodCopies(), v.OnlyOlder)
			for _, one := range v.Older {
				all += " " + one.Tape
			}
			all += "; "
		}
		return all
	}
	before := "1 replaced  planned 0 good, only older false:; 1–2 closed T005 written 1 good, only older false: T001 T002 T101; "
	s.want("before", volumes(), before)
	if one := s.tape("T001"); one.Outlived() {
		t.Errorf("T005 counts: %+v", one)
	}
	for _, is := range []library.Condition{library.Lost, library.Damaged} {
		s.mark("T005", is)
		s.want(string(is), volumes(), "1 closed T005 lost 0 good, only older true: T001 T101; 2 closed T005 lost 0 good, only older true: T002; ")
		if one := s.tape("T001"); !one.Outlived() || !one.CanRebuildNewer() || one.PartOfIs != is {
			t.Errorf("T005 is %s: %+v", is, one)
		}
		if is == library.Lost {
			s.mark("T005", library.OK)
			s.want("found again", volumes(), before)
		}
	}
	// What is left of a volume can get lost too.
	s.mark("T002", library.Lost)
	s.want("without T002", volumes(), "1 closed T005 lost 0 good, only older true: T001 T101; 2 closed T005 lost 0 good, only older false:; ")
}
