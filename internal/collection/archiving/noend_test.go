package archiving

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// This file is about a power cut that takes the end of the data from the tape of the job. The guard of the rig
// fails the test if the job mounts that tape for writing or formats it afterwards.

// silent runs f in a bubble with a drive that cannot say whether a tape has its end of data.
func silent(t *testing.T, speed float64, f func(*testing.T, *rig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		inBubbleWith(t, fake.DriveOptions{Speed: speed, EndUnknown: true}, jobtest.Everywhere, f)
	})
}

// The ways in which the power can go.
const (
	everything = "everything"     // the computer and the drive
	driveAlone = "the drive only" // the computer goes on
)

// loseEnd cuts the power at this moment, and everything is on again afterwards. If the tape was mounted for
// writing, it has no end of data then, which is the result.
func (r *rig) loseEnd(tp *fake.Tape, how string, release func()) (lost bool) {
	r.t.Helper()
	r.drive.set(func() {
		if lost = r.drive.writing; lost {
			r.drive.lost = tp
		}
		r.drive.writing = false
	})
	if lost {
		r.drive.LoseEnd()
	}
	if how == driveAlone {
		r.drive.PowerOff()
		release()
		r.seen()
		r.wait(time.Minute)
		r.drive.PowerOn()
		return lost
	}
	var found *store.Store
	r.drive.OnPowerOff(func() { found = storetest.AfterCrash(r.t, r.store) })
	r.drive.PowerOff()
	release()
	r.stop()
	r.cuts++
	r.drive.OnPowerOff(nil)
	r.look(found)
	r.seen()
	r.drive.PowerOn()
	r.start(found)
	return lost
}

// seen calls atCut, if a test has set it.
func (r *rig) seen() {
	if r.atCut != nil {
		r.atCut()
	}
}

// goesOn follows a job that has left a tape until it asks for a blank one, without a question, and gives it that.
// Then it has to end. It returns what the job said when it asked.
func (r *rig) goesOn(id int64) (asked *job.Job) {
	r.t.Helper()
	next := func(j *job.Job) bool {
		return j.State.Finished() || j.State == job.Stopped || j.State == job.Waiting && j.Wait.Reason != job.ReasonDrive
	}
	asked = r.follow(id, next)
	if asked.State != job.Waiting || asked.Wait.Reason != job.ReasonBlankTape {
		r.t.Fatalf("the job does not ask for a blank tape: %s\n%s", summary(asked), r.lines(id))
	}
	r.insertFor(id, r.blank())
	if j := r.follow(id, next); j.State != job.Done {
		r.t.Fatalf("the job does not go on: %s\n%s", summary(j), r.lines(id))
	}
	return asked
}

// left fails the test unless the library and the job say that the tape was left.
func (r *rig) left(id int64, number string, is library.Condition) {
	r.t.Helper()
	known := must(r.library.Tape(r.t.Context(), number))
	if known.NoEndAt == nil || known.Condition != is {
		r.t.Errorf("%s is %s, and has lost its end at %v; want %s", number, known.Condition, known.NoEndAt, is)
	}
	if log := r.lines(id); !strings.Contains(log, number+" has no end of data after a power cut, so nothing can be written to it any more. The job goes on with a blank tape.") {
		r.t.Errorf("the log does not say why the job has left %s:\n%s", number, log)
	}
	for _, one := range r.entries(known.Row) {
		if one.Location.VerifiedAt == nil || one.Location.Readable {
			r.t.Errorf("the catalog has %s on %s, with %+v", one.File.Path, number, one.Location)
		}
	}
}

// atOperation is a moment in a job.
type atOperation struct {
	n     int
	after bool // between the end of the operation and what the job stores then
	how   string
}

func (a atOperation) String() string {
	when := "in"
	if a.after {
		when = "after"
	}
	return fmt.Sprintf("%s, %s operation %d", a.how, when, a.n)
}

// cutAt begins a job and cuts the power at a moment. lost is false if the tape has kept its end.
func (r *rig) cutAt(a atOperation, tp *fake.Tape, queue func() int64) (id int64, lost bool) {
	r.t.Helper()
	var moment <-chan struct{}
	release := func() {}
	if a.after {
		moment, release = r.watch.HoldAfter(a.n)
		defer func() { release() }()
	} else {
		moment = r.watch.Begins(a.n)
	}
	id = queue()
	select {
	case <-moment:
	case <-time.After(time.Hour):
		r.t.Fatalf("the drive does only %v: %s", r.watch.Operations(), summary(r.get(id)))
	}
	if !a.after {
		r.wait(time.Millisecond)
	}
	return id, r.loseEnd(tp, a.how, release)
}

