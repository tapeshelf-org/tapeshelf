package library_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

func (s *shelf) mark(id string, is library.Condition) {
	s.Helper()
	marked, err := s.Mark(s.Context(), id, is)
	s.must(err)
	if marked.Condition != is || marked.ID != id {
		s.Errorf("%s was marked as %s, but is %+v", id, is, marked)
	}
}

// refusesMark wants a tape to stay as it is.
func (s *shelf) refusesMark(id string, is library.Condition, code fault.Code, message string) {
	s.Helper()
	before, _ := s.Tape(s.Context(), id)
	_, err := s.Mark(s.Context(), id, is)
	wantFault(s.T, err, code, message)
	if after, _ := s.Tape(s.Context(), id); !reflect.DeepEqual(after, before) {
		s.Errorf("a refused mark changed %s", id)
	}
}

// recovery describes what is left of a tape, such as "3 files: 1 NAS, 1 tapes (T101:1), 1
// nowhere (games:1); next T002, can lost damaged".
func (s *shelf) recovery(id string) string {
	s.Helper()
	r, err := s.Recovery(s.Context(), id)
	s.must(err)
	var others, folders, can []string
	for _, o := range r.Others {
		others = append(others, fmt.Sprintf("%s:%d", o.Tape.ID, o.Files))
	}
	for _, f := range r.Folders {
		folders = append(folders, fmt.Sprintf("%s:%d", f.Path, f.Files))
	}
	for _, c := range r.Can {
		can = append(can, string(c))
	}
	text := fmt.Sprintf("%d files: %d NAS, %d tapes (%s), %d nowhere (%s); next %s", r.Files.Files, r.OnNAS.Files, r.OnTapes.Files,
		strings.Join(others, " "), r.Nowhere.Files, strings.Join(folders, " "), r.Next)
	if r.Successor != "" {
		text += ", successor " + r.Successor
	}
	return text + ", can " + strings.Join(can, " ")
}

func TestMark(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	_, promised := s.reserve(ps5(0, 1))
	s.refusesMark("T099", library.Lost, fault.NotFound, "There is no tape T099")
	s.refusesMark(promised, library.Lost, fault.NotFound, promised)
	s.refusesMark("T001", library.Retired, fault.BadRequest, "must be lost, damaged or destroyed")
	s.refusesMark("T001", library.OK, fault.Conflict, "T001 still counts, so it cannot be marked as found")

	// What is in the drive is there, but it can be damaged.
	in := []string{s.tape("T001").UUID}
	s.WatchDrives(func() []string { return in })
	s.refusesMark("T001", library.Lost, fault.Conflict, "T001 is in the drive, so it is not lost")
	s.refusesMark("T001", library.Destroyed, fault.Conflict, "T001 is in the drive, so it is not destroyed")
	in = nil

	s.mark("T001", library.Lost)
	s.refusesMark("T001", library.Lost, fault.Conflict, "T001 is lost, so it cannot be marked as lost")
	s.mark("T001", library.OK)
	in = []string{s.tape("T001").UUID}
	s.mark("T001", library.Damaged)
	s.refusesMark("T001", library.OK, fault.Conflict, "T001 is damaged, so it cannot be marked as found")
	in = nil
	s.mark("T001", library.Destroyed)
	s.refusesMark("T001", library.OK, fault.Conflict, "T001 is destroyed")
}

// A job that needs a tape would fail or wait for ever.
func TestMarkWhileAJobNeedsTheTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.write(ps5(0, 1))
	s.mark("T001", library.Lost)
	s.job("queued", "T001", "T002")
	s.mark("T001", library.OK)
	for _, is := range []library.Condition{library.Lost, library.Damaged, library.Destroyed} {
		s.refusesMark("T002", is, fault.Conflict, "T002 is needed by job #1")
	}
	if r, err := s.Recovery(t.Context(), "T002"); err != nil || r.Job != 1 || r.JobRests {
		t.Errorf("job %d needs T002, %v, want 1", r.Job, err)
	}

	// One that waits for somebody goes on without it. The tape can be stuck in a drive.
	for i, state := range []string{"waiting", "paused", "stopped"} {
		id := s.write(ps5(0, 1))
		s.job(state, id)
		if r, err := s.Recovery(t.Context(), id); err != nil || r.Job == 0 || !r.JobRests {
			t.Errorf("the job that is %s and needs %s: %+v, %v", state, id, r, err)
		}
		s.mark(id, []library.Condition{library.Lost, library.Damaged, library.Destroyed}[i])
	}
	// But not if another one is about to use it.
	id := s.write(ps5(0, 1))
	s.job("waiting", id)
	s.job("pausing", id)
	s.refusesMark(id, library.Damaged, fault.Conflict, id+" is needed by job #")
}

