package jobs

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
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

func TestNeedsBlank(t *testing.T) {
	v := library.Volume{Number: 2, Copies: []library.Copy{{Number: 1, State: library.CopyWritten, Tape: "T004"}, {Number: 2, State: library.CopyPlanned}}}
	due := func(collectionID, tape string, number int, why collection.WhyNot) []app.CopyDue {
		return []app.CopyDue{{NotQueued: copying.NotQueued{Collection: collectionID, From: library.Tape{ID: tape}, Copy: number, Reason: why}}}
	}
	for _, tt := range []struct {
		name string
		due  []app.CopyDue
		want bool
	}{
		{"needs one", due("ps4", "T004", 2, collection.NotBlank), true},
		{"another reason", due("ps4", "T004", 2, collection.NotYet), false},
		{"no drive", due("ps4", "T004", 2, collection.NotDrivable), false},
		{"another copy", due("ps4", "T004", 3, collection.NotBlank), false},
		{"another tape", due("ps4", "T002", 2, collection.NotBlank), false},
		{"another collection", due("ps5", "T004", 2, collection.NotBlank), false},
		{"nobody asked", nil, false},
	} {
		if got := NeedsBlank(tt.due, "ps4", v, 2); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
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