// whileWriting runs a job to its end, and returns the numbers of the operations that find the tape mounted
// for writing when they begin, and when they have ended.
func (r *rig) whileWriting(queue func() int64) (in, after []int) {
	r.t.Helper()
	r.watch.Begins(0) // counts from here
	var mounts []int
	r.drive.set(func() { r.drive.mounted = func() { mounts = append(mounts, len(r.watch.Operations())) } })
	if id := queue(); !r.follow(id, func(j *job.Job) bool { return j.State.Finished() }).State.Finished() {
		r.t.Fatalf("the job is %s\n%s", summary(r.get(id)), r.lines(id))
	}
	all := r.watch.Operations()
	for _, n := range mounts {
		for all[n-1] != "unmount" {
			after = append(after, n)
			n++
			in = append(in, n)
		}
	}
	return in, after
}

// course is a job that cutEverywhere disturbs.
type course struct {
	tp    *fake.Tape // the one that the job writes
	queue func() int64
	// wants looks at the job in the end. asked is what it said when it asked for a blank tape.
	wants func(id int64, asked *job.Job)
}

// cutEverywhere cuts the power at each step-th moment of a job, which begin prepares anew for each of them. Only a
// tape that is mounted for writing can lose its end, so the other moments are left out, about half of them.
// TestInterruptedAtEveryMoment has those.
func cutEverywhere(t *testing.T, step int, begin func(r *rig) course) {
	var in, after []int
	with(t, 200, func(_ *testing.T, r *rig) {
		in, after = r.whileWriting(begin(r).queue)
	})
	if len(in) < 10 || len(after) < 10 {
		t.Fatalf("the tape is mounted for writing in the operations %v, and after %v", in, after)
	}
	for i, a := range []atOperation{{how: everything}, {how: everything, after: true}, {how: driveAlone}, {how: driveAlone, after: true}} {
		t.Run(strings.TrimSuffix(a.String(), " operation 0"), func(t *testing.T) {
			t.Parallel()
			moments := in
			if a.after {
				moments = after
			}
			for _, a.n = range moments {
				if a.n%step != (1+i)%step {
					continue
				}
				with(t, 200, func(t *testing.T, r *rig) {
					c := begin(r)
					id, lost := r.cutAt(a, c.tp, c.queue)
					if !lost {
						t.Fatalf("the tape was not mounted for writing: %v", r.watch.Operations())
					}
					before := r.print(c.tp)
					c.wants(id, r.goesOn(id))
					if r.print(c.tp) != before {
						t.Error("the job has changed the tape")
					}
				})
				if t.Failed() {
					t.Fatalf("after a cut: %s", a)
				}
			}
		})
	}
}

// Whenever the tape loses its end, the job leaves it without a question, and a new tape has everything.
func TestANewTapeLosesItsEnd(t *testing.T) { newTapeLosesItsEnd(t, 6) }

func newTapeLosesItsEnd(t *testing.T, step int) {
	t.Parallel()
	cutEverywhere(t, step, func(r *rig) course {
		r.item("g/one")
		r.item("g/two")
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		return course{tp, func() int64 { return r.queue(g) }, func(id int64, _ *job.Job) {
			// The library has no T001 if it did not know the volume yet.
			if first := r.tapes()[0]; first.ID == "T001" {
				// It is damaged if the cut came after everything was read back.
				is := library.Retired
				if len(r.entries(first.Row)) > 0 {
					is = library.Damaged
				}
				r.left(id, "T001", is)
			}
			r.nothingLeft(g)
			r.described(g)
			if j := r.get(id); fmt.Sprint(j.Tapes) != "[T002]" {
				r.t.Errorf("the job has the tapes %v", j.Tapes)
			}
		}}
	})
}

