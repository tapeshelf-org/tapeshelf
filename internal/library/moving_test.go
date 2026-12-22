package library_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// to is a tape to which the volumes from first to last of PS5 move.
func to(first, last int) library.Target {
	return library.Target{Collection: "ps5", Volume: last, Copy: 1, Instead: true, Moves: true, From: first}
}

// old writes full tapes: volume 1, with a second copy, and volume 2.
func (s *shelf) old() {
	s.Helper()
	for _, target := range []library.Target{ps5(0, 1), ps5(1, 2), ps5(0, 1)} {
		id := s.write(target)
		s.onTape(id, "games/"+id)
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(id, empty), t.Fill(id)) })
	}
}

// A new tape counts for nothing until it takes the place of the old ones, whatever is on it.
func TestAMovedTapeWaits(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.old()
	s.want("before", s.volume(1)+" | "+s.volume(2), "closed T001 written, T101 written | closed T002 written, planned")
	next, err := s.NextNumbers(t.Context(), 1)
	s.must(err)
	archived := s.archived()
	number := s.write(to(1, 2))
	s.want("the number", number, next[0])
	s.onTape(number, "games/more")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(number, empty), t.Complete(number)) })

	made := s.tape(number)
	if made.Condition != library.Standby || made.State != library.State(library.Standby) || !made.InUse() || made.MovedBy == 0 || made.NextCheckAt != nil ||
		made.Name != "PS5 Vol. 1–2" || made.FirstVolume != 1 || made.Volume != 2 {
		t.Errorf("the tape is %+v", made)
	}
	s.want("the volumes", s.volume(1)+" | "+s.volume(2), "closed T001 written, T101 written | closed T002 written, planned")
	if got := s.archived(); got != archived {
		t.Errorf("%d bytes are archived, and before it were %d", got, archived)
	}
	for name, refused := range map[string]func(*library.Tx) error{
		"lost":  func(t *library.Tx) error { return t.Lose(number) },
		"kept":  func(t *library.Tx) error { return t.Keep(number, 2) },
		"found": func(t *library.Tx) error { return t.Find(number) },
	} {
		if err := s.Change(t.Context(), refused); err == nil || !strings.Contains(err.Error(), "has not taken the place of the old tapes yet") {
			t.Errorf("%s: %v", name, err)
		}
	}
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Replace("T001", number) }), fault.Conflict, "cannot take the place")

	var covered []string
	s.do(func(t *library.Tx) error {
		firsts, further, err := t.Covered(number)
		for _, one := range append(firsts, further...) {
			covered = append(covered, one.ID)
		}
		return errors.Join(err, t.TakePlace(number, false))
	})
	s.want("the tapes that it replaces", fmt.Sprint(covered), "[T001 T002 T101]")
	made = s.tape(number)
	if made.Condition != library.OK || made.MovedBy != 0 || made.State != library.StateOpen || made.Name != "PS5 Vol. 1–2" {
		t.Errorf("now the tape is %+v", made)
	}
	for _, id := range covered[:2] {
		if one := s.tape(id); one.Condition != library.Replaced || one.ReplacedBy != number {
			t.Errorf("%s is %+v", id, one)
		}
	}
	if one := s.tape("T101"); one.Condition != library.OK || one.PartOf != number || one.Copy != 2 || one.Mark != nil {
		t.Errorf("copy 2 of volume 1 is %+v", one)
	}
	if got := s.archived(); got != 10 { // in this test, only one file is on the new tape
		t.Errorf("%d bytes are archived", got)
	}
	s.want("the volumes", s.volume(1)+" | "+s.volume(2), "replaced planned, planned | open T003 written, planned")
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.TakePlace(number, false) }), fault.Conflict, "T003 is ok, so it cannot take the place")
	// The next volume comes after those that are on the tape.
	if next := s.write(ps5(0, 1)); s.tape(next).Volume != 3 {
		t.Errorf("the next tape is %+v", s.tape(next))
	}
}

