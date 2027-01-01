package library_test

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// said is what a tape says about itself, and the files in its list.
type said struct {
	library.Described
	files []string
	// partly means that the list is damaged, and files says what can be read of it.
	partly bool
}

// says makes the description of a tape of PS5, such as "T103 1-2/2": the volumes 1 and 2, copy 2. The order
// of writing is the hour. It has a file for each volume, and those in more.
func says(id, volumes string, hour int, more ...string) said {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).Add(time.Duration(hour) * time.Hour)
	var n, first, last, copy int
	if _, err := fmt.Sscanf(id+" "+volumes, "T%d %d-%d/%d", &n, &first, &last, &copy); err != nil {
		panic(err)
	}
	s := said{Described: library.Described{
		ID: id, Barcode: fmt.Sprintf("T%05dL5", n), Generation: 5, Cartridge: "HU" + id, UUID: "uuid " + id, Collection: "ps5",
		Volume: last, Copy: copy, Full: true, FormattedAt: at.Add(-time.Minute), WrittenAt: at, Usage: empty,
	}}
	if first != last {
		s.FirstVolume = first
	}
	for v := first; v <= last; v++ {
		s.files = append(s.files, fmt.Sprintf("games/%d", v))
	}
	s.files = append(s.files, more...)
	return s
}

// without is a tape whose list lacks a file: the list is damaged, or somebody has moved the volume
// without a file that nobody could read.
func (s said) without(file string) said {
	s.files = slices.DeleteFunc(slices.Clone(s.files), func(f string) bool { return f == file })
	return s
}

// unlisted is a tape of whose list nothing can be read.
func (s said) unlisted() said { s.files, s.partly = nil, true; return s }

// endless is a tape without an end of data.
func (s said) endless() said { s.NoEnd = true; return s }

func (s said) open() said { s.Full = false; return s }

func (s said) moving() said { s.Incomplete = true; return s }

// readsTape adds a tape as internal/recovery does: the files come between the two calls.
func (s *shelf) readsTape(d said) {
	s.Helper()
	s.do(func(t *library.Tx) error { _, err := t.Describe(d.Described); return err })
	if d.NoEnd {
		s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
			return q.SetRecoveryTape(s.Context(), gen.SetRecoveryTapeParams{VolumeUuid: d.UUID, State: "skipped"})
		}))
	}
	s.describesFiles(d)
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		err := q.DeleteRecoveryTape(s.Context(), d.UUID)
		if d.partly {
			err = q.SetRecoveryTape(s.Context(), gen.SetRecoveryTapeParams{VolumeUuid: d.UUID, State: "damaged"})
		}
		if err != nil {
			return err
		}
		t, err := s.In(s.Context(), q)
		if err != nil {
			return err
		}
		return t.CloseDescribed(d.Described)
	}))
}

func (s *shelf) describesFiles(d said) {
	s.Helper()
	var lines []catalog.Described
	for i, f := range d.files {
		lines = append(lines, catalog.Described{
			WrittenContent: catalog.WrittenContent{Size: 5, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(f)},
			Path:           f, Item: "games", Partition: "b", Block: int64(i + 1), Length: 5, WrittenAt: d.WrittenAt, VerifiedAt: d.WrittenAt,
		})
	}
	s.must(s.catalog.RecordDescribed(s.Context(), s.tape(d.ID).Row, s.ps5, lines))
}

// becomes says everything about some tapes and their volumes that could depend on the order of reading.
func (s *shelf) becomes(ids []string) string {
	s.Helper()
	var b strings.Builder
	b.WriteString(s.roles(ids...))
	for _, id := range ids {
		if t := s.tape(id); t.MarkText() != "" {
			b.WriteString("; " + id + " " + t.MarkText())
		} else if t.ReplacedBy != "" || t.Replaces != "" {
			b.WriteString("; " + id + " without a note")
		}
	}
	volumes, err := s.Volumes(s.Context(), "ps5")
	s.must(err)
	for _, v := range volumes {
		fmt.Fprintf(&b, "; %d %s", v.Number, s.volume(v.Number))
		if len(v.Older) > 0 {
			fmt.Fprintf(&b, ", %d older", len(v.Older))
		}
		if v.OlderSets > 0 {
			fmt.Fprintf(&b, ", %d whole", v.OlderSets)
		}
	}
	return b.String()
}