// Everything on the new tape was read back, and counts, when the power goes in the last step. Its files wait again
// then, and the same job writes them.
func TestTheLastStepLosesTheEnd(t *testing.T) {
	t.Parallel()
	all := strings.Fields(operations)
	last := len(all) - 1
	for ; all[last] != "sync"; last-- {
	}
	for name, a := range map[string]atOperation{
		"in the sync":             {last + 1, false, everything},
		"in the unmount":          {last + 2, false, everything},
		"in the unmount, a drive": {last + 2, false, driveAlone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, 200, func(t *testing.T, r *rig) {
				r.item("g/one")
				r.item("g/two")
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.insert(tp)
				r.atCut = func() {
					var c checkpoint
					row := must(r.store.Read().GetJob(t.Context(), 1))
					r.must(json.Unmarshal([]byte(*row.Checkpoint), &c))
					if described := a.n == last+2; c.Described != described {
						t.Errorf("the tape is described: %t, want %t", !described, described)
					}
					if len(r.waiting(g)) > 0 {
						t.Errorf("%v wait before the job knows it", r.waiting(g))
					}
				}
				id, lost := r.cutAt(a, tp, func() int64 { return r.queue(g) })
				if !lost {
					t.Fatal("the tape was not mounted for writing")
				}
				r.goesOn(id)
				r.left(id, "T001", library.Damaged)
				if j := r.get(id); fmt.Sprint(j.Tapes) != "[T002]" || j.TapeCount != 1 {
					t.Errorf("the job has the tapes %v of %d", j.Tapes, j.TapeCount)
				}
				r.nothingLeft(g)
				r.described(g)
			})
		})
	}
}

// A tape that had counted files is damaged. What the NAS has of them is on the new tape at the end, although it is
// not enough for one, and the log names the rest.
func TestAnOpenTapeLosesItsEnd(t *testing.T) { openTapeLosesItsEnd(t, 5) }

func openTapeLosesItsEnd(t *testing.T, step int) {
	t.Parallel()
	cutEverywhere(t, step, func(r *rig) course {
		r.item("g/old")
		r.item("g/gone")
		g := r.collect("g")
		r.scan()
		tp := r.blank()
		r.insert(tp)
		r.finish(r.queue(g))
		r.must(os.RemoveAll(r.path("g/gone")))
		r.agrees("T001")
		r.item("g/new")
		r.scan()
		r.setThreshold(g, 1_500_000)
		queue := func() int64 { return must(r.engine.Queue(r.t.Context(), Spec(g, true))).ID }
		return course{tp, queue, func(id int64, asked *job.Job) {
			r.left(id, "T001", library.Damaged)
			if log := r.lines(id); !strings.Contains(log, "“g/gone/large” is only on T001 now.") || strings.Contains(log, "“g/old/large”") || strings.Contains(log, "“g/new/large”") {
				r.t.Errorf("the log does not name what only T001 has:\n%s", log)
			}
			if d := current(asked).Detail; !strings.HasPrefix(d, "T001 has no end of data after a power cut") || !strings.HasSuffix(d, "Insert a blank LTO-5 tape. It becomes T002.") {
				r.t.Errorf("the step says %q", d)
			}
			if w := asked.Wait; w.OutNumber != "T001" || !w.OutNoEnd || w.WrongTape != "" {
				r.t.Errorf("the job waits for %+v", w)
			}
			r.nothingLeft(g)
			r.described(g)
		}}
	})
}

