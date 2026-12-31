package jobs

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func sampleJobs(t *testing.T, states ...job.State) []job.Job {
	t.Helper()
	page, err := fixture.Open(fixture.Everyday).Jobs(t.Context(), states, paging.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

// running returns the sample job after a change.
func running(t *testing.T, change func(j *job.Job)) job.Job {
	t.Helper()
	j := sampleJobs(t, job.Running)[0]
	j.Steps = slices.Clone(j.Steps)
	change(&j)
	return j
}

// describing is the job of the mockup whose collection has an exporter.
func describing(t *testing.T, change func(j *job.Job)) job.Job {
	t.Helper()
	return running(t, func(j *job.Job) {
		j.ID, j.Title, j.Collection, j.Tapes = 59, "Retro Games: 214 new items → Vol. 2", "retro-games", []string{"T011"}
		j.Progress = &job.Progress{Total: job.Amount{Bytes: 630e9, Files: 41_589}}
		j.Steps = []job.Step{
			{Name: job.StepSummary}, {Name: job.StepPlan, Detail: "214 new items, 0.63 TB"}, {Name: job.StepFormat}, {Name: job.StepWrite},
			{Name: job.StepVerify, Detail: "Every new file is read again from the tape"}, {Name: job.StepFinalize, Detail: "Manifest and catalog copy on the tape, catalog backup on the NAS"},
		}
		for i := range j.Steps {
			j.Steps[i].State = job.StepPending
		}
		change(j)
	})
}

func at(hour, minute int) *time.Time {
	t := time.Date(2026, time.December, 18, hour, minute, 0, 0, golden.Now.Location())
	return &t
}

const insert = "The tape “PS4” is not blank. It was ejected, and nothing was written to it. Insert a blank LTO-5 tape."

// states are all the states that a card can have, by the name of their golden file.
func states(t *testing.T) map[string]job.Job {
	waiting := func(w job.Wait, detail string) job.Job {
		return running(t, func(j *job.Job) { j.State, j.Wait, j.Steps[1].Detail = job.Waiting, &w, detail })
	}
	return map[string]job.Job{
		"running":    running(t, func(*job.Job) {}),
		"pausing":    running(t, func(j *job.Job) { j.State = job.Pausing }),
		"cancelling": running(t, func(j *job.Job) { j.Cancelling = true }),
		"paused":     running(t, func(j *job.Job) { j.State = job.Paused; j.Progress.Rate = 0 }),
		"aside":      running(t, func(j *job.Job) { j.State, j.HoldsDrive = job.Paused, false }),
		"stopped": running(t, func(j *job.Job) {
			j.State, j.HoldsDrive, j.Steps[1].Detail = job.Stopped, false, "T008 is full."
		}),
		"blank-tape": waiting(job.Wait{Reason: job.ReasonBlankTape, Generation: 5, WrongTape: "PS4", Since: *at(20, 55)}, insert),
		"snoozed":    waiting(job.Wait{Reason: job.ReasonTape, Tape: "T008", Since: *at(20, 55), SnoozedUntil: at(22, 30)}, ""),
		"own-tape":   waiting(job.Wait{Reason: job.ReasonTape}, ""),
		"drive":      waiting(job.Wait{Reason: job.ReasonDrive, Since: *at(20, 55)}, ""),
		"source":     waiting(job.Wait{Reason: job.ReasonSource}, ""),
		"cleaning":   waiting(job.Wait{Reason: job.ReasonCleaning}, ""),
		"decision":   waiting(job.Wait{Reason: job.ReasonDecision}, ""),
	}
}

func TestFragments(t *testing.T) {
	for name, j := range states(t) {
		golden.Check(t, "running-card-"+name, RunningCard(newRunningCard([]job.Job{j}, nil, nil, nil, golden.Now)))
	}
	golden.Check(t, "running-card-none", RunningCard(newRunningCard(nil, nil, nil, nil, golden.Now)))
	golden.Check(t, "queue-empty", Queue(newQueue(nil, coming{}, golden.Now)))
	golden.Check(t, "done-empty", Done(newDone(paging.Page[job.Job]{}, nil, golden.Now)))
	golden.Check(t, "drives-none", Drives(NewDrives(nil, remote.HubState{}, nil, golden.Now, drivesID)))
}

func TestCardStates(t *testing.T) {
	all := states(t)
	for name, want := range map[string]struct {
		state       string
		tone        ui.Tone
		instruction string
		amounts     string
		note        string
		buttons     string
	}{
		"running":    {"Running", ui.Info, "", "60 of 96 GB · 108 MB/s from the NAS · about 6 min left", "Started Dec 18, 21:13.", "Pause after this file, Cancel job"},
		"pausing":    {"Pausing", ui.Info, "", "60 of 96 GB · 108 MB/s from the NAS · about 6 min left", "It pauses after the current file. Until then, the drive stays busy.", "Pausing… (busy), Keep running, Cancel job"},
		"cancelling": {"Cancelling", ui.Warn, "", "60 of 96 GB · 108 MB/s from the NAS · about 6 min left", "It ends as soon as the drive can stop.", "Cancelling… (busy)"},
		"paused":     {"Paused", "", "", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Resume, Skip, run the next job, Cancel job"},
		"aside":      {"Paused", "", "", "60 of 96 GB", "Other jobs may use the drive in the meantime.", "Resume, Cancel job"},
		"stopped":    {"Stopped with a problem", ui.Bad, "T008 is full.", "60 of 96 GB", "Other jobs may use the drive in the meantime.", "Resume, Cancel job"},
		"blank-tape": {"Waiting for a tape", ui.Warn, insert, "60 of 96 GB", "Waiting since Dec 18, 20:55. The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"snoozed":    {"Waiting for a tape", ui.Warn, "Insert T008.", "60 of 96 GB", "Waiting since Dec 18, 20:55. You will be reminded on Dec 18, 22:30. The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"own-tape":   {"Waiting for a tape", ui.Warn, "Insert the tape of this job.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"drive":      {"Waiting for the drive", ui.Warn, "The drive does not answer. The job goes on by itself when it is back.", "60 of 96 GB", "Waiting since Dec 18, 20:55. The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"source":     {"Waiting for a folder", ui.Warn, "A folder on the NAS cannot be read. The job goes on by itself when it is back.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"cleaning":   {"Waiting for a cleaning", ui.Warn, "Insert a cleaning cartridge. The job goes on by itself after it.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"decision":   {"Waiting for your decision", ui.Warn, "The job cannot decide by itself how to go on.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
	} {
		c := newCard(all[name], app.JobTime{}, false, golden.Now)
		var buttons []string
		for _, a := range c.Actions {
			label := a.Label
			if a.Busy {
				label += " (busy)"
			}
			buttons = append(buttons, label)
			if a.Of != c.Title || a.Target != "#"+runningCardID {
				t.Errorf("%s: the button %+v does not say which job it means, or changes something else", name, a)
			}
		}
		if c.State != want.state || c.Tone != want.tone || c.Instruction != want.instruction || c.Amounts != want.amounts || c.Note != want.note || strings.Join(buttons, ", ") != want.buttons {
			t.Errorf("%s:\n%+v\nbuttons %q, want\n%+v", name, c, buttons, want)
		}
		if forTape := name == "blank-tape" || name == "snoozed" || name == "own-tape"; (c.Tape.Href == "/jobs/57/insert-tape") != forTape {
			t.Errorf("%s: the link to the page about the tape is %q", name, c.Tape.Href)
		}
		if c.Percent != "62%" || c.Pct != 62 || c.Meta != "job #57 · T008" {
			t.Errorf("%s: %s, %d, %s", name, c.Percent, c.Pct, c.Meta)
		}
	}
	if len(all) != 13 {
		t.Error("a state has no line in this test")
	}
}

// A collection with an exporter has one more step, before the first plan and never again.
func TestSummaryStep(t *testing.T) {
	cards := map[string]job.Job{
		"summary": describing(t, func(j *job.Job) {
			j.Steps[0].State, j.Steps[0].Detail = job.StepRunning, "Asking the exporter romm, 0:42 of 10:00"
		}),
		"summary-warning": describing(t, func(j *job.Job) {
			j.Steps[0].State, j.Steps[0].Warning = job.StepDone, true
			j.Steps[0].Detail = "No answer from the exporter romm after 10 minutes. The job goes on with the summary from Dec 12."
			j.Steps[1].State, j.Steps[2].State = job.StepDone, job.StepDone
			j.Steps[3].State, j.Steps[3].Detail = job.StepRunning, "Item 17 of 214 done, writing the next"
			j.Progress.Done.Bytes, j.Progress.Rate = 50e9, 117e6
		}),
	}
	for name, j := range cards {
		golden.Check(t, "running-card-"+name, RunningCard(newRunningCard([]job.Job{j}, nil, nil, nil, golden.Now)))
	}
	asks, warned := newCard(cards["summary"], app.JobTime{}, false, golden.Now), newCard(cards["summary-warning"], app.JobTime{}, false, golden.Now)
	if asks.Amounts != "nothing is written yet · 630 GB to write" || asks.Percent != "0%" || asks.Steps[0].Title != "Summary" || asks.Steps[0].ShowBar ||
		asks.Steps[3].Detail != "Starts as soon as the exporter has answered, or its time is up" {
		t.Errorf("while it asks, the card is %+v", asks)
	}
	if warned.Steps[0].State != ui.StepWarned || warned.Steps[1].State != ui.StepDone || !warned.Steps[3].ShowBar {
		t.Errorf("without an answer, the card is %+v", warned)
	}
	second := cards["summary-warning"]
	second.Steps = append(slices.Clone(second.Steps), job.Step{Name: job.StepPlan, State: job.StepRunning})
	if got := newCard(second, app.JobTime{}, false, golden.Now).Steps; len(got) != 1 || got[0].Title != "Plan" {
		t.Errorf("with the second tape, the steps are %+v", got)
	}
}

// The numbers come only from what the job knows.
func TestCardWithLittleInformation(t *testing.T) {
	c := newCard(job.Job{ID: 5, Title: "Test of the drive", State: job.Running}, app.JobTime{}, false, golden.Now)
	if c.HasProgress || c.Meta != "job #5" || c.Note != "" || len(c.Steps) != 0 {
		t.Errorf("%+v", c)
	}
	// A drive test has no collection, so its data does not come from the NAS.
	test := running(t, func(j *job.Job) { j.Collection = "" })
	if c := newCard(test, app.JobTime{}, false, golden.Now); c.Amounts != "60 of 96 GB · 108 MB/s · about 6 min left" {
		t.Errorf("a drive test says %q", c.Amounts)
	}
	// The next step has not begun, and 100% would look as if the job were done.
	between := running(t, func(j *job.Job) {
		j.State, j.Steps[1].State, j.Progress.Done = job.Paused, job.StepDone, j.Progress.Total
	})
	if c := newCard(between, app.JobTime{}, false, golden.Now); c.HasProgress {
		t.Errorf("between two steps it says %s", c.Percent)
	}
	waiting := running(t, func(j *job.Job) { j.State, j.Wait = job.Waiting, nil })
	if c := newCard(waiting, app.JobTime{}, false, golden.Now); c.State != "Waiting for your decision" {
		t.Errorf("without a reason: %q", c.State)
	}
}

func TestSteps(t *testing.T) {
	done := newStep(job.Step{Name: job.StepVerify, State: job.StepDone, Rate: 108e6}, job.Job{})
	if done.State != ui.StepDone || done.Title != "Read back and compare sha256" || done.Aside != "108 MB/s" {
		t.Errorf("%+v", done)
	}
	for name, want := range map[string]string{
		job.StepPrepare: "Look for changes", job.StepPlan: "Plan", job.StepFormat: "Format the tape", job.StepRead: "Read from the tape", job.StepWrite: "Write to T008",
		job.StepFinalize: "Finish", "polish": "polish",
	} {
		if got := stepTitle(name, job.Job{Tapes: []string{"T008"}}); got != want {
			t.Errorf("the step %s is called %q, want %q", name, got, want)
		}
	}
	if got := stepTitle(job.StepWrite, job.Job{Tapes: []string{"T006", "T106"}}); got != "Write to the tape" {
		t.Errorf("with two tapes: %q", got)
	}
	if got := stepTitle(job.StepVerify, job.Job{Kind: "restore"}); got != "Check files that were in parts" {
		t.Errorf("the last step of a restore is %q", got)
	}
	if got := stepTitle(job.StepFinalize, job.Job{Kind: "copy"}); got != "Update catalog and /_tapeshelf/" {
		t.Errorf("the last step of a copy is called %q", got)
	}
}

// A job with several tapes says at which one it is, and shows only the steps for that one.
func TestSeveralTapes(t *testing.T) {
	step := func(name string, state job.StepState) job.Step { return job.Step{Name: name, State: state} }
	j := running(t, func(j *job.Job) {
		j.Tapes, j.TapeIndex, j.TapeCount = []string{"T008", "T010"}, 2, 3
		j.Steps = []job.Step{
			step(job.StepPlan, job.StepDone), step(job.StepWrite, job.StepDone), step(job.StepVerify, job.StepDone), step(job.StepFinalize, job.StepDone),
			step(job.StepPlan, job.StepDone), step(job.StepFormat, job.StepDone), step(job.StepWrite, job.StepRunning), step(job.StepVerify, job.StepPending), step(job.StepFinalize, job.StepPending),
		}
	})
	c := newCard(j, app.JobTime{}, false, golden.Now)
	var titles []string
	for _, s := range c.Steps {
		titles = append(titles, s.Title)
	}
	if got, want := strings.Join(titles, ", "), "Plan, Format the tape, Write to T010, Read back and compare sha256, Update catalog and /_tapeshelf/"; got != want {
		t.Errorf("steps: %s, want %s", got, want)
	}
	if want := "job #57 · T010 · tape 2 of 3"; c.Meta != want {
		t.Errorf("%q, want %q", c.Meta, want)
	}
	// The plan for the next tape is still to come.
	j.Steps = append(j.Steps[:4], step(job.StepPlan, job.StepPending))
	if c := newCard(j, app.JobTime{}, false, golden.Now); len(c.Steps) != 5 {
		t.Errorf("%d steps between two tapes", len(c.Steps))
	}

	r := waitsFor(t, func(r *app.TapeRequest) { r.Job.TapeIndex, r.Job.TapeCount = 2, 3 })
	if got, want := newRequest(r, golden.Now).Meta, "job #2 · tape 2 of 3"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSeveralDrives(t *testing.T) {
	second := running(t, func(j *job.Job) { j.ID, j.Title, j.Drive, j.Tapes, j.State = 58, "Photos", "HU2", nil, job.Paused })
	vm := newRunningCard([]job.Job{running(t, func(*job.Job) {}), second}, nil, nil, nil, golden.Now)
	if len(vm.Cards) != 2 || vm.Cards[0].Meta != "job #57 · T008 · drive HU10427XJK" || vm.Cards[1].Meta != "job #58 · drive HU2" {
		t.Errorf("%+v", vm.Cards)
	}
	if want := "PS5: 2 new items → Vol. 3: Writing. Photos: Paused."; vm.Status != want {
		t.Errorf("screen readers hear %q, want %q", vm.Status, want)
	}
	golden.Check(t, "running-card-two", RunningCard(vm))
}

func TestQueue(t *testing.T) {
	jobs := sampleJobs(t, ahead...)
	// Somebody has resumed one job on the drive and one that had left it.
	resumed := job.Job{ID: 50, Title: "Photos", State: job.Queued, StartedAt: at(20, 0), HoldsDrive: true}
	aside := job.Job{ID: 51, Title: "Docs", State: job.Queued, StartedAt: at(20, 0), Position: 5}
	a := fixture.Open(fixture.Everyday)
	times, err := a.JobTimes(t.Context(), jobs)
	o, failed := a.Overview(t.Context())
	if err != nil || failed != nil {
		t.Fatal(err, failed)
	}
	vm := newQueue(slices.Concat([]job.Job{resumed}, jobs, []job.Job{aside}), coming{times, o.TapeChanges}, golden.Now)
	type row struct{ title, caption, pill, moves, actions string }
	var got []row
	for _, r := range vm.Rows {
		var moves, actions []string
		for _, a := range r.Moves {
			if a.Disabled {
				moves = append(moves, a.Value+" (off)")
			} else {
				moves = append(moves, a.Value)
			}
		}
		for _, a := range r.Actions {
			actions = append(actions, a.Label+" "+a.URL)
		}
		got = append(got, row{r.Title, r.Caption, r.Pill, strings.Join(moves, ", "), strings.Join(actions, ", ")})
	}
	want := []row{
		{"Photos", "", "continues next", "", "Cancel job /jobs/50/cancel"},
		{"1 · Family archive · Vol. 1 → new tape T010", "474 GB · added by mikolaj · in about 15 min, insert a blank tape, which becomes T010 · about 1 h 15 min plus read-back", "next · blank tape", "up (off), down", "Remove /jobs/58"},
		{"2 · Retro Games · Vol. 2 → new tape T011", "630 GB · added by itself · in about 2 h, insert a blank tape, which becomes T011 · about 1 h 30 min plus read-back", "blank tape", "up, down", "Remove /jobs/59"},
		{"3 · Copy 2 of PS5 Vol. 2 → new tape T106", "1.49 TB · added by itself · in about 5 h, insert T006, then a blank tape, which becomes T106 · about 9 h", "T006 + blank tape", "up, down", "Remove /jobs/60"},
		{"4 · Projects & docs · snapshot", "Dec 30, 02:00 · added by itself · it will ask for T009", "scheduled", "", "Run now /jobs/61/run-now, Remove /jobs/61"},
		{"5 · Docs", "", "", "up, down (off)", "Cancel job /jobs/51/cancel"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("the queue has\n%+v, want\n%+v", got, want)
	}
	if d := vm.Rows[3].Details; d.Label != "Details" || d.Href != "/tapes?tape=T006" || vm.Rows[1].Details.Label != "" {
		t.Errorf("the links are %+v and %+v", d, vm.Rows[1].Details)
	}

	// Without any of that, nothing is made up.
	unknown := job.Job{ID: 52, Title: "PS4", State: job.Queued, Position: 1, Tapes: []string{"T012"}}
	if r := newQueue([]job.Job{unknown}, coming{}, golden.Now).Rows[0]; r.Caption != "" || r.Pill != "next · T012" {
		t.Errorf("a job about which nothing is known: %+v", r)
	}
	due := coming{changes: []app.TapeChange{{Job: 52, Blank: true, Tape: "T012"}}}
	if r := newQueue([]job.Job{unknown}, due, golden.Now).Rows[0]; r.Caption != "insert a blank tape, which becomes T012" {
		t.Errorf("a tape that is due now, or at a time that nobody knows: %q", r.Caption)
	}
	const why = "Only the drive HU1 can do this job."
	unknown.Blocked = why
	if r := newQueue([]job.Job{unknown}, coming{}, golden.Now).Rows[0]; r.Caption != why {
		t.Errorf("a job that no drive may run: %q", r.Caption)
	}
	if note := waitNote(job.Job{Blocked: why}, golden.Now); !strings.HasSuffix(note, " "+why) {
		t.Errorf("such a job that waits without a drive: %q", note)
	}
	only := newQueue(jobs[:1], coming{}, golden.Now).Rows[0].Moves
	if !only[0].Disabled || !only[1].Disabled {
		t.Error("the only job can be moved")
	}
}

func TestDone(t *testing.T) {
	jobs := sampleJobs(t, finished...)
	if vm := newDone(paging.Page[job.Job]{Items: jobs}, nil, golden.Now); len(vm.Rows) != 5 || vm.HistoryURL != "" {
		t.Errorf("%d rows, and the link to the history is %q", len(vm.Rows), vm.HistoryURL)
	}
	// 30 days later, the jobs are only in the history.
	if vm := newDone(paging.Page[job.Job]{Items: jobs}, nil, golden.Now.AddDate(0, 0, 30)); len(vm.Rows) != 0 || vm.HistoryURL != "/jobs/history" {
		t.Errorf("30 days later: %+v", vm)
	}
	if vm := newDone(paging.Page[job.Job]{Items: jobs, Next: "more"}, nil, golden.Now); vm.HistoryURL != "/jobs/history" {
		t.Errorf("with more jobs than fit: the link is %q", vm.HistoryURL)
	}
	for _, tt := range []struct {
		job  job.Job
		late []app.Setback
		want DoneRowVM
	}{
		{job.Job{State: job.Done, StartedAt: at(20, 0), FinishedAt: at(20, 4)}, nil, DoneRowVM{When: "Dec 18", What: "took 4 min", Result: "✓ done", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "check", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "T001 is as it was written."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "T001 is as it was written.", Result: "✓ healthy", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "check", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Warning: true, Detail: "T001 has failed its check."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "T001 has failed its check.", Result: "✕ not healthy", Tone: ui.Bad, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "drive_check", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Warning: true, Detail: "This drive cannot read T001 well."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "This drive cannot read T001 well.", Result: "✕ not all readable", Tone: ui.Warn, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "drive_check", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "This drive reads T001."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "This drive reads T001.", Result: "✓ done", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "write", State: job.Done, FinishedAt: at(20, 4), TapeCount: 3, Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone}, {Name: job.StepFinalize, State: job.StepDone, Detail: "Archived 2 files, 3 GB, on T003."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "3 tapes. The last one: Archived 2 files, 3 GB, on T003.", Result: "✓ verified", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "write", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "All of it."}}},
			[]app.Setback{{Kind: app.ProblemPowerCut, From: *at(19, 0), Until: *at(19, 5)}, {Kind: app.ProblemSource, Path: "/storage/a", From: *at(19, 10), Until: *at(19, 30)}},
			DoneRowVM{When: "Dec 18", What: "Held up on Dec 18, 19:00: the power was gone. That was over on Dec 18, 19:30. All of it.", Result: "↻ finished late", Tone: ui.Warn, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "write", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "All of it."}}},
			[]app.Setback{{Kind: app.ProblemDriveGone, Gone: problem.GoneFacts{Times: 3, Ended: 3}, From: *at(19, 0), Until: *at(19, 5)}},
			DoneRowVM{When: "Dec 18", What: "Held up on Dec 18, 19:00: LTFS ended several times. That was over on Dec 18, 19:05. All of it.", Result: "↻ finished late", Tone: ui.Warn, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "restore", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "3 files were restored to /storage/a."}}}, nil,
			DoneRowVM{When: "Dec 18", What: "3 files were restored to /storage/a.", Result: "✓ verified", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{State: job.Cancelled, FinishedAt: at(20, 4)}, nil, DoneRowVM{When: "Dec 18", What: "It had not begun.", Result: "cancelled", LogURL: "/jobs/0/log"}},
		{job.Job{State: job.Failed, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepWrite, State: job.StepFailed, Detail: "The tape is damaged."}, {Name: job.StepVerify}}}, nil,
			DoneRowVM{When: "Dec 18", What: "The tape is damaged.", Result: "✕ failed", Tone: ui.Bad, LogURL: "/jobs/0/log"}},
	} {
		if got := newDoneRow(tt.job, tt.late, golden.Now); got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.job.State, got, tt.want)
		}
	}
}