// A tape that was marked as damaged never counts, because nothing has made it the copy of anything.
func TestADamagedMovedTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.old()
	number := s.write(to(1, 2))
	s.onTape(number, "games/more")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(number, empty), t.Damage(number)) })
	archived := s.archived()
	s.do(func(t *library.Tx) error { return errors.Join(t.Lose("T001"), t.Lose("T002")) })
	s.do(func(t *library.Tx) error {
		counts, err := t.CheckPassed(number)
		if counts {
			s.Error("it counts after a check")
		}
		return err
	})
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Repair(number) }), fault.Conflict, "T003 never took the place")
	if got := s.tape(number); got.Condition != library.Damaged || archived-s.archived() != 10 {
		t.Errorf("the tape is %+v, and %d bytes are archived", got, s.archived())
	}
	// The next one for the same volumes is another tape.
	if again := s.tape(s.write(to(1, 2))); again.ID != "T004" || again.Condition != library.Standby {
		t.Errorf("the next tape is %+v", again)
	}
}

func TestMerge(t *testing.T) {
	t.Parallel()
	old := func(volume, copy, used int, change ...func(*library.Tape)) library.Tape {
		one := library.Tape{ID: fmt.Sprintf("T%d%02d", copy-1, volume), Collection: "ps5", Volume: volume, Copy: copy, Generation: 5, Condition: library.OK,
			Usage: tape.Usage{Capacity: 1000, Free: int64(1000 - used)}}
		for _, f := range change {
			f(&one)
		}
		return one
	}
	is := func(c library.Condition) func(*library.Tape) { return func(t *library.Tape) { t.Condition = c } }
	lacks := func(t *library.Tape) { t.Missing = 3 }
	from := func(first int) func(*library.Tape) { return func(t *library.Tape) { t.FirstVolume = first } }
	partOf := func(id string) func(*library.Tape) { return func(t *library.Tape) { t.PartOf = id } }
	for _, tt := range []struct {
		name string
		all  []library.Tape
		want string
	}{
		{"in the order of the volumes", []library.Tape{old(3, 1, 100), old(1, 1, 100), old(2, 1, 100), old(2, 2, 100)}, "PS5 Vol. 1–3 T001 T002 T003"},
		{"a volume is never divided", []library.Tape{old(1, 1, 400), old(2, 1, 700), old(3, 1, 300)}, "PS5 Vol. 1 T001 | PS5 Vol. 2–3 T002 T003"},
		{"one that is larger than a tape", []library.Tape{old(1, 1, 1100), old(2, 1, 100)}, "PS5 Vol. 1 T001 | PS5 Vol. 2 T002"},
		{"from another copy", []library.Tape{old(1, 1, 100, is(library.Lost)), old(1, 2, 100), old(2, 1, 100, lacks), old(2, 2, 100), old(3, 1, 100, lacks)}, "PS5 Vol. 1–3 T101 T102 T003"},
		{"a volume that is lost", []library.Tape{old(1, 1, 100), old(2, 1, 100, is(library.Destroyed)), old(3, 1, 100)}, "PS5 Vol. 1 T001 | PS5 Vol. 3 T003"},
		{"what does not move", []library.Tape{
			old(1, 1, 100, func(t *library.Tape) { t.Collection = "ps4" }), old(2, 1, 100, func(t *library.Tape) { t.Generation = 7 }), old(3, 1, 0), old(4, 1, 100, is(library.Standby)),
		}, ""},
		{"a tape that was merged before", []library.Tape{old(3, 1, 100, func(t *library.Tape) { t.FirstVolume = 1 }), old(4, 1, 100)}, "PS5 Vol. 1–4 T003 T004"},
		// The copy has both volumes, and T002 has only one of them.
		{"the copy of a merged tape that is lost", []library.Tape{old(1, 1, 100, is(library.Replaced)), old(2, 1, 100, partOf("T003")), old(3, 1, 200, from(1), is(library.Lost)), old(3, 2, 200, from(1))}, "PS5 Vol. 1–3 T103"},
		{"the copy, and an old first copy of its last volume", []library.Tape{old(3, 1, 100, partOf("T009")), old(3, 2, 200, from(1))}, "PS5 Vol. 1–3 T103"},
		{"an old tape that is part of a lost one", []library.Tape{old(1, 1, 100, partOf("T003")), old(3, 1, 200, from(1), is(library.Lost)), old(3, 2, 200, from(1))}, "PS5 Vol. 1–3 T103"},
	} {
		var got []string
		for _, m := range library.Merge(library.Sources(tt.all, "ps5", 7), "PS5", 1000, nil) {
			text, sum := m.Name, int64(0)
			for _, one := range m.Tapes {
				text, sum = text+" "+one.ID, sum+one.Usage.Used()
			}
			if sum != m.Bytes {
				t.Errorf("%s: %d bytes, want %d", tt.name, m.Bytes, sum)
			}
			got = append(got, text)
		}
		if text := strings.Join(got, " | "); text != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, text, tt.want)
		}
	}
}

