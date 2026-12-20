package archiving

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// This file has courses in which a job once failed, although it or the user could go on.

// The last file before a pause has met a bad spot, and the drive says so only in the sync. The
// job is paused all the same, and asks for another tape afterwards.
func TestWriteErrorDuringAPause(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		for n := range 8 {
			r.put(fmt.Sprintf("g/%d/a", n), 30_000)
		}
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.must(tp.FailWritesAt(132_000))
		r.insert(tp)
		fourth := r.watch.Begins(14)
		id := r.queue(g)
		<-fourth
		must(r.engine.Pause(t.Context(), id))
		j := r.until(id, "paused")
		// Otherwise the bad spot is not in the file that was in hand.
		if current(j).Name != job.StepVerify {
			t.Errorf("the job has not met the bad spot: %s after %v", summary(j), r.watch.Operations())
		}
		if log := r.lines(id); !strings.Contains(log, " and everything after it waits for the next tape.") {
			t.Errorf("the log is\n%s", log)
		}
		r.compare(g)
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "stopped")
		if p := r.problem(id); p.Kind != problem.WriteError || p.Tape != "T001" {
			t.Errorf("the problem is %+v", p)
		}
		r.wantSuspect("T001")
		r.compare(g)
		r.answer(id, problem.UseBlankTape)
		r.finish(id)
		r.nothingLeft(g)
	})
}

// A cancelled job has left the half of an item on the tape, and the item has grown since. The next
// job takes that half off, because the item goes to another tape, and the drive cannot do it.
func TestTapeThatLetsGoOfNothing(t *testing.T) {
	t.Parallel()
	with(t, 100, func(t *testing.T, r *rig) {
		r.put("g/1/a", 350_000)
		for n := range 6 {
			r.put(fmt.Sprintf("g/2/%d", n), 120_000) // more than between two syncs
		}
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		id := r.queue(g)
		r.until(id, "write")
		for len(r.entries(r.tapes()[0].Row)) < 1+2 {
			r.wait(100 * time.Millisecond)
		}
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		r.put("g/2/huge", 1_000_000)
		r.scan()

		r.drive.set(func() { r.drive.removeError = tape.ErrMedia })
		id = r.queue(g)
		r.until(id, "stopped")
		if p := r.problem(id); p.Kind != problem.WriteError || p.Tape != "T001" {
			t.Errorf("the problem is %+v", p)
		}
		r.wantSuspect("T001")
		if found := r.compare(g)["T001"]; found.claimed != 1 || len(found.unknown) < 2 {
			t.Errorf("the tape has %+v, want only the first item and the half that stays there", found)
		}
		r.drive.set(func() { r.drive.removeError = nil })
		r.answer(id, problem.UseBlankTape)
		if j := r.finish(id); fmt.Sprint(j.Tapes) != "[T001 T002]" {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.nothingLeft(g)
	})
}

// An item of many small files has just enough room on a new tape. It still has when the tape was
// formatted for it and has its first description. A little more is refused, and no tape is asked
// for: if that is not so any more, take other sizes here, right below and above what fits.
func TestItemThatJustFits(t *testing.T) {
	t.Parallel()
	for size, fits := range map[int]bool{15_800: true, 16_000: false} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.known()
				for n := range 100 {
					r.put(fmt.Sprintf("g/one/%d", n), size)
				}
				g := r.collect("g")
				r.scan()
				r.insert(r.blank())
				j, err := r.engine.Queue(t.Context(), Spec(g, false))
				if !fits {
					if err == nil || !strings.Contains(err.Error(), "larger than a tape") {
						t.Errorf("the job is refused with %v", err)
					}
					return
				}
				r.must(err)
				if j := r.finish(j.ID); fmt.Sprint(j.Tapes) != "[T001]" {
					t.Errorf("the job has %v", j.Tapes)
				}
				r.wantAll(g)
			})
		})
	}
}