// What a job does is in the step that runs.
func TestDriveOfAJob(t *testing.T) {
	d := fixture.Open(fixture.Everyday).Drives()[0]
	for step, want := range map[string]string{
		job.StepFormat: "Formatting", job.StepWrite: "Writing", job.StepVerify: "Reading back", job.StepRead: "Reading", job.StepFinalize: "Finishing",
	} {
		j := job.Job{ID: *new(d.Job), State: job.Running, Steps: []job.Step{{Name: step, State: job.StepRunning}}}
		if got := newDrive(d, &j, golden.Now, drivesID); got.State != want || got.Job != "job #57" {
			t.Errorf("during %s, the drive is %+v", step, got)
		}
	}
}

func TestBlank(t *testing.T) {
	sample := func(s fixture.Scenario) app.Overview {
		o, err := fixture.Open(s).Overview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	with := func(b app.BlankTapes, change func(o *app.Overview)) (o app.Overview) {
		o.BlankTapes = b
		change(&o)
		return o
	}
	missing := []app.MissingCopy{{Name: "PS4 Vol. 2", Copy: 2}}
	for name, tt := range map[string]struct {
		o    app.Overview
		want string
	}{
		"everyday":     {sample(fixture.Everyday), "3 | Planned for T010, T011 and T106. | Buy 1 more for copy 2 of PS4 Vol. 2."},
		"none":         {app.Overview{}, "0"},
		"enough":       {with(app.BlankTapes{Blank: 5}, func(o *app.Overview) {}), "5 | None of them is planned."},
		"uncounted":    {with(app.BlankTapes{NotCounted: true, Planned: 1}, func(o *app.Overview) { o.MissingCopies = missing }), " | Nobody has counted them yet. Type how many you have. | What waits needs 1 blank tape."},
		"too few":      {sample(fixture.FreshInstall), "5 | The queue needs 10. | Buy 5 more for everything that waits."},
		"no number":    {with(app.BlankTapes{Blank: 4, Planned: 4}, func(o *app.Overview) { o.TapeChanges = []app.TapeChange{{Blank: true, Tape: "T010"}} }), "4 | 4 are planned for the queue."},
		"in a drive":   {with(app.BlankTapes{InDrives: 1}, func(o *app.Overview) {}), "0 | 1 is in a drive, which the number does not have."},
		"many missing": {with(app.BlankTapes{ToBuy: 4, Spare: 1}, func(o *app.Overview) { o.MissingCopies = missing }), "0 | Buy 4 more for everything that waits."},
		"to spare":     {with(app.BlankTapes{Blank: 1, Planned: 1, ToBuy: 1, Spare: 1}, func(o *app.Overview) {}), "1 | 1 is planned for the queue. | Buy 1 more to have one to spare."},
	} {
		vm := BlankOf(tt.o, "jobs-blank", blankID)
		if got := strings.Join(append([]string{vm.Count}, vm.Notes...), " | "); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
		if name == "uncounted" {
			golden.Check(t, "blank-uncounted", Blank(vm))
		}
	}
	golden.Check(t, "notify-none", Notify(NotifyVM{}))
}

func TestNumberOfBlankTapes(t *testing.T) {
	vm := NewBlank(3, true, "x", "y")
	if vm.Count != "3" || vm.Fewer.Value != "2" || vm.More.Value != "4" || vm.Fewer.Disabled || vm.More.Method != "PUT" || vm.More.Target != "#y" {
		t.Errorf("%+v", vm)
	}
	if vm := NewBlank(0, true, "x", "y"); vm.Count != "0" || !vm.Fewer.Disabled || vm.Fewer.Value != "0" || vm.More.Disabled {
		t.Errorf("without tapes: %+v", vm)
	}
	if vm := NewBlank(0, false, "x", "y"); vm.Count != "" || !vm.Fewer.Disabled || vm.More.Value != "1" {
		t.Errorf("nobody has counted them: %+v", vm)
	}
	vm.Notes, vm.Warn = []string{"Planned for T010.", "Buy 1 more."}, true
	golden.Check(t, "blank-tapes", BlankTapes(vm))
}

func TestDrives(t *testing.T) {
	drive := func(state drives.State, loaded *drives.Loaded) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Vendor: "HP", Model: "Ultrium 3000", Generation: 5}, State: state, Loaded: loaded}
	}
	replaced, broken := drive(drives.StateNew, nil), drive(drives.StateGone, nil)
	replaced.Version, broken.Role = 2, drives.RoleAll
	for _, tt := range []struct {
		drive drives.Drive
		want  DriveVM
	}{
		{fixture.Open(fixture.Everyday).Drives()[0], DriveVM{State: "Busy", Tone: ui.Info, Tape: "PS5 Vol. 3", Code: "T008", Job: "job #57"}},
		{drive(drives.StateIdle, nil), DriveVM{State: "Idle", Tone: ui.Ok, Tape: "No tape is in the drive"}},
		// For a while after a tape went in, and after a start of tapeshelf.
		{drive(drives.StateBusy, nil), DriveVM{State: "Busy", Tone: ui.Info, Tape: "It loads or ejects a tape, or looks at what is on it"}},
		{drive(drives.StateNeedsCleaning, &drives.Loaded{Blank: true}), DriveVM{State: "Needs cleaning", Tone: ui.Warn, Tape: "Blank tape"}},
		{drive(drives.StateNew, &drives.Loaded{Foreign: true}), DriveVM{State: "New", Tone: ui.Violet, Tape: "A tape that is not in the catalog"}},
		{replaced, DriveVM{State: "Not in use", Tone: ui.Muted, Tape: "No tape is in the drive"}},
		{drive(drives.StateGone, nil), DriveVM{State: "Not connected", Tone: ui.Muted}},
		{broken, DriveVM{State: "Not connected", Tone: ui.Bad}},
	} {
		tt.want.Name = "HP Ultrium 3000 · LTO-5"
		if got := newDrive(tt.drive, nil, golden.Now, drivesID); got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.drive.State, got, tt.want)
		}
	}
}

