package copying

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// withTwo is with, for a server with the drives HU1 and HU2. The staging folder has no room, so
// nothing can go through it.
func withTwo(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	withTwoAndSpool(t, jobtest.Everywhere, f)
}

// withTwoAndSpool gives the first one a spool for size bytes, if that is not 0.
func withTwoAndSpool(t *testing.T, size int64, f func(*testing.T, *rig)) {
	t.Helper()
	withSpool(t, size, func(t *testing.T, r *rig) {
		r.free, r.busy = 0, time.Hour
		var err error
		r.other, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: 1000})
		r.must(err)
		r.second = &guard{Drive: jobtest.Watch(r.other), r: r, serial: "HU2"}
		r.stop()
		r.start(r.store)
		f(t, r)
	})
}

// insert2 puts a tape into the second drive.
func (r *rig) insert2(tp *fake.Tape) {
	r.t.Helper()
	r.other.AwaitStart()
	r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
	r.second.inside = tp
	r.must(r.other.Insert(tp))
}

// both brings the tapes that a job asks for, to the drives for which it does, until the job ends
// or until held is closed.
func (r *rig) both(id int64, original *fake.Tape, held <-chan struct{}) *job.Job {
	r.t.Helper()
	bring := func(j *job.Job, reason job.Reason, number, drive string) {
		tp := original
		switch {
		case reason == job.ReasonBlankTape:
			if tp = nil; len(r.copies) > 0 {
				tp = r.copies[len(r.copies)-1]
			}
			if tp == nil || tp.State().Content != tape.ContentBlank {
				tp = r.blank()
			}
		case number != j.Tapes[0]:
			tp = r.copies[len(r.copies)-1]
		}
		if drive == "HU2" {
			if r.inside == tp {
				r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
				r.inside = nil
			}
			if r.second.inside != tp || tp.State().Ejected {
				r.insert2(tp)
			}
			return
		}
		if r.second.inside == tp {
			r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
			r.second.inside = nil
		}
		if r.inside != tp || tp.State().Ejected {
			r.insert(tp)
		}
	}
	for range 4_000 {
		j := r.get(id)
		select {
		case <-held:
			return j
		default:
		}
		switch w := j.Wait; {
		case j.State.Finished():
			return j
		case j.State == job.Stopped:
			_, err := r.engine.Resume(r.t.Context(), id)
			r.must(err)
		case j.State != job.Waiting || w == nil:
		case w.Reason == job.ReasonDecision && w.Otherwise == job.ReasonBlankTape:
			if r.inside.State().Content != tape.ContentBlank {
				r.insert(r.blank())
			}
		case w.Reason == job.ReasonTape || w.Reason == job.ReasonBlankTape:
			bring(j, w.Reason, w.Tape, cmp.Or(w.Drive, j.Drive))
			if w.Also != nil {
				bring(j, w.Also.Reason, w.Also.Tape, w.Also.Drive)
			}
		}
		r.wait(50 * time.Millisecond)
	}
	r.t.Fatalf("the job does not end: %s", r.says(id))
	return nil
}

// wantStraight says that nothing was ever in the staging folder, and that the job has always known
// how far it was: otherwise the last comparison would have found something that is not on the copy.
func (r *rig) wantStraight(id int64) {
	r.t.Helper()
	for _, s := range r.get(id).Steps {
		if s.Name == job.StepRead {
			r.t.Error("the job has read the original into the staging folder")
		}
	}
	if says := r.says(id); strings.Contains(says, "does not have everything") {
		r.t.Errorf("the job was not as far as it thought: %s", says)
	}
	r.wantEmpty()
}

