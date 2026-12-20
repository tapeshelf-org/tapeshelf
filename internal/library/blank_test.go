package library_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// blank is such as "3, 1 promised".
func (s *shelf) blank() string {
	s.Helper()
	b, err := s.BlankTapes(s.Context())
	s.must(err)
	count := "not counted"
	if b.Count != nil {
		count = fmt.Sprint(*b.Count)
	}
	return fmt.Sprintf("%s, %d promised", count, b.Promised)
}

func TestBlankTapes(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.want("at first", s.blank(), "not counted, 0 promised")
	s.write(ps5(0, 1))
	s.want("formatted before anybody has counted", s.blank(), "not counted, 0 promised")

	for _, n := range []int{-1, 10_000} {
		wantFault(t, s.SetBlankTapes(t.Context(), n), fault.BadRequest, "count must be a number from 0 to 9999")
	}
	s.published()
	s.must(s.SetBlankTapes(t.Context(), 0))
	s.want("counted, none", s.blank()+", event "+s.published(), "0, 0 promised, event blank")
	s.must(s.SetBlankTapes(t.Context(), 2))
	s.must(s.SetBlankTapes(t.Context(), 2))
	s.want("counted twice", s.blank()+", event "+s.published(), "2, 0 promised, event blank")

	job, _ := s.reserve(ps5(0, 1))
	s.want("reserved", s.blank(), "2, 1 promised")
	begun := s.begin(job, "cartridge 2")
	s.want("begun", s.blank(), "2, 1 promised")
	s.published()
	s.formatted(job, begun.Barcode)
	s.want("formatted", s.blank(), "1, 0 promised")
	if got := s.published(); got != "blank T002 ps5" && got != "T002 ps5 blank" {
		t.Errorf("the events of a formatted tape are %q", got)
	}

	// What is rolled back has taken nothing.
	broken := errors.New("broken")
	job, _ = s.reserve(ps5(0, 1))
	begun = s.begin(job, "cartridge 3")
	err := s.Change(t.Context(), func(tx *library.Tx) error {
		if _, err := tx.Formatted(job, tape.VolumeInfo{UUID: "u", Barcode: begun.Barcode}, empty); err != nil {
			return err
		}
		return broken
	})
	if !errors.Is(err, broken) {
		t.Fatal(err)
	}
	s.want("rolled back", s.blank(), "1, 1 promised")

	s.formatted(job, begun.Barcode)
	s.write(ps5(0, 1))
	s.want("one more than there were", s.blank(), "0, 0 promised")
}

func TestHaveLabels(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	want := func(when string, n int, want bool) {
		t.Helper()
		if got, err := s.HaveLabels(t.Context(), n); err != nil || got != want {
			t.Errorf("%s: %t, %v", when, got, err)
		}
	}
	printed := func(kind label.Kind, numbers ...string) {
		t.Helper()
		s.do(func(tx *library.Tx) error {
			var errs []error
			for _, number := range numbers {
				errs = append(errs, tx.SetPrinted(number, kind))
			}
			return errors.Join(errs...)
		})
	}
	want("nothing printed", 2, false)
	printed(label.Case, "T001", "T002")
	want("only those for the cases", 2, false)
	printed(label.Cartridge, "T001", "T002")
	want("both", 2, true)
	want("one is missing", 3, false)
	job, _ := s.reserve(ps5(0, 1))
	want("the first one is promised", 2, true)
	s.formatted(job, s.begin(job, "c").Barcode)
	want("the first one is written", 1, true)
	want("there is no label for T003", 2, false)

	// An insert lists what is on the tape, so it does not hold when more was written.
	needs := func(when string, kind label.Kind, want bool) {
		t.Helper()
		s.do(func(tx *library.Tx) error {
			one, err := tx.Tape("T001")
			if err == nil && tx.NeedsLabel(one, kind) != want {
				t.Errorf("%s: T001 needs a label of the kind %s: %t", when, kind, !want)
			}
			return err
		})
	}
	needs("without an insert", label.Insert, true)
	printed(label.Insert, "T001")
	needs("with an insert", label.Insert, false)
	s.do(func(tx *library.Tx) error { return tx.Fill("T001") })
	needs("when the tape is full", label.Insert, true)
	needs("when the tape is full", label.Case, false)
	printed(label.Insert, "T001")
	printed(label.Insert, "T001")
	needs("with the second insert", label.Insert, false)
}
