package rebuilding

import (
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// losesEnd takes the end of the data from T001. The library knows it only if it is told.
func (r *rig) losesEnd(told bool) {
	r.t.Helper()
	jobtest.LoseEnd(r.t, r.shelf, r.tape("T001"))
	if told {
		r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.NoEnd("T001") }))
	}
}

// An old tape without an end of data never counts again, so a check of it spares nothing. The NAS and the other tapes
// give the files, and the old tape is asked for only if nobody else has one. The guard of the rig fails the test if
// the job could change it.
func TestRebuildATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		unknown bool // until the job finds it out
		away    bool
		deleted []string
		noOther bool   // T101 is destroyed
		asks    string // which tapes, in this order
		says    string
	}{
		"the NAS has everything":              {says: "Only what none of them has is read from it at the end."},
		"the job finds it out":                {unknown: true, asks: "T001", says: "T001 has no end of data, so it never counts again."},
		"another tape has it":                 {deleted: []string{"a/1", "b/two"}, asks: "T101", says: "T101 has files that are still missing"},
		"only the old tape has it":            {deleted: []string{"a/1", "b/two"}, noOther: true, asks: "T001", says: "Only T001 has files that are still missing, so it is read now."},
		"only the old tape, in another place": {away: true, deleted: []string{"a/1", "b/two"}, noOther: true, asks: "T001", says: "Only T001 has files that are still missing, so it is read now."},
		"only the old tape, found out by the job": {unknown: true, deleted: []string{"a/1", "b/two"}, noOther: true, asks: "T001",
			says: "Only T001 has files that are still missing, so it is read now."},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				old := r.tape("T001")
				r.losesEnd(!tt.unknown)
				if tt.unknown {
					r.suspect("T001")
				}
				if tt.noOther {
					r.mark("T101", library.Destroyed)
				}
				r.deletes(tt.deleted...)
				if r.away = tt.away; r.away {
					r.stop()
					r.start(r.store)
				}
				sum := jobtest.Checksum(t, old)
				id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
				r.must(err)
				for _, number := range strings.Fields(tt.asks) {
					r.waitsFor(id, number)
					r.insert(r.tape(number))
				}
				r.done(id)
				r.wantSays(id, tt.says, "Nothing is missing.", "T002 has taken the place of T001 as copy 1 of Games Vol. 1. It has everything.")
				if told := r.says(id); strings.Contains(told, "write-protect tab") {
					t.Errorf("the job says\n%s", told)
				}
				r.wantOn("T002")
				r.wantReplaced("T001", "T002")
				if jobtest.Checksum(t, old) != sum {
					t.Error("the job has changed the old tape")
				}
			})
		})
	}
}