// wantHonest says that everything which the catalog has on a tape is there.
func (r *rig) wantHonest(tp *fake.Tape, number string) {
	r.t.Helper()
	list, err := tp.Files()
	if err != nil { // it was not formatted yet
		if all := r.recordedOn(number); len(all) > 0 {
			r.t.Errorf("the catalog has %d files on the copy, which has none", len(all))
		}
		return
	}
	there := map[tape.Position]int64{}
	empties := 0
	for _, f := range list {
		if f.Size == 0 {
			empties++
		} else {
			there[f.Position] = f.Size
		}
	}
	known, err := r.library.Tape(r.t.Context(), number)
	if err != nil || known.UUID == "" {
		return
	}
	r.must(r.catalog.Recorded(r.t.Context(), known.Row, func(one catalog.Recorded) error {
		size, ok := there[tape.Position{Partition: one.Partition, Block: one.Block}]
		if one.Size == 0 {
			if empties--; empties < 0 {
				r.t.Error("the catalog has an empty file that is not on the copy")
			}
		} else if !ok || size != one.Size {
			r.t.Errorf("the catalog has %+v, which is not on the copy", one)
		}
		return nil
	}))
}

func TestCopyWithTwoDrives(t *testing.T) {
	t.Parallel()
	eitherWay(t, "drive", func(t *testing.T, spool int64) {
		withTwoAndSpool(t, spool, func(t *testing.T, r *rig) {
			tp, number := r.original()
			same := r.untouched(tp)
			blank := r.blank()
			r.insert(blank)
			r.insert2(tp)
			r.second.HoldAfter(-1) // forget what happened before
			id, err := r.queue(Request{Tape: number, Copy: 2})
			r.must(err)
			asked, released := false, false
			var waits *job.Buffer
			r.until(id, func(j *job.Job) bool {
				if j.Buffer != nil {
					waits = j.Buffer
				}
				if !j.Quiet.IsZero() {
					t.Errorf("the copy says that the NAS does not answer, and reads a tape")
				}
				asked = asked || j.State == job.Waiting
				if !j.State.Finished() && slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepRunning }) && j.SecondDrive == "" {
					released = true
				}
				return j.State == job.Done
			})
			if asked {
				t.Errorf("the job has asked for a tape: %s", r.says(id))
			}
			if !released {
				t.Error("the second drive was not free before the end")
			}
			if (waits != nil) != (spool > 0) || waits != nil && (waits.Arrived == 0 || waits.Room == 0) {
				t.Errorf("with a spool of %d, the job says that %+v waits", spool, waits)
			}
			r.wantCopyOf(tp, number, blank, "T101")
			r.wantStraight(id)
			r.wantSays(id, "Started on drive HU1, and HU2 reads for it.", "Everything on T001 is on T101: 7 files", "T101 is copy 2 of Games Vol. 1 now")
			same()
			if tp.State().Ejected {
				t.Error("the original was ejected before the job had ended") // the rule for idle tapes decides
			}
			if known := r.tapeOf(number); known.CheckedAt == nil || known.Suspect {
				t.Error("reading the whole original does not count as a check")
			}
			if got := r.second.Operations(); slices.Contains(got, "write") || slices.Contains(got, "format") {
				t.Errorf("the second drive has done %v", got)
			}
			// In the order of the original, so that it never has to wind the tape.
			a, err := tp.Files()
			r.must(err)
			b, err := blank.Files()
			r.must(err)
			order := func(all []tape.File) (names []string) {
				all = slices.DeleteFunc(slices.Clone(all), func(f tape.File) bool {
					return f.Size == 0 || strings.HasPrefix(f.Path, "_tapeshelf") || f.Path == "d/new" || f.Path == "x/unknown"
				})
				slices.SortFunc(all, func(a, b tape.File) int { return int(a.Position.Block) - int(b.Position.Block) })
				for _, f := range all {
					names = append(names, f.Path)
				}
				return names
			}
			if !slices.Equal(order(a), order(b)) || len(order(a)) != 5 {
				t.Errorf("the original has %v, and the copy %v", order(a), order(b))
			}
		})
	})
}

