package library_test

import (
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// TestAnotherDriveTakesOver has LTO-5 tapes in every state.
func TestAnotherDriveTakesOver(t *testing.T) {
	t.Parallel()
	for drive, want := range map[tape.Generation]struct{ does, full, blank string }{
		5: {"writes [T001 T002 T101], reads [], cannot read [], closes []", "T001", "7 <nil>"},
		6: {"writes [T001 T002 T101], reads [], cannot read [], closes []", "T001", "7 <nil>"},
		7: {"writes [], reads [T001 T002 T101], cannot read [], closes [T002]", "T001 T002", "0 <nil>"},
		8: {"writes [], reads [], cannot read [T001 T002 T101], closes []", "T001", "0 <nil>"},
	} {
		t.Run(drive.String(), func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			ctx := t.Context()
			s.write(ps5(0, 1))
			s.do(func(t *library.Tx) error { return t.Fill("T001") })
			s.write(ps5(0, 1))
			s.write(ps5(1, 2)) // a copy that is not complete
			s.write(ps5(0, 1))
			s.mark("T003", library.Lost)
			s.must(s.SetBlankTapes(ctx, 7))
			// T002 has a file that was read back, and more than is read at once that were not.
			s.onTape("T002", "games/a")
			written := make([]catalog.Written, 1001)
			for i := range written {
				written[i] = catalog.Written{Size: 5, Block: int64(i + 10), Partition: "b", Content: &catalog.WrittenContent{File: 1, Size: 5, SHA256: *catalogtest.Hash("games/a")}}
			}
			_, err := s.catalog.RecordWritten(ctx, s.tape("T002").Row, 1, catalogtest.Now, written)
			s.must(err)
			s.published()

			d, err := s.Drive(ctx, drive)
			s.must(err)
			s.want("the drive", fmt.Sprintf("writes %v, reads %v, cannot read %v, closes %v", d.Writes, d.ReadsOnly, d.Unreadable, d.Closes), want.does)
			s.do(func(t *library.Tx) error { return t.TakeOver(drive, 5) })
			full := ""
			all, err := s.Tapes(ctx)
			s.must(err)
			for _, one := range all {
				if one.Full {
					full += " " + one.ID
				}
			}
			s.want("the closed tapes", full, " "+want.full)
			blank, err := s.BlankTapes(ctx)
			s.must(err)
			count := 0
			if blank.Count != nil {
				count = *blank.Count
			}
			s.want("the blank tapes", fmt.Sprint(count, " ", err), want.blank)
			unread, err := s.store.Read().ListUnverifiedTapes(ctx)
			s.must(err)
			if (len(unread) == 0) != (drive == 7) {
				t.Errorf("what was not read back is on the tapes %v", unread)
			}
			if s.archived() != 5 {
				t.Errorf("%d bytes count, want those that were read back", s.archived())
			}
			if events := s.published(); (events == "") != (drive < 7) {
				t.Errorf("the events are %q", events)
			}
			s.do(func(t *library.Tx) error { return t.TakeOver(drive, drive) })
			s.want("the events of the second time", s.published(), "")
		})
	}
}

// Without a drive before, the blank tapes were counted for this one.
func TestTheFirstDriveKeepsTheBlankTapes(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.must(s.SetBlankTapes(t.Context(), 7))
	s.do(func(t *library.Tx) error { return t.TakeOver(8, 0) })
	if blank, err := s.BlankTapes(t.Context()); err != nil || blank.Count == nil || *blank.Count != 7 {
		t.Errorf("%+v, %v", blank, err)
	}
}
