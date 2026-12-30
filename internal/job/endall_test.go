package job_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func TestEndAll(t *testing.T) {
	bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
		st := storetest.New(t)
		kinds := map[string]job.Kind{"test": needsBlank(), "quick": &jobtest.Kind{}}
		r := start(t, st, kinds, drive)
		done := r.queue("quick")
		jobtest.Settle()
		r.wantState(done, job.Done)
		waiting, queued := r.queue("test"), r.queue("test")
		jobtest.Settle()
		r.wantState(waiting, job.Waiting)
		r.Stop()

		for _, want := range [][]int64{{waiting, queued}, nil} {
			ended, err := job.EndAll(t.Context(), st, "The catalog was recovered.", nil)
			if slices.Sort(ended); err != nil || !slices.Equal(ended, want) {
				t.Errorf("ended %v, %v, want %v", ended, err, want)
			}
		}
		r = start(t, st, kinds, drive)
		for id, want := range map[int64]job.State{done: job.Done, waiting: job.Cancelled, queued: job.Cancelled} {
			r.wantState(id, want)
		}
		log, err := r.Log(t.Context(), waiting)
		if err != nil || !slices.ContainsFunc(log, func(l job.LogLine) bool { return l.Text == "The catalog was recovered." }) {
			t.Errorf("the log is %v, %v", log, err)
		}
	})
}

// Only a job that was in the middle of its last step can have been finished, and nobody is asked about the
// others: one that has another tape to write, that is cancelled, that waits, or that has a step left.
func TestEndAllAsksWhatWasFinished(t *testing.T) {
	for _, tt := range []struct {
		name         string
		steps        []string
		index, count int
		waits        bool
		cancel       bool
		pause        bool
		asked        bool
	}{
		{name: "the last step", steps: []string{job.StepFinalize}, asked: true},
		{name: "the last tape", steps: []string{job.StepFinalize}, index: 2, count: 2, asked: true},
		{name: "a pause was asked for", steps: []string{job.StepFinalize}, pause: true, asked: true},
		{name: "another tape follows", steps: []string{job.StepFinalize}, index: 1, count: 2},
		{name: "another step follows", steps: []string{job.StepFinalize, job.StepPlan}},
		{name: "another step", steps: []string{job.StepVerify}},
		{name: "it was cancelled", steps: []string{job.StepFinalize}, cancel: true},
		{name: "it waits", steps: []string{job.StepFinalize}, waits: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bubble(t, func(t *testing.T, _ *fake.Shelf, drive *fake.Drive) {
				st := storetest.New(t)
				let := make(chan struct{})
				kind := &jobtest.Kind{
					OnDescribe: func(json.RawMessage) (job.Description, error) {
						return job.Description{Title: "Write", Access: job.ReadTape, Steps: tt.steps, TapeIndex: tt.index, TapeCount: tt.count}, nil
					},
					OnStep: func(ctx context.Context, _ *job.Run) (job.Outcome, error) {
						if tt.waits {
							return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T001"}), nil
						}
						<-let
						return job.Outcome{}, context.Canceled
					},
				}
				r := start(t, st, map[string]job.Kind{"test": kind}, drive)
				id := r.queue("test")
				jobtest.Settle()
				if tt.cancel {
					r.must(r.Cancel, id)
				}
				if tt.pause {
					r.must(r.Pause, id)
				}
				lost := storetest.AfterCrash(t, st)
				close(let)
				r.Stop()

				at := time.Now()
				time.Sleep(time.Hour)
				asked, want := false, job.Cancelled
				_, err := job.EndAll(t.Context(), lost, "It was not done.", func(one job.Record) *job.Finish {
					asked = one.ID == id
					return &job.Finish{Detail: "What it did.", Log: "It was done.", At: at}
				})
				if err != nil {
					t.Fatal(err)
				}
				if tt.asked {
					want = job.Done
				}
				j, err := job.New(job.Config{Store: lost, Drives: &jobtest.Drives{}}).Get(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				if asked != tt.asked || j.State != want {
					t.Fatalf("asked: %t, and the job is %s; want %t and %s", asked, j.State, tt.asked, want)
				}
				if last := j.Steps[0]; tt.asked && (last.State != job.StepDone || last.Detail != "What it did." || j.FinishedAt.Unix() != at.Unix() || last.FinishedAt.Unix() != at.Unix()) {
					t.Errorf("the job is %+v", j)
				}
			})
		})
	}
}