// The power fails after every operation of each of the two drives.
func TestPowerCutWithTwoDrives(t *testing.T) {
	t.Parallel()
	var ended, adopted atomic.Int32
	const writes, reads = 27, 8
	t.Cleanup(func() {
		if ended.Load() >= writes+reads && adopted.Load() == 0 {
			t.Error("no job has found files on the tape that the catalog did not know")
		}
	})
	for _, with := range everyFew {
		for n := 1; n <= writes+reads; n += with.step {
			t.Run(name(n, with.spool), func(t *testing.T) {
				withTwoAndSpool(t, with.spool, func(t *testing.T, r *rig) {
					tp, number := r.original()
					same := r.untouched(tp)
					r.insert(r.blank())
					r.insert2(tp)
					r.wait(time.Second)
					drive, nth := r.drive, n
					if n > writes {
						drive, nth = r.second, n-writes
					}
					held, release := drive.HoldAfter(nth)
					id, err := r.queue(Request{Tape: number, Copy: 2})
					r.must(err)
					if j := r.both(id, tp, held); j.State.Finished() {
						t.Fatalf("the job has only %d operations: %v", len(drive.Operations()), drive.Operations())
					}
					restart := r.crash(func() { r.wantHonest(r.copies[len(r.copies)-1], "T101") })
					go release()
					restart()
					before := r.recordedOn("T101")
					j := r.both(id, tp, nil)
					if j.State != job.Done {
						t.Fatal(r.says(id))
					}
					r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], j.Tapes[1])
					for i, one := range before {
						if now := r.recordedOn(j.Tapes[1]); j.Tapes[1] == "T101" && (now[i].Block != one.Block || now[i].ID != one.ID) {
							t.Errorf("%+v was written again: %+v", one, now[i])
						}
					}
					r.wantStraight(id)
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

// The power fails right after a sync, so that the copy has files that the catalog does not know. It
// fails once more while the job finds that out.
func TestTwoPowerCuts(t *testing.T) {
	t.Parallel()
	const sync, reads = 11, 8
	for n := 1; n <= reads; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				r.insert(r.blank())
				r.insert2(tp)
				r.wait(time.Second)
				held, release := r.drive.HoldAfter(sync)
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.both(id, tp, held)
				var again <-chan struct{}
				var releaseAgain func()
				restart := r.crash(func() { again, releaseAgain = r.second.HoldAfter(n) })
				if ops := r.drive.Operations(); ops[len(ops)-1] != "sync" || len(r.recorded("T101")) > 0 {
					t.Fatalf("the power fails after %v, and the catalog has %d files", ops, len(r.recorded("T101")))
				}
				go release()
				restart()
				r.both(id, tp, again)
				restart = r.crash(func() { r.wantHonest(r.copies[0], "T101") })
				go releaseAgain()
				restart()
				if j := r.both(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, r.copies[0], "T101")
				r.wantStraight(id)
			})
		})
	}
}

// recordedOn is recorded for a tape that may not be there.
func (r *rig) recordedOn(number string) []catalog.Recorded {
	r.t.Helper()
	if known, err := r.library.Tape(r.t.Context(), number); err != nil || known.UUID == "" {
		return nil
	}
	return r.recorded(number)
}

// One of the drives is gone in the middle of every operation, and is back a moment later.
func TestADriveIsGoneForAMoment(t *testing.T) {
	t.Parallel()
	for _, reads := range []bool{false, true} {
		for n := 1; n <= 10; n++ {
			t.Run(fmt.Sprint(reads, n), func(t *testing.T) {
				withTwo(t, func(t *testing.T, r *rig) {
					tp, number := r.original()
					r.insert(r.blank())
					r.insert2(tp)
					r.wait(time.Second)
					drive, power := r.drive, r.fake
					if reads {
						drive, power = r.second, r.other
					}
					begins := drive.Begins(n)
					id, err := r.queue(Request{Tape: number, Copy: 2})
					r.must(err)
					r.both(id, tp, begins)
					power.PowerOff()
					r.wait(2 * time.Second)
					r.wantHonest(r.copies[0], "T101")
					power.PowerOn()
					if j := r.both(id, tp, nil); j.State != job.Done {
						t.Fatal(r.says(id))
					}
					r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], r.get(id).Tapes[1])
					r.wantStraight(id)
				})
			})
		}
	}
}

