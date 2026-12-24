package library_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// longChain is a chain of snaps on three tapes, with real files:
//
//	             a     b     c     d    e    written       needs
//	s1 on T001   one   one   one             a b c         T001
//	s2 on T001   one   two   one             b             T001
//	s3 on T002   one   two   two             c             T001 (a b), T002 (c)
//	s4 on T002   one   two   two   one       d             T001 (a b), T002 (c d)
//	s5 on T003   one   two   three one       c             T001 (a b), T002 (d), T003 (c)
//	s6 on T003                          one  e             T003
//	s7 on T003   one         three one  one  nothing       T001 (a), T002 (d), T003 (c e)
//
// The tables in the tests were counted from this one by hand.
type longChain struct {
	*shelf
	snaps     int64
	taken     []int64          // the snapshots, the first one at 0
	fileID    map[string]int64 // by the name
	first     map[string]int64 // what is on the first chain, by the file and its content, such as "a one", in tape_files
	block     int64
	one, two  string
	three     string
	otherOne  string // copy 2, see copyTwo
	otherTwo  string
	versionOf []map[string]string // of each snapshot
}

func newLongChain(t *testing.T) *longChain {
	s := &longChain{shelf: newChains(t), fileID: map[string]int64{}, first: map[string]int64{}}
	s.must(s.store.ReadTx(t.Context(), func(q *gen.Queries) error {
		all, err := catalog.In(t.Context(), q).Collections()
		s.snaps = all[slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == "snaps" })].ID
		return err
	}))
	files := map[string]string{"a": "one", "b": "one", "c": "one"}
	s.one = s.goOn(snaps(0, 1), "")
	s.take(s.one, files, "a", "b", "c")
	files["b"] = "two"
	s.take(s.one, files, "b")
	s.do(func(tx *library.Tx) error { return tx.Fill(s.one) })
	s.two = s.goOn(snaps(2, 1), s.one)
	files["c"] = "two"
	s.take(s.two, files, "c")
	files["d"] = "one"
	s.take(s.two, files, "d")
	s.do(func(tx *library.Tx) error { return tx.Fill(s.two) })
	s.three = s.goOn(snaps(3, 1), s.one)
	files["c"] = "three"
	s.take(s.three, files, "c")
	s.take(s.three, map[string]string{"e": "one"}, "e")
	delete(files, "b")
	files["e"] = "one"
	s.take(s.three, files)
	return s
}

// goOn makes a tape that goes on with the chain that begins with the tape first, or begins one for "".
func (s *longChain) goOn(target library.Target, first string) string {
	s.Helper()
	if first == "" {
		return s.write(target)
	}
	job, _ := s.reserve(target)
	begun, made := s.begin(job, fmt.Sprint("cartridge ", job)), library.Tape{}
	row := s.tape(first).Row
	s.do(func(tx *library.Tx) (err error) {
		made, err = tx.FormattedAfter(job, tape.VolumeInfo{UUID: "uuid of " + begun.Barcode, Barcode: begun.Barcode}, empty, row)
		return err
	})
	return made.ID
}

// used is what every tape has, as the method exposed wants it.
var used = tape.Usage{Capacity: 1000, Free: 600}

// record puts files on a tape as one snapshot has them, and returns their numbers in tape_files.
func (s *longChain) record(on string, files map[string]string, names ...string) (entries []int64) {
	s.Helper()
	var written []catalog.Written
	for _, name := range names {
		s.block++
		written = append(written, catalog.Written{Partition: "b", Block: s.block, Size: 5, Content: &catalog.WrittenContent{
			File: s.fileID[name], Size: 5, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash(name + " " + files[name]),
		}})
	}
	entries, err := s.catalog.RecordWritten(s.Context(), s.tape(on).Row, 1, catalogtest.Now, written)
	s.must(err)
	s.must(s.catalog.Verified(s.Context(), entries, catalogtest.Now))
	s.do(func(tx *library.Tx) error { return tx.Written(on, used) })
	return entries
}

