package library_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (s *shelf) noEnd(id string) { s.Helper(); s.do(func(t *library.Tx) error { return t.NoEnd(id) }) }

// notReadBack records a file that a job has written to a tape and never read back.
func (s *shelf) notReadBack(id string) {
	s.Helper()
	_, err := s.catalog.RecordWritten(s.Context(), s.tape(id).Row, 1, catalogtest.Now, []catalog.Written{{Size: 5, Content: &catalog.WrittenContent{
		File: 1, Size: 5, ModTime: catalogtest.Now, SHA256: *catalogtest.Hash("games/a"),
	}}})
	s.must(err)
	s.do(func(t *library.Tx) error { return t.Written(id, empty) })
}

// updated says whether an event has named a tape since the last call.
func (s *shelf) updated(id string) (found bool) {
	for len(s.events.C) > 0 {
		if e, ok := (<-s.events.C).Event.(events.TapeUpdated); ok && e.Tape == id {
			found = true
		}
	}
	return found
}

// What becomes of a tape when it turns out that it has no end of data, from each condition.
func TestNoEnd(t *testing.T) {
	t.Parallel()
	full := func(s *shelf, id string) {
		s.do(func(t *library.Tx) error { return errors.Join(t.Written(id, empty), t.Fill(id)) })
	}
	// counted makes T001, which counts and has a file that was read back.
	counted := func(s *shelf) {
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
	}
	marked := func(is library.Condition) func(*shelf) string {
		return func(s *shelf) string { counted(s); s.mark("T001", is); return "T001" }
	}
	for name, tt := range map[string]struct {
		tape func(*shelf) string // makes one
		want library.Condition
	}{
		"something was read back": {func(s *shelf) string { counted(s); return "T001" }, library.Damaged},
		"full, and its check is due": {func(s *shelf) string {
			counted(s)
			full(s, "T001")
			s.do(func(t *library.Tx) error { return t.Suspect("T001") })
			return "T001"
		}, library.Damaged},
		"only formatted": {func(s *shelf) string { return s.write(ps5(0, 1)) }, library.Retired},
		"nothing was read back": {func(s *shelf) string {
			s.write(ps5(0, 1))
			s.onTape("T001", "games/a")
			s.write(ps5(0, 1))
			s.notReadBack("T002")
			return "T002"
		}, library.Retired},
		"the catalog may not know all of it": {func(s *shelf) string {
			s.write(ps5(0, 1))
			s.do(func(t *library.Tx) error { return t.SetUnlisted("T001", true) })
			return "T001"
		}, library.Damaged},
		"made in place of another one": {func(s *shelf) string {
			counted(s)
			s.mark("T001", library.Lost)
			id := s.write(ps5(1, 1))
			s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
			return id
		}, library.Retired},
		"a collection moves to it": {func(s *shelf) string {
			counted(s)
			id := s.write(library.Target{Collection: "ps5", Volume: 1, Copy: 1, Instead: true, Moves: true, From: 1})
			s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
			return id
		}, library.Retired},
		"a copy that is not complete": {func(s *shelf) string {
			counted(s)
			full(s, "T001")
			id := s.write(ps5(1, 2))
			s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
			return id
		}, library.Retired},
		"a copy that is all that is left": {func(s *shelf) string {
			counted(s)
			full(s, "T001")
			id := s.write(ps5(1, 2))
			s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
			s.mark("T001", library.Lost)
			return id
		}, library.Damaged},
		"a complete copy": {func(s *shelf) string {
			counted(s)
			full(s, "T001")
			id := s.write(ps5(1, 2))
			s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
			full(s, id)
			return id
		}, library.Damaged},
		"damaged": {marked(library.Damaged), library.Damaged},
		"damaged, and nothing was read back": {func(s *shelf) string {
			id := s.write(ps5(0, 1))
			s.mark(id, library.Damaged)
			return id
		}, library.Retired},
		"lost":      {marked(library.Lost), library.Lost},
		"destroyed": {marked(library.Destroyed), library.Destroyed},
		"retired": {func(s *shelf) string {
			counted(s)
			s.do(func(t *library.Tx) error { return t.Retire("T001") })
			return "T001"
		}, library.Retired},
		"replaced": {func(s *shelf) string {
			counted(s)
			s.mark("T001", library.Lost)
			s.rebuilt("T001", ps5(1, 1))
			return "T001"
		}, library.Replaced},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newShelf(t)
			id := tt.tape(s)
			before := s.tape(id)
			s.updated(id)
			if before.NoEndAt != nil {
				t.Errorf("before, the tape is %+v", before)
			}
			s.noEnd(id)
			after := s.tape(id)
			if after.Condition != tt.want || after.NoEndAt == nil || time.Since(*after.NoEndAt) > time.Minute || after.Version <= before.Version || after.Replaces != "" {
				t.Errorf("the tape is %+v, want it %s", after, tt.want)
			}
			if !s.updated(id) {
				t.Error("no event says that the tape has changed")
			}
			s.noEnd(id)
			if again := s.tape(id); !reflect.DeepEqual(again, after) || s.updated(id) {
				t.Errorf("a second call changes the tape to %+v, from %+v", again, after)
			}
		})
	}
	s := newShelf(t)
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.NoEnd("T001") }), fault.NotFound, "T001")
}