// The second drive does not come back. If the staging folder has room, the rest goes through it, and
// what is on the copy stays there.
func TestTheSecondDriveStaysAway(t *testing.T) {
	t.Parallel()
	for _, room := range []int64{0, 1e15} {
		t.Run(fmt.Sprint(room), func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				blank := r.blank()
				r.insert(blank)
				r.insert2(tp)
				r.second.speed = 30_000 // the reading is not ahead of the writing
				r.kind.Tune = func(o *pipeline.Options) { o.Buffer, o.Block = 20_000, 10_000 }
				held, release := r.drive.HoldAfter(7) // some files are on the copy
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.both(id, tp, held)
				r.other.PowerOff()
				release()
				r.free = room
				r.until(id, func(j *job.Job) bool { return j.State == job.Waiting })
				before := r.recorded("T101")
				if len(before) == 0 || len(before) == 6 {
					t.Fatalf("there are %d files on the copy", len(before))
				}
				if w := r.get(id).Wait; w.Reason != job.ReasonDrive || w.Drive != "HU2" {
					t.Errorf("it waits for %+v", w)
				}
				r.wait(10 * time.Minute)
				// Somebody takes the tape out of the dead drive.
				r.must(r.other.PullOut())
				r.second.inside = nil
				r.insert(tp)
				r.wait(10 * time.Minute)
				if room == 0 {
					if j := r.get(id); j.State != job.Waiting || j.HoldsDrive {
						t.Fatal(r.says(id))
					}
					r.other.PowerOn()
					r.must(errors.Join(r.fake.Eject(), r.fake.TakeOut()))
					r.insert(blank)
					r.insert2(tp)
				}
				for range 2_000 {
					j := r.get(id)
					if j.State.Finished() {
						break
					}
					if w := j.Wait; room > 0 && j.State == job.Waiting && w.Tape == "T101" && r.inside != blank {
						r.insert(blank)
					}
					r.wait(50 * time.Millisecond)
				}
				if j := r.get(id); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, blank, "T101")
				for i, one := range before {
					if now := r.recorded("T101")[i]; now.ID != one.ID || now.Block != one.Block {
						t.Errorf("%+v was written again: %+v", one, now)
					}
				}
				if room > 0 {
					r.wantSays(id, "The other drive is not free, so what is left on T001 goes through the staging folder")
				} else {
					r.wantStraight(id)
				}
				r.wantEmpty()
			})
		})
	}
}

// The drive that writes does not come back. The original is in the other one, which can do the rest
// alone.
func TestTheFirstDriveStaysAway(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		blank := r.blank()
		r.insert(blank)
		r.insert2(tp)
		r.second.speed = 30_000
		r.kind.Tune = func(o *pipeline.Options) { o.Buffer, o.Block = 20_000, 10_000 }
		begins := r.drive.Begins(5)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.both(id, tp, begins)
		_, err = r.engine.Pause(t.Context(), id) // so some files are on the copy for sure
		r.must(err)
		r.until(id, func(j *job.Job) bool { return j.State == job.Paused })
		before := r.recorded("T101")
		if len(before) == 0 || len(before) == 6 {
			t.Fatalf("there are %d files on the copy", len(before))
		}
		r.fake.PowerOff()
		r.free = 1e15
		_, err = r.engine.Resume(t.Context(), id)
		r.must(err)
		r.wait(time.Minute)
		if !r.get(id).Holds("HU2") {
			t.Errorf("the other drive was given back at once: %s", r.says(id))
		}
		r.must(r.fake.PullOut())
		r.wait(10 * time.Minute)
		r.until(id, func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Reason == job.ReasonTape })
		if j := r.get(id); j.Wait.Tape != "T101" || j.Drive != "HU2" || !tp.State().Ejected {
			t.Fatal(r.says(id))
		}
		r.insert2(blank)
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.inside, r.second.inside = nil, nil
		r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
		r.wantCopyOf(tp, number, blank, "T101")
		for i, one := range before {
			if now := r.recorded("T101")[i]; now.ID != one.ID || now.Block != one.Block {
				t.Errorf("%+v was written again: %+v", one, now)
			}
		}
		r.wantSays(id, "what is left on T001 goes through the staging folder")
		r.wantEmpty()
	})
}