// take scans the files, by their names with what is in them, and takes a snapshot of them, for which those in
// write go on the tape.
func (s *longChain) take(on string, files map[string]string, write ...string) {
	s.Helper()
	ctx := s.Context()
	scan, err := s.catalog.StartScan(ctx, catalogtest.Now)
	s.must(err)
	batch := catalog.Batch{Scan: scan, Collection: s.snaps}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		batch.Found = append(batch.Found, catalog.Found{Path: name, Item: name, Size: 5, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(name + " " + files[name])})
	}
	for name, id := range s.fileID {
		if files[name] == "" {
			batch.Gone = append(batch.Gone, id)
		}
	}
	_, err = s.catalog.RecordScan(ctx, batch)
	s.must(err)
	s.must(s.store.ReadTx(ctx, func(q *gen.Queries) error {
		page, err := catalog.In(ctx, q).FilesBelow(s.snaps, "", paging.Request{Limit: 10})
		for _, f := range page.Items {
			s.fileID[f.Path] = f.ID
		}
		return err
	}))
	var id int64
	s.must(s.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		id, err = catalog.In(ctx, q).Freeze("snaps", 1, catalogtest.Now.Add(time.Duration(len(s.taken))*24*time.Hour))
		return err
	}))
	for i, entry := range s.record(on, files, write...) {
		s.first[write[i]+" "+files[write[i]]] = entry
	}
	row := s.tape(on).Row
	s.must(s.store.WriteTx(ctx, func(q *gen.Queries) error {
		tx := catalog.In(ctx, q)
		done, err := tx.PutSnapshotOnTape(id, row, 5, false)
		if err == nil && (done.LeftOut != 0 || int(done.Files) != len(files)) {
			err = fmt.Errorf("the snapshot is %+v, want the files %v", done, files)
		}
		return errors.Join(err, tx.SnapshotDone(id))
	}))
	s.taken, s.versionOf = append(s.taken, id), append(s.versionOf, maps.Clone(files))
}

// copyTwo writes a second chain on two tapes, with other borders than the first one: s2, s4 and s5 on the
// first tape, and s7 on the second one, which has only e. It never got s1, s3 and s6.
func (s *longChain) copyTwo() {
	s.Helper()
	put := func(on string, n int, write ...string) {
		s.Helper()
		s.record(on, s.versionOf[n-1], write...)
		row := s.tape(on).Row
		s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
			tx := catalog.In(s.Context(), q)
			lacks, err := tx.PutSnapshotCopy(s.taken[n-1], row, 2, 5, false)
			if err == nil && lacks != 0 {
				err = fmt.Errorf("copy 2 of snapshot %d lacks %d files", n, lacks)
			}
			return errors.Join(err, tx.SnapshotCopyDone(2))
		}))
	}
	s.otherOne = s.goOn(snaps(1, 2), "")
	put(s.otherOne, 2, "a", "b", "c")
	put(s.otherOne, 4, "c", "d")
	put(s.otherOne, 5, "c")
	s.do(func(tx *library.Tx) error { return tx.Fill(s.otherOne) })
	s.otherTwo = s.goOn(snaps(2, 2), s.otherOne)
	put(s.otherTwo, 7, "e")
}

// without describes what is left of the first chain without a tape: the counts, what is lacking and
// how much of it another chain has, and the same for each snapshot, "-" for a whole one.
func (s *longChain) without(when, of, want string) {
	s.Helper()
	r, err := s.Recovery(s.Context(), of)
	s.must(err)
	c := r.Snapshots.Chain
	if c == nil {
		s.want(when, "one tape", want)
		return
	}
	whole, lacking, gone := c.Count()
	got := fmt.Sprintf("%d of %d, needed by%s: %d whole, %d lack files, %d gone; %d files, %d elsewhere;", c.Place, len(c.Tapes), ids(c.NeededBy), whole, lacking, gone, c.Lacks.Files, c.Elsewhere.Files)
	for _, one := range c.Snapshots {
		if one.Whole() {
			got += " -"
			continue
		}
		got += fmt.Sprintf(" %d/%d", one.Lacks, one.Elsewhere)
	}
	s.want(when, got, want)
	if c.Lacks.Bytes != 5*c.Lacks.Files || c.Elsewhere.Bytes != 5*c.Elsewhere.Files {
		s.Errorf("%s: the bytes are %+v and %+v", when, c.Lacks, c.Elsewhere)
	}
}

