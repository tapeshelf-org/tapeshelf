package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// PageVM has the fragments, which load themselves.
type PageVM struct {
	Shell                            layout.ShellVM
	RunningCard, Queue, Done, Drives templ.Component
	NotQueued, Problems              templ.Component
}

// RunningCardVM has a card for every job that has begun and not ended: one for each
// drive at most, and those that the user has put aside.
type RunningCardVM struct {
	Status string // one sentence for each job, read out when it changes
	Cards  []CardVM
}

type CardVM struct {
	ID, Title, Meta string
	State           string
	Tone            ui.Tone
	Box             ui.BoxKind
	Instruction     string // what the user has to do; empty for nothing
	HasProgress     bool
	Pct             int
	Percent         string
	Amounts         string // "60 of 96 GB · 108 MB/s from the NAS · about 6 min left"
	BarLabel        string
	Fill            ui.Fill
	Steps           []StepVM
	Note            string
	InsertURL       string // the page about the tape that the job waits for, or ""
	Actions         []ui.Action
}

type StepVM struct {
	ui.StepProps
	Detail  string
	ShowBar bool
}

// QueueVM is what comes next.
type QueueVM struct{ Rows []QueueRowVM }

type QueueRowVM struct {
	ID, Title, Caption string
	Pill               string // empty for none
	Tone               ui.Tone
	Moves, Actions     []ui.Action
}

// DoneVM is the newest part of the history.
type DoneVM struct {
	Rows       []DoneRowVM
	HistoryURL string
}

type DoneRowVM struct {
	When, Title, What, Result string
	Tone                      ui.Tone
	LogURL                    string
}

// HistoryVM is one page of the whole history.
type HistoryVM struct {
	Shell    layout.ShellVM
	Rows     []DoneRowVM
	OlderURL string // empty on the last page
}

// DrivesVM has all drives.
type DrivesVM struct{ Drives []DriveVM }

type DriveVM struct {
	Model, State string
	Tone         ui.Tone
	Tape, Code   string // Code is the number of the tape, such as "T008"
	Job          string
	Note         string // what is going on, if that needs an explanation
	// Eject has no URL if there is no tape, or if a job uses it.
	Eject ui.Action
}

func newRunningCard(jobs []job.Job, list []drives.Drive, now time.Time) RunningCardVM {
	if len(jobs) == 0 {
		return RunningCardVM{Status: copy.JobsNone}
	}
	var vm RunningCardVM
	var states []string
	for _, j := range jobs {
		c := newCard(j, now)
		if len(jobs) > 1 && j.Drive != "" {
			c.Meta += " · " + copy.JobOnDrive(j.Drive)
		}
		if i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == j.Drive }); i >= 0 && j.HoldsDrive && !j.Cancelling {
			if note := Calibrates(list[i], now); note != "" {
				c.State, c.Tone, c.Instruction = copy.DriveCalibrating, ui.Info, note
			}
		}
		vm.Cards = append(vm.Cards, c)
		states = append(states, copy.JobStatus(c.Title, c.State))
	}
	vm.Status = strings.Join(states, " ")
	return vm
}