// What had counted on the tape takes more than one of the new tapes, which are smaller. The rest is not enough for
// another one, but it had counted, so the same job writes it. What never did has to reach the threshold.
func TestWhatHadCountedNeedsNoThreshold(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		counted int  // files on the tape
		twice   bool // the next tape loses its end too
		tapes   string
		waits   string
	}{{3, false, "[T002 T003]", "[]"}, {3, true, "[T003 T004]", "[]"}, {2, false, "[T002]", "[g/new/a]"}} {
		t.Run(fmt.Sprintf("%d files had counted, twice %t", tt.counted, tt.twice), func(t *testing.T) {
			t.Parallel()
			with(t, 200, func(t *testing.T, r *rig) {
				r.known()
				for i := range tt.counted {
					r.put(fmt.Sprintf("g/%d/a", i), 500_000)
				}
				g := r.collect("g")
				r.scan()
				tp := r.blank()
				r.insert(tp)
				r.finish(r.queue(g))
				r.put("g/new/a", 200_000)
				r.scan()
				id := r.queue(g)
				r.until(id, job.StepWrite)
				r.wait(5 * time.Second)
				r.setThreshold(g, 1_100_000)
				r.capacity = 1_300_000
				if !r.loseEnd(tp, everything, func() {}) {
					t.Fatalf("the tape was not mounted: %s", summary(r.get(id)))
				}
				next := func(j *job.Job) bool { return j.State.Finished() || j.State == job.Stopped || asksForBlank(j) }
				j := r.follow(id, next)
				for ; asksForBlank(j); j = r.follow(id, next) {
					small, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: r.capacity})
					r.must(err)
					r.insertFor(id, small)
					if tt.twice {
						tt.twice = false
						r.until(id, job.StepWrite)
						r.wait(5 * time.Second)
						if !r.loseEnd(small, everything, func() {}) {
							t.Fatalf("the second tape was not mounted: %s", summary(r.get(id)))
						}
					}
				}
				if j.State != job.Done || fmt.Sprint(j.Tapes) != tt.tapes || fmt.Sprint(r.waiting(g)) != tt.waits {
					t.Errorf("the job is %s, with the tapes %v, and %v wait\n%s", summary(j), j.Tapes, r.waiting(g), r.lines(id))
				}
			})
		})
	}
}

// The drive loses its power alone, or with the computer, and it cannot say what became of the tape.
func TestTheDriveCannotSayIt(t *testing.T) {
	t.Parallel()
	const unsure = "The power was gone while T001 was mounted for writing. The drive cannot tell whether the tape still has its end of data, and tapeshelf does not risk the tape."
	begin := func(r *rig) (g string, tp *fake.Tape, id int64) {
		g, tp = r.archived()
		r.put("g/three/large", 600_000)
		r.scan()
		id = r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(20 * time.Second)
		return g, tp, id
	}
	for _, marked := range []bool{false, true} {
		t.Run(fmt.Sprint("a power cut, and the end is there: ", marked), func(t *testing.T) {
			t.Parallel()
			silent(t, 10, func(t *testing.T, r *rig) {
				g, tp, id := begin(r)
				r.drive.set(func() { r.drive.lost = tp })
				if marked {
					r.start(r.cutPower())
				} else if !r.loseEnd(tp, everything, func() {}) {
					t.Fatal("the tape was not mounted")
				}
				r.goesOn(id)
				if known := must(r.library.Tape(t.Context(), "T001")); known.NoEndAt == nil || known.Condition != library.Damaged {
					t.Errorf("T001 is %s, %v", known.Condition, known.NoEndAt)
				}
				// Without the end, LTFS says so when it only looks.
				says := "T001 has no end of data after a power cut"
				if marked {
					says = unsure
				}
				if log := r.lines(id); !strings.Contains(log, says) {
					t.Errorf("the log is\n%s", log)
				}
				r.nothingLeft(g)
			})
		})
	}
	t.Run("only the drive", func(t *testing.T) {
		t.Parallel()
		silent(t, 10, func(t *testing.T, r *rig) {
			g, tp, id := begin(r)
			before := ""
			if !r.loseEnd(tp, driveAlone, func() {}) {
				t.Fatal("the tape was not mounted")
			}
			r.drive.set(func() { r.drive.lost = nil }) // nobody knows it before the job tries
			before = r.print(tp)
			r.goesOn(id)
			r.left(id, "T001", library.Damaged)
			r.nothingLeft(g)
			if r.print(tp) != before {
				t.Error("the job has changed the tape")
			}
		})
	})
	t.Run("without a cut in the record", func(t *testing.T) {
		t.Parallel()
		silent(t, 10, func(t *testing.T, r *rig) {
			g, _, id := begin(r)
			r.strike("server killed", func() {}, func() {})
			if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T001]" {
				t.Errorf("the job has the tapes %v\n%s", j.Tapes, r.lines(id))
			}
			r.wantAll(g)
		})
	})
	t.Run("the tape was unmounted before the cut", func(t *testing.T) {
		t.Parallel()
		silent(t, 10, func(t *testing.T, r *rig) {
			g, _, id := begin(r)
			r.stop() // as the system does when it shuts down
			r.cuts++
			r.start(r.store)
			if j := r.until(id, "done"); fmt.Sprint(j.Tapes) != "[T001]" {
				t.Errorf("the job has the tapes %v\n%s", j.Tapes, r.lines(id))
			}
			r.wantAll(g)
		})
	})
}

