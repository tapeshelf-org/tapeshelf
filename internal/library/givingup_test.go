package library_test

import (
	"errors"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// question is what somebody sees behind the button.
func (s *shelf) question(id string) library.GivingUp {
	s.Helper()
	g, err := s.BeforeGivingUp(s.Context(), id)
	s.must(err)
	quick, err := s.MayGiveUp(s.Context(), id)
	if s.must(err); quick.Refused != g.Refused || quick.Newer != g.Newer || quick.Job != g.Job {
		s.Errorf("the page of %s says %+v, and the question %+v", id, quick, g)
	}
	return g
}

// giveUp answers it.
func (s *shelf) giveUp(g library.GivingUp) (library.Tape, error) {
	return s.GiveUp(s.Context(), g.Tape.ID, library.Discarded{Version: g.Tape.Version, Nowhere: g.Elsewhere.Nowhere.Files})
}

// refusesToGiveUp wants the question to say why, and the answer to somebody who has not seen that to change nothing.
func (s *shelf) refusesToGiveUp(id string, why library.NotGivenUp, message string) {
	s.Helper()
	g := s.question(id)
	if g.Refused != why {
		s.Errorf("giving up %s is refused as %q, want %q", id, g.Refused, why)
	}
	_, err := s.giveUp(g)
	wantFault(s.T, err, fault.Conflict, message)
	if now := s.tape(id); now.Version != g.Tape.Version || now.Condition != g.Tape.Condition {
		s.Errorf("a refused answer has changed %s to %+v", id, now)
	}
}

// put is onTape for a file that is number n of the catalog, so that the catalog knows whether the NAS has it.
func (s *shelf) put(id string, n int64, path string) {
	s.Helper()
	scan, err := s.catalog.StartScan(s.Context(), catalogtest.Now)
	s.must(err)
	hash := catalogtest.Hash(path)
	_, err = s.catalog.RecordScan(s.Context(), catalog.Batch{Scan: scan, Collection: s.ps5, Found: []catalog.Found{{Path: path, Size: 5, ModTime: catalogtest.Now, SHA256: hash}}})
	s.must(err)
	s.entry(s.tape(id).Row, catalog.Written{Size: 5, Content: &catalog.WrittenContent{File: n, Size: 5, ModTime: catalogtest.Now, SHA256: *hash}})
}

// movedFiles is moved for the volumes 1 and 2, with the files 1 and 2 on T001 and 3 on T002. The new tape has
// only 2.
func (s *shelf) movedFiles() string {
	s.Helper()
	first := s.write(ps5(0, 1))
	s.put(first, 1, "games/1")
	s.put(first, 2, "games/2")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(first, empty), t.Fill(first)) })
	second := s.write(ps5(0, 1))
	s.put(second, 3, "games/3")
	s.do(func(t *library.Tx) error { return errors.Join(t.Written(second, empty), t.Fill(second)) })
	number := s.write(to(1, 2))
	s.put(number, 2, "games/2")
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written(number, empty), t.Complete(number), t.TakePlace(number, true))
	})
	return number
}

// Both kinds of old tapes can be given up. Then their files do not count any more, no check is due, and the
// cartridge can be erased.
func TestGiveUpAnOldTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.wants(1)
	number := s.movedFiles()
	_, err := s.KeepReplaced(t.Context(), "T001", 0)
	s.must(err)
	s.want("the old tapes", s.roles("T001", "T002"), "T001 copy 2 of "+number+", T002 replaced")
	if s.tape("T001").NextCheckAt == nil {
		t.Error("the older copy has no check")
	}
	for id, files := range map[string]int64{"T001": 2, "T002": 1} {
		g := s.question(id)
		if g.Refused != "" || g.Newer != number || g.Elsewhere.Files.Files != files || g.Elsewhere.OnNAS.Files != files || g.Elsewhere.Nowhere.Files != 0 {
			t.Errorf("the question about %s is %+v", id, g)
		}
		if c := s.cartridge(loadedTape(s.tape(id))); c.Keep == "" {
			t.Errorf("before, somebody can erase %s", id)
		}
		_, err := s.GiveUp(t.Context(), id, library.Discarded{})
		wantFault(t, err, fault.BadRequest, "is required")
		gone, err := s.giveUp(g)
		s.must(err)
		if gone.Condition != library.Retired || gone.ReplacedBy != number || gone.PartOf != "" || gone.NextCheckAt != nil {
			t.Errorf("afterwards, it is %+v", gone)
		}
		if c := s.cartridge(loadedTape(gone)); c.Keep != "" {
			t.Errorf("the cartridge of %s: %s", id, c.Keep)
		}
		_, err = s.giveUp(g)
		wantFault(t, err, fault.Conflict, "changed in the meantime")
		s.refusesToGiveUp(id, library.NotOld, id+" is retired already")
	}
}