func newCard(j job.Job, now time.Time) CardVM {
	number := strconv.FormatInt(j.ID, 10)
	c := CardVM{
		ID: runningCardID + "-" + number, Title: j.Title, Meta: copy.JobMeta(number, whichTape(j)...),
		BarLabel: copy.JobProgress(j.Title),
	}
	act := func(label, url string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, URL: url, Target: "#" + runningCardID}
	}
	pause, resume := act(copy.JobPause, routes.JobPause(j.ID)), act(copy.JobResume, routes.JobResume(j.ID))
	cancel := act(copy.JobCancel, routes.JobCancel(j.ID))
	cancel.Confirm = copy.JobCancelAsk(j.Title)

	c.State, c.Tone = StateOf(j)

	moving := false // the amounts change
	switch j.State {
	case job.Running:
		moving = true
		if j.StartedAt != nil {
			c.Note = copy.JobStarted(format.DateTime(*j.StartedAt, now))
		}
		c.Actions = []ui.Action{pause, cancel}
	case job.Pausing:
		moving = true
		c.Note = copy.JobPausesSoon
		pause.Label, pause.Busy = copy.JobPauseBusy, true
		resume.Label = copy.JobKeepRunning
		c.Actions = []ui.Action{pause, resume, cancel}
	case job.Waiting:
		_, c.Instruction = waitingFor(j)
		c.Box, c.Fill = ui.BoxWarn, ui.FillGrey
		c.Note = waitNote(j, now)
		if waitsForTape(j) {
			c.InsertURL = routes.JobInsertTape(j.ID)
		}
		c.Actions = append(waitButtons(j, runningCardID), cancel)
	case job.Paused:
		c.Fill = ui.FillGrey
		c.Note = driveNote(j)
		resume.Kind = ui.BtnPrimary
		c.Actions = []ui.Action{resume, cancel}
		if j.HoldsDrive {
			c.Actions = []ui.Action{resume, act(copy.JobSkip, routes.JobSkip(j.ID)), cancel}
		}
	default: // job.Stopped
		c.Box, c.Fill = ui.BoxBad, ui.FillGrey
		c.Instruction = currentDetail(j)
		c.Note = copy.JobLeftDrive
		c.Actions = []ui.Action{resume, cancel}
	}
	if j.Cancelling {
		c.Note, c.InsertURL = copy.JobEndsSoon, ""
		cancel.Label, cancel.Busy = copy.JobCancelBusy, true
		c.Actions = []ui.Action{cancel}
	}

	asks := CurrentStep(j).Name == job.StepSummary
	// Between two steps, the progress is still that of the step before.
	if p := j.Progress; p != nil && p.Total.Bytes > 0 && CurrentStep(j).Name != "" {
		c.HasProgress = true
		c.Pct = format.Percent(p.Done.Bytes, p.Total.Bytes)
		c.Percent = strconv.Itoa(c.Pct) + "%"
		amounts := []string{format.BytesOf(p.Done.Bytes, p.Total.Bytes)}
		if moving && p.Rate > 0 {
			rate := format.Rate(p.Rate)
			if CurrentStep(j).Name == job.StepWrite && j.Collection != "" {
				rate = copy.JobRateFromNAS(rate)
			}
			amounts = append(amounts, rate)
		}
		if moving && p.Remaining > 0 {
			amounts = append(amounts, copy.JobLeft(format.About(p.Remaining)))
		}
		c.Amounts = strings.Join(amounts, " · ")
		if asks {
			c.Amounts = copy.JobNothingWritten(format.Bytes(p.Total.Bytes))
		}
	}
	for _, s := range stepsNow(j) {
		step := newStep(s, j)
		if step.State == ui.StepCurrent {
			step.ShowBar = c.HasProgress && !asks
			if step.Detail == c.Instruction {
				step.Detail = "" // it is above, where the user looks first
			}
		}
		if asks && s.Name == job.StepWrite {
			step.Detail = copy.JobAfterSummary
		}
		c.Steps = append(c.Steps, step)
	}
	return c
}

// StateOf returns the state of a job that has begun and not ended, in words.
func StateOf(j job.Job) (state string, tone ui.Tone) {
	if j.Cancelling {
		return copy.JobCancelling, ui.Warn
	}
	switch j.State {
	case job.Running:
		return copy.JobRunning, ui.Info
	case job.Pausing:
		return copy.JobPausing, ui.Info
	case job.Waiting:
		state, _ = waitingFor(j)
		return state, ui.Warn
	case job.Paused:
		return copy.JobPaused, ""
	default: // job.Stopped
		return copy.JobStopped, ui.Bad
	}
}

// CurrentStep returns the step that has begun and is not over, or an empty one.
func CurrentStep(j job.Job) job.Step {
	i := slices.IndexFunc(j.Steps, func(s job.Step) bool { return s.State == job.StepRunning })
	if i < 0 {
		return job.Step{}
	}
	return j.Steps[i]
}

func currentDetail(j job.Job) string { return CurrentStep(j).Detail }