// calibrating is an LTO-9 drive that has been measuring a new tape for half an hour.
func calibrating() drives.Drive {
	return drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU9", Vendor: "HP", Model: "Ultrium 45000", Generation: 9}, State: drives.StateBusy, Calibrating: *at(20, 35)}
}

func TestCalibration(t *testing.T) {
	list := []drives.Drive{calibrating()}
	waits := job.Job{
		ID: 7, Title: "PS5 Vol. 1", State: job.Waiting, HoldsDrive: true, Drive: "HU9", Wait: &job.Wait{Reason: job.ReasonBlankTape, Generation: 9, Since: *at(20, 30)},
		Steps: []job.Step{{Name: job.StepFormat, State: job.StepRunning, Detail: "Insert a blank LTO-9 tape."}},
	}
	card := newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now).Cards[0]
	if card.State != "Calibrating a new tape" || card.Tone != ui.Info || !strings.Contains(card.Instruction, "since Dec 18, 20:35. That is normal") {
		t.Errorf("the card of the job: %+v", card)
	}
	golden.Check(t, "running-card-calibrating", RunningCard(newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now)))
	vm := NewDrives(list, remote.HubState{}, []job.Job{waits}, golden.Now, drivesID)
	if d := vm.Drives[0]; d.Eject.URL != "" || d.State != "Calibrating a new tape" || d.Job != "job #7" {
		t.Errorf("the drive: %+v", d)
	}
	golden.Check(t, "drives-calibrating", Drives(vm))
	waits.Drive, waits.State = "HU1", job.Running
	if card := newRunningCard([]job.Job{waits}, list, nil, nil, golden.Now).Cards[0]; card.State == "Calibrating a new tape" {
		t.Error("a job at another drive waits for the calibration")
	}
}

