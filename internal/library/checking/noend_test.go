package checking

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
)

// A check reads what it can from a tape without an end of data, and says how much that was. The tape stays as it is,
// and nobody has to decide anything about it, so there is no card on Problems, also not one from before.
func TestACheckWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for _, away := range []bool{false, true} {
		for _, silent := range []bool{false, true} {
			t.Run(fmt.Sprintf("away %t, silent %t", away, silent), func(t *testing.T) {
				withDrive(t, away, func(t *testing.T, r *rig) {
					tp, number := r.tape(1, all)
					r.must(tp.MakeUnreadable("b/two", 1000))
					r.check(tp, number)
					if p, _ := r.problem(number); p == nil || p.Kind != problem.TapeCheck {
						t.Errorf("after the first check, the problem is %+v", p)
					}

					r.insert(nil)
					cut := jobtest.LoseEnd
					if silent {
						cut = jobtest.NotUnmounted
						r.silent()
					}
					cut(t, r.shelf, tp)
					r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { return tx.NoEnd(number) }))
					sum := jobtest.Checksum(t, tp)
					id := r.check(tp, number)
					r.says(id, number+" has no end of data, so it is read without LTFS", number+" has no end of data. 8 of 9 files could be read.",
						"It stays marked as damaged, and no check makes it count again.")
					if j := r.get(id); !slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Warning }) || strings.Contains(r.lines(id), "write-protect tab") {
						t.Errorf("the job has the steps %+v, and says\n%s", j.Steps, r.lines(id))
					}
					if p, _ := r.problem(number); p != nil {
						t.Errorf("there is still the problem %+v", p)
					}
					if one := r.tapeOf(number); one.Condition != library.Damaged || one.NoEndAt == nil {
						t.Errorf("after the check, the tape is %+v", one)
					}
					r.wantLeft(number, "8 read, 1 wrong, 0 not read: 1 NAS, 0 tapes, 0 only here, 0 nowhere")
					r.insert(nil)
					if jobtest.Checksum(t, tp) != sum {
						t.Error("the check has changed the tape")
					}
				})
			})
		}
	}
}

// No index can be trusted any more. The check knows its tape by the label, and says that nothing can be read.
func TestACheckKnowsTheLabel(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		jobtest.LoseEnd(t, r.shelf, tp)
		r.must(tp.LoseIndex())
		id := r.check(tp, number)
		r.says(id, "LTFS cannot open "+number+" any more, so nothing on it can be read in this drive.")
		if one := r.tapeOf(number); one.Condition != library.Damaged || one.NoEndAt == nil || one.CheckedAt != nil {
			t.Errorf("after the check, the tape is %+v", one)
		}
	})
}

// Nobody knows before the check that the tape has no end of data.
func TestACheckFindsNoEnd(t *testing.T) {
	t.Parallel()
	for _, silent := range []bool{false, true} {
		t.Run(fmt.Sprintf("silent %t", silent), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.tape(1, all)
				jobtest.LoseEnd(t, r.shelf, tp)
				if silent {
					r.silent()
				}
				r.says(r.check(tp, number), number+" has no end of data. 9 files could be read, and nothing is wrong with what was read.")
				if one := r.tapeOf(number); one.Condition != library.Damaged || one.NoEndAt == nil || one.CheckedAt != nil {
					t.Errorf("after the check, the tape is %+v", one)
				}
			})
		})
	}
}
