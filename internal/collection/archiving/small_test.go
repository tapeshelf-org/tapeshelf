package archiving

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// wantTooSmall waits for the question about a tape on which nothing fits.
func (r *rig) wantTooSmall(id int64, number string) {
	r.t.Helper()
	r.until(id, "stopped")
	if p := r.problem(id); p.Kind != problem.TapeTooSmall || p.Tape != number || !strings.Contains(p.Message, number+" is empty and has room for only ") {
		r.t.Errorf("the problem is %+v", p)
	}
	if i := slices.IndexFunc(r.tapes(), func(t library.Tape) bool { return t.ID == number }); i < 0 || r.tapes()[i].Full || r.tapes()[i].Suspect {
		r.t.Errorf("%s is closed or suspect: %+v", number, r.tapes())
	}
}

// The tapes are much smaller than their generation says. One job after the other comes to the same
// question, and none takes the next blank tape before somebody has agreed.
func TestNothingFits(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/one/huge", 1_500_000)
		r.put("g/one/more", 1_500_000)
		g := r.collect("g")
		r.scan()
		first := r.blank()
		r.insert(first)
		id := r.queue(g)
		r.wantTooSmall(id, "T001")
		r.described(g)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")

		spare := r.blank()
		r.insert(spare)
		id = r.queue(g) // by hand
		r.wantTooSmall(id, "T001")
		must(r.engine.Resume(t.Context(), id)) // that is no answer
		r.wait(time.Minute)
		r.wantTooSmall(id, "T001")
		if len(r.tapes()) != 1 || r.drive.formats != 1 {
			t.Errorf("%d tapes were formatted: %+v", r.drive.formats, r.tapes())
		}

		// The next one is as small, so the question comes again.
		r.insert(first)
		r.answer(id, problem.UseBlankTape)
		// The job has ejected the tape itself, so nobody has inserted a wrong one.
		if j := r.follow(id, asksForBlank); j.Wait.WrongNumber != "" || !first.State().Ejected {
			t.Errorf("the job waits for %+v", j.Wait)
		}
		r.insert(spare)
		r.wait(time.Minute)
		r.wantTooSmall(id, "T002")
		if len(r.tapes()) != 2 || spare.State().Drive == "" {
			t.Errorf("the tapes are %+v", r.tapes())
		}
		r.answer(id, problem.UseBlankTape)
		large := must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 10 * capacity}))
		r.follow(id, asksForBlank)
		r.insert(large)
		if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T003]" {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.wantAll(g)

		// The small ones are not lost: they get what fits, the first one first. And nobody is asked
		// again about a tape for which he has agreed.
		r.item("g/small")
		r.scan()
		id = r.queue(g)
		r.follow(id, func(j *job.Job) bool { return j.State == job.Waiting })
		if j := r.get(id); j.Wait == nil || j.Wait.Tape != "T001" {
			t.Errorf("the job does not ask for T001: %s", summary(j))
		}
	})
}

// A new tape has not even room for its own description, so it is of no use for anything. That is a
// damage, and not a question about what fits.
func TestNoRoomForTheDescription(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		tiny := r.blank()
		r.must(tiny.Shrink(1000))
		r.insert(tiny)
		id := r.queue(g)
		r.until(id, "stopped")
		if p := r.problem(id); p.Kind != problem.WriteError || p.Tape != "T001" || !strings.HasPrefix(p.Message, "The drive could not write on T001 any more. Nothing on it counts as archived.") {
			t.Errorf("the problem is %+v", p)
		}
		if all := r.tapes(); len(all) != 1 || !all[0].Full || !all[0].Suspect {
			t.Errorf("the tapes are %+v", all)
		}
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.insert(r.blank())
		if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T001 T002]" {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.nothingLeft(g)
	})
}

// After the answer, no job asks again about the same tape. The item would have just enough room if
// the tape had not its first description, so the job learns that only from the tape.
func TestNothingFitsIsAskedOnce(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/one/a", 1_899_000) // up to 1,880 kB fit, and from 1,920 kB on nobody would think so
		r.put("g/one/b", 1_000)
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.wantTooSmall(id, "T001")
		r.answer(id, problem.UseBlankTape)
		r.until(id, "waiting")
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")

		id = r.queue(g)
		if j := r.until(id, "waiting"); !asksForBlank(j) || len(r.tapes()) != 1 {
			t.Errorf("the job: %s, %+v", summary(j), r.tapes())
		}
	})
}

// A snapshot goes on another tape after the answer, and the empty one does not become a closed
// volume that gets copies.
func TestSnapshotOnATapeThatIsTooSmall(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/a", 1_200_000)
		r.put("docs/b", 1_200_000)
		r.docs(collection.SnapshotChanges{})
		r.insert(r.blank())
		id := r.queueSnapshot()
		r.wantTooSmall(id, "T001")
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.insert(must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 10 * capacity})))
		r.until(id, "done")
		if all := r.snapshots(); len(all) != 1 || all[0].Volume != 2 || !all[0].Full {
			t.Errorf("the snapshots are %+v", all)
		}
		if first := r.tapes()[0]; first.Full || first.WrittenAt != nil {
			t.Errorf("the empty tape is closed, or counts: %+v", first)
		}
	})
}

// The tape of the second chain is the small one. The question is about that tape, and the first
// chain has nothing to do with it.
func TestSecondChainOnATapeThatIsTooSmall(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("docs/a", 1_200_000)
		r.put("docs/b", 1_200_000)
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		large := func() *fake.Tape {
			return must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 10 * capacity}))
		}
		r.insert(large())
		r.takes()
		r.insert(r.blank())
		id := r.queueCopy(2)
		r.wantTooSmall(id, "T101")
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.insertFor(id, large())
		r.until(id, "done")
		if small, next := r.chainTape(1, 2), r.chainTape(2, 2); small.Full || small.WrittenAt != nil || next.WrittenAt == nil {
			t.Errorf("the tapes are %+v", r.tapes())
		}
		if on := r.snapshots()[0].Tapes; len(on) != 2 || len(r.due()) > 0 {
			t.Errorf("the snapshot is on %+v, and %+v is missing", on, r.due())
		}
	})
}