// Nothing makes a tape without an end of data count again.
func TestNoEndIsForGood(t *testing.T) {
	t.Parallel()
	passes := func(s *shelf) {
		s.Helper()
		before := s.tape("T001")
		s.do(func(t *library.Tx) error {
			counts, err := t.CheckPassed("T001")
			if counts {
				s.Error("a check makes the tape count again")
			}
			return err
		})
		if after := s.tape("T001"); !reflect.DeepEqual(after, before) || after.Condition != library.Damaged || after.NoEndAt == nil {
			s.Errorf("after a check that has read everything, the tape is %+v", after)
		}
		wantFault(s.T, s.Change(s.Context(), func(t *library.Tx) error { return t.Repair("T001") }), fault.Conflict, "T001 has no end of data after a power cut, so it cannot count as readable again")
		if n := s.archived(); n != 0 {
			s.Errorf("%d bytes count", n)
		}
	}
	lost := func(s *shelf) {
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.do(func(t *library.Tx) error { return errors.Join(t.Written("T001", empty), t.Fill("T001")) })
		s.mark("T001", library.Lost)
	}
	t.Run("damaged", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.noEnd("T001")
		passes(s)
		s.want("its volume", s.volume(1), "closed T001 lost, planned")
	})
	t.Run("found", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		lost(s)
		s.noEnd("T001")
		if found, err := s.Mark(t.Context(), "T001", library.OK); err != nil || found.Condition != library.Damaged {
			t.Errorf("the found tape is %+v, %v", found, err)
		}
		passes(s)
	})
	t.Run("kept", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		lost(s)
		s.rebuilt("T001", ps5(1, 1))
		s.noEnd("T001")
		// What helps somebody who gives it up does not promise that it counts again.
		s.do(func(t *library.Tx) error { return t.SetUnlisted("T001", true) })
		discard := func(t *library.Tx) error { _, err := t.Discard("T001", library.Discarded{}); return err }
		wantFault(t, s.Change(t.Context(), discard), fault.Conflict, "Keep the tape and check it: a check reads")
		kept, err := s.KeepReplaced(t.Context(), "T001", 0)
		if err != nil || kept.Condition != library.Damaged || s.roles("T001") != "T001 damaged of T002" {
			t.Errorf("the kept tape is %+v, %v", kept, err)
		}
		s.want("the volume", s.volume(1), "closed T002 written, planned")
		wantFault(t, s.Change(t.Context(), discard), fault.Conflict, "Check the tape first: a check reads")
		before := s.tape("T001")
		s.do(func(t *library.Tx) error {
			counts, err := t.CheckPassed("T001")
			if counts {
				s.Error("a check makes the kept tape count again")
			}
			return err
		})
		if after := s.tape("T001"); !reflect.DeepEqual(after, before) {
			t.Errorf("after its check, the tape is %+v", after)
		}
	})
	t.Run("replaced after it was damaged", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		lost(s)
		s.noEnd("T001")
		s.mark("T001", library.Damaged)
		s.rebuilt("T001", ps5(1, 1))
		s.do(func(t *library.Tx) error { return t.Keep("T001", 2) })
		if kept := s.tape("T001"); kept.Condition != library.Damaged || kept.NoEndAt == nil {
			t.Errorf("the kept tape is %+v", kept)
		}
	})
}

