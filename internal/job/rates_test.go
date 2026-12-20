package job

import (
	"maps"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

func TestRates(t *testing.T) {
	e := idle(t)
	var now int64 = 1_800_000_000
	// done adds a job that has written for some seconds, and has read that back.
	done := func(kind, drive string, seconds, written, read int64, state State) {
		t.Helper()
		now += 3600
		err := e.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			id, err := q.AddJob(t.Context(), gen.AddJobParams{Kind: kind, Title: "Test", Tapes: "[]", Params: "{}", State: string(state), CreatedAt: now})
			if err != nil {
				return err
			}
			for i, rate := range []int64{written, read} {
				n, end := int64(i)+1, now+seconds
				if err := q.AddJobStep(t.Context(), gen.AddJobStepParams{Job: id, N: n, Name: []string{StepWrite, StepVerify}[i], State: string(StepPending)}); err != nil {
					return err
				}
				if err := q.UpdateJobStep(t.Context(), gen.UpdateJobStepParams{State: string(StepDone), StartedAt: &now, FinishedAt: &end, Job: id, N: n}); err != nil {
					return err
				}
				if err := q.SetJobStepProgress(t.Context(), gen.SetJobStepProgressParams{Rate: rate, Job: id, N: n}); err != nil {
					return err
				}
			}
			j := gen.Job{ID: id, State: string(state), Drive: drive, StartedAt: &now}
			if state.Finished() {
				j.FinishedAt = &now
			}
			return (&change{ctx: t.Context(), q: q}).save(&j)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(when string, want map[Pass]int64) {
		t.Helper()
		got, err := e.Rates(t.Context(), "HU1")
		if err != nil || !maps.Equal(got, want) {
			t.Errorf("%s: %v, %v, want %v", when, got, err, want)
		}
	}
	want("at first", map[Pass]int64{})
	done("write", "HU1", 59, 10, 10, Done)
	done("write", "HU2", 3600, 20, 20, Done)
	done("write", "HU1", 3600, 30, 30, Running)
	want("nothing that counts", map[Pass]int64{})
	done("write", "HU1", 60, 900, 1400, Done) // too long ago, as soon as there are five others
	done("copy", "HU1", 60, 1300, 0, Done)
	want("after one of each", map[Pass]int64{{"write", StepWrite}: 900, {"write", StepVerify}: 1400, {"copy", StepWrite}: 1300})
	for _, rate := range []int64{500, 100, 110, 105, 1} {
		done("write", "HU1", 600, rate, 140, Done)
	}
	want("after five more", map[Pass]int64{{"write", StepWrite}: 105, {"write", StepVerify}: 140, {"copy", StepWrite}: 1300})
}