// Another job has one of the drives when the copy is next.
func TestTheOtherDriveWorks(t *testing.T) {
	t.Parallel()
	for _, room := range []int64{0, 1e15} {
		t.Run(fmt.Sprint(room), func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				r.free = room
				tp, number := r.original()
				busy, err := r.engine.Queue(t.Context(), job.Spec{Kind: "busy", Params: json.RawMessage("0")})
				r.must(err)
				r.wait(time.Second)
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				next, err := r.engine.Queue(t.Context(), job.Spec{Kind: "busy", Params: json.RawMessage("1")})
				r.must(err)
				r.wait(time.Minute)
				if room == 0 {
					// It cannot do without the other drive, and nobody waits for it.
					if j := r.get(id); j.State != job.Queued {
						t.Errorf("it is %s", j.State)
					}
					if j := r.get(next.ID); j.State != job.Running {
						t.Errorf("the next one is %s", j.State)
					}
				} else if j := r.get(id); j.State != job.Waiting || j.Wait.Tape != number || j.Pair != nil {
					t.Error(r.says(id))
				}
				r.wait(2 * time.Hour)
				if room == 0 {
					if j := r.both(id, tp, nil); j.State != job.Done {
						t.Fatal(r.says(id))
					}
					r.wantStraight(id)
				} else {
					other := r.get(id).Drive == "HU2"
					if other { // the rig brings tapes to the first one only
						r.fake, r.other, r.drive, r.second = r.other, r.fake, r.second, r.drive
						r.inside = nil
					}
					if j := r.serve(id, tp, nil); j.State != job.Done {
						t.Fatal(r.says(id))
					}
					r.wantSays(id, "goes through the staging folder")
				}
				r.wantCopyOf(tp, number, r.copies[0], "T101")
				if j := r.get(busy.ID); j.State != job.Done {
					t.Errorf("the other job is %s", j.State)
				}
			})
		})
	}
}

// A file on the original is not what was written, or cannot be read. There is no copy then, but
// everything else is read, and the next job goes on with what is there.
func TestUnreadableOriginalWithTwoDrives(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		spoil func(*fake.Tape) error
		files int
	}{
		{"a file", func(tp *fake.Tape) error { return tp.MakeUnreadable("a/3", 5_000) }, 1},
		{"the first one", func(tp *fake.Tape) error { return tp.Corrupt("a/1", 5_000) }, 1},
		{"a part", func(tp *fake.Tape) error { return tp.Corrupt("c/large.part-0", 50_000) }, 1},
		{"in a pack", func(tp *fake.Tape) error { return tp.Corrupt("b/pack-0001.tar", 10_000) }, 1},
		{"a pack", func(tp *fake.Tape) error { return tp.MakeUnreadable("b/pack-0001.tar", 10_000) }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				blank := r.blank()
				r.insert(blank)
				r.insert2(tp)
				r.must(tt.spoil(tp))
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.until(id, func(j *job.Job) bool { return j.State == job.Failed })
				r.wantSays(id, "was not copied, because", "T101 is not complete and does not count. The next job for this copy goes on with it.")
				r.wantHonest(blank, "T101")
				if known := r.tapeOf(number); !known.Suspect {
					t.Error("the original is not suspect")
				}
				if p := r.problem(problem.TapeCheck, number); p == nil {
					t.Error("there is no problem")
				}
				if made := r.tapeOf("T101"); made.Full {
					t.Error("the copy counts as complete")
				}
				before := r.recorded("T101")
				for _, one := range before {
					if one.Verified {
						t.Errorf("%+v counts", one)
					}
				}

				r.must(tp.ClearFaults())
				r.must(r.library.Change(t.Context(), func(tx *library.Tx) error { _, err := tx.CheckPassed(number); return err }))
				id, err = r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				if j := r.both(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, blank, "T101")
				for i, one := range before {
					if now := r.recorded("T101")[i]; now.ID != one.ID || now.Block != one.Block {
						t.Errorf("%+v was written again: %+v", one, now)
					}
				}
				r.wantStraight(id)
			})
		})
	}
}

