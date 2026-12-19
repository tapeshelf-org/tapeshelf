package library_test

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// TestUpcoming compares what the settings page says with the numbers that the next jobs
// really get.
func TestUpcoming(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	want := func(what string, g tape.Generation, want library.Upcoming) {
		t.Helper()
		got, err := s.Upcoming(t.Context(), g)
		s.must(err)
		if got != want {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
	want("an empty library", 5, library.Upcoming{Tape: "T001", Barcode: "T00001L5"})
	want("no drive", 0, library.Upcoming{Tape: "T001"})

	s.pairs(1)
	open := s.write(ps5(0, 1))
	want("an open volume needs no copy yet", 6, library.Upcoming{Tape: "T003", Barcode: "T00003L6"})
	s.do(func(tx *library.Tx) error { return tx.Fill(open) })
	want("a closed one does", 5, library.Upcoming{Tape: "T003", Barcode: "T00003L5", Copy: "T102", CopyOf: "PS5 Vol. 2"})

	s.set("numbering.prefix", "K")
	want("a copy has the prefix of its original", 5, library.Upcoming{Tape: "K001", Barcode: "K00001L5", Copy: "T102", CopyOf: "PS5 Vol. 2"})
	s.set("numbering.copy_scheme", config.CopyNextFree)
	want("the next free number", 5, library.Upcoming{Tape: "K001", Barcode: "K00001L5", Copy: "K001", CopyOf: "PS5 Vol. 2"})
	if id := s.write(ps5(2, 2)); id != "K001" {
		t.Errorf("the copy has got %s", id)
	}
	_, err := s.Upcoming(t.Context(), 3)
	wantFault(t, err, fault.Conflict, "generation")
}