// waitingFor returns the state in words and what the user has to do. The step knows
// that best, such as which cartridge it needs.
func waitingFor(j job.Job) (state, instruction string) {
	w := j.Wait
	if w == nil {
		w = &job.Wait{}
	}
	switch w.Reason {
	case job.ReasonTape:
		state, instruction = copy.JobWaitsForTape, copy.JobInsertOwnTape
		if w.Tape != "" {
			instruction = copy.JobInsertTape(w.Tape)
		}
	case job.ReasonBlankTape:
		state, instruction = copy.JobWaitsForTape, copy.JobInsertBlank(format.Generation(w.Generation))
	case job.ReasonDrive:
		state, instruction = copy.JobWaitsForDrive, copy.JobConnectDrive
	case job.ReasonSource:
		state, instruction = copy.JobWaitsForSource, copy.JobFindSource
	case job.ReasonCleaning:
		state, instruction = copy.JobWaitsForClean, copy.JobCleanDrive
	default: // job.ReasonDecision
		state, instruction = copy.JobWaitsForAnswer, copy.JobDecide
		if w.Answer != "" {
			instruction = copy.JobAnswered
		}
	}
	return state, cmp.Or(currentDetail(j), instruction)
}

func waitNote(j job.Job, now time.Time) string {
	var parts []string
	if w := j.Wait; w != nil {
		if !w.Since.IsZero() {
			parts = append(parts, copy.JobWaitsSince(format.DateTime(w.Since, now)))
		}
		if w.SnoozedUntil != nil {
			parts = append(parts, copy.JobRemindsAt(format.DateTime(*w.SnoozedUntil, now)))
		}
	}
	return strings.Join(append(parts, driveNote(j)), " ")
}

func driveNote(j job.Job) string {
	if j.HoldsDrive {
		return copy.JobHoldsDrive
	}
	return copy.JobLeftDrive
}

func newStep(s job.Step, j job.Job) StepVM {
	vm := StepVM{StepProps: ui.StepProps{Title: stepTitle(s.Name, j.PresentTapes()), State: ui.StepTodo}, Detail: s.Detail}
	switch s.State {
	case job.StepRunning:
		vm.State = ui.StepCurrent
	case job.StepDone:
		vm.State = ui.StepDone
		if s.Rate > 0 {
			vm.Aside = format.Rate(s.Rate)
		}
		if s.Warning {
			vm.State = ui.StepWarned
		}
	}
	return vm
}

// whichTape returns such as "T010" and "tape 2 of 3".
func whichTape(j job.Job) []string {
	where := slices.Clone(j.PresentTapes())
	if j.TapeCount > 1 {
		where = append(where, copy.JobTapeOf(strconv.Itoa(j.TapeIndex), strconv.Itoa(j.TapeCount)))
	}
	return where
}

// stepsNow returns the steps for the present tape. For each one, a job plans again. What comes
// before the first plan stays with the first tape.
func stepsNow(j job.Job) []job.Step {
	for i, s := range slices.Backward(j.Steps) {
		if s.Name == job.StepPlan && s.State != job.StepPending {
			if !slices.ContainsFunc(j.Steps[:i], func(s job.Step) bool { return s.Name == job.StepPlan }) {
				return j.Steps
			}
			return j.Steps[i:]
		}
	}
	return j.Steps
}

func stepTitle(name string, tapes []string) string {
	switch name {
	case job.StepSummary:
		return copy.JobSummary
	case job.StepPlan:
		return copy.JobPlan
	case job.StepFormat:
		return copy.JobFormat
	case job.StepRead:
		return copy.JobRead
	case job.StepWrite:
		if len(tapes) == 1 {
			return copy.JobWriteTo(tapes[0])
		}
		return copy.JobWrite
	case job.StepVerify:
		return copy.JobVerify
	case job.StepFinalize:
		return copy.JobFinalize
	case job.StepClean:
		return copy.JobClean
	}
	return name
}