func TestRecovery(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.want("at first", s.recovery("T001"), "1 files: 1 NAS, 0 tapes (), 0 nowhere (); next T002, can lost damaged destroyed")

	ctx := t.Context()
	scan, err := s.catalog.StartScan(ctx, s.tape("T001").FormattedAt)
	s.must(err)
	_, err = s.catalog.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: s.ps5, Gone: []int64{1}})
	s.must(err)
	s.mark("T001", library.Lost)
	s.want("lost and deleted", s.recovery("T001"), "1 files: 0 NAS, 0 tapes (), 1 nowhere (games:1); next T002, can ok damaged destroyed")
	files, err := s.NowhereElse(ctx, "T001")
	if err != nil || len(files) != 1 || files[0] != (catalog.NowhereElse{Path: "games/a", Size: 5}) {
		t.Errorf("only T001 has %+v, %v", files, err)
	}

	// A tape in its place is the only thing that a found tape cannot come back from, as soon
	// as it is complete.
	job, _ := s.reserve(ps5(1, 1))
	s.formatted(job, s.begin(job, "C2").Barcode)
	s.entry(s.tape("T002").Row, catalog.Written{CopyOf: 1})
	s.want("while T002 is made", s.recovery("T001"), "1 files: 0 NAS, 1 tapes (T002:1), 0 nowhere (); next T003, successor T002, can ok damaged destroyed")
	s.do(func(t *library.Tx) error { return t.Complete("T002") })
	s.want("after that", s.recovery("T001"), "1 files: 0 NAS, 1 tapes (T002:1), 0 nowhere (); next T003, successor T002, can destroyed")

	for _, id := range []string{"T003", "T099"} {
		_, err := s.Recovery(ctx, id)
		wantFault(t, err, fault.NotFound, id)
		_, err = s.NowhereElse(ctx, id)
		wantFault(t, err, fault.NotFound, id)
	}
}

// Only a complete copy protects something.
func TestCopiesOfALostTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Written("T001", empty), tx.Fill("T001")) })
	s.write(ps5(1, 2))
	s.write(ps5(0, 1))
	copies := func() (all []string) {
		r, err := s.Recovery(t.Context(), "T001")
		s.must(err)
		for _, c := range r.Copies {
			all = append(all, c.ID)
		}
		return all
	}
	if got := copies(); got != nil {
		t.Errorf("the copies are %v before T101 is complete", got)
	}
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Written("T101", empty), tx.Fill("T101")) })
	if got := copies(); !slices.Equal(got, []string{"T101"}) {
		t.Errorf("the copies are %v, want T101", got)
	}
}

// reads stores what a check of a tape has found, which is nothing wrong unless it failed.
func (s *shelf) reads(id string, failed bool) {
	s.Helper()
	s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
		return catalog.In(s.Context(), q).ReadUpTo(s.tape(id).Row, catalog.Recorded{ID: 1 << 40, Partition: "z"}, time.Now())
	}))
	if failed {
		s.do(func(t *library.Tx) error { return t.CheckFailed(id) })
	}
}

