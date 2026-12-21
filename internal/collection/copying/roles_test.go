package copying

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// This file is about a copy that has chosen its drive, and then that one may only read.

// setRole changes the role of a drive as the application does.
func (r *rig) setRole(serial string, role drives.Role) {
	r.t.Helper()
	r.must(r.engine.ChangeRoles(r.t.Context(), func(context.Context, *gen.Queries) (func(), error) {
		r.drives.SetRole(serial, role)
		return nil, nil
	}))
	r.wait(time.Second)
}

func (r *rig) busyWith(drive string) {
	r.t.Helper()
	j, err := r.engine.Queue(r.t.Context(), job.Spec{Kind: "busy", Params: json.RawMessage("0")})
	r.must(err)
	r.wait(time.Second)
	if j := r.get(j.ID); j.State != job.Running || j.Drive != drive {
		r.t.Fatalf("the other job is %s in %q", j.State, j.Drive)
	}
}

func TestTheDriveOfACopyMayOnlyRead(t *testing.T) {
	t.Parallel()
	t.Run("in the queue", func(t *testing.T) {
		withTwo(t, func(t *testing.T, r *rig) {
			r.free = 1e15
			tp, number := r.original()
			r.drives.SetRole("HU2", drives.RoleFinishVolumes) // it makes the copies
			r.drives.SetRole("HU1", drives.RoleReadOnly)
			r.busyWith("HU1")
			r.drives.SetRole("HU1", drives.RoleAll)
			r.busyWith("HU2")
			id, err := r.queue(Request{Tape: number, Copy: 2})
			r.must(err)
			r.wait(time.Second)
			if j := r.get(id); j.State != job.Queued || j.Pair == nil || j.Pair.AloneIn != "HU2" {
				t.Fatalf("the copy is %s, for %+v", j.State, j.Pair)
			}
			r.setRole("HU2", drives.RoleReadOnly)
			if j := r.get(id); !slices.Equal(j.Drives, []string{"HU1", "HU2"}) || j.Pair.AloneIn == "HU2" {
				t.Errorf("the drives %v can do it, alone in %q", j.Drives, j.Pair.AloneIn)
			}
			r.wait(2 * time.Hour)
			if j := r.both(id, tp, nil); j.State != job.Done {
				t.Fatal(r.says(id))
			}
			r.wantCopyOf(tp, number, r.copies[0], "T101")
		})
	})
	// The other drive had no time, so the job goes through the staging folder, in one drive.
	for _, at := range []string{"it waits for the original", "it was skipped", "it has read the original", "it is paused", "it is at work", "it has begun to write"} {
		t.Run(at, func(t *testing.T) {
			withTwo(t, func(t *testing.T, r *rig) {
				r.free, r.busy = 1e15, time.Minute
				tp, number := r.original()
				r.drives.SetRole("HU2", drives.RoleFinishVolumes)
				r.drives.SetRole("HU1", drives.RoleReadOnly)
				r.busyWith("HU1")
				r.drives.SetRole("HU1", drives.RoleAll)
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				r.waitsFor(id, number)
				if j := r.get(id); j.Drive != "HU2" || j.OnlyDrive != "HU2" {
					t.Fatalf("it is in %s, for %q only", j.Drive, j.OnlyDrive)
				}
				r.wait(2 * time.Minute) // the other drive is free
				release := func() {}
				switch at {
				case "it was skipped":
					_, err := r.engine.Skip(t.Context(), id)
					r.must(err)
				case "it has read the original":
					r.insert2(tp)
					r.waitsFor(id, "")
				case "it is paused":
					r.insert2(tp)
					r.waitsFor(id, "")
					_, err := r.engine.Pause(t.Context(), id)
					r.must(err)
				case "it is at work":
					var held <-chan struct{}
					held, release = r.second.HoldAfter(5)
					r.insert2(tp)
					<-held
				case "it has begun to write":
					r.insert2(tp)
					r.waitsFor(id, "")
					r.insert2(r.blank())
					r.until(id, func(j *job.Job) bool { return j.Steps[2].State == job.StepRunning })
				}
				r.setRole("HU2", drives.RoleReadOnly)
				switch at {
				case "it is at work":
					release()
				case "it is paused":
					if j := r.get(id); j.State != job.Paused || j.HoldsDrive {
						t.Errorf("it is %s and keeps the drive: %v", j.State, j.HoldsDrive)
					}
					_, err := r.engine.Resume(t.Context(), id)
					r.must(err)
				}
				if at != "it has begun to write" {
					// Every role allows that the original is read, and then HU1 writes.
					j := r.until(id, func(j *job.Job) bool { return j.State == job.Waiting })
					if reads := at == "it waits for the original" || at == "it was skipped"; !slices.Contains(j.Drives, "HU1") || j.Wait.Tape == number != reads || !reads && j.Drive != "HU1" {
						t.Fatalf("%v can run it: %s", j.Drives, r.says(id))
					}
				}
				if j := r.both(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				if j := r.get(id); (j.Drive == "HU2") != (at == "it has begun to write") || !slices.Equal(j.Tapes, []string{number, "T101"}) || len(r.copies) != 1 {
					t.Errorf("it has ended in %s with %v", j.Drive, j.Tapes)
				}
				r.must(errors.Join(r.other.Eject(), r.other.TakeOut()))
				r.wantCopyOf(tp, number, r.copies[0], "T101")
			})
		})
	}
}

// Nobody can make the copy until the role changes back, so nothing is read for it meanwhile.
func TestNoDriveMayMakeTheCopy(t *testing.T) {
	t.Parallel()
	for _, read := range []bool{false, true} {
		name := "at the beginning"
		if read {
			name = "with the original in the staging folder"
		}
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.original()
				r.insert(tp)
				if !read {
					r.busy = time.Minute
					r.busyWith("HU1")
				}
				id, err := r.queue(Request{Tape: number, Copy: 2})
				r.must(err)
				if read {
					r.waitsFor(id, "")
				}
				r.setRole("HU1", drives.RoleReadOnly)
				r.wait(time.Hour)
				if j := r.get(id); j.State != job.Queued || len(j.Drives) != 0 || !read && j.StartedAt != nil {
					t.Errorf("it can run in %v: %s", j.Drives, r.says(id))
				}
				if j := r.get(id); !strings.Contains(j.Blocked, "may write the new tape") {
					t.Errorf("it says %q", j.Blocked)
				}
				r.setRole("HU1", drives.RoleFinishVolumes)
				if j := r.get(id); j.Blocked != "" {
					t.Errorf("it still says %q", j.Blocked)
				}
				if j := r.serve(id, tp, nil); j.State != job.Done {
					t.Fatal(r.says(id))
				}
				r.wantCopyOf(tp, number, r.copies[0], "T101")
			})
		})
	}
}