func ids(tapes []library.Tape) (text string) {
	for _, t := range tapes {
		text += " " + t.ID
	}
	return text
}

// What a chain on three tapes loses with each of them. The first one is a case of its own: its
// snapshots are gone, and the later ones lack what never changed.
func TestLostTapeOfAChain(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	s.want("the tapes", s.one+" "+s.two+" "+s.three, "T001 T002 T003")
	volumes, err := s.Volumes(t.Context(), "snaps")
	s.must(err)
	continues := ""
	for _, v := range volumes {
		continues += fmt.Sprintf("Vol. %d %q; ", v.Number, v.Continues)
	}
	s.want("the volumes that go on with a chain", continues, `Vol. 1 ""; Vol. 2 "T001"; Vol. 3 "T001"; `)
	alone := map[string]string{
		s.one:   "1 of 3, needed by T002 T003: 1 whole, 4 lack files, 2 gone; 5 files, 0 elsewhere; 3/0 3/0 2/0 2/0 2/0 - 1/0",
		s.two:   "2 of 3, needed by T003: 3 whole, 4 lack files, 0 gone; 3 files, 0 elsewhere; - - 1/0 2/0 1/0 - 1/0",
		s.three: "3 of 3, needed by: 4 whole, 2 lack files, 1 gone; 3 files, 0 elsewhere; - - - - 1/0 1/0 2/0",
	}
	newest := func(when, of, want string) {
		t.Helper()
		r, err := s.Recovery(t.Context(), of)
		s.must(err)
		got := fmt.Sprintf("%d of %d on%s, newest", r.Snapshots.Also, r.Snapshots.On, ids(r.Snapshots.Tapes))
		for _, n := range r.Snapshots.Newest {
			got += fmt.Sprintf(" %s-%d", n.Tape.ID, n.Lacks)
		}
		if r.Snapshots.Begins {
			got += ", begins anew"
		}
		s.want(when, got, want)
	}
	for _, id := range []string{s.one, s.two, s.three} {
		s.without("before "+id+" is lost", id, alone[id])
		s.mark(id, library.Lost)
		s.without("when "+id+" is lost", id, alone[id])
		s.mark(id, library.OK)
		s.without("when "+id+" was found", id, alone[id])
	}
	// The last snapshot is on T003 and needs both other tapes. So the next one is a full copy without any of them.
	newest("without the first tape", s.one, "0 of 2 on, newest T003-1, begins anew")
	newest("without the last tape", s.three, "0 of 3 on, newest, begins anew")

	// Two tapes at once.
	s.mark(s.one, library.Destroyed)
	s.without("without the first tape too", s.two, "2 of 3, needed by T003: 1 whole, 2 lack files, 4 gone; 8 files, 0 elsewhere; 3/0 3/0 3/0 4/0 3/0 - 2/0")

	s = newLongChain(t)
	s.copyTwo()
	s.want("the tapes of copy 2", s.otherOne+" "+s.otherTwo, "T101 T102")
	for id, want := range map[string]string{ // b was never on copy 2 as it was in the first snapshot
		s.one:      "1 of 3, needed by T002 T003: 1 whole, 4 lack files, 2 gone; 5 files, 4 elsewhere; 3/2 3/3 2/2 2/2 2/2 - 1/1",
		s.two:      "2 of 3, needed by T003: 3 whole, 4 lack files, 0 gone; 3 files, 3 elsewhere; - - 1/1 2/2 1/1 - 1/1",
		s.three:    "3 of 3, needed by: 4 whole, 2 lack files, 1 gone; 3 files, 3 elsewhere; - - - - 1/1 1/1 2/2",
		s.otherOne: "1 of 2, needed by T102: 0 whole, 1 lack files, 3 gone; 9 files, 9 elsewhere; 3/3 4/4 4/4 3/3",
		s.otherTwo: "2 of 2, needed by: 3 whole, 1 lack files, 0 gone; 1 files, 1 elsewhere; - - - 1/1",
	} {
		s.without("with copy 2, without "+id, id, want)
	}
	newest("with copy 2, without the first tape", s.one, "1 of 2 on T101, newest T003-1 T102-0, begins anew")
	newest("with copy 2, without its first tape", s.otherOne, "3 of 3 on T001 T002 T003, newest T003-0 T102-3, begins anew")
	// T102 lacks what is on T101 then, so nobody may say that copy 2 has the last snapshot.
	s.mark(s.otherOne, library.Lost)
	newest("with half of copy 2", s.three, "0 of 3 on, newest T102-3, begins anew")
	s.mark(s.otherOne, library.OK)
	newest("with all of copy 2", s.three, "2 of 3 on T101 T102, newest T102-0, begins anew")

	// A full copy on a new tape begins the next chain, and the tapes of the old one do not matter for it.
	s.take(s.goOn(snaps(4, 1), ""), map[string]string{"a": "one"}, "a")
	newest("after a new chain", s.two, "1 of 2 on T101, newest T004-0")
	r, err := s.Recovery(t.Context(), "T004")
	if s.must(err); r.Snapshots.Chain != nil {
		t.Errorf("a chain of one tape has %+v", r.Snapshots.Chain)
	}
}

