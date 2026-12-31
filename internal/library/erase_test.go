package library_test

import (
	"errors"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (s *shelf) cartridge(loaded tape.Tape) library.Cartridge {
	s.Helper()
	c, err := s.Cartridge(s.Context(), loaded)
	s.must(err)
	return c
}

func loadedTape(t library.Tape) tape.Tape {
	return tape.Tape{Cartridge: t.Cartridge, Generation: 5, Content: tape.ContentVolume, Volume: tape.VolumeInfo{UUID: t.UUID}}
}

// Only a tape that somebody has given up may be erased, whichever of its two marks it is
// recognised by.
func TestWhichTapesMayBeErased(t *testing.T) {
	t.Parallel()
	for condition, action := range map[library.Condition]string{
		library.OK: "", library.Lost: "lose", library.Damaged: "damage", library.Replaced: "replace",
		library.Destroyed: "destroy", library.Retired: "retire",
	} {
		t.Run(string(condition), func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			s.write(ps5(0, 1))
			s.write(ps5(0, 1))
			if action != "" {
				s.do(func(tx *library.Tx) error { return actions[action].do(tx, "T001") })
			}
			one := s.tape("T001")
			exchanged, copied := loadedTape(one), loadedTape(one)
			exchanged.Cartridge = "another chip"
			copied.Volume.UUID = "another volume"
			may := condition == library.Destroyed || condition == library.Retired
			for what, in := range map[string]tape.Tape{"the tape": loadedTape(one), "by its UUID": exchanged, "by its cartridge": copied} {
				c := s.cartridge(in)
				if c.Tape == nil || c.Tape.ID != "T001" || (c.Keep == "") != may {
					t.Errorf("%s: %+v, want that it may be erased: %t", what, c, may)
				}
				if may {
					continue
				}
				wantFault(t, s.Change(t.Context(), func(tx *library.Tx) error { return tx.Erase(in, library.Loss{}) }), fault.Conflict, "This is T001")
				if now := s.tape("T001"); now.Condition != condition {
					t.Errorf("%s: a refused erase has made the tape %s", what, now.Condition)
				}
			}
			if may {
				s.do(func(tx *library.Tx) error { return tx.Erase(loadedTape(one), library.Loss{}) })
				if now := s.tape("T001"); now.Condition != library.Destroyed {
					t.Errorf("after the erase, the tape is %s", now.Condition)
				}
			}
		})
	}
}

func TestErasedTapesAreBlankAgain(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.must(s.SetBlankTapes(t.Context(), 3))
	s.write(ps5(0, 1))
	one := s.tape("T001")
	s.want("formatted", s.blank(), "2, 0 promised")

	s.do(func(tx *library.Tx) error { return tx.Destroy("T001") })
	s.want("marked as destroyed, which a broken tape is too", s.blank(), "2, 0 promised")

	s.published()
	s.do(func(tx *library.Tx) error { return tx.Erase(loadedTape(one), library.Loss{}) })
	s.want("erased", s.blank()+", event "+s.published(), "3, 0 promised, event blank")
	s.do(func(tx *library.Tx) error { return tx.Erase(loadedTape(one), library.Loss{}) })
	s.want("erased again, because the power was cut", s.blank(), "3, 0 promised")

	s.do(func(tx *library.Tx) error {
		return tx.Erase(tape.Tape{Cartridge: "foreign", Content: tape.ContentOther}, library.Loss{})
	})
	s.want("a tape of another program", s.blank(), "3, 0 promised")

	// The cartridge becomes another tape, and the same can happen to that one.
	job, _ := s.reserve(ps5(0, 1))
	begun := s.begin(job, one.Cartridge)
	second := s.formatted(job, begun.Barcode)
	s.want("formatted again", s.blank(), "2, 0 promised")
	if c := s.cartridge(loadedTape(second)); c.Keep == "" || c.Tape.ID != second.ID {
		t.Errorf("the cartridge is %+v, want that it is %s and counts", c, second.ID)
	}
	s.do(func(tx *library.Tx) error { return tx.Retire(second.ID) })
	s.do(func(tx *library.Tx) error { return tx.Erase(loadedTape(second), library.Loss{}) })
	s.want("erased for the second time", s.blank(), "3, 0 promised")
}

func TestErasingBeforeAnybodyHasCounted(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.do(func(tx *library.Tx) error { return tx.Retire("T001") })
	s.do(func(tx *library.Tx) error { return tx.Erase(loadedTape(s.tape("T001")), library.Loss{}) })
	s.want("erased", s.blank(), "not counted, 0 promised")
}

func TestFilesThatExistNowhereElse(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "a/game.pkg")
	if c := s.cartridge(loadedTape(s.tape("T001"))); c.Keep == "" || c.Nowhere.Files != 0 {
		t.Errorf("for a tape that counts: %+v", c)
	}
	s.do(func(tx *library.Tx) error { return tx.Retire("T001") })
	if c := s.cartridge(loadedTape(s.tape("T001"))); c.Keep != "" || c.Nowhere.Files != 0 {
		t.Errorf("the NAS has the file: %+v", c)
	}
	later := catalogtest.Now.Add(time.Hour)
	scan, err := s.catalog.StartScan(t.Context(), later)
	s.must(err)
	_, err = s.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: s.ps5, Gone: []int64{1}})
	s.must(err)
	if c := s.cartridge(loadedTape(s.tape("T001"))); c.Keep != "" || c.Nowhere.Files != 1 {
		t.Errorf("the file is gone from the NAS: %+v", c)
	}
}

// The question before a tape is erased says what nobody knows, and an answer allows no more than the question has said.
func TestWhatIsLostWithATape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "a/game.pkg")
	s.do(func(tx *library.Tx) error { return tx.Destroy("T001") })
	in := loadedTape(s.tape("T001"))
	refused := func(told library.Loss) {
		t.Helper()
		if err := s.Change(t.Context(), func(tx *library.Tx) error { return tx.Erase(in, told) }); !errors.Is(err, library.ErrMoreLost) {
			t.Errorf("after a question with %+v: %v", told, err)
		}
	}
	nothing := s.cartridge(in).Loss
	if nothing != (library.Loss{}) {
		t.Errorf("the NAS has everything: %+v", nothing)
	}

	// The catalog comes back from the tapes, so nobody has seen the file.
	s.do(func(tx *library.Tx) error { return tx.SetUnlisted("T001", true) })
	unlisted := s.cartridge(in).Loss
	if !unlisted.Unknown || unlisted.NotSeen.Files != 0 {
		t.Errorf("the catalog may lack files: %+v", unlisted)
	}
	refused(nothing)
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		if _, err := catalog.In(t.Context(), q).AddSource(s.ps5, "a", true); err != nil {
			return err
		}
		return q.SetAllFoldersUnseen(t.Context())
	}))
	unseen := s.cartridge(in).Loss
	if unseen.NotSeen.Files != 1 || unseen.NotSeen.Bytes == 0 || unseen.Nowhere.Files != 0 {
		t.Errorf("nobody has seen the file: %+v", unseen)
	}
	refused(unlisted)

	// A scan does not find it.
	scan, err := s.catalog.StartScan(t.Context(), catalogtest.Now.Add(time.Hour))
	s.must(err)
	_, err = s.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: s.ps5, Gone: []int64{1}})
	s.must(err)
	refused(unseen)
	now := s.cartridge(in).Loss
	if now.Nowhere.Files != 1 || now.NotSeen.Files != 0 || !now.Unknown {
		t.Errorf("the file is gone: %+v", now)
	}
	s.do(func(tx *library.Tx) error { return tx.Erase(in, now) })
}
