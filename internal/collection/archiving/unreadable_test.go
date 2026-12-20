package archiving

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// refuse lets every mount fail with err, or those in one mode.
func (r *rig) refuse(err error, modes ...tape.MountMode) {
	r.drive.set(func() {
		r.drive.mountError = func(mode tape.MountMode) error {
			if len(modes) > 0 && modes[0] != mode {
				return nil
			}
			return err
		}
	})
}

func (r *rig) readsAgain() {
	r.drive.set(func() { r.drive.mountError, r.drive.listError = nil, nil })
}

// wantUnreadable waits for the question about T001. Nobody knows yet whether it is the tape.
func (r *rig) wantUnreadable(id int64) {
	r.t.Helper()
	r.until(id, "stopped")
	if p := r.problem(id); p.Kind != problem.TapeUnreadable || p.Tape != "T001" || p.Drive != serial || !strings.HasPrefix(p.Message, "LTFS could not read T001.") {
		r.t.Errorf("the problem is %+v", p)
	}
	r.wantState("T001", false)
}

// wantState compares whether a tape is suspect. It is open in every case, so that it can get files
// again if it was the drive.
func (r *rig) wantState(number string, suspect bool) {
	r.t.Helper()
	known := must(r.library.Tape(r.t.Context(), number))
	if known.Full || known.Suspect != suspect || suspect != (known.State == library.StateCheckDue) {
		r.t.Errorf("%s is %+v", number, known)
	}
}

// LTFS cannot open a tape or list what is on it. The drive can be dirty, so the tape is as good as
// before if it can be read later. Otherwise the job goes on without it, and no job asks for it
// before somebody has checked it.
func TestUnreadableTape(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*rig){
		"it has an error": func(r *rig) { r.refuse(tape.ErrMedia) },
		// The chip says that the right volume is there, and LTFS cannot read it, as after some
		// power cuts. To ask for the same tape again and again would help nobody.
		"no volume":       func(r *rig) { r.refuse(tape.ErrNoVolume) },
		"it has no index": func(r *rig) { r.drive.set(func() { r.drive.listError = tape.ErrMedia }) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, own := r.archived()
				files := fmt.Sprint(must(own.Files()))
				spoil(r)
				id := r.queue(slug)
				r.wantUnreadable(id)
				r.answer(id, problem.Retry)
				r.wait(time.Minute)
				r.wantUnreadable(id)
				if got := fmt.Sprint(must(own.Files())); got != files {
					t.Errorf("the tape had %s and has %s", files, got)
				}

				r.readsAgain() // the drive was cleaned
				r.answer(id, problem.Retry)
				if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T001]" {
					t.Errorf("the job has %v", j.Tapes)
				}
				r.wantState("T001", false)
				r.wantAll(slug)
			})
		})
	}
}

func TestGoesOnWithoutTheTape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		slug, own := r.archived()
		r.refuse(tape.ErrMedia)
		id := r.queue(slug)
		r.wantUnreadable(id)
		r.answer(id, problem.UseBlankTape)
		// The job has ejected the tape itself, so nobody has inserted a wrong one.
		if j := r.follow(id, asksForBlank); j.Wait.WrongNumber != "" || own.State().Drive != "" && !own.State().Ejected {
			t.Errorf("the job waits for %+v", j.Wait)
		}
		r.wantState("T001", true)
		r.readsAgain()
		r.insert(r.blank())
		if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T002]" {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.nothingLeft(slug)

		// Nobody has checked T001, so it gets nothing.
		r.item("g/three")
		r.scan()
		if j := r.until(r.queue(slug), "done"); fmt.Sprint(j.Tapes) != "[T002]" {
			t.Errorf("the second job has %v", j.Tapes)
		}
		// A check has read all of it, so it was the drive, and the tape is filled up first.
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := must(r.library.In(t.Context(), q))
			must(tx.CheckPassed("T001"))
			return nil
		}))
		r.item("g/four")
		r.scan()
		r.insert(own)
		if j := r.until(r.queue(slug), "done"); fmt.Sprint(j.Tapes) != "[T001]" {
			t.Errorf("the third job has %v", j.Tapes)
		}
		r.nothingLeft(slug)
	})
}

// A cancel is no answer, but the next job does not ask for the tape either. One after the other
// would stop at it.
func TestCancelInsteadOfAnAnswer(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		slug, _ := r.archived()
		r.refuse(tape.ErrMedia)
		id := r.queue(slug)
		r.wantUnreadable(id)
		must(r.engine.Resume(t.Context(), id)) // that tries again
		r.wait(time.Minute)
		r.wantUnreadable(id)
		must(r.engine.Cancel(t.Context(), id))
		r.until(id, "cancelled")
		r.wantState("T001", true)
		if j := r.follow(r.queue(slug), asksForBlank); !asksForBlank(j) || fmt.Sprint(j.Tapes) != "[T002]" {
			t.Errorf("the next job is %s with %v", summary(j), j.Tapes)
		}
	})
}