// Two files far apart cannot be read. Nothing is written after the first one, but the original is
// read to its end, so that the problem lists both.
func TestEverythingUnreadableIsListedWithTwoDrives(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		blank := r.blank()
		r.insert(blank)
		r.insert2(tp)
		r.must(errors.Join(tp.MakeUnreadable("a/1", 5_000), tp.MakeUnreadable("a/3", 5_000)))
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.until(id, func(j *job.Job) bool { return j.State == job.Failed })
		r.wantSays(id, "because 2 files on it cannot be read", "The page about "+number+" lists them")
		listed, err := r.catalog.Unreadable(t.Context(), r.tapeOf(number).Row, false, paging.Request{Limit: 10})
		r.must(err)
		var paths []string
		for _, u := range listed.Items {
			paths = append(paths, u.Path)
		}
		if want := []string{"a/1", "a/3"}; !slices.Equal(paths, want) {
			t.Errorf("the page about %s lists %v, want %v", number, paths, want)
		}
		if p := r.problem(problem.TapeCheck, number); p == nil {
			t.Error("there is no problem")
		}
		r.wantHonest(blank, "T101")
	})
}

// The new tape is of no use. The original is needed again then, because nothing is in a folder.
func TestBadCopyTapeWithTwoDrives(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(*fake.Tape) error{
		"while it is written":   func(tp *fake.Tape) error { return tp.FailWritesAt(150_000) },
		"when it is read again": func(tp *fake.Tape) error { return tp.Corrupt("a/2", 100) },
	} {
		eitherWay(t, name, func(t *testing.T, spool int64) {
			withTwoAndSpool(t, spool, func(t *testing.T, r *rig) {
				tp, number := r.original()
				bad := r.blank()
				r.insert(bad)
				r.insert2(tp)
				if name == "while it is written" {
					r.must(spoil(bad))
				}
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				spoiled := false
				r.until(id, func(j *job.Job) bool {
					if i := slices.IndexFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepRunning }); i >= 0 && !spoiled && name != "while it is written" {
						spoiled = true
						r.must(spoil(bad))
					}
					return j.State == job.Stopped
				})
				j := r.get(id)
				if j.HoldsDrive {
					t.Error("the job keeps a drive")
				}
				if p := r.problem(problem.VerifyFailed, "T101"); p == nil {
					p = r.problem(problem.WriteError, "T101")
					if p == nil || !strings.Contains(p.Message, "T001 is fine. The job reads it again, and writes everything on the next blank tape.") {
						t.Errorf("the problem is %+v", p)
					}
				}
				if j := r.both(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				if len(r.copies) != 2 {
					t.Fatalf("the job has used %d tapes", len(r.copies))
				}
				r.wantCopyOf(tp, number, r.copies[1], r.get(id).Tapes[1])
				r.wantStraight(id)
			})
		})
	}
}