// A volume of a chain has as many copies as there are chains that have its newest snapshot whole.
func TestCopiesOfALongChain(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	s.chains("1: T001 on 1, 2: T002 on 1, 3: T003 on 1")
	s.exposed("3/3 home=3 after 3")
	s.copyTwo()
	s.chains("1: T001 T101 on 2, 2: T002 T102 on 2, 3: T003 on 2")

	// Without the first tape, nothing after it is whole on the first chain.
	s.mark(s.one, library.Lost)
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 1, 3: T003 on 1")
	s.mark(s.otherOne, library.Lost)
	s.chains("1: T001 T101 on 0, 2: T002 T102 on 1, 3: T003 on 1") // two halves are not two copies
	s.exposed("2/2 home=2 after 2")
	s.mark(s.one, library.OK)
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 1, 3: T003 on 1")
	s.mark(s.otherOne, library.OK)
	s.chains("1: T001 T101 on 2, 2: T002 T102 on 2, 3: T003 on 2")

	// Copy 2 is safe at the family house only when both of its tapes are there.
	s.want("an earlier tape of copy 2", s.belongs(s.otherOne), "family-house copy")
	s.want("the last tape of copy 2", s.belongs(s.otherTwo), "family-house copy")
	s.exposed("3/3 home=3 after 0")
	s.pack(1, s.otherTwo)
	s.must(s.arrived(1))
	s.exposed("3/3 home=3 after 0")
	s.pack(2, s.otherOne)
	s.exposed("3/3 home=3 after 0")
	s.must(s.arrived(2))
	s.exposed("0/3 after 0")

	// Only the last tape comes home for the next snapshot, and none if the chain has ended.
	s.take(s.three, s.versionOf[6])
	s.want("an earlier tape", s.belongs(s.otherOne), "family-house copy")
	s.want("the last tape", s.belongs(s.otherTwo), "home more")
	s.mark(s.otherOne, library.Lost)
	s.want("the last tape of a chain that has ended", s.belongs(s.otherTwo), "family-house copy")
}

// A tape that ended early has files of the next snapshot and none of its own. It is no unfinished copy
// as soon as the snapshot is on the next tape.
func TestTapeWithPartOfASnapshot(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	early := s.goOn(snaps(1, 2), "")
	s.record(early, s.versionOf[6], "a", "c")
	s.want("before the snapshot is complete", s.belongs(early), "home more")
	s.do(func(tx *library.Tx) error { return tx.Fill(early) })
	last := s.goOn(snaps(2, 2), early)
	s.record(last, s.versionOf[6], "d", "e")
	s.second(s.taken[6], last)
	s.do(func(tx *library.Tx) error { return tx.Written(last, used) })
	s.want("afterwards", s.belongs(early), "family-house copy")
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 2, 3: T003 on 2")
	s.without("without a tape that lists nothing", early, "1 of 2, needed by T102: 0 whole, 1 lack files, 0 gone; 2 files, 2 elsewhere; 2/2")
	s.mark(s.one, library.Destroyed)
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 1, 3: T003 on 1")
}