// The tape cannot be read any more in a later step of the job that has written to it. What nobody
// has read back does not count, and is written again.
func TestUnreadableAfterTheWrite(t *testing.T) {
	t.Parallel()
	for _, step := range []string{job.StepVerify, job.StepFinalize} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, _ := r.archived()
				id := r.queue(slug)
				r.until(id, job.StepWrite)
				mode := tape.ReadOnly // verify reads only, and finalize begins with a description
				if step == job.StepFinalize {
					r.until(id, job.StepVerify)
					mode = tape.ReadWrite
				}
				r.refuse(tape.ErrMedia, mode)
				r.wantUnreadable(id)
				if j := r.get(id); current(j).Name != step {
					t.Fatalf("the job has stopped at another step: %s", summary(j))
				}
				left := len(r.waiting(slug))
				if (left == 0) != (step == job.StepFinalize) {
					t.Errorf("%d files wait", left)
				}
				r.answer(id, problem.UseBlankTape)
				if step == job.StepVerify {
					r.follow(id, asksForBlank)
					r.readsAgain()
					r.insert(r.blank())
				}
				r.until(id, "done")
				r.wantState("T001", true)
				r.nothingLeft(slug)
				if unread := must(r.store.Read().ListUnverifiedTapes(t.Context())); len(unread) > 0 {
					t.Errorf("nobody ever reads back what is left on the tapes %v", unread)
				}
			})
		})
	}
}

// Everything was read back, and only the new description cannot be. The job asks once and then
// goes on with the next volume, or ends.
func TestUnreadableBeforeTheLastLook(t *testing.T) {
	t.Parallel()
	for _, again := range []bool{true, false} {
		t.Run(fmt.Sprint("again ", again), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				slug, _ := r.archived()
				id := r.queue(slug)
				r.until(id, job.StepVerify)
				r.drive.set(func() {
					r.drive.mountError = func(mode tape.MountMode) error {
						var c checkpoint
						row := must(r.store.Read().GetJob(context.Background(), id))
						r.must(json.Unmarshal([]byte(*row.Checkpoint), &c))
						if c.Described {
							return tape.ErrMedia
						}
						return nil
					}
				})
				r.wantUnreadable(id)
				if w := r.waiting(slug); len(w) > 0 || !strings.Contains(r.problem(id).Message, "Everything that it has written there was read back.") {
					t.Errorf("%v wait, and the problem is %+v", w, r.problem(id))
				}
				action := problem.UseBlankTape
				if again {
					r.readsAgain()
					action = problem.Retry
				}
				r.answer(id, action)
				r.until(id, "done")
				r.wantState("T001", !again)
				r.wantAll(slug)
			})
		})
	}
}

// The power is cut right after the format, and then LTFS cannot read the new volume. The job does
// not take the next blank tape by itself.
func TestNewVolumeCannotBeRead(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("g/one")
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		var found *store.Store
		r.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store) })
		for len(r.tapes()) == 0 || r.tapes()[0].UUID == "" {
			r.wait(10 * time.Millisecond)
		}
		if j := r.get(id); current(j).Name != job.StepFormat {
			t.Fatalf("too late: %s", summary(j))
		}
		r.drive.PowerOff()
		r.stop()
		r.drive.OnPowerOff(nil)
		r.look(found)
		r.drive.PowerOn()
		r.refuse(tape.ErrNoVolume)
		r.start(found)
		r.wantUnreadable(id)
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.readsAgain()
		r.insert(r.blank())
		if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T002]" {
			t.Errorf("the job has %v", j.Tapes)
		}
		r.wantState("T001", true)
		r.nothingLeft(g)
	})
}

// A chain that cannot be read gets no more snapshots. The next one begins a new chain.
func TestUnreadableChain(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.insert(r.blank())
		r.until(r.queueSnapshot(), "done")
		r.item("docs/two")
		r.refuse(tape.ErrMedia)
		id := r.queueSnapshot()
		r.wantUnreadable(id)
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.readsAgain()
		r.insert(r.blank())
		r.until(id, "done")
		r.wantState("T001", true)
		all := r.snapshots()
		if len(all) != 2 || !all[1].Full || all[1].Volume != 2 {
			t.Errorf("the snapshots are %+v", all)
		}
	})
}

// The same on the second chain. The first one knows nothing of it.
func TestUnreadableSecondChain(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.item("docs/one")
		r.docs(collection.SnapshotChanges{})
		r.keeps(2)
		one, two, three := r.blank(), r.blank(), r.blank()
		r.insert(one)
		first := r.takes()
		r.copies(two)
		r.item("docs/two")
		r.insert(one)
		second := r.takes()

		id := r.queueCopy(2)
		r.until(id, "waiting")
		r.refuse(tape.ErrMedia)
		r.insert(two)
		r.until(id, "stopped")
		if p := r.problem(id); p.Kind != problem.TapeUnreadable || p.Tape != "T101" {
			t.Errorf("the problem is %+v", p)
		}
		r.answer(id, problem.UseBlankTape)
		r.follow(id, asksForBlank)
		r.readsAgain()
		r.insertFor(id, three)
		r.until(id, "done")
		r.wantState("T101", true)
		r.wantState("T001", false)
		r.check(one, first, second)
		r.check(two, first)
		r.check(three, second)
		if on := r.snapshots()[1].Tapes; len(on) != 2 || !on[1].Full || len(r.due()) > 0 {
			t.Errorf("the newest snapshot is on %+v, and %+v is missing", on, r.due())
		}
	})
}
