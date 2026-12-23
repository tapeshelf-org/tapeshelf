package jobs

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
)

func TestTitleIn(t *testing.T) {
	for _, tt := range []struct{ title, collection, want string }{
		{"PS5: 2 new items → Vol. 3", "PS5", "2 new items → Vol. 3"},
		{"Projects & docs: snapshot → Vol. 1", "Projects & docs", "snapshot → Vol. 1"},
		{"Projects & docs · Vol. 1", "Projects & docs", "Vol. 1"},
		{"Copy 2 of PS5 Vol. 2", "PS5", "Copy 2 of PS5 Vol. 2"},
		{"PS5: 2 new items", "PS", "PS5: 2 new items"},
		{"PS5 Vol. 3", "PS5", "PS5 Vol. 3"},
		{"PS5", "PS5", ""},
		{"PS5: 2 new items", "", "PS5: 2 new items"},
	} {
		if got := TitleIn(tt.title, tt.collection); got != tt.want {
			t.Errorf("TitleIn(%q, %q) = %q, want %q", tt.title, tt.collection, got, tt.want)
		}
	}
}

// The sample job has written 62% and has about 6 minutes left before it reads back.
func TestDoneAndLeft(t *testing.T) {
	for _, tt := range []struct {
		name       string
		change     func(j *job.Job)
		done, left string
	}{
		{"writes", func(*job.Job) {}, "62%", "about 6 min left, then read-back"},
		{"paused", func(j *job.Job) { j.State = job.Paused }, "62%", ""},
		{"cancelling", func(j *job.Job) { j.Cancelling = true }, "62%", ""},
		{"between two steps", func(j *job.Job) { j.Steps[1].State = job.StepDone }, "", ""},
		{"nobody knows the size", func(j *job.Job) { j.Progress = &job.Progress{Done: job.Amount{Bytes: 5}} }, "", ""},
		{"no time", func(j *job.Job) { p := *j.Progress; p.Remaining = 0; j.Progress = &p }, "62%", ""},
		{"reads back", func(j *job.Job) {
			j.Steps[1].State, j.Steps[2].State = job.StepDone, job.StepRunning
		}, "62%", "about 6 min left"},
		{"asks the exporter", func(j *job.Job) {
			j.Steps[1].State, j.Steps[0].State, j.Steps[0].Name = job.StepPending, job.StepRunning, job.StepSummary
		}, "", ""},
	} {
		j := running(t, tt.change)
		if done, left := DonePart(j), Left(j); done != tt.done || left != tt.left {
			t.Errorf("%s: %q, %q, want %q, %q", tt.name, done, left, tt.done, tt.left)
		}
	}
}

// While a job writes, the second of its two drives only reads. In every other state both drives say
// the same.
func TestWorkOfTheDriveThatOnlyReads(t *testing.T) {
	j := job.Job{State: job.Running, Drive: "HU1", SecondDrive: "HU2", Steps: []job.Step{{Name: job.StepWrite, State: job.StepRunning}}}
	check := func(serial, want string) {
		t.Helper()
		if got, _ := Work(j, serial); got != want {
			t.Errorf("%s, %s on drive %q: %q, want %q", j.State, CurrentStep(j).Name, serial, got, want)
		}
	}
	check("", "Writing")
	check("HU1", "Writing")
	check("HU2", "Reading")
	j.Steps[0].Name = job.StepVerify
	check("HU2", "Reading back")
	j.State = job.Paused
	check("HU2", "Paused")
}
