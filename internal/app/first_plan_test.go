package app

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func TestFirstPlan(t *testing.T) {
	row := func(id string, tapes int) FirstPlanRow {
		return FirstPlanRow{Collection: id, Bytes: int64(tapes) * 100, Tapes: tapes, Write: time.Duration(tapes) * time.Hour, Read: time.Minute}
	}
	p := FirstPlan{
		Order: []FirstPlanRow{row("docs", 1), row("empty", 0), row("photos", 2), row("ps5", 3)},
		Later: []FirstPlanRow{row("films", 40)}, Blank: 3, Begun: 1,
	}
	if p.Bytes() != 600 || p.Needed() != 6 || p.Time() != 6*time.Hour+4*time.Minute {
		t.Errorf("%d bytes on %d tapes in %v", p.Bytes(), p.Needed(), p.Time())
	}
	for i, want := range [][2]int{{1, 1}, {0, 0}, {2, 3}, {4, 6}} {
		if first, last := p.Tapes(i); first != want[0] || last != want[1] {
			t.Errorf("%s gets the tapes %d to %d, want %v", p.Order[i].Collection, first, last, want)
		}
	}
	for _, tt := range []struct{ blank, missing, spare, buy int }{
		{0, 5, 1, 6}, {3, 2, 1, 3}, {5, 0, 1, 1}, {6, 0, 0, 0}, {9, 0, 0, 0},
	} {
		p.Blank = tt.blank
		if p.Missing() != tt.missing || p.Spare() != tt.spare || p.ToBuy() != tt.buy {
			t.Errorf("with %d blank tapes: %d missing, %d spare, %d to buy, want %+v", tt.blank, p.Missing(), p.Spare(), p.ToBuy(), tt)
		}
	}
	p.Blank, p.InDrives = 0, 2
	if p.Missing() != 3 {
		t.Errorf("with 2 blank tapes in drives, %d are missing", p.Missing())
	}
	p.Calibrate = calibrating(9, 3)
	if p.Time() != 8*time.Hour+4*time.Minute {
		t.Errorf("with three new LTO-9 tapes it takes %v", p.Time())
	}
	p.Order = nil
	if p.ToBuy() != 0 || p.Spare() != 0 || p.Needed() != 0 {
		t.Errorf("a plan without collections: %d to buy", p.ToBuy())
	}
}

func TestCalibratingTakesTime(t *testing.T) {
	for _, tt := range []struct {
		generation tape.Generation
		tapes      int
		want       time.Duration
	}{{9, 1, 40 * time.Minute}, {9, 3, 2 * time.Hour}, {9, 0, 0}, {9, -1, 0}, {5, 3, 0}, {8, 3, 0}, {10, 3, 0}, {0, 3, 0}} {
		if got := calibrating(tt.generation, tt.tapes); got != tt.want {
			t.Errorf("%d tapes of %s take %v", tt.tapes, tt.generation, got)
		}
	}
}

// A job that writes has used up a part of the time in the plan.
func TestPassed(t *testing.T) {
	const speed = 140_000_000 // of an LTO-5 drive, in bytes per second
	steps := func(write, verify job.StepState) []job.Step {
		return []job.Step{{Name: job.StepFormat, State: job.StepDone}, {Name: job.StepWrite, State: write}, {Name: job.StepVerify, State: verify}}
	}
	progress := &job.Progress{Done: job.Amount{Bytes: 10 * speed}, Total: job.Amount{Bytes: 100 * speed}}
	for _, tt := range []struct {
		name string
		job  job.Job
		want time.Duration
	}{
		{"waits", job.Job{Steps: steps(job.StepPending, job.StepPending)}, 0},
		{"loads", job.Job{Progress: progress, Steps: steps(job.StepPending, job.StepPending)}, 0},
		{"writes", job.Job{Progress: progress, Steps: steps(job.StepRunning, job.StepPending)}, 10 * time.Second},
		{"reads back", job.Job{Progress: progress, Steps: steps(job.StepDone, job.StepRunning)}, 110 * time.Second},
		{"is done", job.Job{Progress: progress, Steps: steps(job.StepDone, job.StepDone)}, 200 * time.Second},
	} {
		if got := passed(tt.job, 5); got != tt.want {
			t.Errorf("a job that %s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestTapesToBuy(t *testing.T) {
	for _, tt := range []struct{ needed, have, spare, want int }{
		{0, 0, 0, 0}, {0, 0, 1, 0}, {2, 0, 0, 2}, {2, 1, 1, 2}, {2, 2, 0, 0}, {2, 2, 1, 1}, {2, 3, 1, 0}, {2, 9, 1, 0},
	} {
		if got := TapesToBuy(tt.needed, tt.have, tt.spare); got != tt.want {
			t.Errorf("%+v: %d", tt, got)
		}
	}
	// The job that does it already has a number, so its tape is in BlankPlanned.
	underWay := &job.Job{}
	for _, tt := range []struct {
		name      string
		got, want int
	}{
		{"nobody has counted", RecoveryPlan{BlankPlanned: 3}.ToBuy(), 0},
		{"a rebuild", RecoveryPlan{Blank: new(3), BlankPlanned: 3}.ToBuy(), 1},
		{"a rebuild that is queued", RecoveryPlan{Blank: new(3), BlankPlanned: 3, Rebuild: underWay}.ToBuy(), 0},
		{"a copy", TapeCopyPlan{Blank: 3, BlankPlanned: 3}.ToBuy(), 1},
		{"a copy that is queued", TapeCopyPlan{Blank: 3, BlankPlanned: 3, Job: underWay}.ToBuy(), 0},
	} {
		if tt.got != tt.want {
			t.Errorf("%s: %d to buy, want %d", tt.name, tt.got, tt.want)
		}
	}
}