// A paused job keeps its drive, which the registry calls idle.
func TestDriveOfAPausedJob(t *testing.T) {
	list := []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "HU1"}, State: drives.StateIdle}, {DriveInfo: tape.DriveInfo{Serial: "HU2"}, State: drives.StateIdle}}
	jobs := []job.Job{{ID: 7, State: job.Paused, Drive: "HU1", HoldsDrive: true}, {ID: 8, State: job.Paused, Drive: "HU2"}}
	vm := NewDrives(list, remote.HubState{}, jobs, golden.Now, drivesID)
	if d := vm.Drives[0]; d.State != "Paused" || d.Job != "job #7" {
		t.Errorf("the drive of a paused job: %+v", d)
	}
	if d := vm.Drives[1]; d.State != "Idle" || d.Job != "" {
		t.Errorf("a drive that the paused job has left: %+v", d)
	}
}

// One drive writes a copy while the other one reads the original.
func TestTwoDrivesOfAJob(t *testing.T) {
	list := []drives.Drive{
		{DriveInfo: tape.DriveInfo{Serial: "HU1", Generation: 5}, State: drives.StateBusy, Job: 7, Loaded: &drives.Loaded{Tape: "T106"}},
		{DriveInfo: tape.DriveInfo{Serial: "HU2", Generation: 5}, State: drives.StateBusy, Job: 7, Loaded: &drives.Loaded{Tape: "T006"}},
	}
	copying := running(t, func(j *job.Job) {
		j.ID, j.Drive, j.SecondDrive = 7, "HU1", "HU2"
		j.Steps = []job.Step{{Name: job.StepWrite, State: job.StepRunning}, {Name: job.StepVerify, State: job.StepPending}}
	})
	states := func(j job.Job) string {
		vm := NewDrives(list, remote.HubState{}, []job.Job{j}, golden.Now, drivesID)
		return vm.Drives[0].State + ", " + vm.Drives[1].State + ", " + vm.Drives[1].Job
	}
	if got := states(copying); got != "Writing, Reading, job #7" {
		t.Errorf("the drives say %q", got)
	}
	if c := newRunningCard([]job.Job{copying}, list, nil, nil, golden.Now).Cards[0]; !strings.Contains(c.Meta, "drive HU1, and HU2 reads for it") {
		t.Errorf("the card says %q", c.Meta)
	}
	list[0].State, list[0].Job, list[1].State, list[1].Job = drives.StateIdle, 0, drives.StateIdle, 0
	copying.State = job.Paused
	if got := states(copying); got != "Paused, Paused, job #7" {
		t.Errorf("after a pause, the drives say %q", got)
	}
	if c := newCard(copying, app.JobTime{}, false, golden.Now); c.Note != "Both drives are kept for this job, so no other job starts on them." {
		t.Errorf("after a pause, the card says %q", c.Note)
	}
	copying.State, copying.Wait = job.Waiting, &job.Wait{Reason: job.ReasonDrive, Drive: "HU2"}
	if c := newCard(copying, app.JobTime{}, false, golden.Now); !strings.HasPrefix(c.Instruction, "The drive HU2 does not answer. It reads the tape that is copied.") {
		t.Errorf("without the second drive, the card says %q", c.Instruction)
	}
}