// The catalog is gone, and the tapes are read in any order. One that says that it is complete has the
// place of the old ones, because the job that would have asked for that is gone too.
func TestDescribeAMovedTape(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	of := func(n, first, volume int) library.Described {
		return library.Described{
			ID: fmt.Sprintf("T%03d", n), Barcode: fmt.Sprintf("T%05dL5", n), Generation: 5, Cartridge: fmt.Sprint("HU", n), UUID: fmt.Sprint("uuid ", n), Collection: "ps5",
			FirstVolume: first, Volume: volume, Copy: 1, FormattedAt: at, WrittenAt: at.Add(time.Duration(n) * time.Hour), Usage: empty,
		}
	}
	for _, tt := range []struct {
		name   string
		change func(*library.Described)
		want   string
	}{
		{"complete", func(*library.Described) {}, "T001 replaced, T002 replaced, T003 ok"},
		{"not complete", func(d *library.Described) { d.Incomplete = true }, "T001 ok, T002 ok, T003 standby"},
	} {
		for _, order := range [][]int{{0, 1, 2}, {2, 0, 1}, {0, 2, 1}} {
			s := newShelf(t)
			all := []library.Described{of(1, 0, 1), of(2, 0, 2), of(3, 1, 2)}
			tt.change(&all[2])
			for _, i := range order {
				_, err := s.describe(all[i])
				s.must(err)
			}
			var got []string
			for _, d := range all {
				got = append(got, d.ID+" "+string(s.tape(d.ID).Condition))
			}
			s.want(fmt.Sprint(tt.name, order), strings.Join(got, ", "), tt.want)
		}
	}
}

// What only an older copy has needs room on the new tape too.
func TestMergeWithWhatOlderCopiesHave(t *testing.T) {
	t.Parallel()
	var all []library.Tape
	for n := 1; n <= 2; n++ {
		all = append(all, library.Tape{ID: fmt.Sprintf("T%03d", n), Collection: "ps5", Volume: n, Copy: 1, Generation: 5, Condition: library.OK, Usage: tape.Usage{Capacity: 1000, Free: 600}})
	}
	for older, want := range map[int64]int{200: 1, 201: 2} {
		made := library.Merge(library.Sources(all, "ps5", 7), "PS5", 1000, map[string]int64{"T001": older})
		if len(made) != want || made[0].Bytes != 400+older+int64(2-want)*400 {
			t.Errorf("with %d bytes more, the new tapes are %+v", older, made)
		}
	}
}

// Every tape that counts and has some of the same volumes can have something of its own.
func TestBeside(t *testing.T) {
	t.Parallel()
	one := func(id string, first, last int, is library.Condition) library.Tape {
		return library.Tape{ID: id, UUID: id, Collection: "ps5", FirstVolume: first, Volume: last, Condition: is}
	}
	all := []library.Tape{
		one("T001", 0, 1, library.OK), one("T002", 0, 2, library.Replaced), one("T003", 1, 2, library.OK), one("T004", 0, 3, library.OK), one("T101", 0, 1, library.OK), one("T105", 1, 3, library.OK),
	}
	for id, want := range map[string]string{"T001": "T003 T101 T105", "T003": "T001 T101 T105", "T004": "T105"} {
		i := slices.IndexFunc(all, func(t library.Tape) bool { return t.ID == id })
		var got []string
		for _, t := range library.Beside(all, all[i]) {
			got = append(got, t.ID)
		}
		if text := strings.Join(got, " "); text != want {
			t.Errorf("beside %s are %q, want %q", id, text, want)
		}
	}
}
