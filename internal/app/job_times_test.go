package app

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
)

func TestJobTime(t *testing.T) {
	measured := speeds{best: 140, measured: map[job.Pass]int64{
		{Kind: "write", Step: job.StepWrite}: 50, {Kind: "write", Step: job.StepVerify}: 100, {Kind: "check", Step: job.StepVerify}: 200,
	}}
	steps := func(running string, names ...string) (all []job.Step) {
		state := job.StepDone
		for _, name := range names {
			if name == running {
				state = job.StepRunning
			} else if state == job.StepRunning {
				state = job.StepPending
			}
			all = append(all, job.Step{Name: name, State: state})
		}
		if running == "" {
			for i := range all {
				all[i].State = job.StepPending
			}
		}
		return all
	}
	write := []string{job.StepPlan, job.StepFormat, job.StepWrite, job.StepVerify, job.StepFinalize}
	total := job.Amount{Bytes: 2800}
	for name, tt := range map[string]struct {
		speeds speeds
		job    job.Job
		want   JobTime
	}{
		"nothing measured": {speeds{best: 140}, job.Job{Kind: "write", Steps: steps("", write...)}, JobTime{Write: 20 * time.Second, Verify: 20 * time.Second}},
		"measured":         {measured, job.Job{Kind: "write", Steps: steps("", write...)}, JobTime{Write: 56 * time.Second, Verify: 28 * time.Second}},
		"a copy, whose writing nobody has measured": {measured, job.Job{Kind: "copy", Steps: steps("", job.StepRead, job.StepWrite, job.StepVerify)},
			JobTime{Read: 28 * time.Second, Write: 20 * time.Second, Verify: 28 * time.Second}},
		"a check":                        {measured, job.Job{Kind: "check", Steps: steps("", job.StepVerify)}, JobTime{Verify: 14 * time.Second}},
		"a restore looks at the NAS":     {measured, job.Job{Kind: "restore", Steps: steps("", job.StepRead, job.StepVerify)}, JobTime{Read: 28 * time.Second}},
		"the rest of writing":            {measured, job.Job{Kind: "write", Steps: steps(job.StepWrite, write...), Progress: &job.Progress{Total: total, Remaining: time.Minute}}, JobTime{Write: time.Minute, Verify: 28 * time.Second}},
		"writing without a speed yet":    {measured, job.Job{Kind: "write", Steps: steps(job.StepWrite, write...), Progress: &job.Progress{Total: total, Done: job.Amount{Bytes: 2300}}}, JobTime{Write: 10 * time.Second, Verify: 28 * time.Second}},
		"only the last step is left":     {measured, job.Job{Kind: "write", Steps: steps(job.StepFinalize, write...)}, JobTime{}},
		"two drives":                     {speeds{}, job.Job{Kind: "write", Steps: steps("", write...)}, JobTime{}},
		"nobody knows how much is to do": {measured, job.Job{Kind: "write", Steps: steps("", write...), Progress: &job.Progress{}}, JobTime{}},
	} {
		if tt.job.Progress == nil {
			tt.job.Progress = &job.Progress{Total: total}
		}
		if got := tt.speeds.left(tt.job); got != tt.want {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}

// A tape that starts later is done later, and never before everything has come. The rate of a tape that
// stands still says nothing.
func TestJobTimeWithABuffer(t *testing.T) {
	s := speeds{best: 140}
	at := func(done int64, remaining time.Duration, b job.Buffer) time.Duration {
		return s.left(job.Job{Kind: "write", Buffer: &b, Steps: []job.Step{{Name: job.StepWrite, State: job.StepRunning}},
			Progress: &job.Progress{Total: job.Amount{Bytes: 2800}, Done: job.Amount{Bytes: done}, Remaining: remaining}}).Write
	}
	for _, tt := range []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"before the start", at(0, 0, job.Buffer{Arrived: 600, Waiting: 600, Starts: 1800, Rate: 60}), 40 * time.Second},
		{"a slow source", at(0, 0, job.Buffer{Arrived: 600, Waiting: 600, Starts: 700, Rate: 20}), 110 * time.Second},
		{"nobody knows when it starts", at(0, 0, job.Buffer{Arrived: 600, Waiting: 600}), 20 * time.Second},
		{"it stands still again", at(1400, time.Hour, job.Buffer{Arrived: 1400, Starts: 600, Rate: 60}), 23333333333},
		{"it runs", at(1400, 12*time.Second, job.Buffer{Arrived: 2800, Waiting: 1400, Runs: true}), 12 * time.Second},
		{"it runs until the buffer is empty", at(1400, 10*time.Second, job.Buffer{Arrived: 1600, Waiting: 200, Runs: true, Rate: 60}), 20 * time.Second},
	} {
		if (tt.got - tt.want).Abs() > time.Millisecond {
			t.Errorf("%s: %s, want %s", tt.name, tt.got, tt.want)
		}
	}
}

func TestJobSetbacks(t *testing.T) {
	a := &App{store: storetest.New(t)}
	var jobs []job.Job
	err := a.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		for range 2 {
			id, err := q.AddJob(t.Context(), gen.AddJobParams{Kind: "write", Title: "Test", Tapes: "[]", Params: "{}", State: "done", CreatedAt: 1})
			if err != nil {
				return err
			}
			jobs = append(jobs, job.Job{ID: id})
		}
		for i, p := range []struct {
			kind  problem.Kind
			job   int64
			facts string
			over  bool
		}{
			{problem.Source, jobs[0].ID, `{"path":"/storage/games"}`, true},
			{problem.Erase, jobs[0].ID, `{}`, true},
			{problem.PowerCut, jobs[0].ID, `{}`, true},
			{problem.WriteError, jobs[0].ID, `{}`, false}, // nobody has answered it
			{problem.DriveGone, jobs[1].ID, `{"times":3,"ended":2}`, true},
		} {
			at := int64(1000 + 100*i)
			id, err := q.AddProblem(t.Context(), gen.AddProblemParams{Kind: string(p.kind), Job: &p.job, Tape: "T008", Facts: p.facts, OpenedAt: at})
			if err != nil {
				return err
			}
			if p.over {
				if _, err := q.ResolveProblem(t.Context(), gen.ResolveProblemParams{ResolvedAt: new(at + 50), ID: id}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.JobSetbacks(t.Context(), jobs)
	if err != nil || len(got) != 2 || len(got[jobs[0].ID]) != 2 || len(got[jobs[1].ID]) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	for i, want := range []Setback{
		{Kind: ProblemSource, Tape: "T008", Path: "/storage/games", From: time.Unix(1000, 0), Until: time.Unix(1050, 0)},
		{Kind: ProblemPowerCut, Tape: "T008", From: time.Unix(1200, 0), Until: time.Unix(1250, 0)},
	} {
		s := got[jobs[0].ID][i]
		if !s.From.Equal(want.From) || !s.Until.Equal(want.Until) || s.Kind != want.Kind || s.Tape != want.Tape || s.Path != want.Path {
			t.Errorf("%+v, want %+v", s, want)
		}
	}
	if gone := got[jobs[1].ID][0].Gone; gone != (problem.GoneFacts{Times: 3, Ended: 2}) {
		t.Errorf("the drive was gone: %+v", gone)
	}
	if got, err := a.JobSetbacks(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("of no jobs: %+v, %v", got, err)
	}
}
