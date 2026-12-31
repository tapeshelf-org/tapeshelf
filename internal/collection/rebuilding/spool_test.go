package rebuilding

import "testing"

// The last mark comes while the spool still asks the tape for its room, after the last index. The
// new tape has everything then, and the job must not say anything else.
func TestLastMarkAtTheEndOfTheRun(t *testing.T) {
	withSpool(t, 5_000_000, func(t *testing.T, r *rig) {
		r.spool.Late = true
		r.spool.Restart()
		r.damaged()
		id, err := r.queue(Request{Tape: "T001", WaitForCopy: true})
		r.must(err)
		r.waitsFor(id, "T001")
		r.insert(r.tape("T001"))
		r.waitsFor(id, "T101")
		r.insert(r.tape("T101"))
		r.done(id)
		r.wantOn("T002")
	})
}