// lacksNothing checks that every file on a tape that was read is on one that counts, and that nothing that
// can be replaced has the only copy of a file. Nothing is on the NAS.
func (s *shelf) lacksNothing(all []said) {
	s.Helper()
	files, counting := map[string]int64{}, map[string]bool{}
	for _, d := range all {
		for _, f := range d.files {
			if files[f] == 0 {
				files[f] = int64(len(files) + 1)
			}
			if !d.Incomplete && !d.NoEnd { // the old tapes are still the ones that count
				counting[f] = true
			}
		}
	}
	s.gone(slices.Collect(maps.Values(files))...)
	if got, want := s.archived(), int64(5*len(counting)); got != want {
		s.Errorf("%d bytes count as archived, want %d", got, want)
	}
	for _, d := range all {
		r, err := s.Recovery(s.Context(), d.ID)
		s.must(err)
		if is := r.Tape.Condition; is != library.OK && r.Nowhere.Files > 0 && !d.Incomplete && !(d.NoEnd && is == library.Damaged) {
			s.Errorf("%s is %s and has the only copy of %d files", d.ID, is, r.Nowhere.Files)
		}
	}
}

// shuffled returns every order of n tapes. There are too many of them for more than four, so then each tape
// is the first one and the last one, in both directions, and some orders are random, but always the same.
func shuffled(n int) (all [][]int) {
	if n <= 4 {
		var place func(order []int, i int)
		place = func(order []int, i int) {
			if i == n {
				all = append(all, order)
				return
			}
			for at := range len(order) + 1 {
				place(slices.Insert(slices.Clone(order), at, i), i+1)
			}
		}
		place(nil, 0)
		return all
	}
	from := make([]int, n)
	for i := range from {
		from[i] = i
	}
	random := rand.New(rand.NewPCG(1, 2))
	for i := range n {
		order := slices.Concat(from[i:], from[:i])
		back := slices.Clone(order)
		slices.Reverse(back)
		all = append(all, order, back, random.Perm(n))
	}
	return all
}

