package rebuilding

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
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

// losesNew waits for the nth operation from now on, and cuts the power after it. That takes the end of the data from
// the tape tp, on which the job writes, and the guard of the rig fails the test if anything writes to it again.
func (r *rig) losesNew(tp *fake.Tape, n int, serve func(held <-chan struct{})) {
	r.t.Helper()
	held, release := r.drive.HoldAfter(n)
	defer release()
	serve(held)
	r.fake.LoseEnd()
	restart := r.crash(func() { r.drive.Spare(r.t, tp) })
	go release()
	restart()
	if !tp.State().NoEnd {
		r.t.Fatalf("the tape was not mounted for writing: %v", r.drive.Operations())
	}
}

// losesInLastUnmount is losesNew for the moment when the library has the tape as complete, and the last unmount, which
// is the nth operation from now on, begins.
func (r *rig) losesInLastUnmount(tp *fake.Tape, n int, number string, serve func(finalize func(*job.Job) bool)) {
	r.t.Helper()
	begins := r.drive.Begins(n)
	serve(func(j *job.Job) bool {
		return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepFinalize && s.State == job.StepRunning })
	})
	<-begins
	complete := r.tapeOf(number)
	r.fake.LoseEnd()
	r.crash(func() { r.drive.Spare(r.t, tp) })()
	if !tp.State().NoEnd || complete.OwnBytes == nil {
		r.t.Fatalf("%s was not in its last unmount, but %v: %+v", number, r.drive.Operations(), complete)
	}
}

// wantLost says that a tape without an end of data does not count.
func (r *rig) wantLost(number string) {
	r.t.Helper()
	if is := r.tapeOf(number); is.NoEndAt == nil || is.InUse() {
		r.t.Errorf("%s is %+v", number, is)
	}
}

// The new tape of a rebuild loses its end, also in the last unmount, when it has taken the place of the old one. The
// job asks for a blank one without a question, and for no tape that it has read.
func TestTheNewTapeLosesItsEnd(t *testing.T) {
	t.Parallel()
	for _, n := range []int{5, 10, 21, 24, 0} { // 0 stands for the last unmount
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.waitsFor(id, "")
				lost := r.blank()
				if n > 0 {
					r.losesNew(lost, n, func(held <-chan struct{}) { r.insert(lost); r.serve(id, held) })
				} else {
					r.insert(lost)
					r.losesInLastUnmount(lost, 25, "T002", func(finalize func(*job.Job) bool) { r.until(id, finalize) })
				}
				j := r.until(id, func(j *job.Job) bool {
					return j.State.Finished() || j.State == job.Stopped || j.State == job.Waiting && j.Wait.Reason != job.ReasonDrive
				})
				if j.State != job.Waiting || j.Wait.Reason != job.ReasonBlankTape {
					t.Fatalf("the job does not ask for a blank tape: %s", r.says(id))
				}
				r.done(id)
				r.wantSays(id, "T002 has no end of data after a power cut, so the job goes on with another tape.", "T003 has taken the place of T001")
				r.wantLost("T002")
				r.wantOn("T003", "b/two", "c/large")
				if r.tapeOf("T003").Condition != library.OK {
					t.Errorf("T003 is %+v", r.tapeOf("T003"))
				}
				r.wantEmpty()
			})
		})
	}
}

// A rebuilt tape loses its end while it gets what it lacked. It counted, so there is no other tape to go on with.
func TestTheTapeLosesItsEndAsItGetsWhatItLacked(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 4, 14} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.done(id)
				same := r.untouched(r.tape("T101"))
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				later := r.adds("Add what T002 lacks")
				r.waitsFor(later, "T002")
				r.allow("T002")
				lost := r.tape("T002")
				r.losesNew(lost, n, func(held <-chan struct{}) { r.insert(lost); r.serve(later, held) })
				r.until(later, func(j *job.Job) bool { return j.State == job.Failed })
				r.wantSays(later, "T002 has no end of data after a power cut. So nothing is written to T002 any more, it does not count, and the job has ended.",
					"The files that it was going to get are still where they came from.")
				if is := r.tapeOf("T002"); is.NoEndAt == nil || is.Condition != library.Damaged {
					t.Errorf("T002 is %+v", is)
				}
				r.wantEmpty()
				same()
			})
		})
	}
}