func newQueue(jobs []job.Job, now time.Time) QueueVM {
	// The arrows move a job only among those that wait for a drive.
	movable := func(j job.Job) bool { return j.State == job.Queued && !j.HoldsDrive }
	var order []int64
	for _, j := range jobs {
		if movable(j) {
			order = append(order, j.ID)
		}
	}
	var vm QueueVM
	for _, j := range jobs {
		row := newQueueRow(j, now)
		if movable(j) {
			move := func(label, glyph string, to job.Direction, end int64) ui.Action {
				return ui.Action{
					Label: label, Of: j.Title, Glyph: glyph, URL: routes.JobMove(j.ID), Name: "to", Value: string(to),
					Target: "#" + queueID, Disabled: j.ID == end,
				}
			}
			row.Moves = []ui.Action{
				move(copy.JobMoveUp, "↑", job.Up, order[0]),
				move(copy.JobMoveDown, "↓", job.Down, order[len(order)-1]),
			}
			if j.ID == order[0] {
				row.Pill = copy.JobNextWith(row.Pill)
			}
		}
		vm.Rows = append(vm.Rows, row)
	}
	return vm
}

func newQueueRow(j job.Job, now time.Time) QueueRowVM {
	row := QueueRowVM{ID: queueID + "-" + strconv.FormatInt(j.ID, 10), Title: j.Title}
	if j.Position > 0 {
		row.Title = copy.JobPlace(format.Count(j.Position), j.Title)
	}
	if len(j.Tapes) > 0 {
		row.Pill, row.Tone = strings.Join(j.Tapes, " + "), ui.Warn
	}
	var caption []string
	switch {
	case j.Automatic:
		caption = append(caption, copy.JobAutomatic)
	case j.AddedBy != "":
		caption = append(caption, copy.JobAddedBy(j.AddedBy))
	}
	act := func(label, method, url, target string) ui.Action {
		return ui.Action{Label: label, Of: j.Title, Method: method, URL: url, Target: "#" + target}
	}
	remove := act(copy.JobRemove, "DELETE", routes.Job(j.ID), queueID)
	switch {
	case j.State == job.Scheduled:
		if j.ScheduledAt != nil {
			caption = append([]string{format.DateTime(*j.ScheduledAt, now)}, caption...)
		}
		row.Pill, row.Tone = copy.JobScheduled, ui.Muted
		row.Actions = []ui.Action{act(copy.JobRunNow, "", routes.JobRunNow(j.ID), queueID), remove}
	case j.StartedAt != nil:
		// Somebody has resumed it, so it can only be cancelled. If its drive is there,
		// it is in the card above in a moment.
		cancel := act(copy.JobCancel, "", routes.JobCancel(j.ID), runningCardID)
		cancel.Confirm = copy.JobCancelAsk(j.Title)
		row.Actions = []ui.Action{cancel}
		if j.HoldsDrive {
			row.Pill, row.Tone = copy.JobContinues, ui.Info
		}
	default:
		row.Actions = []ui.Action{remove}
	}
	row.Caption = strings.Join(caption, " · ")
	return row
}

// doneFor is how long a job stays on the page.
const doneFor = 30 * 24 * time.Hour

func newDone(page paging.Page[job.Job], now time.Time) DoneVM {
	var vm DoneVM
	for _, j := range page.Items {
		if j.FinishedAt != nil && now.Sub(*j.FinishedAt) <= doneFor {
			vm.Rows = append(vm.Rows, newDoneRow(j, now))
		}
	}
	if page.Next != "" || len(vm.Rows) < len(page.Items) {
		vm.HistoryURL = routes.JobHistory("")
	}
	return vm
}

func newHistory(shell layout.ShellVM, page paging.Page[job.Job], now time.Time) HistoryVM {
	vm := HistoryVM{Shell: shell}
	for _, j := range page.Items {
		vm.Rows = append(vm.Rows, newDoneRow(j, now))
	}
	if page.Next != "" {
		vm.OlderURL = routes.JobHistory(page.Next)
	}
	return vm
}

func newDoneRow(j job.Job, now time.Time) DoneRowVM {
	row := DoneRowVM{Title: j.Title, What: lastDetail(j), LogURL: routes.JobLog(j.ID)}
	if j.FinishedAt != nil {
		row.When = format.Date(*j.FinishedAt, now)
		if row.What == "" && j.StartedAt != nil {
			row.What = copy.JobTook(format.Duration(j.FinishedAt.Sub(*j.StartedAt)))
		}
	}
	switch j.State {
	case job.Failed:
		row.Result, row.Tone = copy.JobResultFailed, ui.Bad
	case job.Cancelled:
		row.Result = copy.JobResultCancelled
	default: // job.Done
		row.Result, row.Tone = copy.JobResultDone, ui.Ok
		if j.Kind == checking.Name {
			// Such a job is done too when the tape has failed, and only What says which.
			row.Result, row.Tone = copy.JobResultChecked, ui.Muted
		} else if slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepDone }) {
			row.Result = copy.JobResultVerified
		}
	}
	return row
}