// Both tapes are asked for at once, each with its drive, and a wrong one is ejected.
func TestAsksForBothTapes(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		wrong, _ := r.original()
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		next, err := r.engine.Queue(t.Context(), job.Spec{Kind: "busy", Params: json.RawMessage("0")})
		r.must(err)
		r.wait(time.Minute)
		j := r.get(id)
		w := j.Wait
		if j.State != job.Waiting || j.HoldsDrive || w.Reason != job.ReasonBlankTape || w.Drive != "HU1" || w.Also == nil || w.Also.Tape != number || w.Also.Drive != "HU2" {
			t.Fatalf("it waits for %+v", w)
		}
		r.wantSays(id, "Insert a blank LTO-5 tape. It becomes T101. Use the drive", "with the serial number HU1 for it. Insert T001 in the drive", "with the serial number HU2.")
		if j := r.get(next.ID); j.State != job.Running {
			t.Errorf("the next job is %s", j.State)
		}
		r.wait(2 * time.Hour)

		r.insert2(wrong)
		r.wait(time.Minute)
		if !wrong.State().Ejected {
			t.Error("the wrong tape is still inside")
		}
		r.wantSays(id, "was not T001. It was ejected, and nothing was written to it.")
		r.insert2(tp)
		r.wait(time.Minute)
		if j := r.get(id); j.State != job.Waiting {
			t.Error(r.says(id))
		}
		r.insert(r.blank())
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantCopyOf(tp, number, r.copies[0], "T101")
		r.wantStraight(id)
	})
}

// The blank tape is there, but a wrong one is in the place of the original. The job touches the blank
// one only when both are right, because somebody may want to use it for something else meanwhile.
func TestAWrongOriginal(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		wrong, _ := r.original()
		r.insert(r.blank())
		r.insert2(wrong)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.waitsFor(id, number)
		if w := r.get(id).Wait; w.Drive != "HU2" || w.Also != nil {
			t.Errorf("it waits for %+v", w)
		}
		if !wrong.State().Ejected {
			t.Error("the wrong tape is still inside")
		}
		if _, err := r.copies[0].Files(); err == nil {
			t.Error("the blank tape was formatted already")
		}
		r.insert2(tp)
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantCopyOf(tp, number, r.copies[0], "T101")
		r.wantStraight(id)
	})
}

// Only the blank tape is missing. Before it comes, somebody takes the original along.
func TestTheOriginalLeavesMeanwhile(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		r.insert2(tp)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		r.wait(time.Minute)
		if w := r.get(id).Wait; w.Reason != job.ReasonBlankTape || w.Drive != "HU1" || w.Also != nil {
			t.Fatalf("it waits for %+v", w)
		}
		r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
		r.insert(r.blank())
		r.waitsFor(id, number)
		if w := r.get(id).Wait; w.Drive != "HU2" || w.Also != nil {
			t.Errorf("then it waits for %+v", w)
		}
		r.insert2(tp)
		r.until(id, func(j *job.Job) bool { return j.State == job.Done })
		r.wantCopyOf(tp, number, r.copies[0], "T101")
	})
}

// The user interrupts the copy at every operation of the drive that writes.
func TestPauseAndCancelWithTwoDrives(t *testing.T) {
	t.Parallel()
	for _, with := range everyFew {
		for n := 3; n <= 26; n += with.step {
			for _, what := range []string{"pause", "cancel"} {
				t.Run(name(fmt.Sprint(what, n), with.spool), func(t *testing.T) {
					withTwoAndSpool(t, with.spool, func(t *testing.T, r *rig) {
						tp, number := r.original()
						same := r.untouched(tp)
						r.insert(r.blank())
						r.insert2(tp)
						r.wait(time.Second)
						begins := r.drive.Begins(n)
						id, err := r.queue(Request{Tape: number, Copy: 2})
						r.must(err)
						r.both(id, tp, begins)
						if what == "cancel" {
							_, err := r.engine.Cancel(t.Context(), id)
							r.must(err)
							r.until(id, func(j *job.Job) bool { return j.State.Finished() })
							if j := r.get(id); j.State == job.Done {
								return // it was too late
							}
							if r.tapeOf("T101").Full {
								return // the copy was complete already
							}
							id, err = r.queue(Request{Tape: number, Copy: 2})
							r.must(err)
						} else {
							if _, err := r.engine.Pause(t.Context(), id); err != nil {
								return // it has ended
							}
							if j := r.until(id, func(j *job.Job) bool { return j.State == job.Paused || j.State.Finished() }); j.State == job.Paused {
								if !j.HoldsDrive {
									t.Error("the job has given back its drives")
								}
								r.wait(time.Hour)
								r.wantHonest(r.copies[0], "T101")
								_, err := r.engine.Resume(t.Context(), id)
								r.must(err)
							}
						}
						if j := r.both(id, tp, nil); j.State != job.Done {
							t.Fatal(r.says(id))
						}
						r.wantCopyOf(tp, number, r.copies[len(r.copies)-1], r.get(id).Tapes[1])
						r.wantStraight(id)
						same()
					})
				})
			}
		}
	}
}