// What a tape still has is known only from a check that came after whatever has damaged it.
func TestWhatADamagedTapeStillHas(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do   func(s *shelf)
		want bool
	}{
		"no check":                        {func(s *shelf) { s.mark("T001", library.Damaged) }, false},
		"a tape that is fine":             {func(s *shelf) { s.reads("T001", false) }, false},
		"a failed check":                  {func(s *shelf) { s.reads("T001", true) }, true},
		"damaged by what the check found": {func(s *shelf) { s.reads("T001", true); s.mark("T001", library.Damaged) }, true},
		"damaged after a check":           {func(s *shelf) { s.reads("T001", false); s.mark("T001", library.Damaged) }, false},
		"read after it was damaged":       {func(s *shelf) { s.mark("T001", library.Damaged); s.reads("T001", false) }, true},
		"lost":                            {func(s *shelf) { s.reads("T001", true); s.mark("T001", library.Lost) }, false},
		"lost and found":                  {func(s *shelf) { s.reads("T001", true); s.mark("T001", library.Lost); s.mark("T001", library.OK) }, true},
		"damaged when it was found":       {func(s *shelf) { s.reads("T001", true); s.mark("T001", library.Lost); s.mark("T001", library.Damaged) }, false},
		"destroyed":                       {func(s *shelf) { s.reads("T001", true); s.mark("T001", library.Destroyed) }, false},
		"a write error after the check":   {func(s *shelf) { s.reads("T001", true); s.do(func(t *library.Tx) error { return t.Suspect("T001") }) }, false},
		"checked after a write error":     {func(s *shelf) { s.do(func(t *library.Tx) error { return t.Suspect("T001") }); s.reads("T001", false) }, true},
		"nothing wrong any more":          {func(s *shelf) { s.reads("T001", true); s.do(func(t *library.Tx) error { return t.Checked("T001") }) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			s.write(ps5(0, 1))
			s.onTape("T001", "games/a")
			tt.do(s)
			r, err := s.Recovery(t.Context(), "T001")
			s.must(err)
			if known := r.Damage != nil; known != tt.want {
				t.Errorf("the plan knows what the tape has: %t, want %t", known, tt.want)
			}
			if r.Damage != nil && r.Damage.Readable != r.Files {
				t.Errorf("the tape has %+v, and can read %+v", r.Files, r.Damage.Readable)
			}
		})
	}
}

// Whoever finds a lost tape has everything as it was, also what a check knows.
func TestFoundIsAsBefore(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.reads("T001", true)
	look := func() []any {
		r, err := s.Recovery(t.Context(), "T001")
		s.must(err)
		r.Tape.Version = 0 // which is another one after each change
		files, err := s.catalog.ToCheck(t.Context(), r.Tape.Row, catalog.Recorded{}, 10)
		s.must(err)
		totals, err := s.catalog.Statistics(t.Context(), s.ps5)
		s.must(err)
		return []any{r, files, totals}
	}
	before := look()
	s.mark("T001", library.Lost)
	if reflect.DeepEqual(look(), before) {
		t.Error("marking the tape as lost has changed nothing")
	}
	s.mark("T001", library.OK)
	if after := look(); !reflect.DeepEqual(after, before) {
		t.Errorf("before: %+v\nafter: %+v", before, after)
	}
}

// Somebody looks at a page on which the tape is something else than it is now.
// rebuilt gives a tape a successor, as a rebuild does.
func (s *shelf) rebuilt(id string, target library.Target) (successor string) {
	s.Helper()
	successor = s.write(target)
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written(successor, empty), t.Fill(successor), t.Complete(successor))
	})
	s.want("the state of "+id, string(s.tape(id).State), "replaced")
	return successor
}

// keeps wants a replaced tape to count again as a copy, or the refusal of it, which is the message
// that Recovery has for the page.
func (s *shelf) keeps(id string, as int, refusal string) {
	s.Helper()
	before := s.tape(id)
	r, err := s.Recovery(s.Context(), id)
	s.must(err)
	if r.KeepAs != as || !strings.Contains(r.KeepRefused, refusal) || (refusal == "") != (r.KeepRefused == "") {
		s.Errorf("%s can be kept as copy %d, %q, want %d, %q", id, r.KeepAs, r.KeepRefused, as, refusal)
	}
	kept, err := s.KeepReplaced(s.Context(), id, before.Version)
	if refusal != "" {
		wantFault(s.T, err, fault.Conflict, refusal)
		if after := s.tape(id); !reflect.DeepEqual(after, before) {
			s.Errorf("a refusal changed %s", id)
		}
		return
	}
	s.must(err)
	if kept.Copy != as || kept.Condition != library.OK || kept.State != library.StateCheckDue || !kept.Suspect || !kept.Full || kept.ReplacedBy != "" {
		s.Errorf("the kept tape is %+v", kept)
	}
}

