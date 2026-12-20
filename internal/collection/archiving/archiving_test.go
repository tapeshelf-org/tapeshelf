package archiving

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// operations is what the drive does for a job with two items that nothing interrupts. Each
// item has a large file, which is followed by a sync, and a pack.
const operations = "load format mount write write write write sync unmount " + // format, with the first description
	"mount read write write sync write write sync unmount " + // write
	"mount read read read read unmount " + // verify
	"mount read read write write write write sync unmount " + // finalize
	"mount read read read read unmount"

// The job goes on after an interruption of each operation of the drive: the drive loses
// its power, the server stops, or both at once. It also goes on after an interruption
// between each operation and the transaction that stores what the operation has done.
//
// A power cut is the hardest of these, so it comes at every fifth moment, and the others at
// every tenth one. The tier scale has all of them.
func TestInterruptedAtEveryMoment(t *testing.T) { interruptAll(t, 10) }

func interruptAll(t *testing.T, step int) {
	t.Parallel()
	all := strings.Fields(operations)
	for offset, how := range []string{"drive gone", "server stops", "server killed", "power cut", "power cut afterwards"} {
		var moments []int
		for i, operation := range all {
			if i > 0 && i < len(all)-1 && all[i-1] == operation && all[i+1] == operation {
				continue // the same as the operations before and after it
			}
			if isAfter(how) && (operation == "write" || operation == "load") {
				continue // nothing is stored after it
			}
			moments = append(moments, i)
		}
		every := step
		if strings.HasPrefix(how, "power cut") {
			every = max(1, step/2)
		}
		var some []int
		for n := offset % every; n < len(moments); n += every {
			some = append(some, moments[n])
		}
		moments = some
		const parts = 3
		for part := range parts {
			t.Run(fmt.Sprintf("%s, part %d", how, part), func(t *testing.T) {
				t.Parallel()
				with(t, 200, func(t *testing.T, r *rig) {
					for n := part; n < len(moments); n += parts {
						folder := fmt.Sprintf("g%02d", n)
						r.item(folder + "/one")
						r.item(folder + "/two")
						r.collect(folder)
					}
					r.scan()
					for n := part; n < len(moments) && !t.Failed(); n += parts {
						r.interrupt(moments[n], fmt.Sprintf("g%02d", n), how)
					}
				})
			})
		}
	}
}

// isAfter says whether the interruption comes between the end of an operation and what the
// job stores about it.
func isAfter(how string) bool { return how == "power cut afterwards" || how == "server killed" }

// interrupt runs a job that is interrupted at the operation with the index i.
func (r *rig) interrupt(i int, slug, how string) {
	t := r.t
	t.Helper()
	first := r.blank()
	r.insert(first)
	afterwards := isAfter(how)
	var moment <-chan struct{}
	release := func() {}
	if afterwards {
		moment, release = r.watch.HoldAfter(i + 1)
		defer func() { release() }()
	} else {
		moment = r.watch.Begins(i + 1)
	}
	id := r.queue(slug)
	select {
	case <-moment:
	case <-time.After(time.Hour):
		t.Fatalf("the drive does only %v: %s", r.watch.Operations(), summary(r.get(id)))
	}
	if !afterwards {
		// In a short operation this is after its end, and in a long one before it.
		r.wait(time.Millisecond)
	}
	at := strings.Join(strings.Fields(operations)[:i+1], " ")
	if got := strings.Join(r.watch.Operations(), " "); !strings.HasPrefix(got, at) {
		t.Fatalf("the drive has done %s, want %s", got, at)
	}
	where := fmt.Sprintf("%s at %d, %s", how, i, strings.Fields(operations)[i])

	r.strike(how, release, func() {
		r.compare(slug)
		if t.Failed() {
			t.Fatalf("the catalog is wrong after: %s", where)
		}
	})

	// Help until the job has ended.
	var second *fake.Tape
	asked := false
	j := r.follow(id, func(j *job.Job) bool {
		if j.State == job.Stopped && !asked && r.problem(id).Kind == problem.PowerCut {
			asked = true
			r.answer(id, problem.Continue)
			return false
		}
		if j.State == job.Waiting && j.Wait.Reason == job.ReasonDecision && second == nil {
			// A tape whose format was interrupted is not blank, so the job asks.
			r.must(r.drive.Eject())
			second = r.blank()
			r.insert(second)
		}
		return j.State.Finished() || j.State == job.Stopped
	})
	if j.State != job.Done {
		t.Fatalf("%s: the job is %s\n%s", where, summary(j), r.lines(id))
	}
	if asked && !strings.HasPrefix(how, "power cut") {
		t.Errorf("%s: the job asks whether to go on after a power cut", where)
	}
	if second != nil && at != "load format" {
		t.Errorf("%s: the job needs a second tape", where)
	}
	if waiting := r.waiting(slug); len(waiting) > 0 {
		t.Errorf("%s: after the job, %v wait", where, waiting)
	}
	tapes := r.compare(slug)
	r.described(slug)
	for number, found := range tapes {
		if found.claimed != 4 {
			t.Errorf("%s: the catalog has %d files on %s", where, found.claimed, number)
		}
		if len(found.unknown) > 0 {
			t.Errorf("%s: %s has %v twice", where, number, found.unknown)
		}
	}
	if !slices.Equal(j.Tapes, r.numbers(slug)) {
		t.Errorf("%s: the job has the tapes %v, and the collection %v", where, j.Tapes, r.numbers(slug))
	}
	if t.Failed() {
		t.Fatalf("after: %s\n%s", where, r.lines(id))
	}
}

func (r *rig) numbers(slug string) (numbers []string) {
	for _, t := range r.tapes() {
		if t.Collection == slug {
			numbers = append(numbers, t.ID)
		}
	}
	return numbers
}

// strike interrupts the job, calls check, and then brings everything back. release lets the
// operation of the drive return that is held, if one is.
func (r *rig) strike(how string, release, check func()) {
	r.t.Helper()
	found := r.store
	switch how {
	case "drive gone":
		r.drive.PowerOff()
	case "server stops":
		r.stop()
	case "server killed":
		// What the old server does after this moment is like LTFS, which goes on for a
		// moment when tapeshelf is killed.
		found = storetest.AfterCrash(r.t, r.store)
		release()
		r.stop()
	default:
		r.drive.OnPowerOff(func() { found = storetest.AfterCrash(r.t, r.store) })
		r.drive.PowerOff()
		release()
		r.stop()
		r.cuts++
		r.drive.OnPowerOff(nil)
	}
	r.wait(15 * time.Second)
	if found != r.store {
		r.look(found)
	}
	check()
	r.drive.PowerOn()
	if how != "drive gone" {
		r.start(found)
	}
}
