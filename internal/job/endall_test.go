package job_test

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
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
			ended, err := job.EndAll(t.Context(), st, "The catalog was recovered.")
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
