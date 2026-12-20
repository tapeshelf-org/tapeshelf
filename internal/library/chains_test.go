package library_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// newChains is a shelf with the collection snaps, which keeps two chains. The second one belongs at
// the family house.
func newChains(t *testing.T) *shelf {
	s := newShelfWithPlaces(t)
	id, err := s.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "snaps", Name: "Snaps", LabelName: "Snaps", Kind: "snapshot", Copies: 2, CreatedAt: catalogtest.Now})
	s.must(err)
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		_, err := library.SetCopyPlaces(t.Context(), q, id, []string{"family-house"})
		return err
	}))
	return s
}

func snaps(volume, copy int) library.Target {
	return library.Target{Collection: "snaps", Volume: volume, Copy: copy}
}

// snapshot takes one, writes it to the tape of the first chain, and returns its number.
func (s *shelf) snapshot(first string) (id int64) {
	s.Helper()
	row := s.tape(first).Row
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) (err error) {
		tx := catalog.In(s.Context(), q)
		if id, err = tx.Freeze("snaps", 1, catalogtest.Now); err != nil {
			return err
		}
		_, err = tx.PutSnapshotOnTape(id, row, 100, false)
		return errors.Join(err, tx.SnapshotDone(id))
	}))
	s.do(func(t *library.Tx) error { return t.Written(first, empty) })
	return id
}

// second writes a snapshot to the tape of another chain.
func (s *shelf) second(snapshot int64, tape string) {
	s.Helper()
	row := s.tape(tape).Row
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		tx := catalog.In(s.Context(), q)
		_, err := tx.PutSnapshotCopy(snapshot, row, 2, 100, false)
		return errors.Join(err, tx.SnapshotCopyDone(2))
	}))
	s.do(func(t *library.Tx) error { return t.Written(tape, empty) })
}

// chains describes the volumes, such as "1: T001 T101 on 2", with how many tapes protect them.
func (s *shelf) chains(want string) {
	s.Helper()
	volumes, err := s.Volumes(s.Context(), "snaps")
	s.must(err)
	var got []string
	for _, v := range volumes {
		text := fmt.Sprint(v.Number, ":")
		for _, c := range v.Copies {
			text += " " + c.Tape
		}
		got = append(got, fmt.Sprintf("%s on %d", text, v.GoodCopies()))
		if missing := v.MissingCopies(); len(missing) > 0 {
			s.Errorf("volume %d can be copied: %+v", v.Number, missing)
		}
	}
	s.want("the volumes", strings.Join(got, ", "), want)
}

// What protects a tape with snapshots is another one that has the newest of them, in whatever volume
// of its chain.
func TestChains(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	one := s.write(snaps(0, 1))
	first := s.snapshot(one)
	s.chains("1: T001 on 1")
	two := s.write(snaps(1, 2))
	s.want("the second tape", two, "T101")
	s.chains("1: T001 T101 on 1")
	s.want("before anything is on it", s.belongs(two), "home more")
	s.second(first, two)
	s.chains("1: T001 T101 on 2")

	// It leaves although its chain goes on there, and comes back for the next snapshot.
	s.want("with the snapshot", s.belongs(two), "family-house copy")
	s.want("the first chain", s.belongs(one), "home more")
	s.next("1 proposed home>family-house T101")
	s.pack(1)
	s.must(s.arrived(1))
	newer := s.snapshot(one)
	s.chains("1: T001 T101 on 1")
	s.want("when there is a newer one", s.belongs(two), "home more")
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		return catalog.In(t.Context(), q).HoldSnapshotCopy(catalog.SnapshotCopy{Snapshot: newer, Copy: 2}, &catalog.SnapshotHold{Job: 3})
	}))
	s.want("when somebody has cancelled it", s.belongs(two), "family-house copy")

	// The first chain is full. Copy 2 of volume 1 has the first snapshot of volume 2.
	s.second(newer, two)
	s.do(func(tx *library.Tx) error { return tx.Fill(one) })
	next := s.write(snaps(2, 1))
	s.second(s.snapshot(next), two)
	s.chains("1: T001 T101 on 2, 2: T002 on 2")
	s.do(func(tx *library.Tx) error { return tx.Lose(two) })
	s.chains("1: T001 T101 on 1, 2: T002 on 1")

	// And a third volume of the second chain, which the first one does not have.
	s.do(func(tx *library.Tx) error { return tx.Find(two) })
	s.chains("1: T001 T101 on 2, 2: T002 on 2")
	third := s.write(snaps(3, 2))
	s.second(s.snapshot(next), third)
	s.chains("1: T001 T101 on 2, 2: T002 on 2, 3: " + third + " on 2")
}