// What is in a drive at the moment says nothing about what it can do: here it is the original itself,
// which the only drive can read and not write.
func TestTheTapeInsideDoesNotMatter(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		r.stop()
		r.sees = true
		r.start(r.store)
		r.another(7)
		r.insert(tp)
		r.wait(time.Minute)
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		r.wantCopyOf(tp, number, r.copies[0], "T101")
	})
}

// The same if one drive reads the original and another one writes: the new one has a tape inside that
// it cannot use at all.
func TestTheTapeInsideTheNewDriveDoesNotMatter(t *testing.T) {
	withTwo(t, func(t *testing.T, r *rig) {
		r.free = 1e15
		tp, number := r.original()
		r.another(8)
		r.drives.Set(r.drive, r.second)
		r.drives.SetRole("HU2", drives.RoleReadOnly)
		r.insert(tp)
		r.wait(time.Minute)
		p, err := r.kind.Plan(t.Context(), Request{Tape: number, Copy: 2})
		r.must(err)
		if r.kind.drive(p); p.NoDrive { // also without both at the same time
			t.Errorf("no drive can make the copy: %+v", p)
		}
	})
}

// A copy is added while there is one drive, for later, and then a second one gets jobs that could read
// the original for it. Both are free when the copy begins, and still it goes through the staging
// folder: it was planned so. docs/product.md, "A copy with two drives", has the rule.
func TestACopyFromBeforeTheSecondDrive(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.sees = true
		r.stop()
		r.start(r.store)
		tp, number := r.original()
		spec, later := Request{Tape: number, Copy: 2}.Spec(), time.Now().Add(2*time.Hour)
		spec.ScheduledAt = &later
		added, err := r.engine.Queue(t.Context(), spec)
		r.must(err)
		id := added.ID

		// The new drive may only read, so the copy could use it only together with the other one.
		r.other, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: 1000})
		r.must(err)
		r.second = &guard{Drive: jobtest.Watch(r.other), r: r, serial: "HU2"}
		r.must(r.engine.ChangeRoles(t.Context(), func(context.Context, *gen.Queries) (func(), error) {
			r.drives.Set(r.drive, r.second)
			r.drives.SetRole("HU2", drives.RoleReadOnly)
			return nil, nil
		}))
		if j := r.get(id); j.State != job.Scheduled || j.Pair != nil {
			t.Fatalf("with two drives, the copy is %s for %+v", j.State, j.Pair)
		}
		r.insert2(tp) // where it is read with two drives
		r.wait(2 * time.Hour)
		if j := r.serve(id, tp, nil); j.State != job.Done || j.Pair != nil || !slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepRead }) {
			t.Fatalf("the copy did not go through the staging folder: %s", r.says(id))
		}
		if strings.Contains(r.says(id), "reads for it") {
			t.Errorf("the copy had two drives: %s", r.says(id))
		}
		r.wantCopyOf(tp, number, r.copies[0], "T101")
		r.wantEmpty()
	})
}
