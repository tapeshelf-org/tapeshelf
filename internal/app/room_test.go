package app

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The room around a job that writes is that of the tape before the job, and after it. The library
// counts each sync of the job already.
func TestRoomOf(t *testing.T) {
	t.Parallel()
	t008 := library.Tape{ID: "T008", Usage: tape.Usage{Capacity: 1500e9, Free: 290e9}}
	writes := func(change func(*job.Job)) *job.Job {
		j := &job.Job{
			ID: 57, Tapes: []string{"T008"}, State: job.Running,
			Progress: &job.Progress{Done: job.Amount{Bytes: 60e9}, Total: job.Amount{Bytes: 96e9}},
			Steps:    []job.Step{{Name: job.StepPlan, State: job.StepDone}, {Name: job.StepWrite, State: job.StepRunning}, {Name: job.StepVerify}},
		}
		change(j)
		return j
	}
	for name, tt := range map[string]struct {
		tape    library.Tape
		writer  *job.Job
		counted bool
		want    TapeRoom
	}{
		"no job":           {t008, nil, true, TapeRoom{Free: 290e9, Known: true}},
		"counted":          {t008, writes(func(*job.Job) {}), true, TapeRoom{Free: 290e9, Known: true, Writing: true, Before: 350e9, After: 254e9}},
		"not counted yet":  {t008, writes(func(*job.Job) {}), false, TapeRoom{Free: 290e9, Known: true, Writing: true, Before: 290e9, After: 194e9}},
		"more than fits":   {t008, writes(func(j *job.Job) { j.Progress.Total.Bytes = 500e9 }), true, TapeRoom{Free: 290e9, Known: true, Writing: true, Before: 350e9}},
		"reads back":       {t008, writes(func(j *job.Job) { j.Steps[1].State, j.Steps[2].State = job.StepDone, job.StepRunning }), true, TapeRoom{Free: 290e9, Known: true}},
		"another tape":     {t008, writes(func(j *job.Job) { j.Tapes = []string{"T010"} }), true, TapeRoom{Free: 290e9, Known: true}},
		"without progress": {t008, writes(func(j *job.Job) { j.Progress = nil }), true, TapeRoom{Free: 290e9, Known: true}},
		"never measured":   {library.Tape{ID: "T008"}, writes(func(*job.Job) {}), true, TapeRoom{}},
	} {
		if got := RoomOf(tt.tape, tt.writer, tt.counted); got != tt.want {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}
