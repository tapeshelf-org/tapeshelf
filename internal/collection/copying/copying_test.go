package copying

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

func TestCopy(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		same := r.untouched(tp)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.get(id); fmt.Sprint(j.Tapes, " ", j.Title, " ", j.Progress.Total.Files) != "[T001 T101] Copy 2 of Games Vol. 1 7" {
			t.Errorf("the job is %v %q %v", j.Tapes, j.Title, j.Progress.Total)
		}
		r.waitsFor(id, number)
		r.insert(tp)
		r.waitsFor(id, "") // and the original has left the drive
		if tp.State().Ejected != true {
			t.Error("the original is still in the drive")
		}
		if r.tapeOf(number).CheckedAt == nil {
			t.Error("reading the whole original does not count as a check")
		}
		blank := r.blank()
		r.insert(blank)
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantSays(id, "T101 is copy 2 of Games Vol. 1 now")
		r.wantCopy(tp, number, blank, "T101", 2)
		r.wantEmpty()
		same()
		if len(r.recorded(number)) != 6 {
			t.Error("the original has other entries than before")
		}
	})
}

// The power fails after every single operation of the drive, and the user brings the tapes again.
// The result is always the same: one complete copy, and nothing in the staging folder.
func TestPowerCutAnywhere(t *testing.T) {
	t.Parallel()
	var ended, adopted atomic.Int32
	t.Cleanup(func() {
		if ended.Load() >= operations && adopted.Load() == 0 {
			t.Error("no job has found files on the tape that the catalog did not know")
		}
	})
	for _, with := range everyFew {
		for n := 1; n <= operations; n += with.step {
			t.Run(name(n, with.spool), func(t *testing.T) {
				withSpool(t, with.spool, func(t *testing.T, r *rig) {
					tp, number := r.original()
					same := r.untouched(tp)
					held, release := r.drive.HoldAfter(n)
					id, err := r.queue(Request{Tape: number, Copy: 2})
					r.must(err)
					if j := r.serve(id, tp, held); j.State.Finished() {
						t.Fatalf("the job has only %d operations", len(r.drive.Operations()))
					}
					restart := r.crash()
					go release()
					restart()
					j := r.serve(id, tp, nil)
					if j.State != job.Done {
						t.Fatal(r.says(id))
					}
					// An interrupted format uses up its tape.
					r.wantCopy(tp, number, r.copies[len(r.copies)-1], j.Tapes[1], 2)
					r.wantEmpty()
					same()
					ended.Add(1)
					if strings.Contains(r.says(id), "Nothing of that is written again.") {
						adopted.Add(1)
					}
				})
			})
		}
	}
}

// operations is how many the drive has in a copy of what rig.original writes.
const operations = 41