// A tape that has a successor was found, or can be read after all.
func TestKeepReplaced(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
	_, err := s.KeepReplaced(t.Context(), "T001", 0)
	wantFault(t, err, fault.Conflict, "T001 still counts, so it cannot be kept as a copy")
	s.mark("T001", library.Lost)
	s.want("the new tape", s.rebuilt("T001", ps5(1, 1)), "T002")
	_, err = s.KeepReplaced(t.Context(), "T001", s.tape("T001").Version+1)
	wantFault(t, err, fault.Conflict, "")
	_, err = s.KeepReplaced(t.Context(), "T099", 0)
	wantFault(t, err, fault.NotFound, "T099")

	s.keeps("T001", 2, "")
	s.want("the volume", s.volume(1), "closed T002 written, T001 written")
	s.do(func(t *library.Tx) error { return t.Checked("T001") })
	if checked := s.tape("T001"); checked.Suspect || checked.State != library.StateFull {
		t.Errorf("after its check, the tape is %+v", checked)
	}

	// Copy 2 is there now, so the next one becomes copy 3, and then there is no number left.
	s.mark("T002", library.Lost)
	s.want("the next new tape", s.rebuilt("T002", ps5(1, 1)), "T003")
	s.keeps("T002", 3, "")
	s.mark("T003", library.Lost)
	s.rebuilt("T003", ps5(1, 1))
	s.keeps("T003", 0, "the volume has every copy that it can have")
}

// Somebody has marked a tape as damaged, and another one has taken its place. Whoever keeps it has a damaged
// tape again, and only a check makes it count.
func TestKeepATapeThatWasDamaged(t *testing.T) {
	t.Parallel()
	for name, replaced := range map[string]func(s *shelf, is library.Condition) (by string){
		"rebuilt": func(s *shelf, is library.Condition) string {
			s.write(ps5(0, 1))
			s.onTape("T001", "games/T001")
			s.do(func(t *library.Tx) error { return t.Written("T001", empty) }) // it was still open
			s.mark("T001", is)
			return s.rebuilt("T001", ps5(1, 1))
		},
		"moved": func(s *shelf, is library.Condition) string {
			number := s.moved(1, 1, "1")
			s.do(func(t *library.Tx) error { return t.Fill(number) })
			s.mark("T001", is)
			s.do(func(t *library.Tx) error { return t.TakePlace(number, true) })
			return number
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			by := replaced(s, library.Damaged)
			before := s.tape("T001")
			r, err := s.Recovery(t.Context(), "T001")
			if err != nil || !before.WasDamaged || r.KeepAs != 2 {
				t.Fatalf("the replaced tape is %+v, copy %d, %v", before, r.KeepAs, err)
			}
			kept, err := s.KeepReplaced(t.Context(), "T001", before.Version)
			s.must(err)
			if s.roles("T001") != "T001 damaged of "+by || kept.State != library.State(library.Damaged) || !kept.Full || kept.WasDamaged || kept.Copy != 2 || kept.NextCheckAt != nil {
				t.Errorf("the kept tape is %+v", kept)
			}
			volume := "closed " + by + " written, planned" // PS5 wants two copies, and this is none
			s.want("the volume", s.volume(1), volume)
			if n := s.sets(1); n != 0 {
				t.Errorf("there are %d older copies that count", n)
			}
			_, err = s.KeepReplaced(t.Context(), "T001", 0)
			wantFault(t, err, fault.Conflict, "T001 is damaged, so it cannot be kept as a copy")

			s.do(func(t *library.Tx) error {
				counts, err := t.CheckPassed("T001")
				if !counts {
					s.Error("a check that finds nothing wrong does not make it count")
				}
				return err
			})
			s.want("after its check", s.roles("T001"), "T001 copy 2 of "+by)
			if one := s.tape("T001"); one.Suspect || one.State != library.StateFull {
				t.Errorf("after its check, the tape is %+v", one)
			}
		})
		t.Run(name+", but it was lost", func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			replaced(s, library.Lost)
			s.keeps("T001", 2, "")
		})
	}
}

// What was copy 2 becomes copy 3, also while copy 2 is only being made or is lost itself.
func TestKeepReplacedBesideACopyThatIsMissing(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
	s.mark("T001", library.Lost)
	s.rebuilt("T001", ps5(1, 1))
	copied := s.write(ps5(1, 2))
	s.mark(copied, library.Lost)
	s.keeps("T001", 3, "")
}

