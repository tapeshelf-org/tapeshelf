package archiving

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// breakDrive switches the drive off for ever and gives its jobs to a new one, as App.AdoptDrive
// does. The tape in the old drive stays there.
func (r *rig) breakDrive(g tape.Generation) (old *fake.Drive) {
	r.t.Helper()
	r.drive.PowerOff()
	r.wait(time.Minute)
	d, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "NEW", Generation: g, Speed: 1000})
	r.must(err)
	change := drives.Change{From: r.drives.List(), To: drives.Drive{DriveInfo: d.Info()}}
	r.must(r.engine.TakeOver(r.t.Context(), change, func(ctx context.Context, q *gen.Queries) (func(), error) {
		tx, err := r.library.In(ctx, q)
		r.must(err)
		return nil, tx.TakeOver(g, change.From[0].Generation)
	}))
	old = r.drive.Drive
	r.drive = &guard{Drive: d, r: r}
	if r.spool != nil {
		r.spool = r.spool.Replace(d)
	}
	r.drives.Set(r.drive)
	return old
}

// asksForT001 returns when the job has the new drive and wants its tape there.
func asksForT001(r *rig, id int64) {
	r.t.Helper()
	asks := func(j *job.Job) bool { return j.State == job.Waiting && j.Wait.Tape == "T001" }
	if j := r.follow(id, asks); !asks(j) {
		r.t.Fatalf("the job does not ask for T001: %s, %+v", summary(j), j.Wait)
	}
}

func (r *rig) blankOf(g tape.Generation) *fake.Tape {
	r.t.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: g, Capacity: capacity})
	r.must(err)
	return tp
}

// TestTheDriveBreaks is about a job that has begun with a tape that has files already, and then
// loses its drive in the middle of them.
func TestTheDriveBreaks(t *testing.T) { theDriveBreaks(t, jobtest.Everywhere) }

// What the spool of the broken drive had is gone with it.
func TestTheDriveBreaksWithItsSpool(t *testing.T) { theDriveBreaks(t, 5_000_000) }

func theDriveBreaks(t *testing.T, spool int64) {
	t.Parallel()
	for name, tt := range map[string]struct {
		drive tape.Generation
		then  func(r *rig, id int64, old *fake.Drive, own *fake.Tape)
		// tape is where the rest goes, and says whether the job tells why.
		tape, says string
	}{
		// It comes out of the broken drive, and goes on as after a power cut of the drive.
		"the same generation": {5, func(r *rig, id int64, old *fake.Drive, own *fake.Tape) {
			asksForT001(r, id)
			r.must(old.PullOut())
			r.must(r.drive.Insert(own))
		}, "T001", ""},
		"the tape does not come out": {5, func(r *rig, id int64, _ *fake.Drive, _ *fake.Tape) {
			asksForT001(r, id)
			must(r.library.Mark(r.t.Context(), "T001", library.Damaged))
		}, "T002", "T001 is marked as damaged, so the job goes on"},
		"a newer one that only reads it":  {7, func(*rig, int64, *fake.Drive, *fake.Tape) {}, "T002", "T001 is an LTO-5 tape, which the LTO-7 drive cannot write, so the job goes on"},
		"a newer one that cannot read it": {8, func(*rig, int64, *fake.Drive, *fake.Tape) {}, "T002", "T001 is an LTO-5 tape, which the LTO-8 drive cannot write, so the job goes on"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			withSpool(t, 10, spool, func(t *testing.T, r *rig) {
				slug, own := r.archived()
				r.put("g/three/large", 600_000)
				r.item("g/three")
				r.scan()
				id := r.queue(slug)
				r.until(id, job.StepWrite)
				r.wait(3 * time.Second)
				tt.then(r, id, r.breakDrive(tt.drive), own)
				if tt.tape != "T001" {
					j := r.follow(id, asksForBlank)
					if !asksForBlank(j) || j.Wait.Generation != tt.drive || fmt.Sprint(j.Tapes) != "[T002]" {
						t.Fatalf("the job does not ask for a new tape: %s, %+v\n%s", summary(j), j.Wait, r.lines(id))
					}
					r.insert(r.blankOf(tt.drive))
				}
				j := r.until(id, "done")
				if j.Drive != "NEW" || j.Tapes[0] != tt.tape || tt.says != "" && !strings.Contains(r.lines(id), tt.says) {
					t.Errorf("the job: %s on %v\n%s", summary(j), j.Tapes, r.lines(id))
				}
				if w := r.waiting(slug); len(w) > 0 {
					t.Errorf("%v wait", w)
				}
				first := must(r.library.Tape(t.Context(), "T001"))
				if first.Full != (tt.drive == 7) {
					t.Errorf("T001 is closed: %t", first.Full)
				}
				if unread := must(r.store.Read().ListUnverifiedTapes(t.Context())); first.Full && len(unread) > 0 {
					t.Errorf("nobody ever reads back what is left on the tapes %v", unread)
				}
			})
		})
	}
}

// The last tape of a job is done except that its description was not read back.
func TestTheDriveBreaksBeforeTheLastLook(t *testing.T) {
	t.Parallel()
	with(t, 100, func(t *testing.T, r *rig) {
		r.put("g/one/large", 150_000)
		slug := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(slug)
		r.until(id, job.StepFinalize)
		described := func() bool {
			var c checkpoint
			row := must(r.store.Read().GetJob(t.Context(), id))
			r.must(json.Unmarshal([]byte(*row.Checkpoint), &c))
			return c.Described
		}
		for range 6000 {
			if described() {
				break
			}
			r.wait(10 * time.Millisecond)
		}
		if j := r.get(id); !described() || j.State != job.Running {
			t.Fatalf("too late: %s", summary(j))
		}
		r.breakDrive(8)
		const says = "T001 is an LTO-5 tape, which the LTO-8 drive cannot read, so its description was not read back."
		if j := r.until(id, "done"); len(r.waiting(slug)) > 0 || !strings.Contains(r.lines(id), says) {
			t.Errorf("%s: %v wait\n%s", summary(j), r.waiting(slug), r.lines(id))
		}
	})
}