// The new tape of a move loses its end, also in the last unmount, when the old tapes wait for the user. They are the
// ones that count, and the job makes another new one.
func TestTheTapeOfAMoveLosesItsEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		two bool
		// after this operation, or if that is 0, in the last unmount, which is that operation
		n, last int
	}{{false, 6, 0}, {false, 64, 0}, {false, 0, 70}, {true, 10, 0}, {true, 36, 0}, {true, 0, 44}} {
		t.Run(fmt.Sprintf("two drives %v, %d", tt.two, tt.n+tt.last), func(t *testing.T) {
			withMoves(t, tt.two, func(t *testing.T, m *moving) {
				m.three()
				id := m.start()
				m.serve(id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Reason == job.ReasonBlankTape })
				lost := m.blank()
				if tt.n > 0 {
					m.losesNew(lost, tt.n, func(held <-chan struct{}) { m.insert(lost); m.serve(id, until(held)) })
				} else {
					m.insert(lost)
					m.losesInLastUnmount(lost, tt.last, "T004", func(finalize func(*job.Job) bool) { m.serve(id, finalize) })
				}
				m.done(id)
				m.wantLost("T004")
				m.wantSays(id, "T004 has no end of data after a power cut, so the job goes on with another tape.")
				m.wantMoved(m.last(id), threeOld)
				m.wantOld()
				m.wantEmpty()
			})
		})
	}
}

// A check has learned a file from T002 that only an interrupted session has written, and has closed the tape. T002 is
// full like every rebuilt tape, so that alone does not keep away the job that adds what it lacks. Without the file, the
// job repairs the tape and goes on.
func TestNothingIsAddedToATapeThatACheckHasClosed(t *testing.T) {
	t.Parallel()
	for _, learned := range []bool{true, false} {
		t.Run(fmt.Sprint(learned), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.damaged()
				id, err := r.queue(Request{Tape: "T001"})
				r.must(err)
				r.insert(r.tape("T001"))
				r.done(id)
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				later := r.adds("Add what T002 lacks")
				r.waitsFor(later, "T002")
				r.allow("T002")
				tp := r.tape("T002")
				content := []byte("synced, and never unmounted")
				jobtest.NotUnmounted(t, r.shelf, tp, func(h *jobtest.Hand) {
					if learned {
						h.Put("late", time.Now(), content)
						r.must(h.Volume.Sync())
					}
				})
				if learned {
					one := catalog.Described{
						WrittenContent: catalog.WrittenContent{Size: int64(len(content)), ModTime: time.Now(), SHA256: sha256.Sum256(content)},
						Path:           "late", Unseen: true, Name: "late", WrittenAt: time.Now(), VerifiedAt: time.Now(),
					}
					r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
						tx, err := r.library.In(t.Context(), q)
						if err != nil {
							return err
						}
						known := catalog.In(t.Context(), q)
						all, err := known.Collections()
						if err != nil {
							return err
						}
						return errors.Join(tx.SetUnlisted("T002", true), tx.CloseForGood("T002"), tx.Learned("T002", func() error {
							return known.RecordDescribed(r.tapeOf("T002").Row, all[0].ID, []catalog.Described{one})
						}), tx.SetUnlisted("T002", false), tx.AgreeToAdd("T002"))
					}))
				}
				sum := jobtest.Checksum(t, tp)
				r.insert(tp)
				j := r.until(later, func(j *job.Job) bool { return j.State.Finished() })
				if !learned {
					if j.State != job.Done {
						t.Errorf("the job has ended as %s: %s", j.State, r.says(later))
					}
					return
				}
				r.wantSays(later, "T002 has files that a check has added to the catalog", "nothing more is written to T002")
				if j.State != job.Failed || jobtest.Checksum(t, tp) != sum || !tp.State().Mounted {
					t.Errorf("the job has ended as %s, and the tape is %+v", j.State, tp.State())
				}
				r.insert(r.tape("T101"))
				r.wait(time.Second)
				r.adds("") // it would end in the same way
			})
		})
	}
}