// After a recovery, the library depends only on which tapes were read, and not on their order. No file is
// lost that is on one of them, and none that can be replaced has the only copy of a file. PS5 wants two
// copies. Its volumes were on T001 and T002, with the copies T101 and T102. Volumes 1 and 2 have moved to T003,
// whose copy is T103, and then to T004 or, with volume 3, to T005. Not every tape is still there.
func TestTheOrderOfRecoveredTapes(t *testing.T) {
	t.Parallel()
	const later = "games/later"
	first1, first2 := says("T001", "1-1/1", 1), says("T002", "2-2/1", 2)
	copy1, copy2 := says("T101", "1-1/2", 3), says("T102", "2-2/2", 4)
	moved, itsCopy := says("T003", "1-2/1", 5), says("T103", "1-2/2", 6)
	again := says("T004", "1-2/1", 8)
	for _, tt := range []struct {
		name  string
		tapes []said
		want  string
	}{
		{"both tapes of a move", []said{first1, first2, moved, itsCopy},
			"T001 replaced, T002 replaced, T003 copy 1, T103 copy 2; T001 PS5 Vol. 1 · replaced by T003; T002 PS5 Vol. 2 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, T103 written"},
		{"with an older copy", []said{first1, copy1, moved, itsCopy},
			"T001 replaced, T101 copy 2 of T003, T003 copy 1, T103 copy 2; T001 PS5 Vol. 1 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, T103 written, 1 older"},
		// Copy 2 is one good copy of volume 2, so the volume is not a replaced one.
		{"only the copy of the new tape", []said{first1, copy1, first2, itsCopy},
			"T001 replaced, T101 copy 2 of T103, T002 replaced, T103 copy 2; T001 PS5 Vol. 1 · replaced by T103; T002 PS5 Vol. 2 · replaced by T103; 1 replaced planned, planned; 2 closed planned, T103 written, 1 older"},
		{"a third copy", []said{first1, says("T203", "1-2/3", 7), moved},
			"T001 replaced, T203 copy 3, T003 copy 1; T001 PS5 Vol. 1 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, planned, T203 written"},
		// The first tape that has taken the place of T001 is the one that its sticker names.
		{"a second move", []said{first1, moved, itsCopy, again},
			"T001 replaced, T003 replaced, T103 copy 2, T004 copy 1; T001 PS5 Vol. 1 · replaced by T003; T003 PS5 Vol. 1–2 · replaced by T004; 1 replaced planned, planned; 2 closed T004 written, T103 written"},
		{"a second move, without the first tape", []said{first1, copy1, itsCopy, again},
			"T001 replaced, T101 copy 2 of T004, T103 copy 2, T004 copy 1; T001 PS5 Vol. 1 · replaced by T004; 1 replaced planned, planned; 2 closed T004 written, T103 written, 1 older"},
		// T004 can get more files, or has some already that T103 does not have. So T103 is no second copy of it.
		{"a second move to a tape that is open", []said{moved, itsCopy, again.open()},
			"T003 replaced, T103 copy 2 of T004, T004 copy 1; T003 PS5 Vol. 1–2 · replaced by T004; 2 open T004 written, planned, 1 older"},
		{"a second move to a tape that got more files", []said{moved, itsCopy, says("T004", "1-2/1", 8, later)},
			"T003 replaced, T103 copy 2 of T004, T004 copy 1; T003 PS5 Vol. 1–2 · replaced by T004; 2 closed T004 written, planned, 1 older"},
		{"a second move with one more volume", []said{itsCopy, says("T005", "1-3/1", 8), says("T105", "1-3/2", 9)},
			"T103 copy 2 of T005, T005 copy 1, T105 copy 2; 2 replaced planned, planned; 3 closed T005 written, T105 written, 1 older"},
		{"only the copy of the widest tape", []said{moved, itsCopy, says("T105", "1-3/2", 9)},
			"T003 replaced, T103 copy 2 of T105, T105 copy 2; T003 PS5 Vol. 1–2 · replaced by T105; 2 replaced planned, planned; 3 closed planned, T105 written, 1 older"},
		{"a copy that was made again", []said{moved, itsCopy, says("T104", "1-2/2", 9)},
			"T003 copy 1, T103 replaced, T104 copy 2; T103 PS5 Vol. 1–2 · replaced by T104; 2 closed T003 written, T104 written"},
		{"a move that was not done", []said{first1, moved, again.moving()},
			"T001 replaced, T003 copy 1, T004 standby; T001 PS5 Vol. 1 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, planned"},
		{"one volume, made again", []said{first1, copy1, says("T006", "1-1/1", 9)},
			"T001 replaced, T101 copy 2, T006 copy 1; T001 PS5 Vol. 1 · replaced by T006; 1 closed T006 written, T101 written"},
		// What the new tape lacks is on the old one, which goes on counting for it.
		{"one volume, made again without a file", []said{says("T001", "1-1/1", 1, later), copy1, says("T006", "1-1/1", 9)},
			"T001 copy 1 of T006, T101 copy 2, T006 copy 1; 1 closed T006 written, T101 written, 1 older"},
		{"a damaged list", []said{first1, first2, copy1, moved.without("games/2")},
			"T001 replaced, T002 copy 1 of T003, T101 copy 2 of T003, T003 copy 1; T001 PS5 Vol. 1 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, planned, 2 older"},
		{"a damaged list of the copy", []said{first1, first2, copy2, itsCopy.without("games/2")},
			"T001 replaced, T002 copy 1, T102 copy 2 of T002, T103 copy 2; T001 PS5 Vol. 1 · replaced by T103; 1 replaced planned, planned; 2 closed T002 written, T103 written, 1 older"},
		{"a damaged list, and a second move", []said{first2, moved.without("games/2"), itsCopy, again},
			"T002 replaced, T003 replaced, T103 copy 2, T004 copy 1; T002 PS5 Vol. 2 · replaced by T004; T003 PS5 Vol. 1–2 · replaced by T004; 2 closed T004 written, T103 written"},
		// Nobody knows what is on a tape without its list, so another one never has all of it.
		{"no list of an old tape", []said{first1.unlisted(), first2, moved, itsCopy},
			"T001 copy 1 of T003, T002 replaced, T003 copy 1, T103 copy 2; T002 PS5 Vol. 2 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, T103 written, 1 older"},
		{"a part of the list of an old tape", []said{{first1.Described, first1.files, true}, first2, moved},
			"T001 copy 1 of T003, T002 replaced, T003 copy 1; T002 PS5 Vol. 2 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, planned, 1 older"},
		{"no list of the new tape", []said{first1, first2, moved.unlisted(), itsCopy.unlisted()},
			"T001 copy 1 of T003, T002 copy 1 of T003, T003 copy 1, T103 copy 2; 1 replaced planned, planned; 2 closed T003 written, T103 written, 2 older"},
		{"no list at all", []said{first1.unlisted(), copy1.unlisted(), moved.unlisted(), again.unlisted()},
			"T001 copy 1 of T004, T101 copy 2 of T004, T003 copy 1 of T004, T004 copy 1; 1 replaced planned, planned; 2 closed T004 written, planned, 3 older"},
		{"no list of a tape between two moves", []said{first1, moved.unlisted(), itsCopy, again},
			"T001 replaced, T003 copy 1 of T004, T103 copy 2, T004 copy 1; T001 PS5 Vol. 1 · replaced by T004; 1 replaced planned, planned; 2 closed T004 written, T103 written, 1 older"},
		{"no list of a tape on standby", []said{first1.unlisted(), again.moving().unlisted()},
			"T001 copy 1, T004 standby; 1 closed T001 written, planned; 2 closed T004 queued, planned"},
		{"no list of a tape that was made again", []said{first1.unlisted(), copy1.unlisted(), says("T006", "1-1/1", 9), says("T106", "1-1/2", 10)},
			"T001 copy 1 of T006, T101 copy 2 of T006, T006 copy 1, T106 copy 2; 1 closed T006 written, T106 written, 2 older"},
		// What has no end of data never counts. Nothing gives way to it, and it gives way to what has all of it.
		{"an old tape without an end of data", []said{first1.endless(), first2, moved, itsCopy},
			"T001 replaced, T002 replaced, T003 copy 1, T103 copy 2; T001 PS5 Vol. 1 · replaced by T003; T002 PS5 Vol. 2 · replaced by T003; 1 replaced planned, planned; 2 closed T003 written, T103 written"},
		{"an old tape without an end of data, with the only copy of a file", []said{says("T001", "1-1/1", 1, later).endless(), copy1, says("T006", "1-1/1", 9)},
			"T001 damaged of T006, T101 copy 2, T006 copy 1; 1 closed T006 written, T101 written"},
		{"the new tape without an end of data", []said{first1, first2, moved.endless()},
			"T001 copy 1, T002 copy 1, T003 damaged; 1 closed T001 written, planned; 2 closed T002 written, planned"},
		{"the new tape without an end of data, and its copy", []said{first1, first2, moved.endless(), itsCopy},
			"T001 replaced, T002 replaced, T003 damaged, T103 copy 2; T001 PS5 Vol. 1 · replaced by T103; T002 PS5 Vol. 2 · replaced by T103; 1 replaced planned, planned; 2 closed T003 lost, T103 written"},
		{"a tape on standby without an end of data", []said{first1, again.moving().endless()},
			"T001 copy 1, T004 damaged; 1 closed T001 written, planned; 2 closed T004 lost, planned"},
		{"all tapes of a volume without an end of data", []said{first1.endless(), copy1.endless()},
			"T001 damaged, T101 damaged; 1 closed T001 lost, T101 lost"},
		{"an open tape without an end of data", []said{first1.open().endless()},
			"T001 damaged; 1 closed T001 lost, planned"},
		{"all of them", []said{first1, first2, copy1, copy2, moved, itsCopy, again},
			"T001 replaced, T002 replaced, T101 copy 2 of T004, T102 copy 2 of T004, T003 replaced, T103 copy 2, T004 copy 1; T001 PS5 Vol. 1 · replaced by T003; T002 PS5 Vol. 2 · replaced by T003; T003 PS5 Vol. 1–2 · replaced by T004; 1 replaced planned, planned; 2 closed T004 written, T103 written, 2 older"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var ids []string
			for _, d := range tt.tapes {
				ids = append(ids, d.ID)
			}
			results := map[string][]string{}
			for i, order := range shuffled(len(tt.tapes)) {
				s := newShelf(t)
				var read []string
				for _, i := range order {
					s.readsTape(tt.tapes[i])
					read = append(read, tt.tapes[i].ID)
				}
				if i == 0 { // a recovery that was interrupted reads its tape once more
					for _, d := range tt.tapes {
						s.readsTape(d)
					}
				}
				is := s.becomes(ids)
				results[is] = append(results[is], strings.Join(read, " "))
				if s.lacksNothing(tt.tapes); t.Failed() {
					t.Fatalf("after %s: %s", strings.Join(read, " "), is)
				}
			}
			for _, is := range slices.Sorted(maps.Keys(results)) {
				if is != tt.want {
					t.Errorf("%d orders, such as %s:\n got %s\nwant %s", len(results[is]), results[is][0], is, tt.want)
				}
			}
		})
	}
}