// Between the question and the answer, a file goes from the NAS, and another tape turns out to lack one. The answer
// to the old number changes nothing.
func TestTheNumberOfFilesIsCountedAgain(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.wants(1)
	number := s.movedFiles()
	is := s.roles("T001")

	seen := func(nas, tapes, nowhere int64) library.GivingUp {
		t.Helper()
		g := s.question("T001")
		if e := g.Elsewhere; e.OnNAS.Files != nas || e.OnTapes.Files != tapes || e.Nowhere.Files != nowhere {
			t.Errorf("%d files on the NAS, %d on tapes, %d nowhere, want %d, %d and %d", e.OnNAS.Files, e.OnTapes.Files, e.Nowhere.Files, nas, tapes, nowhere)
		}
		return g
	}
	refused := func(g library.GivingUp, n int64) {
		t.Helper()
		_, err := s.giveUp(g)
		wantFault(t, err, fault.Conflict, "neither on the NAS nor on another tape that counts")
		if f, _ := errors.AsType[*fault.Error](err); f == nil || f.Details["missing_files"] != n {
			t.Errorf("the answer is %+v, want %d files", f, n)
		}
		s.want("after the refusal", s.roles("T001"), is)
	}
	first := seen(2, 0, 0)
	s.gone(1, 2)
	refused(first, 1)
	second := seen(0, 1, 1)
	if len(second.Others) != 1 || second.Others[0].Tape.ID != number {
		t.Errorf("the other tapes are %+v", second.Others)
	}

	// A check cannot read the file on the new tape.
	files, err := s.catalog.ToCheck(t.Context(), s.tape(number).Row, catalog.Recorded{}, 10)
	s.must(err)
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		return catalog.In(t.Context(), q).Checked(files[len(files)-1].ID, []int64{0}, true)
	}))
	refused(second, 2)
	gone, err := s.giveUp(seen(0, 0, 2))
	s.must(err)
	if gone.Condition != library.Retired {
		t.Errorf("with the number of now, it is %+v", gone)
	}
}

// Whatever is no old tape has no button, also if it still has a note from the time when it was one.
func TestOnlyOldTapesAreGivenUp(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	number := s.moved(1, 1, "1")
	message := func(id string) string {
		return "No other tape has taken the place of " + id + ", so it cannot be retired. If nobody needs it all the same, mark it as destroyed."
	}
	s.refusesToGiveUp("T001", library.NotOld, message("T001"))
	s.refusesToGiveUp(number, library.NotOld, message(number))
	s.do(func(t *library.Tx) error { return errors.Join(t.Fill(number), t.TakePlace(number, true)) })
	if one := s.tape("T001"); one.PartOf != "" || one.Copy != 2 || one.Mark == nil {
		t.Fatalf("T001 is no ordinary copy: %+v", one)
	}
	s.refusesToGiveUp("T001", library.NotOld, message("T001"))
	s.refusesToGiveUp(number, library.NotOld, message(number))
	s.mark("T001", library.Lost)
	s.refusesToGiveUp("T001", library.NotOld, "T001 is lost, so it cannot be retired. Mark it as found first")
	_, err := s.GiveUp(t.Context(), "T099", library.Discarded{Version: 1})
	wantFault(t, err, fault.NotFound, "T099")
}

// Without a newer tape, an old one may be all that is left, also if somebody has replaced it.
func TestTheLastTapeIsNotGivenUp(t *testing.T) {
	t.Parallel()
	const message = "it may be all that is left"
	s := newShelf(t)
	s.wants(1)
	number := s.moved(1, 2, "1", "2")
	s.do(func(t *library.Tx) error { return errors.Join(t.Fill(number), t.TakePlace(number, true)) })
	_, err := s.KeepReplaced(t.Context(), "T001", 0)
	s.must(err)
	kept, replaced := s.question("T001"), s.question("T002")
	s.mark(number, library.Lost)
	for _, g := range []library.GivingUp{kept, replaced} {
		if now := s.tape(g.Tape.ID); now.Version != g.Tape.Version {
			t.Errorf("%s has another version, which alone refuses the answer", now.ID)
		}
		_, err := s.giveUp(g) // the page still has the button
		wantFault(t, err, fault.Conflict, message)
		s.refusesToGiveUp(g.Tape.ID, library.AllThatIsLeft, message)
	}
	s.do(func(t *library.Tx) error { return t.Find(number) })
	if g := s.question("T001"); g.Refused != "" {
		t.Errorf("with the newer tape again, it is refused: %s", g.Refused)
	}

	// A whole copy of the newer tape is as good, and one that nobody has finished is not.
	second := s.write(library.Target{Collection: "ps5", Volume: 2, Copy: 2, From: 1})
	s.onTape(second, "games/copy")
	s.do(func(t *library.Tx) error { return t.Written(second, tape.Usage{Capacity: 1000, Free: 900}) })
	s.mark(number, library.Lost)
	s.refusesToGiveUp("T001", library.AllThatIsLeft, message)
	s.do(func(t *library.Tx) error { return t.Fill(second) })
	if g := s.question("T001"); g.Refused != "" {
		t.Errorf("with a copy of the newer tape, it is refused: %s", g.Refused)
	}
	s.mark(second, library.Damaged)
	s.refusesToGiveUp("T001", library.AllThatIsLeft, message)
}