// A tape can be ejected unless a job needs it in the drive.
func TestEject(t *testing.T) {
	loaded := &drives.Loaded{Blank: true}
	drive := func(state drives.State, job int64, l *drives.Loaded) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU 1"}, State: state, Job: job, Loaded: l}
	}
	holds := func(s job.State) []job.Job { return []job.Job{{ID: 7, State: s, Drive: "HU 1", HoldsDrive: true}} }
	for name, tt := range map[string]struct {
		drive drives.Drive
		jobs  []job.Job
		want  bool
	}{
		"a tape":              {drive(drives.StateIdle, 0, loaded), nil, true},
		"no tape":             {drive(drives.StateIdle, 0, nil), nil, false},
		"a drive that is off": {drive(drives.StateGone, 0, loaded), nil, false},
		"a job runs":          {drive(drives.StateBusy, 7, loaded), holds(job.Running), false},
		"a job is paused":     {drive(drives.StateIdle, 0, loaded), holds(job.Paused), false},
		"a job wants another": {drive(drives.StateIdle, 0, loaded), holds(job.Waiting), true},
		"a job has begun":     {drive(drives.StateIdle, 0, loaded), holds(job.Running), false},
		"the drive is dirty":  {drive(drives.StateNeedsCleaning, 0, loaded), nil, true},
	} {
		eject := NewDrives([]drives.Drive{tt.drive}, remote.HubState{}, tt.jobs, golden.Now, drivesID).Drives[0].Eject
		if (eject.URL == "/drives/HU%201/eject") != tt.want {
			t.Errorf("%s: the button is %+v", name, eject)
		}
	}
}