// A tape that the catalog knows as lost gives way to one of the same volumes, whichever is newer, because it
// counts for nothing. Somebody who finds it can keep it. An older copy of a first copy that is kept for its
// files goes on so with the next move.
func TestRecoveredBesideWhatTheCatalogKnows(t *testing.T) {
	t.Parallel()
	first, moved, again := says("T001", "1-1/1", 1), says("T003", "1-2/1", 5), says("T004", "1-2/1", 8)
	for _, tt := range []struct {
		name  string
		first said
		is    library.Condition
		then  said
		want  string
		again string // the first tape when it counts again, if it has no list
	}{
		{"an old tape that is lost", first, library.Lost, moved, "T001 replaced, T003 copy 1", ""},
		{"one that is damaged", first, library.Damaged, moved, "T001 replaced, T003 copy 1", ""},
		{"one that is destroyed", first, library.Destroyed, moved, "T001 destroyed, T003 copy 1", ""},
		{"the newer tape is lost", again, library.Lost, moved, "T004 replaced, T003 copy 1", ""},
		{"the new tape is lost, and an old one is read", moved, library.Lost, first, "T003 lost, T001 copy 1", ""},
		// Nobody knows everything on these, so they are never replaced, and count again beside the others.
		{"a lost one without a list", first.unlisted(), library.Lost, moved, "T001 lost of T003, T003 copy 1", "T001 copy 1 of T003"},
		{"a damaged one without a list", first.unlisted(), library.Damaged, moved, "T001 damaged of T003, T003 copy 1", "T001 copy 1 of T003"},
		{"a destroyed one without a list", first.unlisted(), library.Destroyed, moved, "T001 destroyed, T003 copy 1", ""},
		{"the newer tape is lost and has no list", again.unlisted(), library.Lost, moved, "T004 lost of T003, T003 copy 1", "T004 copy 1 of T003"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			s.readsTape(tt.first)
			s.mark(tt.first.ID, tt.is)
			s.readsTape(tt.then)
			s.want("the tapes", s.roles(tt.first.ID, tt.then.ID), tt.want)
			if s.tape(tt.first.ID).Condition != library.Destroyed && tt.first.partly && tt.is != library.OK {
				if one := s.tape(tt.first.ID); !one.Full {
					t.Error("something could be written behind unknown files")
				}
				s.do(func(t *library.Tx) error {
					if tt.is == library.Lost {
						return t.Find(tt.first.ID)
					}
					return t.Repair(tt.first.ID)
				})
				s.want("when it counts again", s.roles(tt.first.ID), tt.again)
			}
			if tt.is == library.Destroyed && s.tape(tt.first.ID).ReplacedBy != tt.then.ID {
				t.Error("somebody still misses the destroyed tape")
			}
		})
	}
	t.Run("two moves that were not done", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.readsTape(moved.moving())
		if _, err := s.describe(again.moving().Described); !errors.Is(err, library.ErrNotOurs) {
			t.Errorf("a second tape on Standby for the same copy: %v", err)
		}
	})
	t.Run("the next move", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.readsTape(first.open())
		s.readsTape(moved.without("games/1"))
		s.want("after the recovery", s.roles("T001"), "T001 copy 1 of T003")
		if one := s.tape("T001"); !one.Full || one.GetsMore() {
			t.Errorf("an older copy can get more files: %+v", one)
		}
		next := s.write(to(1, 2))
		s.do(func(t *library.Tx) error {
			return errors.Join(t.Written(next, empty), t.Complete(next), t.TakePlace(next, true))
		})
		s.want("after the move", s.roles("T001"), "T001 copy 1 of "+next)
	})
}

// Nothing is written behind files that the catalog does not know, also not after a lost or damaged tape
// counts again. A tape that never comes back stays as it is.
func TestFillUnlisted(t *testing.T) {
	t.Parallel()
	open := says("T001", "1-1/1", 1).open()
	for _, tt := range []struct {
		is    library.Condition
		after bool // full
	}{{library.OK, true}, {library.Lost, true}, {library.Damaged, true}, {library.Destroyed, false}} {
		s := newShelf(t)
		s.readsTape(open)
		if tt.is != library.OK {
			s.mark("T001", tt.is)
		}
		for range 2 {
			s.do(func(t *library.Tx) error { return t.FillUnlisted("T001") })
		}
		if one := s.tape("T001"); one.Full != tt.after || one.Condition != tt.is {
			t.Errorf("a tape that is %s: %+v", tt.is, one)
		}
	}
	s := newShelf(t)
	s.readsTape(open)
	s.mark("T001", library.Lost)
	s.readsTape(says("T001", "1-1/1", 1).unlisted())
	if one := s.tape("T001"); !one.Full || one.Condition != library.Lost {
		t.Errorf("a lost tape that says that it is full: %+v", one)
	}
}