// Two older copies of the same volume do not speak for each other: each can lack what the other has.
func TestAnotherOldTapeIsNoNewerOne(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.wants(3)
	number := s.moved(1, 2, "1", "1/2", "2")
	s.do(func(t *library.Tx) error { return errors.Join(t.Fill(number), t.TakePlace(number, true)) })
	s.want("the old tapes", s.roles("T001", "T101"), "T001 copy 3 of "+number+", T101 copy 2 of "+number)
	s.mark(number, library.Lost)
	for _, id := range []string{"T001", "T101"} {
		s.refusesToGiveUp(id, library.AllThatIsLeft, "it may be all that is left")
	}
}

func TestATapeThatAJobNeedsIsNotGivenUp(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	number := s.moved(1, 1, "1")
	s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
	before := s.question("T001")
	s.job("queued", "T001")
	_, err := s.giveUp(before)
	wantFault(t, err, fault.Conflict, "T001 is needed by job")
	s.refusesToGiveUp("T001", library.NeededByJob, "T001 is needed by job")
	if g := s.question("T001"); g.Job == 0 {
		t.Error("the question does not name the job")
	}
}

// The files of an old snapshot can all be somewhere, and still nobody else knows what the folders were like.
func TestATapeWithTheOnlySnapshotIsNotGivenUp(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	one := s.write(snaps(0, 1))
	first := s.snapshot(one)
	other := s.write(snaps(1, 2))
	s.second(first, other)
	s.do(func(tx *library.Tx) error { return tx.Fill(other) })
	// The new tape begins with the next snapshot, so the first one is only on the tapes one and other.
	again := s.write(library.Target{Collection: "snaps", Volume: 1, Copy: 2, Instead: true})
	s.second(s.snapshot(one), again)
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Fill(again), tx.Complete(again)) })
	if g := s.question(other); g.Refused != "" || g.Tape.Condition != library.Replaced {
		t.Errorf("although %s has the snapshot too, it is refused as %q: %+v", one, g.Refused, g.Tape)
	}
	s.mark(one, library.Lost)
	s.refusesToGiveUp(other, library.HasSnapshots, "snapshots that are on no other tape")
}

// The catalog may lack files of an old tape. Then the number of files is not about all of them, so whoever does not
// say that they give up the others too is refused, and so is whoever has seen the question before that.
func TestGiveUpATapeThatIsUnlisted(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		becomes func(s *shelf)
		helps   string
	}{
		"replaced": {func(*shelf) {}, "Keep the tape, so that it counts again, and check it: a check reads"},
		"an older copy": {func(s *shelf) {
			_, err := s.KeepReplaced(s.Context(), "T001", 0)
			s.must(err)
		}, "Check the tape first: a check reads"},
		"a damaged one": {func(s *shelf) {
			_, err := s.KeepReplaced(s.Context(), "T001", 0)
			s.must(err)
			s.mark("T001", library.Damaged)
		}, "Check the tape first: if nothing is wrong with it, it counts again"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			s.wants(1)
			s.movedFiles()
			tt.becomes(s)
			before := s.question("T001")
			if before.Refused != "" || before.Unknown() {
				t.Fatalf("the question is %+v", before)
			}
			s.unlisted("T001", true)
			_, err := s.giveUp(before)
			wantFault(t, err, fault.Conflict, "changed in the meantime")
			_, err = s.Decide(t.Context(), "T001", library.Discard, "", library.Discarded{})
			wantFault(t, err, fault.Conflict, "T001 can have files that the catalog does not know, so nobody can say whether they exist anywhere else. "+tt.helps)
			g := s.question("T001")
			if !g.Unknown() || g.Elsewhere.Files.Files != 2 {
				t.Errorf("the question is %+v", g)
			}
			gone, err := s.giveUp(g)
			if s.must(err); gone.Condition != library.Retired {
				t.Errorf("afterwards, it is %+v", gone)
			}
		})
	}
}
