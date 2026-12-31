package copying

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
)

// A copy for a drive with a spool is interrupted at every moment at which the job or the tape does
// something with it. The catalog never has anything that the tape does not have, what it has is not
// written again, and the copy is complete in the end.
func TestSpoolInterrupted(t *testing.T) {
	t.Parallel()
	for _, two := range []bool{false, true} {
		for i, how := range []string{"server killed", "power cut"} {
			for n := 1 + i; n <= 24; n += 2 {
				t.Run(fmt.Sprintf("%s at %d, two drives %t", how, n, two), func(t *testing.T) {
					run := withSpool
					if two {
						run = func(t *testing.T, size int64, f func(*testing.T, *rig), _ ...string) { withTwoAndSpool(t, size, f) }
					}
					run(t, 5_000_000, func(t *testing.T, r *rig) { r.interruptSpool(n, how, two) })
				})
			}
		}
	}
}

func (r *rig) interruptSpool(n int, how string, two bool) {
	t := r.t
	m := jobtest.StopAt(n)
	tp, number := r.original()
	r.small = 2_000_000 // so there are several marks
	r.spool.Moments = m
	r.spool.Restart()
	serve := func(id int64, held <-chan struct{}) *job.Job { return r.serve(id, tp, held) }
	if two {
		r.insert(r.blank())
		r.insert2(tp)
		serve = func(id int64, held <-chan struct{}) *job.Job { return r.both(id, tp, held) }
	}
	id, err := r.queue(Request{Tape: number, Copy: 2})
	r.must(err)
	if j := serve(id, m.There); j.State.Finished() {
		t.Log("the job was done sooner, after ", strings.Join(m.Seen(), ", "))
		return
	}
	r.wait(3 * time.Second) // the job records what it can
	var restart func()
	if how == "power cut" {
		restart = r.crash()
		m.Release()
	} else {
		restart = r.serverDies(m.Release)
	}
	restart()
	copied := r.copies[len(r.copies)-1]
	r.wantHonest(copied, "T101")
	before := r.recordedOn("T101")
	j := serve(id, nil)
	if j.State != job.Done || j.Tapes[1] != "T101" {
		t.Fatalf("after %v: %s", m.Seen(), r.says(id))
	}
	r.wantCopyOf(tp, number, copied, "T101")
	now := r.recordedOn("T101")
	for i, one := range before {
		if now[i].Block != one.Block || now[i].ID != one.ID {
			t.Errorf("%+v was written again: %+v", one, now[i])
		}
	}
	if two {
		r.wantStraight(id)
	}
	if t.Failed() {
		t.Logf("%d files were recorded after %v\n%s", len(before), m.Seen(), r.says(id))
	}
}

// The last mark comes while the spool still asks the tape for its room, after the last index. The
// copy is complete then, so the original is read only once.
func TestLastMarkAtTheEndOfTheRun(t *testing.T) {
	withSpool(t, 5_000_000, func(t *testing.T, r *rig) {
		tp, number := r.original()
		r.spool.Late = true
		r.spool.Restart()
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		if says := r.says(id); strings.Contains(says, "T001 is read again") {
			t.Error(says)
		}
		r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], "T101")
	})
}
