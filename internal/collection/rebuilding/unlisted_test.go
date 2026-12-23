package rebuilding

import (
	"errors"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

func (r *rig) unlisted(number string, is bool) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.SetUnlisted(number, is) }))
}

func wantCheckFirst(t *testing.T, err error, number string) {
	t.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || !strings.Contains(f.Message, "Check "+number+" first") {
		t.Errorf("the answer is %v, want one about %s", err, number)
	}
}

// Neither an old tape nor an older copy beside it may have files that the catalog does not know, because the
// job would say that the new tape has everything.
func TestMoveRefusesATapeWithoutAList(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.kept()
		m.deletesAll()
		for _, number := range []string{"T001", "T003"} {
			m.unlisted(number, true)
			p, err := m.mover.Plan(t.Context(), "games")
			m.must(err)
			wantCheckFirst(t, p.Refused(), number)
			_, err = m.engine.Queue(t.Context(), MoveRequest{Collection: "games"}.Spec())
			wantCheckFirst(t, err, number)
			m.unlisted(number, false)
		}
		// T002 is replaced, so no file comes from it.
		m.unlisted("T002", true)
		m.done(m.start())
	})
}

// A check has found files that the catalog does not know after the job has begun or ended.
func TestReplaceRefusesATapeWithoutAList(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"))
		m.volume(2, one("e/1"))
		m.remember()
		id := m.start()
		m.done(id)
		m.unlisted("T002", true)
		m.notReplaced(id, Replacement{}, "So nobody can say that T003 has everything. Check T002 first", nil)
		m.notReplaced(id, Replacement{Missing: 1}, "Check T002 first", nil)
		m.unlisted("T002", false)
		_, err := m.mover.Replace(t.Context(), id, Replacement{})
		m.must(err)
		m.isNow("T001 replaced", "T002 replaced", "T003 1")
	})
}

func TestTheEndOfAMoveRefusesATapeWithoutAList(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.volume(1, one("a/1"), one("a/2"))
		m.remember()
		held, release := m.drive.HoldAfter(6)
		id := m.start()
		m.serve(id, until(held))
		m.unlisted("T001", true)
		release()
		if j := m.serve(id, nil); j.State != job.Failed {
			t.Errorf("the job is %s", j.State)
		}
		if says := m.says(id); !strings.Contains(says, "Check T001 first") || strings.Contains(says, "has everything") {
			t.Errorf("the job says %s", says)
		}
		m.stillCount("T001")
	})
}

// A good tape has to be checked first. A damaged one is rebuilt from what is known, and nobody says that the new
// tape has everything of it.
func TestRebuildATapeWithoutAList(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.unlisted("T001", true)
		r.wantRefused(Request{Tape: "T001"}, fault.Conflict, "They would not be on the new tape. Check T001 first")
		r.must(r.tape("T001").Corrupt("a/1", 0))
		r.mark("T001", library.Damaged)
		id, err := r.queue(Request{Tape: "T001"})
		r.must(err)
		r.waitsFor(id, "T001")
		r.insert(r.tape("T001"))
		r.waitsFor(id, "")
		r.done(id)
		r.wantSays(id, "It has every file of T001 that the catalog knows. T001 can have had more that nobody has a list of.")
		if strings.Contains(r.says(id), "It has everything") {
			t.Error(r.says(id))
		}
	})
}
