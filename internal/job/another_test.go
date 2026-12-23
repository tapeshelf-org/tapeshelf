package job_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// A tape of the catalog that somebody inserts while a job waits for another one stays in the
// drive, and nothing is written to it; any other tape is ejected. The job does not look at the
// tape that it has left there again and again, and goes on once somebody has ejected it and
// inserted the right one (the decision of the owner of 2026-12-21).
func TestAWrongTapeOfTheCatalogStays(t *testing.T) {
	bubble(t, func(t *testing.T, shelf *fake.Shelf, drive *fake.Drive) {
		var steps atomic.Int64
		r := start(t, storetest.New(t), one(&jobtest.Kind{
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				steps.Add(1)
				status, err := run.Drive().Status(ctx)
				if err != nil {
					return job.Outcome{}, err
				}
				wait := job.Wait{Reason: job.ReasonBlankTape, Generation: 5}
				switch in := status.Tape; {
				case in == nil:
					return job.WaitFor(wait), nil
				case in.Content != tape.ContentBlank:
					number := "" // only a volume of LTFS is in the catalog here
					if in.Content == tape.ContentVolume {
						number = "T004"
					}
					run.Detail(job.Another(run.Drive(), &wait, in, number, "It is not blank."))
					out := job.WaitFor(wait)
					return out, out.Eject(run.Drive())
				}
				return job.End(), nil
			},
			OnLook: func(_ job.Record, status tape.Status) (job.Sight, error) {
				switch {
				case status.Tape == nil:
					return job.NotYet, nil
				case status.Tape.Content != tape.ContentBlank:
					return job.Wrong, nil
				}
				return job.Right, nil
			},
		}), drive)
		id := r.queue("test")
		time.Sleep(time.Minute)

		other, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentOther})
		if err != nil {
			t.Fatal(err)
		}
		insert(t, drive, other)
		time.Sleep(time.Minute)
		if j := r.wantState(id, job.Waiting); !other.State().Ejected || j.Wait.Kept != "" || !strings.HasSuffix(j.Steps[0].Detail, "It was ejected, and nothing was written to it.") {
			t.Errorf("a tape of nobody is %+v, the job waits for %+v: %q", other.State(), j.Wait, j.Steps[0].Detail)
		}
		if err := drive.TakeOut(); err != nil {
			t.Fatal(err)
		}

		ours, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Content: tape.ContentVolume})
		if err != nil {
			t.Fatal(err)
		}
		before := ours.State()
		insert(t, drive, ours)
		time.Sleep(time.Minute)
		j := r.wantState(id, job.Waiting)
		if ours.State().Ejected || j.Wait.WrongNumber != "T004" || j.Wait.Kept == "" || !strings.HasSuffix(j.Steps[0].Detail, "It was left in the drive, and nothing was written to it.") {
			t.Errorf("T004 is %+v, the job waits for %+v: %q", ours.State(), j.Wait, j.Steps[0].Detail)
		}
		looked := steps.Load()
		time.Sleep(10 * time.Minute)
		if steps.Load() != looked || ours.State().Ejected || ours.State().Volume != before.Volume {
			t.Errorf("the job took %d more steps while T004 stayed, which is %+v", steps.Load()-looked, ours.State())
		}

		// Somebody takes it out and inserts it again, maybe after a decision about it: one more look.
		if err := drive.PullOut(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		insert(t, drive, ours)
		time.Sleep(10 * time.Minute)
		if now := steps.Load(); now != looked+1 || ours.State().Ejected {
			t.Errorf("the job took %d more steps when T004 came back, want 1", now-looked)
		}

		// What "Eject now" does, then the right one.
		if err := drive.Eject(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		insertBlank(t, shelf, drive, "blank")
		time.Sleep(time.Minute)
		r.wantState(id, job.Done)
	})
}