// Without room in the staging folder, one drive makes no copy by itself, and two do.
func TestAutomaticWithTwoDrives(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		r.original()
		all, err := r.kind.NotQueued(t.Context())
		r.must(err)
		if len(all) != 1 || all[0].Reason != collection.NotYet || all[0].Plan.Pair == nil || !all[0].Plan.HasRoom {
			t.Errorf("the missing copies are %+v", all)
		}
		r.drives.Set(r.drive)
		all, err = r.kind.NotQueued(t.Context())
		r.must(err)
		if len(all) != 1 || all[0].Reason != NotStaged || all[0].Plan.Pair != nil {
			t.Errorf("with one drive, they are %+v", all)
		}
	})
}

// The drive that reads is slower than the one that writes, so the files go through the buffer on the
// disk, as those of a slow folder do.
func TestSlowSecondDrive(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		used := false
		r.second.speed = 30_000
		r.kind.Tune = func(o *pipeline.Options) {
			o.Buffer, o.Block, o.StageBelow = 100_000, 10_000, 1_000_000
			before := o.Progress
			o.Progress = func(p pipeline.Progress) {
				used = used || p.Phase == pipeline.Staging
				if before != nil {
					before(p)
				}
			}
		}
		tp, number := r.original()
		r.insert(r.blank())
		r.insert2(tp)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.both(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		if !used {
			t.Error("the buffer on the disk was not used")
		}
		r.wantCopyOf(tp, number, r.copies[0], "T101")
		r.wantStraight(id)
		if left, err := os.ReadDir(filepath.Join(r.staging)); err != nil || len(left) > 0 {
			t.Errorf("the folder has %v; %v", left, err)
		}
	})
}

// There is no source folder to advise about when the other drive feeds the tape,
// including when a slow drive makes the pipeline use its staging buffer.
func TestTwoDriveCopyKeepsNoBufferRecords(t *testing.T) {
	t.Parallel()
	for _, slow := range []bool{false, true} {
		t.Run(fmt.Sprintf("slow reader %t", slow), func(t *testing.T) {
			withTwoAndSpool(t, 0, func(t *testing.T, r *rig) {
				used := false
				if slow {
					r.second.speed = 30_000
					r.kind.Tune = func(o *pipeline.Options) {
						o.Buffer, o.Block, o.StageBelow = 100_000, 10_000, 1_000_000
						before := o.Progress
						o.Progress = func(p pipeline.Progress) {
							used = used || p.Phase == pipeline.Staging
							if before != nil {
								before(p)
							}
						}
					}
				}
				tp, number := r.original()
				blank := r.blank()
				r.insert(blank)
				r.insert2(tp)
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				if j := r.both(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				if slow && !used {
					t.Error("the slow reader never used the buffer")
				}
				r.wantStraight(id)
				records, err := r.flows.OfJob(t.Context(), id)
				r.must(err)
				if len(records) != 0 {
					t.Errorf("a copy without a source folder stored buffer advice records: %+v", records)
				}
				r.wantCopyOf(tp, number, blank, "T101")
			})
		})
	}
}