// A failed check of an earlier tape takes only what could not be read, and its problem stays until a new
// chain has begun.
func TestFailedCheckInAChain(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	s.copyTwo()
	finds := func(on, content string, unreadable ...int64) {
		t.Helper()
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return catalog.In(t.Context(), q).Checked(s.first[content], unreadable, s.tape(on).Condition == library.OK)
		}))
		s.do(func(tx *library.Tx) (err error) {
			if len(unreadable) > 0 {
				return tx.CheckFailed(on)
			}
			_, err = tx.CheckPassed(on)
			return err
		})
	}
	last := func(when, want string) {
		t.Helper()
		r, err := s.Recovery(t.Context(), s.otherTwo)
		s.must(err)
		n := r.Snapshots.Newest[0]
		s.want(when, fmt.Sprintf("%s lacks %d, doubtful %t", n.Tape.ID, n.Lacks, n.Doubtful), want)
	}
	last("before the check", "T003 lacks 0, doubtful false")
	finds(s.one, "b two", 0) // which the last snapshot of volume 1 has, on T003 and T101, but not the last one of all
	last("after a check of the first tape", "T003 lacks 0, doubtful true")
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 2, 3: T003 on 2")
	finds(s.one, "a one", 0)
	last("after another file", "T003 lacks 1, doubtful true")
	s.chains("1: T001 T101 on 1, 2: T002 T102 on 1, 3: T003 on 1")
	s.without("without the second tape", s.two, "2 of 3, needed by T003: 1 whole, 4 lack files, 2 gone; 6 files, 6 elsewhere; 1/1 2/2 3/3 4/4 3/3 - 2/2")

	// Neither its loss nor its return changes that, and a check that reads everything ends it.
	s.mark(s.one, library.Damaged)
	last("when it is damaged", "T003 lacks 1, doubtful true")
	finds(s.one, "b two")
	finds(s.one, "a one")
	last("after a check without an error", "T003 lacks 0, doubtful false")
	s.chains("1: T001 T101 on 2, 2: T002 T102 on 2, 3: T003 on 2")
}

func TestProblemOfAnEarlierTape(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		_, err := problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: s.one, Message: "It has failed."}, catalogtest.Now)
		return err
	}))
	s.do(func(tx *library.Tx) error { return tx.CheckFailed(s.one) })
	open := func(when string, want bool) {
		t.Helper()
		p, err := problem.OfTape(t.Context(), s.store.Read(), problem.TapeCheck, s.one)
		if s.must(err); (p != nil) != want {
			t.Errorf("%s: the problem is %+v", when, p)
		}
	}
	s.do(func(tx *library.Tx) error { return tx.ChainGoesOn(s.three) })
	open("after a snapshot on a later tape of the chain", true)
	next := s.goOn(snaps(4, 1), "")
	s.do(func(tx *library.Tx) error { return tx.ChainGoesOn(next) })
	open("after a full copy in a new chain", false)
}

// Nobody gives up a tape that later snapshots need, also if every snapshot on it is on another chain too.
func TestATapeThatSnapshotsNeedIsNotGivenUp(t *testing.T) {
	t.Parallel()
	s := newLongChain(t)
	s.copyTwo()
	// Somebody has made another tape in the place of the first one, which happened before chains had several tapes.
	again := s.write(library.Target{Collection: "snaps", Volume: 1, Copy: 2, Instead: true})
	s.do(func(tx *library.Tx) error {
		return errors.Join(tx.Written(again, used), tx.Fill(again), tx.Complete(again))
	})
	s.want("the first tape of copy 2", string(s.tape(s.otherOne).State), "replaced")
	s.refusesToGiveUp(s.otherOne, library.NeededBySnapshots, "T101 has files that the snapshots on T102 need. Keep the tape")
	s.mark(s.otherTwo, library.Lost)
	s.refusesToGiveUp(s.otherOne, library.NeededBySnapshots, "the snapshots on T102 need") // it can turn up
	s.mark(s.otherTwo, library.Destroyed)
	g := s.question(s.otherOne)
	gone, err := s.giveUp(g)
	if s.must(err); g.Refused != "" || gone.Condition != library.Retired {
		t.Errorf("when nothing needs it any more, it is refused as %q and is %+v", g.Refused, gone)
	}
}
