package library_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

func (s *shelf) unlisted(id string, is bool) {
	s.Helper()
	s.do(func(t *library.Tx) error { return t.SetUnlisted(id, is) })
}

// The catalog may lack files of a tape until somebody says that it has all of them. Whoever has seen the tape
// before that has to look again.
func TestATapeCanBeUnlisted(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.old()
	before := s.tape("T001")
	s.unlisted("T001", true)
	is := s.tape("T001")
	if !is.Unlisted || s.tape("T002").Unlisted || is.Version == before.Version || is.Condition != library.OK {
		t.Errorf("the tape is %+v", is)
	}
	s.unlisted("T001", true)
	if again := s.tape("T001"); again.Version != is.Version {
		t.Error("the same words have changed the tape")
	}
	err := library.RefuseUnlisted([]library.Tape{s.tape("T002"), is}, "Why.")
	wantFault(t, err, fault.Conflict, "T001 can have files that the catalog does not know: the list of them was damaged, or nobody has read it. Why. Check T001 first")
	s.unlisted("T001", false)
	if known := s.tape("T001"); known.Unlisted || known.Version == is.Version {
		t.Errorf("the tape is %+v", known)
	}
	if err := library.RefuseUnlisted([]library.Tape{s.tape("T001"), s.tape("T002")}, "Why."); err != nil {
		t.Error(err)
	}
}

// A new tape seems to have everything of the old ones, because the catalog knows nothing else. Those of which it may
// not know everything go on counting all the same, whatever they are copies of.
func TestAnUnlistedTapeIsNotReplaced(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		unlisted []string
		mark     library.Condition
		want     string
	}{
		"the first copy":       {[]string{"T001"}, "", "T001 copy 1 of T002, T101 replaced"},
		"the further copy":     {[]string{"T101"}, "", "T001 replaced, T101 copy 2 of T002"},
		"both":                 {[]string{"T001", "T101"}, "", "T001 copy 1 of T002, T101 copy 2 of T002"},
		"none":                 {nil, "", "T001 replaced, T101 replaced"},
		"somebody has decided": {[]string{"T001"}, library.Damaged, "T001 replaced, T101 replaced"},
	} {
		for _, keep := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " ", keep), func(t *testing.T) {
				t.Parallel()
				s := newShelf(t)
				s.wants(1)
				first := s.write(ps5(0, 1))
				s.put(first, 1, "games/1")
				s.do(func(t *library.Tx) error { return errors.Join(t.Written(first, empty), t.Fill(first)) })
				further := s.write(ps5(1, 2))
				s.do(func(t *library.Tx) error { return t.Written(further, empty) }) // nobody has finished it
				for _, id := range tt.unlisted {
					s.do(func(t *library.Tx) error { return t.SetUnlisted(id, true) })
				}
				if tt.mark != "" {
					_, err := s.Mark(t.Context(), first, tt.mark)
					s.must(err)
				}
				made := s.write(to(1, 1))
				s.put(made, 1, "games/1")
				s.do(func(t *library.Tx) error {
					return errors.Join(t.Written(made, empty), t.Complete(made), t.TakePlace(made, keep))
				})
				s.want("the old tapes", s.roles(first, further), tt.want)
			})
		}
	}
}