// If the tape is not in the drive after the power cut, the job asks as always, and finds it out when the tape is
// there. The drive need not be able to say it.
func TestTheTapeIsOutsideAfterThePowerCut(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]func(*testing.T, float64, func(*testing.T, *rig)){"missing": with, "unknown": silent} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in(t, 10, func(t *testing.T, r *rig) {
				g, tp := r.archived()
				r.put("g/three/large", 600_000)
				r.scan()
				id := r.queue(g)
				r.until(id, job.StepWrite)
				r.wait(20 * time.Second)
				r.drive.set(func() { r.drive.lost = tp })
				r.drive.LoseEnd()
				found := r.cutPower()
				r.drive.AwaitStart()
				r.must(r.drive.Drive.Eject())
				r.must(r.drive.TakeOut())
				r.start(found)
				r.until(id, "stopped")
				if p := r.problem(id); p.Kind != problem.PowerCut {
					t.Fatalf("the problem is %+v", p)
				}
				r.answer(id, problem.Continue)
				if j := r.until(id, "waiting"); j.Wait.Tape != "T001" {
					t.Fatalf("the job waits for %+v", j.Wait)
				}
				r.insert(tp)
				r.follow(id, func(j *job.Job) bool { return j.State.Finished() || asksForBlank(j) })
				r.goesOn(id)
				if known := must(r.library.Tape(t.Context(), "T001")); known.NoEndAt == nil {
					t.Error("the library does not know it")
				}
				r.nothingLeft(g)
			})
		})
	}
}

// The cut has taken every index too. The job still knows its tape by the label, and leaves it.
func TestOnlyTheLabelIsLeft(t *testing.T) {
	t.Parallel()
	with(t, 10, func(t *testing.T, r *rig) {
		g, tp := r.archived()
		r.put("g/three/large", 600_000)
		r.scan()
		id := r.queue(g)
		r.until(id, job.StepWrite)
		r.wait(20 * time.Second)
		r.drive.set(func() { r.drive.lost = tp })
		r.drive.LoseEnd()
		found := r.cutPower()
		r.must(tp.LoseIndex())
		r.start(found)
		r.goesOn(id)
		r.left(id, "T001", library.Damaged)
		r.nothingLeft(g)
	})
}

// A snapshot goes as a full copy on a new tape, whenever its tape loses its end: in the first chain, also if the job
// was done with the tape, and in that of copy 2.
func TestTheTapeOfAChainLosesItsEnd(t *testing.T) { chainLosesItsEnd(t, 6) }

func chainLosesItsEnd(t *testing.T, step int) {
	t.Parallel()
	for _, copy := range []int{1, 2} {
		t.Run(fmt.Sprint("copy ", copy), func(t *testing.T) {
			t.Parallel()
			cutEverywhere(t, step, func(r *rig) course {
				r.item("docs/one")
				r.docs(collection.SnapshotChanges{})
				first, second := r.blank(), r.blank()
				bad, tp := "T001", first
				r.insert(first)
				r.takes()
				if copy == 2 {
					r.keeps(2)
					r.copies(second)
					bad, tp = "T101", second
					r.insert(first)
				}
				r.put("docs/new", 40_000)
				want := r.onNAS()
				queue := r.queueSnapshot
				if copy == 2 {
					r.takes()
					r.insert(tp)
					queue = func() int64 { return r.queueCopy(2) }
				}
				return course{tp, queue, func(id int64, _ *job.Job) {
					r.left(id, bad, library.Damaged)
					known := r.tapes()
					i := slices.IndexFunc(known, func(t library.Tape) bool { return t.Copy == copy && t.Condition == library.OK })
					if i < 0 {
						r.t.Fatalf("there is no new tape for copy %d: %+v", copy, known)
					}
					all := r.snapshots()
					on := all[len(all)-1].Tapes
					at := slices.IndexFunc(on, func(s catalog.SnapshotTape) bool { return s.Tape == known[i].Row })
					if at < 0 || !on[at].Full {
						r.t.Errorf("the last snapshot is on %+v, want a full copy on %s", on, known[i].ID)
					}
					r.check(r.shelf.Tapes()[len(r.shelf.Tapes())-1], want)
				}}
			})
		})
	}
}