func TestKeepReplacedIsRefused(t *testing.T) {
	t.Parallel()
	t.Run("its place is open", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
		s.mark("T001", library.Lost)
		successor := s.write(ps5(1, 1))
		s.do(func(t *library.Tx) error { return t.Complete(successor) })
		// It has a part of what the other one will have.
		s.keeps("T001", 2, "")
		if kept := s.tape("T001"); kept.PartOf != successor {
			t.Errorf("the kept tape is %+v", kept)
		}
	})
	t.Run("another volume", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
		s.do(func(t *library.Tx) error { return t.Fill("T001") })
		other := s.write(ps5(0, 1))
		s.do(func(t *library.Tx) error { return errors.Join(t.Fill(other), t.Replace("T001", other)) })
		s.keeps("T001", 0, "its files are in another volume now")
	})
	t.Run("never complete", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
		s.do(func(t *library.Tx) error { return t.Fill("T001") })
		part := s.write(ps5(1, 2)) // and its job was cancelled
		s.mark(part, library.Lost)
		s.rebuilt(part, ps5(1, 2))
		s.keeps(part, 0, "it was never complete")
	})
	t.Run("snapshots", func(t *testing.T) {
		t.Parallel()
		s := newChains(t)
		one := s.write(snaps(0, 1))
		s.snapshot(one)
		s.mark(one, library.Lost)
		s.rebuilt(one, snaps(1, 1))
		s.keeps(one, 0, "it has snapshots")
	})
}

func TestMarkAnOldVersion(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	seen := s.tape("T001").Version
	s.mark("T001", library.Lost)
	s.mark("T001", library.OK)
	_, err := s.MarkAs(t.Context(), "T001", library.Destroyed, seen)
	wantFault(t, err, fault.Conflict, "This was changed in the meantime")
	now := s.tape("T001")
	if now.Condition != library.OK || now.Version != seen+2 {
		t.Errorf("the tape is %+v", now)
	}
	marked, err := s.MarkAs(t.Context(), "T001", library.Destroyed, now.Version)
	if err != nil || marked.Condition != library.Destroyed || marked.Version != now.Version+1 {
		t.Errorf("the tape is %+v, %v", marked, err)
	}
}

// Of several tapes with the same files, the closest one is named, because the job takes that one.
func TestWhichTapesAreAway(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	for copy := 2; copy <= 3; copy++ {
		s.entry(s.tape(s.write(ps5(1, copy))).Row, catalog.Written{CopyOf: 1})
	}
	s.do(func(tx *library.Tx) (err error) {
		for _, id := range []string{"T001", "T101", "T201"} {
			err = errors.Join(err, tx.Written(id, empty), tx.Fill(id))
		}
		return err
	})
	scan, err := s.catalog.StartScan(t.Context(), time.Now())
	s.must(err)
	_, err = s.catalog.RecordScan(t.Context(), catalog.Batch{Scan: scan, Collection: s.ps5, Gone: []int64{1}})
	s.must(err)
	move := func(id, place string) {
		_, err := s.Edit(t.Context(), id, s.tape(id).Version, library.Changes{Place: &place})
		s.must(err)
	}
	var in []string
	s.WatchDrives(func() []string { return in })
	want := func(when, want string) {
		t.Helper()
		r, err := s.Recovery(t.Context(), "T001")
		s.must(err)
		got := ""
		for _, o := range r.Others {
			got += fmt.Sprintf("%s:%d away %t", o.Tape.ID, o.Files, o.Away)
		}
		s.want(when, got, want)
	}
	want("both are at home", "T101:1 away false")
	move("T101", "family-house")
	want("T101 is away", "T201:1 away false")
	s.do(func(tx *library.Tx) error { return tx.Suspect("T201") })
	want("and T201 is suspect", "T101:1 away true")
	in = []string{s.tape("T101").UUID}
	want("T101 is in the drive", "T101:1 away false")
	in = nil
	move("T101", "home")
	s.pack(1, "T101")
	want("T101 is on the way", "T101:1 away true")
}

// The new tape has got more files since it took the place of the old one, and is full now. Who keeps the old
// one then has no whole copy of it.
func TestKeepReplacedBesideATapeWithMore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
		s.mark("T001", library.Lost)
		next := s.write(ps5(1, 1))
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(next, empty), t.Complete(next)) })
		time.Sleep(1100 * time.Millisecond) // the library counts in seconds
		s.onTape(next, "games/later")
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(next, empty), t.Fill(next)) })
		_, err := s.KeepReplaced(t.Context(), "T001", 0)
		s.must(err)
		s.want("the kept tape", s.roles("T001"), "T001 copy 2 of "+next)
		s.want("the volume", s.volume(1), "closed "+next+" written, planned")
	})
}
