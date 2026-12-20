package library_test

import (
	"maps"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// Somebody has chosen a place for one copy. It stays so for the tape that replaces it, as long as
// the place exists.
func TestChosenPlaceOfACopy(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.copiesBelong("family-house")
	s.write(ps5(0, 1))
	chosen := ps5(1, 2)
	chosen.Place = "moon"
	wantFault(t, s.Change(t.Context(), func(tx *library.Tx) error { _, err := tx.Reserve(99, chosen); return err }), fault.BadRequest, "moon")

	copied := func(target library.Target) string {
		t.Helper()
		id := s.full(target)
		s.do(func(tx *library.Tx) error { return tx.Complete(id) })
		return id
	}
	chosen.Place = "office"
	first := copied(chosen)
	s.want("a copy with a place of its own", s.belongs(first), "office copy")
	s.do(func(tx *library.Tx) error { return tx.Lose(first) })
	second := copied(ps5(1, 2))
	s.want("the one that replaces it", s.belongs(second), "office copy")
	s.want("another copy", s.belongs(copied(ps5(1, 3))), "")
	s.must(s.DeletePlace(t.Context(), "office"))
	s.want("without that place", s.belongs(second), "family-house copy")
}

func TestCopyHolds(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	original := s.write(ps5(0, 1))
	second, third := library.CopyOf{Collection: "ps5", Volume: 1, Copy: 2}, library.CopyOf{Collection: "ps5", Volume: 1, Copy: 3}
	want := func(want map[library.CopyOf]library.CopyHold) {
		t.Helper()
		s.do(func(tx *library.Tx) error {
			got, err := tx.CopyHolds()
			if !maps.Equal(got, want) {
				t.Errorf("held are %v, want %v", got, want)
			}
			return err
		})
	}
	hold := func(failed bool) {
		s.do(func(tx *library.Tx) error { return tx.HoldCopy(second, &library.CopyHold{Job: 7}) })
		s.do(func(tx *library.Tx) error { return tx.HoldCopy(third, &library.CopyHold{Job: 8, Failed: failed}) })
	}
	want(map[library.CopyOf]library.CopyHold{})
	hold(true)
	want(map[library.CopyOf]library.CopyHold{second: {Job: 7}, third: {Job: 8, Failed: true}})
	// A check that finds nothing wrong is a reason to try again what has failed.
	s.do(func(tx *library.Tx) error { _, err := tx.CheckPassed(original); return err })
	want(map[library.CopyOf]library.CopyHold{second: {Job: 7}})
	s.do(func(tx *library.Tx) error { return tx.HoldCopy(second, nil) })
	want(map[library.CopyOf]library.CopyHold{})

	// Whatever is missing can be asked for, also when a job makes another copy.
	job, number := s.reserve(ps5(1, 3))
	s.do(func(tx *library.Tx) error {
		tp, err := tx.Begun(third)
		if err != nil || tp == nil || tp.ID != number || tp.UUID != "" {
			t.Errorf("the tape of copy 3 is %+v, %v", tp, err)
		}
		if tp, err := tx.Begun(second); tp != nil || err != nil {
			t.Errorf("the tape of copy 2 is %+v, %v", tp, err)
		}
		return nil
	})
	s.formatted(job, s.begin(job, "c").Barcode)
	s.do(func(tx *library.Tx) error {
		if tp, err := tx.Begun(third); err != nil || tp == nil || tp.UUID == "" {
			t.Errorf("a tape that is not complete is %+v, %v", tp, err)
		}
		return nil
	})
}