// Every page has these words about a tape that comes out by itself.
func TestLeaves(t *testing.T) {
	drive := drives.Drive{DriveInfo: tape.DriveInfo{Serial: "HU 1"}, State: drives.StateIdle}
	if got := newLeaves(drive, golden.Now, drivesID); got != (LeavesVM{}) {
		t.Errorf("an empty drive: %+v", got)
	}
	for text, leaving := range map[string]drives.Leaving{
		"": {},
		"Comes out at 21:54, because no job needs it.":                                  {At: golden.Now.Add(30 * time.Minute)},
		"Comes out on Dec 19, 21:24, because no job needs it.":                          {At: golden.Now.Add(24 * time.Hour)},
		"Stays in until you eject it.":                                                  {Kept: true},
		"No job needs this tape, but the drive did not give it out. Eject it yourself.": {Stuck: true},
	} {
		drive.Loaded = &drives.Loaded{Blank: true, Stay: "abc", Leaving: leaving}
		got := newLeaves(drive, golden.Now, drivesID)
		if got.Text != text {
			t.Errorf("%+v: %q, want %q", leaving, got.Text, text)
		}
		want := ui.Action{}
		if !leaving.At.IsZero() {
			want = ui.Action{Label: "Keep it in", Of: "HU 1", URL: "/drives/HU%201/keep", Target: "#jobs-drives", Name: "stay", Value: "abc", Key: "tape", Size: ui.Size32}
		}
		if got.Keep != want {
			t.Errorf("%+v: the button is %+v, want %+v", leaving, got.Keep, want)
		}
	}
	drive.Loaded.Leaving = drives.Leaving{At: golden.Now.Add(30 * time.Minute)}
	golden.Check(t, "drives-leaving", Drives(NewDrives([]drives.Drive{drive}, remote.HubState{}, nil, golden.Now, drivesID)))
}