// Volumes of two chains that have the same snapshot count once, and the places of both say whether
// one fire takes it.
func TestExposureOfChains(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	used := tape.Usage{Capacity: 1000, Free: 600}
	one := s.write(snaps(0, 1))
	first := s.snapshot(one)
	s.do(func(tx *library.Tx) error { return tx.Written(one, used) })
	s.exposed("1/1 home=1 after 1")
	two := s.write(snaps(1, 2))
	s.second(first, two)
	s.exposed("1/1 home=1 after 0")
	s.pack(1, two)
	s.must(s.arrived(1))
	s.exposed("0/1 after 0")
	newer := s.snapshot(one)
	s.do(func(tx *library.Tx) error { return tx.Written(one, used) })
	s.exposed("1/1 home=1 after 1")

	// The second chain begins a volume that the first one does not have.
	third := s.write(snaps(2, 2))
	s.second(newer, third)
	s.do(func(tx *library.Tx) error { return tx.Written(third, used) })
	s.exposed("1/1 home=1 after 0")
}

// Only a tape with all snapshots of another one, and all of their files, makes it superfluous.
func TestRecoveryOfAChain(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	one := s.write(snaps(0, 1))
	first := s.snapshot(one)
	two := s.write(snaps(1, 2))
	s.second(first, two)
	copies := func(of, want string) {
		t.Helper()
		r, err := s.Recovery(t.Context(), of)
		s.must(err)
		var got []string
		for _, c := range r.Copies {
			got = append(got, c.ID)
		}
		s.want("the copies of "+of, strings.Join(got, " "), want)
	}
	copies(one, two)
	copies(two, one)
	s.snapshot(one)
	copies(one, "")
	copies(two, one)
}

// A chain goes over three tapes. What is safe without one of them depends on which one it is, and on
// the second chain.
func TestSnapshotsElsewhere(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	elsewhere := func(of, want string) {
		t.Helper()
		r, err := s.Recovery(t.Context(), of)
		s.must(err)
		e := r.Snapshots
		got := fmt.Sprintf("%d of %d on", e.Also, e.On)
		for _, one := range e.Tapes {
			got += " " + one.ID
		}
		got += ", newest on"
		for _, n := range e.Newest {
			got += fmt.Sprint(" ", n.Tape.ID, "-", n.Lacks)
		}
		if e.Begins {
			got += ", begins anew"
		}
		s.want("without "+of, got, want)
	}
	one := s.write(snaps(0, 1))
	elsewhere(one, "0 of 0 on, newest on, begins anew")
	s.snapshot(one)
	second := s.snapshot(one)
	s.do(func(tx *library.Tx) error { return tx.Fill(one) })
	two := s.write(snaps(2, 1))
	s.snapshot(two)
	s.do(func(tx *library.Tx) error { return tx.Fill(two) })
	three := s.write(snaps(3, 1))
	last := s.snapshot(three)
	elsewhere(one, "0 of 2 on, newest on "+three+"-0")
	elsewhere(two, "0 of 1 on, newest on "+three+"-0")
	elsewhere(three, "0 of 1 on, newest on, begins anew")

	other := s.write(snaps(1, 2))
	s.second(second, other)
	elsewhere(one, "1 of 2 on "+other+", newest on "+three+"-0")
	elsewhere(three, "0 of 1 on, newest on, begins anew")
	s.second(last, other)
	elsewhere(three, "1 of 1 on "+other+", newest on "+other+"-0, begins anew")
	elsewhere(other, "2 of 2 on "+one+" "+three+", newest on "+three+"-0, begins anew")

	// A tape that lacks files of a snapshot does not have it, but it has most of it.
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetLacking(t.Context(), gen.SetLackingParams{Lacks: 3, SnapshotID: last, TapeID: s.tape(other).Row})
	}))
	elsewhere(three, "0 of 1 on, newest on "+other+"-3, begins anew")

	// What is lost has nothing.
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Lose(other), tx.Lose(three)) })
	elsewhere(one, "0 of 2 on, newest on")
	elsewhere(three, "0 of 1 on, newest on, begins anew")
	elsewhere(other, "1 of 2 on "+one+", newest on, begins anew")
}

// The card of a failed check is over when the chain goes on on another tape, and only then.
func TestChainGoesOn(t *testing.T) {
	t.Parallel()
	s := newChains(t)
	one := s.write(snaps(0, 1))
	s.snapshot(one)
	other := s.write(snaps(1, 2))
	for _, id := range []string{one, other} {
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			_, err := problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: id, Message: "It has failed."}, catalogtest.Now)
			return err
		}))
		s.do(func(tx *library.Tx) error { return tx.CheckFailed(id) })
	}
	open := func(want ...string) {
		t.Helper()
		page, err := problem.List(t.Context(), s.store.Read(), true, paging.Request{Limit: 10})
		s.must(err)
		var got []string
		for _, p := range page.Items {
			got = append(got, p.Tape)
		}
		slices.Sort(got)
		s.want("the open problems", fmt.Sprint(got), fmt.Sprint(want))
	}
	s.do(func(tx *library.Tx) error { return tx.ChainGoesOn(one) })
	open(one, other)
	two := s.write(snaps(2, 1))
	s.do(func(tx *library.Tx) error { return tx.ChainGoesOn(two) })
	open(other)
	if !s.tape(one).Suspect {
		t.Error(one + " is not suspect any more")
	}
}