// The library knows a tape by its volume. A cartridge that was erased has another tape, which has its end.
func TestFoundNoEnd(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	in := tape.Tape{Cartridge: "cartridge 1", Volume: tape.VolumeInfo{UUID: s.tape("T001").UUID}, End: tape.EndMissing}
	finds := func(what string, loaded tape.Tape, want string) {
		t.Helper()
		if id, err := s.FoundNoEnd(t.Context(), loaded); err != nil || id != want {
			t.Errorf("%s: %q, %v, want %q", what, id, err, want)
		}
	}
	for what, change := range map[string]func(*tape.Tape){
		"a tape with its end":             func(t *tape.Tape) { t.End = tape.EndMarked },
		"a drive that does not say it":    func(t *tape.Tape) { t.End = tape.EndUnknown },
		"another volume on the cartridge": func(t *tape.Tape) { t.Volume.UUID = "other" },
		"a tape without a volume":         func(t *tape.Tape) { t.Volume.UUID = "" },
		"the volume on another cartridge": func(t *tape.Tape) { t.Cartridge = "other" },
	} {
		loaded := in
		change(&loaded)
		finds(what, loaded, "")
	}
	if one := s.tape("T001"); one.NoEndAt != nil || one.Condition != library.OK {
		t.Errorf("the tape is %+v", one)
	}
	finds("the tape", in, "T001")
	finds("the tape once more", in, "")

	s.do(func(t *library.Tx) error { return t.Erase(in, library.Loss{}) })
	job, _ := s.reserve(ps5(0, 1))
	next := s.formatted(job, s.begin(job, "cartridge 1").Barcode)
	if old := s.tape("T001"); next.NoEndAt != nil || next.Condition != library.OK || old.Condition != library.Destroyed || old.NoEndAt == nil {
		t.Errorf("the new tape is %+v, and the old one %+v", next, old)
	}
}

// noEndProblem is the open problem of a tape, such as "2 files: 1 NAS, 0 tapes, 1 only [1:1]", or "".
func (s *shelf) noEndProblem(id string) string {
	s.Helper()
	p, err := problem.OfTape(s.Context(), s.store.Read(), problem.TapeNoEnd, id)
	s.must(err)
	if p == nil {
		return ""
	}
	var f problem.NoEndFacts
	s.must(p.Facts(&f))
	if at := s.tape(id).NoEndAt; at == nil || !f.FoundAt.Equal(*at) || p.Job != 0 || !strings.HasPrefix(p.Message, id+" has no end of data") {
		s.Errorf("the problem is %+v with %+v", p, f)
	}
	if !f.Counted {
		return "not counted"
	}
	text := fmt.Sprintf("%d files: %d NAS, %d tapes, %d only", f.Files, f.OnNASFiles, f.OnTapesFiles, f.OnlyFiles)
	if len(f.Only) > 0 {
		text += fmt.Sprintf(" %v", f.Only)
	}
	if f.Unknown {
		text += ", and unknown ones"
	}
	return text
}

func (s *shelf) count() {
	s.Helper()
	s.must(s.CountNoEnd(s.Context()))
}

// onNAS makes the first file be on the NAS, or not any more.
func (s *shelf) onNAS(is bool) {
	s.Helper()
	scan, err := s.catalog.StartScan(s.Context(), catalogtest.Now)
	s.must(err)
	b := catalog.Batch{Scan: scan, Collection: s.ps5, Gone: []int64{1}}
	if is {
		found := catalogtest.Found("games/a", []byte("games/a"))
		found.Size = 5 // as on the tape
		b.Gone, b.Found = nil, []catalog.Found{found}
	}
	_, err = s.catalog.RecordScan(s.Context(), b)
	s.must(err)
}