// The sample data and the golden tests mean the same evening.
func TestSampleTime(t *testing.T) {
	if !fixture.Now.Equal(golden.Now) {
		t.Errorf("the sample data is from %v, the golden tests are from %v", fixture.Now, golden.Now)
	}
}

// The running card says that its end is told, with the rule of app.Notices: a job that takes
// longer than the setting.
func TestToldWhenDone(t *testing.T) {
	t.Parallel()
	if toldAfter(nil) != nil || toldAfter([]app.Messages{{Channel: notify.Email, Events: []config.NotifyEvent{config.EventWeeklySummary}}}) != nil {
		t.Error("nobody is told, but the card says so")
	}
	ten := 10 * time.Minute
	told := toldAfter([]app.Messages{{Channel: notify.Email}, {Channel: notify.Ntfy, Events: []config.NotifyEvent{config.EventProblem, config.EventJobFinished}, Longer: ten}})
	if told == nil || *told != ten {
		t.Fatalf("the rule is %v", told)
	}
	j := running(t, func(*job.Job) {}) // began 11 minutes ago
	left := app.JobTime{Write: 5 * time.Minute, Verify: 10 * time.Minute}
	for name, tt := range map[string]struct {
		left app.JobTime
		told *time.Duration
		want string
	}{
		"told":         {left, told, "Started Dec 18, 21:13. No tape change needed. Done in about 15 min with read-back; you get a notification."},
		"nobody":       {left, nil, "Started Dec 18, 21:13. No tape change needed. Done in about 15 min with read-back."},
		"too short":    {app.JobTime{Write: time.Minute}, new(30 * time.Minute), "Started Dec 18, 21:13. No tape change needed. Done in about 1 min."},
		"nobody knows": {app.JobTime{}, told, "Started Dec 18, 21:13."},
	} {
		c := newRunningCard([]job.Job{j}, nil, map[int64]app.JobTime{j.ID: tt.left}, tt.told, golden.Now).Cards[0]
		if c.Note != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", name, c.Note, tt.want)
		}
	}
}