// lastDetail is the reason of a failure, or what the last step with something to say
// has done.
func lastDetail(j job.Job) string {
	for _, s := range slices.Backward(j.Steps) {
		if s.Detail != "" {
			return s.Detail
		}
	}
	return ""
}

// NewDrives gets the jobs that are under way too, because a drive is idle for the
// registry while its job is paused.
func NewDrives(list []drives.Drive, jobs []job.Job, now time.Time) DrivesVM {
	var vm DrivesVM
	for _, d := range list {
		i := slices.IndexFunc(jobs, func(j job.Job) bool { return j.HoldsDrive && j.Drive == d.Serial })
		var holder int64
		if i >= 0 {
			holder = jobs[i].ID
		}
		one := newDrive(d, holder, now)
		// The tape of a paused job stays, because it goes on with it.
		if d.Loaded != nil && d.State != drives.StateGone && d.Job == 0 && (holder == 0 || jobs[i].State == job.Waiting) {
			one.Eject = ui.Action{Label: copy.DriveEject, Of: d.Serial, URL: routes.DriveEject(d.Serial), Target: "#" + drivesID}
		}
		vm.Drives = append(vm.Drives, one)
	}
	return vm
}

// Calibrates explains why a drive with a new tape is busy for so long, or is "" if it does
// not calibrate one.
func Calibrates(d drives.Drive, now time.Time) string {
	if d.Calibrating.IsZero() {
		return ""
	}
	usual, longest := d.Generation.Calibration()
	return copy.DriveCalibrates(format.Generation(d.Generation), format.About(usual), format.Duration(longest), format.DateTime(d.Calibrating, now))
}

func newDrive(d drives.Drive, holder int64, now time.Time) DriveVM {
	vm := DriveVM{Model: copy.JobDriveModel(format.Generation(d.Generation), d.Model), Tape: copy.JobDriveEmpty}
	switch d.State {
	case drives.StateIdle:
		vm.State, vm.Tone = copy.JobDriveIdle, ui.Ok
	case drives.StateNeedsCleaning:
		vm.State, vm.Tone = copy.JobDriveCleaning, ui.Warn
	case drives.StateNew:
		vm.State, vm.Tone = copy.JobDriveNew, ui.Violet
		if d.Replaced() {
			vm.State, vm.Tone = copy.JobDriveReplaced, ui.Muted
		}
	case drives.StateGone:
		vm.State, vm.Tone, vm.Tape = copy.JobDriveGone, ui.Bad, ""
		if !d.Chosen() {
			vm.Tone = ui.Muted // no job waits for it
		}
	default: // drives.StateBusy
		vm.State, vm.Tone = copy.JobDriveBusy, ui.Info
		if d.Cleaning {
			vm.State = copy.JobDriveCleans
		}
	}
	if l := d.Loaded; l != nil {
		switch {
		case l.Tape != "":
			vm.Tape, vm.Code = l.Cartridge.Volume.Name, l.Tape
		case l.Blank:
			vm.Tape = copy.JobDriveBlank
		default:
			vm.Tape = copy.JobDriveForeign
		}
	}
	switch {
	case d.Job != 0:
		vm.Job = copy.JobDriveUsed(strconv.FormatInt(d.Job, 10))
	case holder != 0:
		vm.Job = copy.JobDriveKept(strconv.FormatInt(holder, 10))
		if d.State == drives.StateIdle {
			vm.State, vm.Tone = copy.JobDriveBusy, ui.Info
		}
	}
	if note := Calibrates(d, now); note != "" {
		vm.State, vm.Tone, vm.Tape, vm.Note = copy.DriveCalibrating, ui.Info, copy.JobDriveNewTape, note
	}
	return vm
}
