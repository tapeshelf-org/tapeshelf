package library_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// checks plays the checks of a tape with one file, each of which takes two hours and begins an
// hour after the one before. A step is "pass", "fail" (the file cannot be read), "description"
// (only the description cannot be read), "stop" (cancelled before it has found anything), "stop
// after fail" (cancelled after the file could not be read), "suspect" (a write error), "kept"
// (lost, rebuilt and kept as a copy), or a condition to mark the tape with. It returns when each
// check began, in their order. hour lets an hour pass on the fake clock.
func (s *shelf) checks(hour func(), id string, steps ...string) (began []time.Time) {
	s.Helper()
	files, err := s.catalog.ToCheck(s.Context(), s.tape(id).Row, catalog.Recorded{}, 10)
	s.must(err)
	if len(files) != 1 {
		s.Fatalf("%s has %d files, want 1", id, len(files))
	}
	file, row := files[0], s.tape(id).Row
	for _, step := range steps {
		switch step {
		case "suspect":
			s.do(func(t *library.Tx) error { return t.Suspect(id) })
			continue
		case "damaged", "lost":
			s.mark(id, library.Condition(step))
			continue
		case "kept":
			// Lost, rebuilt and found again: it is suspect without a check.
			s.mark(id, library.Lost)
			s.rebuilt(id, ps5(1, 1))
			s.keeps(id, 2, "")
			continue
		}
		hour() // a check never begins in the second in which the one before has ended
		began = append(began, time.Now())
		hour()
		unreadable := []int64(nil)
		if strings.HasSuffix(step, "fail") {
			unreadable = []int64{0}
		}
		// What the job stores after each file, in one transaction.
		s.must(s.store.WriteTx(s.Context(), func(q *gen.Queries) error {
			c := catalog.In(s.Context(), q)
			if err := c.ReadUpTo(row, file.Recorded, began[len(began)-1]); err != nil {
				return err
			}
			return c.Checked(file.ID, unreadable, true)
		}))
		if unreadable != nil {
			s.do(func(t *library.Tx) error { return t.CheckFailed(id) })
		}
		hour()
		switch step {
		case "pass":
			s.do(func(t *library.Tx) error { _, err := t.CheckPassed(id); return err })
		case "fail", "description":
			s.do(func(t *library.Tx) error { return t.CheckFailed(id) })
		}
	}
	return began
}

// "Last check" is the last check that has passed. The date of one that has failed after it is
// when that one began, because the reading of the tape has it.
func TestTheDateOfAFailedCheck(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		steps []string
		want  int // the check whose beginning it is, from 1, or 0 for none
	}{
		"never checked":                    {nil, 0},
		"passed":                           {[]string{"pass"}, 0},
		"failed after a pass":              {[]string{"pass", "fail"}, 2},
		"failed without a pass":            {[]string{"fail"}, 1},
		"passed after a failure":           {[]string{"fail", "pass"}, 0},
		"failed twice":                     {[]string{"pass", "fail", "fail"}, 3},
		"only the description":             {[]string{"pass", "description"}, 2},
		"stopped before it found nothing":  {[]string{"pass", "stop"}, 0},
		"stopped after it found something": {[]string{"pass", "stop after fail"}, 2},
		"a suspect tape that reads well":   {[]string{"pass", "suspect", "stop"}, 0},
		"a suspect tape that fails":        {[]string{"suspect", "fail"}, 1},
		"damaged after it failed":          {[]string{"pass", "fail", "damaged"}, 2},
		"lost after it failed":             {[]string{"fail", "lost"}, 1},
		"a write error after it failed":    {[]string{"fail", "suspect"}, 0}, // nobody knows any more what it can read
		"kept after it passed":             {[]string{"pass", "kept"}, 0},
		"kept after it failed":             {[]string{"fail", "kept"}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newShelf(t)
				defer s.events.Close()
				id := s.write(ps5(0, 1))
				s.onTape(id, "game/a")
				s.do(func(t *library.Tx) error { return t.Written(id, empty) })
				time.Sleep(24 * time.Hour)
				began := s.checks(func() { time.Sleep(time.Hour) }, id, tt.steps...)
				got := s.tape(id).CheckFailedAt
				switch {
				case tt.want == 0 && got != nil:
					t.Errorf("a failed check began at %v", got)
				case tt.want > 0 && (got == nil || !got.Equal(began[tt.want-1])):
					t.Errorf("a failed check began at %v, want %v", got, began[tt.want-1])
				}
				// The list of all tapes says the same.
				all, err := s.Tapes(s.Context())
				s.must(err)
				if i := slices.IndexFunc(all, func(one library.Tape) bool { return one.ID == id }); i < 0 || !reflect.DeepEqual(all[i].CheckFailedAt, got) {
					t.Errorf("the list has %+v", all)
				}
			})
		})
	}
}