// The drive says how much room its tape had before the job that writes to it, and has after.
func TestRoomInTheDrive(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		room app.TapeRoom
		want string
	}{
		{app.TapeRoom{Free: 350e9, Known: true, Writing: true, Before: 350e9, After: 254e9}, "350 GB free before this job, 254 GB after"},
		{app.TapeRoom{Free: 350e9, Known: true}, "350 GB free"},
		{app.TapeRoom{}, ""},
	} {
		if got := roomOf(tt.room); got != tt.want {
			t.Errorf("%+v: %q, want %q", tt.room, got, tt.want)
		}
	}
}

// While a job waits, its card names the tape to insert and no other one.
func TestNamesTheTapeToInsert(t *testing.T) {
	two := []string{"T001", "T002"}
	copies := []string{"T001", "T101"}
	for name, tt := range map[string]struct {
		tapes        []string
		index, count int
		wait         *job.Wait
		want         string
	}{
		"a restore reads the first":                {two, 1, 2, nil, "T001 · tape 1 of 2"},
		"a restore reads the second":               {two, 2, 2, nil, "T002 · tape 2 of 2"},
		"a restore asks for the first":             {two, 1, 2, &job.Wait{Reason: job.ReasonTape, Tape: "T001"}, "T001 · tape 1 of 2"},
		"a restore asks for the second":            {two, 2, 2, &job.Wait{Reason: job.ReasonTape, Tape: "T002"}, "T002 · tape 2 of 2"},
		"after a wrong tape":                       {two, 1, 2, &job.Wait{Reason: job.ReasonTape, Tape: "T001", WrongTape: "PS4", WrongNumber: "T002"}, "T001 · tape 1 of 2"},
		"it waits for the drive":                   {two, 1, 2, &job.Wait{Reason: job.ReasonDrive}, "T001 · tape 1 of 2"},
		"an archive needs its second tape":         {two, 2, 3, &job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, "T002 · tape 2 of 3"},
		"a copy from before an update":             {copies, 0, 0, nil, "T001 · T101"},
		"a copy asks for the original":             {copies, 0, 0, &job.Wait{Reason: job.ReasonTape, Tape: "T001"}, "T001"},
		"a copy asks for the new tape":             {copies, 0, 0, &job.Wait{Reason: job.ReasonTape, Tape: "T101"}, "T101"},
		"a copy asks for a blank tape":             {copies, 0, 0, &job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, ""},
		"a copy asks whether it may erase":         {copies, 0, 0, &job.Wait{Reason: job.ReasonDecision, Otherwise: job.ReasonBlankTape}, ""},
		"two drives, both tapes are missing":       {copies, 0, 0, &job.Wait{Reason: job.ReasonTape, Tape: "T101", Drive: "A", Also: &job.Wanted{Reason: job.ReasonTape, Tape: "T001", Drive: "B"}}, "T101 · T001"},
		"two drives, a blank one and the original": {copies, 0, 0, &job.Wait{Reason: job.ReasonBlankTape, Drive: "A", Also: &job.Wanted{Reason: job.ReasonTape, Tape: "T001", Drive: "B"}}, "T001"},
		"two drives, only the original":            {copies, 0, 0, &job.Wait{Reason: job.ReasonTape, Tape: "T001", Drive: "B"}, "T001"},
	} {
		j := running(t, func(j *job.Job) {
			if j.Tapes, j.TapeIndex, j.TapeCount = tt.tapes, tt.index, tt.count; tt.wait != nil {
				j.State, j.Wait = job.Waiting, tt.wait
			}
		})
		want := "job #57"
		if tt.want != "" {
			want += " · " + tt.want
		}
		if c := newCard(j, app.JobTime{}, false, golden.Now); c.Meta != want {
			t.Errorf("%s: %q, want %q", name, c.Meta, want)
		}
	}
	// A copy says which of its tapes it uses, also while nothing moves. The tape to insert wins.
	for _, tt := range []struct {
		state job.State
		wait  *job.Wait
		uses  []string
		want  string
	}{
		{job.Running, nil, []string{"T001"}, "job #57 · T001"},
		{job.Running, nil, []string{"T101"}, "job #57 · T101"},
		{job.Running, nil, copies, "job #57 · T001 · T101"},
		{job.Paused, nil, []string{"T101"}, "job #57 · T101"},
		{job.Stopped, nil, []string{"T001"}, "job #57 · T001"},
		{job.Waiting, &job.Wait{Reason: job.ReasonDrive}, []string{"T101"}, "job #57 · T101"},
		{job.Waiting, &job.Wait{Reason: job.ReasonTape, Tape: "T101"}, []string{"T001"}, "job #57 · T101"},
		{job.Waiting, &job.Wait{Reason: job.ReasonBlankTape, Generation: 5}, []string{"T101"}, "job #57"},
	} {
		j := running(t, func(j *job.Job) {
			j.Tapes, j.TapeIndex, j.TapeCount, j.Present, j.State, j.Wait = copies, 0, 0, tt.uses, tt.state, tt.wait
		})
		if c := newCard(j, app.JobTime{}, false, golden.Now); c.Meta != tt.want {
			t.Errorf("%s %+v with %v: %q, want %q", tt.state, tt.wait, tt.uses, c.Meta, tt.want)
		}
	}
}