// A damaged tape without an end of data has a problem as long as something is only there.
func TestProblemOfATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	// problems are the events about problems since the last call.
	problems := func(s *shelf) (opened, resolved int) {
		for len(s.events.C) > 0 {
			switch (<-s.events.C).Event.(type) {
			case events.ProblemOpened:
				opened++
			case events.ProblemResolved:
				resolved++
			}
		}
		return opened, resolved
	}
	want := func(s *shelf, when, want string, opened, resolved int) {
		s.Helper()
		if got := s.noEndProblem("T001"); got != want {
			s.Errorf("%s, the problem is %q, want %q", when, got, want)
		}
		if o, r := problems(s); o != opened || r != resolved {
			s.Errorf("%s, %d problems were opened and %d resolved, want %d and %d", when, o, r, opened, resolved)
		}
	}
	damaged := func(t *testing.T) *shelf {
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		problems(s)
		s.noEnd("T001")
		want(s, "at once", "not counted", 1, 0)
		return s
	}
	const only = "1 files: 0 NAS, 0 tapes, 1 only [{1 1}]"

	t.Run("the numbers follow the scans", func(t *testing.T) {
		t.Parallel()
		s := damaged(t)
		s.onNAS(false)
		s.count()
		want(s, "without the file on the NAS", only, 0, 0)
		s.count()
		if s.updated("T001") {
			t.Error("a count without a change says that the tape has changed")
		}
		s.onNAS(true)
		s.count()
		want(s, "when a scan has found it again", "", 0, 1)
		s.count()
		want(s, "after that", "", 0, 0)
		s.onNAS(false)
		s.count()
		want(s, "when it is deleted once more", only, 1, 0)
	})
	t.Run("another tape gets the file", func(t *testing.T) {
		t.Parallel()
		s := damaged(t)
		s.onNAS(false)
		s.count()
		want(s, "before", only, 0, 0)
		id := s.write(ps5(0, 1))
		s.entry(s.tape(id).Row, catalog.Written{CopyOf: 1})
		s.count()
		want(s, "after", "", 0, 1)
	})
	t.Run("nobody knows all of it", func(t *testing.T) {
		t.Parallel()
		s := damaged(t)
		s.do(func(t *library.Tx) error { return t.SetUnlisted("T001", true) })
		s.count()
		want(s, "after the count", "1 files: 1 NAS, 0 tapes, 0 only, and unknown ones", 0, 0)
	})
	for _, is := range []library.Condition{library.Destroyed, library.Retired, library.Replaced} {
		t.Run(string(is), func(t *testing.T) {
			t.Parallel()
			s := damaged(t)
			s.onNAS(false)
			s.count()
			switch is {
			case library.Retired:
				s.do(func(t *library.Tx) error { return t.Retire("T001") })
			case library.Replaced:
				s.rebuilt("T001", ps5(1, 1))
			default:
				s.mark("T001", is)
			}
			want(s, "then", "", 0, 1)
			s.count()
			want(s, "after a count", "", 0, 0)
		})
	}
	t.Run("lost", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.mark("T001", library.Lost)
		problems(s)
		s.noEnd("T001")
		want(s, "while it is lost", "", 0, 0)
		if _, err := s.Mark(t.Context(), "T001", library.OK); err != nil {
			t.Fatal(err)
		}
		want(s, "when it is found", "not counted", 1, 0)
	})
	t.Run("marked as damaged before", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		s.onTape("T001", "games/a")
		s.mark("T001", library.Damaged)
		problems(s)
		s.noEnd("T001")
		want(s, "then", "not counted", 1, 0)
		// A check that reads all of it ends its own problem only.
		s.do(func(t *library.Tx) error { _, err := t.CheckPassed("T001"); return err })
		want(s, "after a check", "not counted", 0, 0)
	})
	t.Run("nothing has ever counted", func(t *testing.T) {
		t.Parallel()
		s := newShelf(t)
		s.write(ps5(0, 1))
		problems(s)
		s.noEnd("T001")
		want(s, "then", "", 0, 0)
		s.count()
		want(s, "after a count", "", 0, 0)
	})
}
