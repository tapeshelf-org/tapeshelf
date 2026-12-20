package jobs

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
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
		"snoozed":    waiting(job.Wait{Reason: job.ReasonTape, Tape: "T006", Since: *at(20, 55), SnoozedUntil: at(22, 30)}, ""),
		"own-tape":   waiting(job.Wait{Reason: job.ReasonTape}, ""),
		"drive":      waiting(job.Wait{Reason: job.ReasonDrive, Since: *at(20, 55)}, ""),
		"source":     waiting(job.Wait{Reason: job.ReasonSource}, ""),
		"cleaning":   waiting(job.Wait{Reason: job.ReasonCleaning}, ""),
		"decision":   waiting(job.Wait{Reason: job.ReasonDecision}, ""),
	}
}

func TestFragments(t *testing.T) {
	for name, j := range states(t) {
		golden.Check(t, "running-card-"+name, RunningCard(newRunningCard([]job.Job{j}, nil, golden.Now)))
	}
	golden.Check(t, "running-card-none", RunningCard(newRunningCard(nil, nil, golden.Now)))
	golden.Check(t, "queue-empty", Queue(newQueue(nil, golden.Now)))
	golden.Check(t, "done-empty", Done(newDone(paging.Page[job.Job]{}, golden.Now)))
	golden.Check(t, "drives-none", Drives(NewDrives(nil, nil, golden.Now)))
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
		"snoozed":    {"Waiting for a tape", ui.Warn, "Insert T006.", "60 of 96 GB", "Waiting since Dec 18, 20:55. You will be reminded on Dec 18, 22:30. The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"own-tape":   {"Waiting for a tape", ui.Warn, "Insert the tape of this job.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"drive":      {"Waiting for the drive", ui.Warn, "The drive does not answer. The job goes on by itself when it is back.", "60 of 96 GB", "Waiting since Dec 18, 20:55. The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"source":     {"Waiting for a folder", ui.Warn, "A folder on the NAS cannot be read. The job goes on by itself when it is back.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"cleaning":   {"Waiting for a cleaning", ui.Warn, "Insert a cleaning cartridge. The job goes on by itself after it.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
		"decision":   {"Waiting for your decision", ui.Warn, "The job cannot decide by itself how to go on.", "60 of 96 GB", "The drive is kept for this job, so no other job starts on it.", "Skip, run the next job, Remind me in 1 h, Cancel job"},
	} {
		c := newCard(all[name], golden.Now)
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
		if forTape := name == "blank-tape" || name == "snoozed" || name == "own-tape"; (c.InsertURL == "/jobs/57/insert-tape") != forTape {
			t.Errorf("%s: the link to the page about the tape is %q", name, c.InsertURL)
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
		golden.Check(t, "running-card-"+name, RunningCard(newRunningCard([]job.Job{j}, nil, golden.Now)))
	}
	asks, warned := newCard(cards["summary"], golden.Now), newCard(cards["summary-warning"], golden.Now)
	if asks.Amounts != "nothing is written yet · 630 GB to write" || asks.Percent != "0%" || asks.Steps[0].Title != "Summary" || asks.Steps[0].ShowBar ||
		asks.Steps[3].Detail != "Starts as soon as the exporter has answered, or its time is up" {
		t.Errorf("while it asks, the card is %+v", asks)
	}
	if warned.Steps[0].State != ui.StepWarned || warned.Steps[1].State != ui.StepDone || !warned.Steps[3].ShowBar {
		t.Errorf("without an answer, the card is %+v", warned)
	}
	second := cards["summary-warning"]
	second.Steps = append(slices.Clone(second.Steps), job.Step{Name: job.StepPlan, State: job.StepRunning})
	if got := newCard(second, golden.Now).Steps; len(got) != 1 || got[0].Title != "Plan" {
		t.Errorf("with the second tape, the steps are %+v", got)
	}
}

// The numbers come only from what the job knows.
func TestCardWithLittleInformation(t *testing.T) {
	c := newCard(job.Job{ID: 5, Title: "Test of the drive", State: job.Running}, golden.Now)
	if c.HasProgress || c.Meta != "job #5" || c.Note != "" || len(c.Steps) != 0 {
		t.Errorf("%+v", c)
	}
	// A drive test has no collection, so its data does not come from the NAS.
	test := running(t, func(j *job.Job) { j.Collection = "" })
	if c := newCard(test, golden.Now); c.Amounts != "60 of 96 GB · 108 MB/s · about 6 min left" {
		t.Errorf("a drive test says %q", c.Amounts)
	}
	// The next step has not begun, and 100% would look as if the job were done.
	between := running(t, func(j *job.Job) {
		j.State, j.Steps[1].State, j.Progress.Done = job.Paused, job.StepDone, j.Progress.Total
	})
	if c := newCard(between, golden.Now); c.HasProgress {
		t.Errorf("between two steps it says %s", c.Percent)
	}
	waiting := running(t, func(j *job.Job) { j.State, j.Wait = job.Waiting, nil })
	if c := newCard(waiting, golden.Now); c.State != "Waiting for your decision" {
		t.Errorf("without a reason: %q", c.State)
	}
}

func TestSteps(t *testing.T) {
	done := newStep(job.Step{Name: job.StepVerify, State: job.StepDone, Rate: 108e6}, job.Job{})
	if done.State != ui.StepDone || done.Title != "Read back and compare sha256" || done.Aside != "108 MB/s" {
		t.Errorf("%+v", done)
	}
	for name, want := range map[string]string{
		job.StepPlan: "Plan", job.StepFormat: "Format the tape", job.StepRead: "Read from the tape", job.StepWrite: "Write to T008",
		job.StepFinalize: "Finish", "polish": "polish",
	} {
		if got := stepTitle(name, []string{"T008"}); got != want {
			t.Errorf("the step %s is called %q, want %q", name, got, want)
		}
	}
	if got := stepTitle(job.StepWrite, []string{"T006", "T106"}); got != "Write to the tape" {
		t.Errorf("with two tapes: %q", got)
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
	c := newCard(j, golden.Now)
	var titles []string
	for _, s := range c.Steps {
		titles = append(titles, s.Title)
	}
	if got, want := strings.Join(titles, ", "), "Plan, Format the tape, Write to T010, Read back and compare sha256, Finish"; got != want {
		t.Errorf("steps: %s, want %s", got, want)
	}
	if want := "job #57 · T010 · tape 2 of 3"; c.Meta != want {
		t.Errorf("%q, want %q", c.Meta, want)
	}
	// The plan for the next tape is still to come.
	j.Steps = append(j.Steps[:4], step(job.StepPlan, job.StepPending))
	if c := newCard(j, golden.Now); len(c.Steps) != 5 {
		t.Errorf("%d steps between two tapes", len(c.Steps))
	}

	r := waitsFor(t, func(r *app.TapeRequest) { r.Job.TapeIndex, r.Job.TapeCount = 2, 3 })
	if got, want := newRequest(r, golden.Now).Meta, "job #2 · tape 2 of 3"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSeveralDrives(t *testing.T) {
	second := running(t, func(j *job.Job) { j.ID, j.Title, j.Drive, j.Tapes, j.State = 58, "Photos", "HU2", nil, job.Paused })
	vm := newRunningCard([]job.Job{running(t, func(*job.Job) {}), second}, nil, golden.Now)
	if len(vm.Cards) != 2 || vm.Cards[0].Meta != "job #57 · T008 · drive HU10427XJK" || vm.Cards[1].Meta != "job #58 · drive HU2" {
		t.Errorf("%+v", vm.Cards)
	}
	if want := "PS5: 2 new items → Vol. 3: Running. Photos: Paused."; vm.Status != want {
		t.Errorf("screen readers hear %q, want %q", vm.Status, want)
	}
	golden.Check(t, "running-card-two", RunningCard(vm))
}

func TestQueue(t *testing.T) {
	jobs := sampleJobs(t, ahead...)
	// Somebody has resumed one job on the drive and one that had left it.
	resumed := job.Job{ID: 50, Title: "Photos", State: job.Queued, StartedAt: at(20, 0), HoldsDrive: true}
	aside := job.Job{ID: 51, Title: "Docs", State: job.Queued, StartedAt: at(20, 0), Position: 5}
	vm := newQueue(slices.Concat([]job.Job{resumed}, jobs, []job.Job{aside}), golden.Now)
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
		{"1 · Family archive · Vol. 1 → new tape T010", "added by mikolaj", "next · T010", "up (off), down", "Remove /jobs/58"},
		{"2 · Retro Games · Vol. 2 → new tape T011", "added by itself", "T011", "up, down", "Remove /jobs/59"},
		{"3 · Copy 2 of PS5 Vol. 2 → new tape T106", "added by itself", "T006 + T106", "up, down", "Remove /jobs/60"},
		{"4 · Projects & docs · snapshot", "Dec 30, 02:00 · added by itself", "scheduled", "", "Run now /jobs/61/run-now, Remove /jobs/61"},
		{"5 · Docs", "", "", "up, down (off)", "Cancel job /jobs/51/cancel"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("the queue has\n%+v, want\n%+v", got, want)
	}
	only := newQueue(jobs[:1], golden.Now).Rows[0].Moves
	if !only[0].Disabled || !only[1].Disabled {
		t.Error("the only job can be moved")
	}
}

func TestDone(t *testing.T) {
	jobs := sampleJobs(t, finished...)
	if vm := newDone(paging.Page[job.Job]{Items: jobs}, golden.Now); len(vm.Rows) != 5 || vm.HistoryURL != "" {
		t.Errorf("%d rows, and the link to the history is %q", len(vm.Rows), vm.HistoryURL)
	}
	// 30 days later, the jobs are only in the history.
	if vm := newDone(paging.Page[job.Job]{Items: jobs}, golden.Now.AddDate(0, 0, 30)); len(vm.Rows) != 0 || vm.HistoryURL != "/jobs/history" {
		t.Errorf("30 days later: %+v", vm)
	}
	if vm := newDone(paging.Page[job.Job]{Items: jobs, Next: "more"}, golden.Now); vm.HistoryURL != "/jobs/history" {
		t.Errorf("with more jobs than fit: the link is %q", vm.HistoryURL)
	}
	for _, tt := range []struct {
		job  job.Job
		want DoneRowVM
	}{
		{job.Job{State: job.Done, StartedAt: at(20, 0), FinishedAt: at(20, 4)}, DoneRowVM{When: "Dec 18", What: "took 4 min", Result: "✓ done", Tone: ui.Ok, LogURL: "/jobs/0/log"}},
		{job.Job{Kind: "check", State: job.Done, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepVerify, State: job.StepDone, Detail: "T001 has failed its check."}}},
			DoneRowVM{When: "Dec 18", What: "T001 has failed its check.", Result: "finished", Tone: ui.Muted, LogURL: "/jobs/0/log"}},
		{job.Job{State: job.Cancelled, FinishedAt: at(20, 4)}, DoneRowVM{When: "Dec 18", Result: "cancelled", LogURL: "/jobs/0/log"}},
		{job.Job{State: job.Failed, FinishedAt: at(20, 4), Steps: []job.Step{{Name: job.StepWrite, State: job.StepFailed, Detail: "The tape is damaged."}, {Name: job.StepVerify}}},
			DoneRowVM{When: "Dec 18", What: "The tape is damaged.", Result: "✕ failed", Tone: ui.Bad, LogURL: "/jobs/0/log"}},
	} {
		if got := newDoneRow(tt.job, golden.Now); got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.job.State, got, tt.want)
		}
	}
}

func TestDrives(t *testing.T) {
	drive := func(state drives.State, loaded *drives.Loaded) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Model: "Ultrium 3000", Generation: 5}, State: state, Loaded: loaded}
	}
	replaced, broken := drive(drives.StateNew, nil), drive(drives.StateGone, nil)
	replaced.Version, broken.Role = 2, drives.RoleAll
	for _, tt := range []struct {
		drive drives.Drive
		want  DriveVM
	}{
		{fixture.Open(fixture.Everyday).Drives()[0], DriveVM{State: "Busy", Tone: ui.Info, Tape: "PS5 Vol. 3", Code: "T008", Job: "used by job #57"}},
		{drive(drives.StateIdle, nil), DriveVM{State: "Idle", Tone: ui.Ok, Tape: "No tape is in the drive"}},
		{drive(drives.StateNeedsCleaning, &drives.Loaded{Blank: true}), DriveVM{State: "Needs cleaning", Tone: ui.Warn, Tape: "Blank tape"}},
		{drive(drives.StateNew, &drives.Loaded{Foreign: true}), DriveVM{State: "New", Tone: ui.Violet, Tape: "A tape that is not in the catalog"}},
		{replaced, DriveVM{State: "Not in use", Tone: ui.Muted, Tape: "No tape is in the drive"}},
		{drive(drives.StateGone, nil), DriveVM{State: "Not connected", Tone: ui.Muted}},
		{broken, DriveVM{State: "Not connected", Tone: ui.Bad}},
	} {
		tt.want.Model = "LTO-5 · Ultrium 3000"
		if got := newDrive(tt.drive, 0, golden.Now); got != tt.want {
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
	card := newRunningCard([]job.Job{waits}, list, golden.Now).Cards[0]
	if card.State != "Calibrating a new tape" || card.Tone != ui.Info || !strings.Contains(card.Instruction, "since Dec 18, 20:35. That is normal") {
		t.Errorf("the card of the job: %+v", card)
	}
	golden.Check(t, "running-card-calibrating", RunningCard(newRunningCard([]job.Job{waits}, list, golden.Now)))
	vm := NewDrives(list, []job.Job{waits}, golden.Now)
	if d := vm.Drives[0]; d.Eject.URL != "" || d.State != "Calibrating a new tape" || d.Job != "kept for job #7" {
		t.Errorf("the drive: %+v", d)
	}
	golden.Check(t, "drives-calibrating", Drives(vm))
	waits.Drive, waits.State = "HU1", job.Running
	if card := newRunningCard([]job.Job{waits}, list, golden.Now).Cards[0]; card.State == "Calibrating a new tape" {
		t.Error("a job at another drive waits for the calibration")
	}
}

// A paused job keeps its drive, which the registry calls idle.
func TestDriveOfAPausedJob(t *testing.T) {
	list := []drives.Drive{{DriveInfo: tape.DriveInfo{Serial: "HU1"}, State: drives.StateIdle}, {DriveInfo: tape.DriveInfo{Serial: "HU2"}, State: drives.StateIdle}}
	jobs := []job.Job{{ID: 7, State: job.Paused, Drive: "HU1", HoldsDrive: true}, {ID: 8, State: job.Paused, Drive: "HU2"}}
	vm := NewDrives(list, jobs, golden.Now)
	if d := vm.Drives[0]; d.State != "Busy" || d.Job != "kept for job #7" {
		t.Errorf("the drive of a paused job: %+v", d)
	}
	if d := vm.Drives[1]; d.State != "Idle" || d.Job != "" {
		t.Errorf("a drive that the paused job has left: %+v", d)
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
		eject := NewDrives([]drives.Drive{tt.drive}, tt.jobs, golden.Now).Drives[0].Eject
		if (eject.URL == "/drives/HU%201/eject") != tt.want {
			t.Errorf("%s: the button is %+v", name, eject)
		}
	}
}

// The sample data and the golden tests mean the same evening.
func TestSampleTime(t *testing.T) {
	if !fixture.Now.Equal(golden.Now) {
		t.Errorf("the sample data is from %v, the golden tests are from %v", fixture.Now, golden.Now)
	}
}
